Title: Load testing the queue: what it buys and what it costs
Part: Scale
Time: 3 hours
Summary: The on-sale rush again, with and without the waiting room: fewer clashes and a calmer booking service, paid for in waiting time. Then how big a crowd the line itself can hold.

## Goal

Replace "a queue helps" with numbers: how much it helps, what it costs buyers, and which setting controls the trade.

## Run it

```bash
docker compose -f deploy/docker-compose.yml up -d db redis
python scripts/loadtest_queue.py          # about 15 minutes; the report lands in loadtest/.out
```

To keep your development Redis out of the figures, give the test its own:

```bash
docker run -d --rm --name eventx-loadtest-redis -p 127.0.0.1:16379:6379 redis:7.4-alpine
python scripts/loadtest_queue.py --redis 127.0.0.1:16379
docker stop eventx-loadtest-redis
```

It is the private copy of chapter 22 (own database, throwaway keys, stand-in catalog) plus a private waiting room. Queued runs first check that a stranger really is refused the seat map, so a run cannot pass with the queue accidentally off.

!!! warning "Check the machine before you believe the numbers"
    With 0.3 GB of memory free, this machine spent its time paging: booking took more than a second to serve its own metrics page. Close other programs, and keep at least 2 GB free.

## The ideas

### 1. Change one thing

Both rushes use the same buyer, in `loadtest/k6/buyer.js`: read the map, choose two neighbouring seats, hold them, and on a refusal look again (five tries). `onsale.js` starts it at once; `queued.js` starts it after waiting in line. Any difference comes from the queue.

### 2. People do not click instantly

Chapter 22's buyer clicked the moment the map arrived. A real one looks first, and meanwhile others take seats. The web page re-reads the map every 5 seconds, so the oldest picture a user can click on is about 5 seconds old. `--look 5` makes each buyer wait a random time up to that. It is the most important number in this chapter, so both versions are shown.

## The results

600 buyers within a second, 1000 seats (500 pairs), one booking process, one waiting room. Three rounds of each setup; the middle value is shown. One 16 CPU machine ran everything.

### What buyers got

| Setup | Got seats | Gave up | Refused holds | Holds that sold nothing | Sale start to seats, middle | p95 |
|---|---|---|---|---|---|---|
| No queue, instant click | 500 | 0 | 269 | 35% | 0.6 s | 1.8 s |
| No queue, up to 5 s to click | 500 | 15 | 685 | **58%** | 3.3 s | 10.6 s |
| Queue, 600 a minute | 500 | 1 | 215 | **30%** | 30.1 s | 54.0 s |
| Queue, 1200 a minute | 500 | 2 | 347 | 41% | 17.7 s | 31.1 s |
| Queue, 3000 a minute | 500 | 8 | 502 | 50% | 10.4 s | 18.4 s |

No seat was sold twice in any run, there were no server errors, and all 600 buyers were accounted for. The instant-click row repeats chapter 22 (246 to 312 refusals then, 199 to 271 now), which says the two tests can be compared.

### What it cost booking

| Setup | Busiest second (requests) | Busiest second (CPU cores) | CPU seconds, whole rush | DB connections busy (peak) | Seat map reads |
|---|---|---|---|---|---|
| No queue, instant click | 793 | 1.7 | 3.7 | 16 of 16 | 869 |
| No queue, up to 5 s to click | 502 | 1.3 | 5.3 | 6 | 1268 |
| Queue, 600 a minute | **52** | 0.2 | 4.9 | 3 | 815 |
| Queue, 1200 a minute | 82 | 0.3 | 5.0 | 3 | 946 |
| Queue, 3000 a minute | 149 | 0.5 | 6.4 | 4 | 1092 |

## Reading them

### The queue flattens the peak, it does not remove work

At 600 a minute booking's busiest second fell about **ten times** (502 requests to 52). The total CPU time over the rush did not fall. The same buyers do the same things, spread over a minute. A queue protects a service from its **worst second**.

### How many are choosing at once

**Little's law**: the number inside a system = the rate they arrive × the time each stays.

| Rate | Time choosing, average | Choosing at once, about |
|---|---|---|
| 10 a second | 3.4 s | 34 |
| 20 a second | 4.1 s | 82 |
| 50 a second | 5.0 s | 250 |
| no queue | 6.1 s | nearly all 600 |

