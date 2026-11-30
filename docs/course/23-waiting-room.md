Title: The waiting room: a fair queue in Redis
Part: Scale
Time: 5 hours
Summary: A new service that holds the crowd for a big sale, puts the waiting room in random order, and lets buyers in at a steady rate however many copies are running.

## Goal

An admin switches a queue on for an event. Buyers join, see their position, and are admitted at the chosen rate. This lesson builds the queue; chapter 24 makes booking enforce it.

!!! note "The queue and the door"
    This chapter decides who is admitted. What stops everyone else is the signed pass of chapter 24.

## See it first

```bash
docker compose -f deploy/docker-compose.yml up -d redis
python scripts/queue_demo.py
```

Twelve pretend buyers, one sale. B1 to B8 enter the waiting room in that order; B9 to B12 arrive after the start. A real run:

```
time      B1    B2    B3    B4    B5    B6    B7    B8    B9   B10   B11   B12
  -0s   wait  wait  wait  wait  wait  wait  wait  wait     -     -     -     -
  +1s     #3    #6    #7    #4    #2    #1    #5    #8    #9   #10   #11   #12
  +3s     #1    #4    #5    #2    IN    IN    #3    #6    #7    #8    #9   #10
  +8s     IN    IN    IN    IN    IN    IN    IN    #1    #2    #3    #4    #5
```

The first to arrive is not first. The latecomers are behind everyone who waited, in the order they came.

## The rules

BookMyShow has told buyers that a waiting room opens an hour before a sale, that everyone in it gets a random position when the sale begins, and that arriving early does not help. For one 2025 release, news reports gave buyers 4 minutes and 4 tickets. We follow those, and decide the rest ourselves:

| Rule | Source |
|---|---|
| room opens 1 hour before; random order at the start | BookMyShow |
| 4 minutes to choose, 4 tickets (booking enforces both, chapter 24) | reported for one release; admin can change both |
| arriving after the start: back of the line, in order | ours |
| one place per account, kept across refreshes and devices | ours (BookMyShow warned that refreshing loses it) |
| away for more than 2 minutes **when your turn comes**: place dropped | ours |

## The ideas

### 1. State lives in Redis, so the service has none

Any copy can answer any buyer, and copies can be added during a sale. Per event:

| Key | Type | Holds |
|---|---|---|
| `wr:{event}:cfg` | hash | sale time, rate, window |
| `wr:{event}:line` | sorted set | who is waiting; **the score is the order** |
| `wr:{event}:seen` | sorted set | when each was last heard from |
| `wr:{event}:in` | sorted set | admitted, scored by when it runs out |
| `wr:{event}:seq` | counter | numbering for latecomers |
| `wr:{event}:bucket` | hash | unused admission allowance |

A sorted set finds anyone's position (`ZRANK`) and takes the front (`ZPOPMIN`) quickly even with hundreds of thousands of members.

The `{event}` braces are a **hash tag**: Redis Cluster places keys by what is inside them, so one event's keys share a node. A script may only touch keys on one node.

Every key **expires** a day after the sale starts. Anything that grows must have an end.

### 2. One script, one step

"Do you have a place? No? Add one" as two commands lets two tabs both answer *no*. A **Lua script** runs inside Redis with nothing in between. See `scripts/place.lua`.

The cost: while a script runs, Redis does nothing else. So scripts must be short, which is why one admission round looks at no more than 500 places.

### 3. Random order without a shuffle

Shuffling 200,000 people at the moment of sale would stall Redis. Instead each person gets a **random score on arrival**:

```
waiting room:   score = secure random number in [0, 1)
after start:    score = 1 + next number        (so always behind, in order)
```

Sorting by score gives a uniformly random order for the room, and nothing happens at the start except that positions become visible. `ZADD ... NX` keeps the first score, so refreshing cannot roll again. The number comes from the server's secure source: a client that could choose it would choose zero.

### 4. One clock

Ten copies of a service have ten clocks. The scripts ask Redis (`TIME`), so "has the sale started?" has one answer. Tests pass their own time instead, which lets them jump half an hour in a microsecond.

