Title: Retries and dead-letter topics
Part: Distributed systems
Time: 4 hours
Summary: Decide for every failure whether to wait, give up or move the event aside, so one bad record cannot block a partition and an outage cannot empty your stream into a bin.

## Goal

A consumer that retries what can heal, moves aside what cannot, never loses an event, and lets an operator inspect and replay the failures.

!!! note "Later changed"
    This chapter is written for two consumers, notification and payment. Chapter 20 removes payment's consumer, so afterwards only notification consumes events: payment has no dead-letter topic and no Kafka permissions. The payment examples still show when a consumer should wait forever.

## The idea

### The two ways a consumer goes wrong

A consumer handles records of a partition **in order** and commits afterwards. So when one record fails, there are two bad extremes:

| Naive choice | Failure |
|---|---|
| retry forever | one bad record **blocks the partition**: every customer behind it waits |
| skip after N tries | a 2-minute outage fails **every** record N times, and your whole stream lands in the bin |

A **dead-letter topic** (DLQ) is where a record goes when it should stop blocking but must not be lost. The hard part is not the topic. It is deciding **which failures qualify**.

### Classify the error

Only the code that failed knows why, so the handler says:

| Class | Meaning | Examples | Consumer does |
|---|---|---|---|
| `Permanent` | retrying cannot help | unreadable JSON, address rejected (SMTP 55x), ticket cannot render | dead-letter **now** |
| `Transient` | a dependency is down | auth, catalog, database, mail server | retry with backoff, optionally up to `MaxTransient` |
| unclassified | a bug | nil pointer, panic, unexpected error | retry `MaxAttempts` (5), then dead-letter |

```go
user, err := s.Users.User(ctx, d.UserID)
if errors.Is(err, directory.ErrNotFound) { return s.finish(ctx, env, d, StatusSkipped, "user no longer exists") }
if err != nil { return kafkax.Transient(fmt.Errorf("look up user: %w", err)) }
```

Notice this depends on chapter 18: because `NOT_FOUND` and `UNAVAILABLE` are different codes, the handler can tell "skip" from "wait".

### Policy differs per consumer

| Consumer | `MaxTransient` | Why |
|---|---|---|
| notification | 30 minutes | a ticket stuck for one bad recipient should not hold back everyone else's |
| payment | none (wait forever) | the event is **money owed**; the only transient failure is our own database, which affects all records equally |

### The order of operations

```
handle ok          -> commit
gives up           -> write copy to DLQ (acks=all) -> commit
DLQ write fails    -> keep trying; do NOT commit
shutting down      -> do nothing; the record comes again
```

Committing before the copy is written would lose the event. Dead-lettering a failure caused by your own shutdown would dump healthy records on every deploy.

A **panic** in the handler is caught and treated as an unclassified error. Otherwise one poisonous record crash-loops the whole service.

### One DLQ and one replay topic per consumer group

```
order.events ──┬──▶ group notification ──fail──▶ order.events.notification.dlq
               │            ▲                              │  operator: replay
               │            └── order.events.notification.replay ◀──┘
               └──▶ group payment ──fail──▶ order.events.payment.dlq ...
```

Replaying into `order.events` would re-deliver the record to **every** group. Each group instead also reads its own replay topic, so a replay touches only the group that failed.

### What goes into a dead letter

The original **key, value and headers** (so a replay is faithful), plus headers saying why and where: reason, error (one line, truncated), attempts, original topic, partition, offset, time, and a **replay count** that survives round trips, so a record bouncing forever is visible.

!!! warning "Dead-letter topics hold personal data"
    The value is the original event, and error text can quote what a server said. Keep error messages free of addresses and secrets, set a retention period, and restrict access like any other data store.

### What you give up: ordering

Once a record is moved aside, later records for the same key are processed **before** it. Check each consumer: can it cope?

- notification acts only on `order.confirmed`, and payment only on `order.cancelled`, so neither depends on the order between two events it handles.
- A replayed ticket older than `NOTIFY_MAX_AGE` (72 h) is recorded as skipped, not mailed.

If a consumer *does* depend on order (for example, applying balance changes), you must park the whole key, not just one record.

### Replay must be safe

A replayed event is processed again, so the consumer's idempotency has to allow it. We hit this: the notification ledger recorded `failed` rows, and "have I seen this event?" would have skipped the replay forever. The rule is now: **only `sent` and `skipped` are finished**, and a `failed` row may be overwritten.

```sql
INSERT INTO notifications (...) VALUES (...)
ON CONFLICT (event_id) DO UPDATE SET status = EXCLUDED.status, detail = EXCLUDED.detail
WHERE notifications.status = 'failed';
```

## Build it

1. A shared module `libs/kafkax` (two consumers need exactly the same behaviour): `Run`, `Permanent`, `Transient`, `Config{MaxAttempts, MaxTransient, Backoff}`.
2. Put the retry loop behind a small `publisher` interface with an injectable clock and sleep, so every rule is a fast unit test with no broker.
3. Replay and discard store progress as the committed offset of a bookkeeping group (`<group>-dlq-replay`). "Pending" = end offset minus that. Nothing is deleted from the topic.
4. Metrics asked of the brokers at scrape time: `eventx_dead_letter_pending`, plus counters for retries and dead letters.
5. Alert: pending above 0 for a minute. **A DLQ nobody watches is a slower way of losing events.**
6. A command-line tool:

```bash
cd libs/kafkax
go run ./cmd/dlq -group notification                          # look
go run ./cmd/dlq -group notification -action replay -limit 5   # after fixing the cause
go run ./cmd/dlq -group notification -action discard -limit 1  # give up on one, deliberately
```

