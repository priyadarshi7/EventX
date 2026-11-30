Title: Running a sale: the admin screen, metrics and alerts
Part: Scale
Time: 5 hours
Summary: Controls that show when two services disagree, the numbers that matter during a sale, and alerts that are tested before they are needed.

## Goal

An admin puts an event behind a queue from the web app, watches the sale, and is told when something is wrong. After this lesson you can run a sale without touching a terminal or a database.

## See it first

Restart booking, the gateway and the waiting room, then restart Prometheus so it reads the new target:

```bash
docker compose -f deploy/docker-compose.yml up -d
docker compose -f deploy/docker-compose.yml restart prometheus
```

Sign in as an admin, open **Admin, Sale queues**, and add a queue. Watch the same numbers in Grafana (`http://localhost:3001`, the *Waiting room* row).

!!! warning "A queue closes sales at once"
    From the moment you save, nobody sees seats without a turn, so nobody buys until the sale starts. The form says so, because setting next week's time on an event already on sale would close it for a week.

## The ideas

### 1. Show the disagreements

A sale is two records: the **queue** in Redis and the **gate** in booking's database. Either can be lost or changed alone. A screen that reads only one lies exactly when it matters.

| Queue | Gate | Shown as | Meaning |
|---|---|---|---|
| yes | yes | Scheduled, Waiting room open, Selling | healthy |
| yes | no | **Not enforced** | anyone can buy |
| no | yes | **Sales stuck** | nobody can buy |
| unreadable | yes | Closed | Redis is down; you can still reopen |

If a side cannot be reached, the screen says so and draws **no conclusion** from it. "No gate seen" and "could not ask" are different facts. It also never says "No queues" when it cannot see them.

### 2. Say what is half done

Saving writes to two places. When the second fails, "something went wrong" leaves the admin guessing whether the event is open. Each failure has its own message:

| Failure | Message |
|---|---|
| booking unreachable | nothing changed |
| gate set, queue not saved | booking is closed: retry, or reopen sales |
| gate lifted, queue not removed | sales are open: the leftovers remain |

### 3. Two kinds of number

| Kind | Example | Across several copies |
|---|---|---|
| counter: what this copy did | buyers let in | `sum` |
| gauge of shared state | buyers waiting (read from Redis) | `max`: every copy reports the same |

Summing a shared gauge over three copies shows three times the crowd.

The queue gauges are read **when Prometheus asks**, so they cannot go stale. When Redis cannot be read, the service reports `eventx_waitingroom_redis_up 0`, because series that silently vanish look like "nothing to report".

### 4. Labels must be few

`event` is a label because admins create a handful of queues. A label per buyer would create a series per buyer and exhaust Prometheus. Refusals are labelled by **reason**, from a fixed list:

```
signed_out  no_pass  expired  invalid  wrong_account  wrong_event  not_configured
```

The buyer is told the same thing whatever the reason; only the metrics know. `expired` is everyday. `invalid` with nothing accepted means the two services hold different keys.

### 5. A series that does not exist

The obvious alert for a stuck queue:

```
waiting > 0 and rate(admissions[2m]) == 0
```

On a copy that has never admitted anyone, the admissions counter **does not exist**, its rate is nothing, and nothing never equals zero: the alert stays silent in the worst case. Write it the other way round:

```
(waiting > 0 and selling == 1)  unless  rate(admissions[2m]) > 0
```

The same reason makes booking create every refusal series at zero when it starts.

### 6. Test the alerts

An alert is code that runs only in emergencies. `deploy/observability/alerts_test.yml` feeds made-up series in and states which alerts must fire, and which must **not** (a queue before its sale, expired passes, one copy of two admitting):

```bash
docker run --rm -v "$PWD/deploy/observability:/w" -w /w --entrypoint promtool \
  prom/prometheus:v2.55.1 test rules alerts_test.yml
```

## What to watch during a sale

| Panel | Healthy | If not |
|---|---|---|
| let in vs chosen rate | the lines meet | rounds failing, or the line is empty |
| choosing now | below rate x minutes | the setting is not what you think |
| turns lost | a small share | a long wait, or a broken waiting page |
| at booking's gate | mostly accepted, some `no_pass` and `expired` | `invalid`: keys differ |
| gate lookup failures | zero | booking's database |

| Alert | Severity |
|---|---|
| `WaitingRoomNotAdmitting`, `WaitingRoomCannotReachRedis`, `GateLookupFailing`, `AdmissionPassesAllRejected`, `GateWithoutPassKey` | critical |
| `WaitingRoomRoundsFailing`, `WaitingRoomManyAbsent` | warning |

## The API added

| Request | Who | Returns |
|---|---|---|
| `GET /queue/admin/queues` | admin | `items` with a `state` each, and `unreachable` |
| `PUT`, `DELETE /queue/admin/queues/{event}` | admin | switch on, change, switch off |
| `GET /internal/gates` (booking) | admin | gates in force; not routed by the gateway |

## What can go wrong

- **Turning the rate down mid-sale** takes effect within a second; turns already running continue.
- **A queue lapses** a day after the sale starts, with its gate: the event is open again.
- **No audit trail** beyond the log line naming the admin who changed a queue.
- **No one is paged:** the project has no Alertmanager, so alerts show in Prometheus only.

## Try it

!!! try "Cause Sales stuck"
    With a queue on, delete its settings from Redis (`DEL "wr:{<event id>}:cfg"`). What does the screen show, and what do buyers see? Make sure you connect to the Redis your services use (see below).

!!! try "Write the naive alert"
    Change `unless ... > 0` to `and ... == 0` in `alerts.yml` and run the tests. Which case fails, and why?

!!! warning "Which Redis?"
    If another Redis runs on your machine (for example inside WSL), `localhost:6379` may reach it while `docker compose exec redis` reaches the container. Compare `redis-cli info server | grep run_id` from both before believing what you see.

## Check yourself

1. Why does the screen need both services to answer "is this sale healthy"?
2. Three copies report 500 waiting each. What do you graph?
3. Why can an alert that compares a rate with zero never fire?
4. Which refusal reason should wake someone, and which should not?