### 5. Admit with a token bucket

Allowance grows at the configured rate; admitting spends it. It is **capped at five seconds' worth**: without a cap, ten quiet minutes would be saved up and spent on the next stampede.

Because the allowance is in Redis and spent inside one script, every copy can run the admission round every second, and together they admit no more than one would. **No leader election.**

Choosing the rate: roughly *people you want choosing at once ÷ minutes each takes*. Chapter 22 saw collisions climb steeply between 300 and 600 simultaneous buyers in a 1000-seat hall. At most `rate × window` can be inside: 100 a minute × 4 minutes = 400.

### 6. Asking is the heartbeat

The queue cannot see a closed tab. Each status request records "still here", and someone silent for two minutes when their turn arrives is skipped, costing no allowance.

The server tells each client when to ask again (`poll_after_seconds`): every 30 seconds far back, every 2 near the front. The longest pause must stay well under the idle limit, or obedient buyers would be dropped; a test enforces that.

## The API

| Request | Who | Does |
|---|---|---|
| `POST /queues/{event}/join` | signed in | take a place (safe to repeat) |
| `GET /queues/{event}/me` | signed in | position, estimated wait |
| `PUT /admin/queues/{event}` | admin | switch on or change |
| `GET /admin/queues/{event}` | admin | settings and counts |
| `DELETE /admin/queues/{event}` | admin | switch off |

```bash
python scripts/run_service.py booking              # switching a queue on tells booking (chapter 24)
python scripts/run_service.py waitingroom          # :8085
curl -X PUT http://localhost:8085/admin/queues/$EVENT -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{"sale_starts_at":"2026-12-01T12:00:00+05:30","admit_per_minute":100}'
```

The buyer's identity comes from the token and never from the request, so nobody can move someone else's place.

## Testing it

```bash
cd services/waitingroom && go test ./...        # needs Docker
```

| Claim | Test |
|---|---|
| arriving early buys nothing | rank correlation between arrival and position stays near 0 for 1000 buyers |
| one place per account | 50 concurrent joins, then the same position every time |
| rate is respected | 20 seconds at 2 a second admits exactly 40 |
| copies do not add up | 10 simultaneous rounds admit 30, not 300 |
| quiet time is not saved up | after 10 idle minutes, 50 at once and no more |
| absent buyers are free | the next person present gets in |
| only admins switch queues | users and partners get 403 |

Seven rules were broken on purpose, one at a time, and a test failed for each. A test you have never seen fail may not be testing anything.

## What can go wrong

- **Redis is down:** requests get `503` and "retry"; nobody new is admitted. Those already holding a pass can finish (chapter 24).
- **Redis loses data** (restart without persistence, or failover to a lagging replica): places are lost. A real sale needs persistence and a replica, and a plan for this.
- **One account, one place, many accounts:** a scalper with 500 accounts has 500 tickets in the draw. Verified accounts, limits per phone or card, and bot checks are separate work.

## Try it

!!! try "Look inside during a run"
    While the demo runs: `docker compose -f deploy/docker-compose.yml exec redis redis-cli -n 15 --scan`, then `ZRANGE <the line key> 0 -1 WITHSCORES`. Find who is below 1 and who is above. Nothing listed? Another Redis may own `localhost:6379` (for example one inside WSL): compare `info server` from both.

!!! try "Break fairness and watch the test"
    In `place.lua`, replace `score = ARGV[3]` with the next number from `seq`. Predict which test fails and what it prints.

!!! try "Remove the cap"
    Take `math.min(cap, ...)` out of `admit.lua`. How many does the quiet-time test admit?

## Check yourself

1. Why is a random score given on arrival fairer, and cheaper, than shuffling at the start?
2. Two copies run an admission round at the same instant. Why can they not admit the same person, or twice the rate?
3. Why must `poll_after_seconds` stay below the idle limit?
4. At 120 a minute and a 4 minute window, what is the most buyers who can be choosing at once?