## Prove it

Unit tests (fake clock and publisher):

- Permanent: dead-lettered after one attempt. Unclassified: exactly `MaxAttempts`.
- 50 transient failures and no time limit: **nothing** dead-lettered.
- A transient failure lasting past the limit is dead-lettered, and not before.
- The dead-letter write failing three times: it waits and retries; no commit.
- Shutdown during a failure: no dead letter, no commit. A panic: dead-lettered, process survives.

Integration test against a real broker (`KAFKA_TEST_BROKERS=localhost:9092 go test ./...`): a poison record between two good ones is moved aside **and the good ones behind it are processed**; replay delivers only that record; discard works one at a time, oldest first.

Live drill:

1. Produce garbage onto `order.events`. Both groups dead-letter it; the alert fires.
2. Stop auth, pay for a seat. Notification retries and dead-letters nothing. Start auth: the ticket goes out.
3. Replay the garbage: it fails again and returns with a replay count of 1. Discard it.

!!! try "Try it"
    Set `MaxTransient` to 20 seconds, stop auth for a minute and watch tickets dead-letter one at a time. Then replay them. Why does the stream drain slowly rather than all at once?

## Hardening: the four things the first version lacked

### 1. Delayed retries, so an outage does not block a partition

Waiting in place keeps order but stalls everything behind the failing record. With **retry tiers**, a record that keeps failing transiently is copied to a delayed topic and committed:

```
order.events ──fail x3──▶ ...notification.retry.1m ──fail──▶ ...retry.10m ──fail──▶ ...retry.10m
                                                                         after 30 min total ──▶ dlq
```

- Each tier has its **own consumer group**, whose only job is to sleep until a record is due. Every record in a tier waits the same time, so they fall due in arrival order and one sleeping record delays no other.
- The record carries `retry-due`, `retry-first-failed` and `retry-attempts` headers, so the time budget is counted from the **first** failure, not per tier.
- The price is **ordering**. Use tiers only where later records may safely overtake earlier ones: notification does; payment waits in place, because its only transient failure is its own database, which affects every record alike.
- Lag on a retry group is normal during an outage, so the backlog alerts exclude it, and a separate `RetriesPilingUp` alert watches it.

### 2. Retention, without silent loss

Auto-created topics get the broker default. `EnsureTopics` creates (or corrects) them: dead letters **30 days**, retry and replay topics 7 days, with daily segments, because Kafka deletes whole segments.

Retention creates a new risk: an unhandled dead letter **disappears**. So `eventx_dead_letter_expiring` counts pending records older than 75% of the retention, and `DeadLettersExpiring` pages while there is still time. It is computed from broker offsets by timestamp, without reading any record.

### 3. Access control: only the operator can read or replay

An application check cannot protect a topic: anyone who can reach the broker can read it with any client. The control has to live **in the broker**: every process authenticates, and ACLs grant exactly what its code does.

| Principal | May | May not |
|---|---|---|
| booking | write `order.events` | read it, touch any retry or dead-letter topic |
| notification, payment | read the source, **write** their dead-letter topic, **read** their replay topic, use their retry topics | read any dead letters, write any replay topic |
| operator | read dead letters, write replay topics, write the audit topic | write `order.events` (cannot forge events) or a dead-letter topic |

Clients take credentials from `KAFKA_SASL_USERNAME`, `KAFKA_SASL_PASSWORD`, `KAFKA_SASL_MECHANISM` and `KAFKA_TLS`. Put each service's own in `services/<name>/.env`, never in the shared `.env`. Half a credential is an error, never a silent anonymous connection.

Run the secured broker and prove the rules:

```bash
docker compose -p eventx-kafka-secure -f deploy/kafka/docker-compose.secure.yml up -d --wait
docker exec eventx-kafka-secure bash /provision/provision.sh
cd libs/kafkax && KAFKA_SECURE_TEST_BROKERS=localhost:9192 go test ./... -run Access -v
```

!!! warning "A negative test that passed for the wrong reason"
    "A service cannot read dead letters" was first tested with the operator tool, which **also** needs a bookkeeping group the service lacks. We granted a service read access to the topic and the test **still passed**. The fix: read the topic directly, as a snooper would, and add a control showing that the same read succeeds for the operator. Mutate the permission, and watch your security tests fail.

The everyday dev broker stays open and unauthenticated. The secured one uses static passwords over plaintext, for testing the rules; production needs SCRAM or mutual TLS over `SASL_SSL`, secrets from a secret manager, and ACLs managed as code.

### 4. Seeing it

The Grafana dashboard (now generated by `deploy/observability/grafana/mkdash.py`) shows dead letters pending and near expiry, records waiting in retry topics, consumer failures by kind, and gRPC calls and latency.

Every replay and discard writes an **audit record** (who, what, which offsets) to `eventx.dlq.audit` **before** acting; if it cannot be written, nothing happens. With authentication on, the operator name includes the principal the broker verified.

## Known gaps

- The audit topic is writable by the operator, who could also add misleading entries; ship it to a store the operator cannot write.
- Retry tiers are fixed in code, and renaming them strands records waiting in the old topics.
- No TLS in the secured test setup.
- A delayed record can be processed twice if its partition moves while the consumer sleeps (handlers are idempotent).

## Exercises

1. Add a third tier of one hour. Which names, ACLs and retention change, and what happens to records already waiting?
2. Add `-key <order id>` to the tool to replay only one order's dead letters. Why is offset-based progress awkward for that?
3. SMTP `450 mailbox busy` is transient for one recipient but looks like an outage. How would you classify it better?
