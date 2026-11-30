Title: Load testing: find what breaks first
Part: Scale
Time: 3 hours
Summary: Put booking under load without touching real data, read the results honestly, and learn what a waiting room does and does not fix.

## Goal

Before building a waiting room, know what happens without one. You end with a repeatable test, a table of numbers to beat, and proof that no seat is sold twice under load.

## Run it

```bash
go install go.k6.io/k6/v2@v2.4.0     # once; then put the Go bin folder on PATH, or set K6 to the file
docker compose -f deploy/docker-compose.yml up -d db
python scripts/loadtest.py           # about 3 minutes; the report lands in loadtest/.out
```

## Test a copy, never the real thing

A load test writes thousands of orders. Against your normal stack it would fill the database with junk and could send **real email** to made-up addresses.

```
            ┌─────────┐  HTTP   ┌──────────────────┐        ┌──────────────────────┐
            │   k6    │ ──────▶ │ booking (:18082) │ ─────▶ │ eventx_loadtest (db) │
            └─────────┘         └──────────────────┘        └──────────────────────┘
                                  │ gRPC GetShow
                                  ▼
                                stand-in for catalog (:19080), throwaway signing key
```

| Danger | How the copy avoids it |
|---|---|
| junk in your data | its own database, created and dropped by the script |
| email and refunds | no Kafka publisher, no payment address: events stay in the outbox table |
| junk in the catalog | `loadtest/stub` answers `GetShow` with a made-up hall |
| using the real signing key | the stand-in makes a new key; booking only gets its public half |

It still shares your Postgres server and CPU, so dev services are slow while it runs.

## The ideas

### Open and closed load

A **closed** model has N users in a loop: when the server slows, they send less, and the server looks healthier than it is. An **open** model sends requests at a fixed rate whatever happens, as real visitors do. `browse.js` is open (`constant-arrival-rate`); its **Never sent** column counts requests k6 could not start on time. `onsale.js` is a burst of buyers who each try until they succeed or give up.

### Percentiles, not averages

**p95 = 400 ms** means 95 of 100 requests were faster, and 5 were slower. An average of 20 ms can hide thousands of people waiting seconds. Read the median for the typical visit and p99 for the unlucky one.

### Correct comes before fast

A `409` is a **right answer**: someone else got the seat. The script tells k6 so, and counts it separately from real failures. After every rush it asks the database whether any seat belongs to two live orders, and whether held seats equal the seats in pending orders. A fast system that double-sells has failed.

### Find out which part failed

"81 requests failed" is not a finding. **Where** did they fail?

- **Not connected** (status 0): the request never reached the service.
- **Server errors**: it arrived and was answered badly.

## The baseline

One machine (16 CPUs, 16 GB, Windows 11) ran k6, one booking process and Postgres, with a 1000-seat hall. Treat the numbers as something to compare against, not as production capacity.

### Browsing the seat map

| Asked | Served | Median | p95 | p99 | Booking CPU cores |
|---|---|---|---|---|---|
| 200/s | 200/s | 1 ms | 4 ms | 8 ms | 0.3 |
| 1000/s | 1000/s | 1 ms | 6 ms | 26 ms | 1.5 |
| 2000/s | 1995/s | 1 ms | 25 ms | 95 ms | 3.1 |
| 4000/s | 3893/s | 3 ms | 85 ms | 201 ms | 5.9 |

The database barely noticed: the 1.5 second seat cache (chapter 6) answers almost every request.

!!! warning "The limit you cannot see on one machine"
    Each response is **119 KB**. The web app refreshes the map every 5 seconds, so 1000 requests a second is only 5,000 people watching one show, and already about **119 MB/s** (950 Mbit/s). Here the data never left the computer. On a real network, bandwidth runs out long before CPU. Compressed, the same map is 27 KB.

### The on-sale rush

| Buyers, within 1 s | Got seats | Told sold out | Refused holds (409) | Server errors | Time to seats p95 | No double selling |
|---|---|---|---|---|---|---|
| 100 | 100 | 0 | 1 | 0 | 104 ms | yes |
| 300 | 300 | 0 | 20 | 0 | 0.9 s | yes |
| 600 | 500 | 100 | 246 | 0 | 1.6 s | yes |

Repeats of the 600-buyer run gave between 246 and 312 refusals. Roughly **one hold attempt in three** was wasted work: a map read, a transaction and a retry that sold nothing. Twice the buyers caused far more than twice the collisions.

### The failure that was not booking's

With 300 buyers arriving in the same instant, 81 requests failed. All 81 said *the target machine actively refused it*, and booking's log had no trace of them. Desktop editions of Windows keep only a short queue of connections waiting to be accepted. Spreading the arrivals over one second removed every refusal.

Production Linux has the same kind of queue (`somaxconn`), larger and configurable. **Check the test rig before blaming the code.**

### One change at a time

During the rush all 16 database connections were busy. The obvious fix is a bigger pool. Three runs each, 600 buyers:

| Pool | Hold p95 | Time to seats p95 |
|---|---|---|
| 16 | 374, 406, 506 ms | 1.6, 1.8, 1.8 s |
| 40 | 420, 523, 586 ms | 1.7, 1.9, 1.9 s |

No improvement, and possibly a little worse. The ranges overlap, so three runs cannot say which is better; they do say the bigger pool did not help. A full pool shows that requests are waiting, not that more connections would let the database go faster. **Keep the default.**

## What a waiting room changes

| Problem found | Does a queue help? |
|---|---|
| collisions growing with the crowd | **yes**: admit buyers at a rate the hall can absorb |
| everyone reading a 119 KB map at once | **yes**: only admitted people see it |
| the map being 119 KB | **no**: compress it, or send only what changed |
| a burst of new connections | **no**: the queue itself must absorb that, so it has to be very cheap |
| fairness | **yes**: without one, the fastest connection wins |

Be honest about the scale: at 600 buyers booking coped, with no errors. A queue is for the crowd this machine cannot create. Chapter 27 runs this test again with the queue in front.

## Try it

!!! try "Make the operating system the bottleneck"
    `python scripts/loadtest.py --only onsale --buyers 300 --arrive 0`. Compare **Not connected** with the same run at `--arrive 1`.

!!! try "Prove the invariant check can fail"
    Run with `--only onsale --buyers 100 --keep`, then in `psql` on `eventx_loadtest` look at `seats` and `order_items`. Write the query that would show a double sale, and compare it with `verify()` in `scripts/loadtest.py`.

!!! try "Predict, then measure"
    Before running, write down what you expect at `--rates 6000`. Which gives out first: booking, k6 or memory? What in the report tells you?

## Limits of this test

One booking process, no gateway (its per-address rate limit would stop a single test machine at 600 requests a minute), 15 second steps, k6 competing for the same CPU, and a few hundred buyers where a real on-sale has hundreds of thousands.

## Check yourself

1. Why can a closed model hide an overload?
2. p95 improved but the average got worse. Is that possible?
3. Why is a `409` not an error, and when would many of them still be a problem?
4. The pool was full. Why was a bigger one not the answer?