You set the first column; the rest follows. Retries lengthen the middle one, so a faster rate is worse than proportional.

### Why 600 a minute still clashes

A useful rough model: the chance that your seat has gone is about **seats taken while you decide ÷ seats still free**. At 10 buyers a second and 2.5 seconds to click, 50 seats go while you decide. With 1000 free that rarely matters; with 60 free it nearly always does. A hall that sells out always ends in that corner. A queue shrinks the top of the fraction and cannot touch the bottom. The test supports the direction (215, 347, 502, 685), not the exact formula.

### The price is waiting

The middle buyer waited 30 seconds instead of 3. And those who got nothing learned it after **61 seconds**, against 15 without a queue: the waiting room knows nothing about seats, so it lets people queue for a sold-out show. A real system should tell the line.

### Choosing the rate

| Rate | Middle wait | Holds that sold nothing | Gave up |
|---|---|---|---|
| 600 a minute | 30 s | 30% | 1 |
| 1200 a minute | 18 s | 41% | 2 |
| 3000 a minute | 10 s | 50% | 8 |

Booking was nowhere near its limit at any of these (chapter 22 served 4000 map reads a second). Here the rate is chosen by **how much clashing buyers should put up with**, against how long they wait. The measured rate matched the setting each time (599, 1198 and 2995 a minute).

### The price of asking

Buyers learned of their turn **1.3 s** after getting it (middle), 2.8 s at p95. That is what polling costs, and what a push connection would save (chapter 25). Nobody lost a place, and booking refused no pass.

## How big a crowd can the line hold?

2000 buyers in line, asking where they stand at a fixed rate:

| Asked | p95 | p99 | Waiting room CPU cores | Redis CPU cores | Waiting buyers that serves |
|---|---|---|---|---|---|
| 500/s | 4 ms | 6 ms | 0.3 | 0.15 | about 17,000 |
| 1000/s | 4 ms | 7 ms | 0.6 | 0.23 | about 33,000 |
| 2000/s | 6 ms | 16 ms | 1.4 | 0.45 | about 67,000 |
| 4000/s | 28 ms | 51 ms | 2.3 | 0.72 | about 134,000 |

The last column is arithmetic: a buyer far back is asked to return every 30 s, 33.5 s with the random extra. At 4000/s the test could not send 169 requests on time.

Compare chapter 22: 4000 seat maps a second needed 5.9 cores and sent 119 KB each. A place cost about half that CPU, Redis included, and its answer is under 200 bytes. **Waiting must be much cheaper than browsing**, or the queue is just a second thing to overload.

!!! warning "Where it stops"
    Add waiting room copies for CPU. Redis is different: one event's queue lives on one node (its keys share a hash tag), and Redis runs commands on one core. At 0.72 of a core for 4000/s, a straight-line estimate puts one event's ceiling near 5,000 questions a second, roughly 180,000 waiting buyers. That was **not measured**. Beyond it, ask buyers less often.

## Limits of this test

- A few hundred buyers, not hundreds of thousands; everything on one machine, so k6 competes with the services.
- Buyers choose seats at random and decide within 5 seconds. Real ones want the same good seats (more clashes), and their page refreshes the map while they look (more reads).
- Everyone was in the waiting room before the sale. Late arrivals were not tested.
- No gateway, so its rate limits are not part of this. No payment step.
- Fairness (random order at the start) is covered by tests in chapter 23, not measured here.

## Try it

!!! try "Predict the next rate"
    Before running `--rates 300`, write down the refused holds and the middle wait you expect. Which did you get closer to, and why?

!!! try "Remove the endgame"
    Run with `--buyers 300`: the hall is never more than 60% sold. What happens to "holds that sold nothing"?

!!! try "A slower buyer"
    Run with `--look 30`, as if the page never refreshed. Which setup suffers most?

## Check yourself

1. Booking's total CPU did not fall. What did the queue protect?
2. At 20 admissions a second and 15 seconds to buy, how many are inside at once?
3. Why can a faster admission rate make each buyer's visit longer?
4. Your sale has 200 seats left and 50,000 in line. What should the waiting room say, and which service knows?
5. Why does adding waiting room copies not raise the ceiling for one very popular event?
