Title: Events: the transactional outbox and Kafka
Part: Events
Time: 4 hours
Summary: Publish an event if and only if the database transaction commits, relay it to Kafka at-least-once, and let consumers deduplicate.

## Goal

When booking changes an order, an event reaches Kafka **if and only if** the change was committed, in order per order, even when Kafka is down.

!!! note "Later changed"
    Chapter 21 replaces the polling relay with Debezium and has the database build the message. The relay remains as the way back (`OUTBOX_PUBLISHER=poll`).

## The idea

### The dual-write problem

You want to update the database **and** publish a message. Two systems, no shared transaction:

| Order | Failure | Result |
|---|---|---|
| DB commit, then publish | crash in between | order changed, **nobody told** |
| publish, then DB commit | commit fails | **told about something that never happened** |

Retrying does not fix this. The only way out is to make both writes go to **one** system.

### The transactional outbox

Write the event as a **row in the same database, in the same transaction** as the state change. A separate process (the relay) reads unpublished rows and sends them to Kafka.

```
BEGIN;
  UPDATE orders SET status='confirmed' ...;
  INSERT INTO outbox_events (...) VALUES (...);     -- atomic with the line above
COMMIT;                                              -- both exist, or neither

relay:  read unpublished rows -> publish to Kafka -> mark published
```

Invariant 4 from the plan: *an event is published if and only if its transaction commits.*

### Delivery guarantee: at-least-once

The relay can crash after publishing but before marking the row. On restart it publishes again. So consumers **will** see duplicates sometimes. We do not pretend otherwise: every event has a unique `event_id` and consumers deduplicate on it. ("Exactly-once" end to end is built from at-least-once delivery plus idempotent consumers.)

### The schema

```sql
CREATE TABLE outbox_events (
    id           BIGSERIAL PRIMARY KEY,          -- relay order
    event_id     UUID NOT NULL UNIQUE,           -- what consumers dedupe on
    topic        TEXT NOT NULL,
    key          TEXT NOT NULL,                  -- Kafka partition key = order id
    type         TEXT NOT NULL,                  -- order.created | confirmed | cancelled | expired
    payload      JSONB NOT NULL,
    request_id   TEXT,                           -- tracing (chapter 15)
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    published_at TIMESTAMPTZ
);
CREATE INDEX outbox_unpublished_idx ON outbox_events (id) WHERE published_at IS NULL;
```

The **partial index** only contains unpublished rows, so it stays tiny however many events you have published.

### Emitting inside the transaction

One SQL statement snapshots the order **after** the status change, so the event describes the state that was actually committed:

```sql
-- name: EmitOrderEvent :exec
INSERT INTO outbox_events (event_id, topic, key, type, payload, request_id)
SELECT gen_random_uuid(), 'order.events', o.id::text, @type,
       jsonb_build_object('order_id', o.id, 'user_id', o.user_id, 'show_id', o.show_id,
                          'status', o.status, 'total_paise', o.total_paise, 'seats', (...)),
       @request_id
FROM orders o WHERE o.id = @order_id;
```

Call it from `Reserve` (`order.created`), `Confirm` (`order.confirmed`), `Cancel` (`order.cancelled`) and `ExpireStale` (`order.expired`), **inside the same transaction**. Rules: a duplicate confirm or cancel emits **nothing**; a rolled-back `Reserve` leaves **no** event.

!!! note "What not to put in an event"
    No event title or user email. Booking does not own them; copying them creates stale data you must keep in sync. Consumers look up what they need from the owner (chapter 13).

### The relay

```go
func (r *Relay) RunOnce(ctx context.Context) (int, error) {
    tx, _ := r.pool.Begin(ctx)
    defer tx.Rollback(ctx)
    q := db.New(tx)

    if got, _ := q.TryLockRelay(ctx); !got { return 0, nil } // pg_try_advisory_xact_lock: one relay fleet-wide
    rows, _ := q.PickUnpublished(ctx, r.batch)               // ORDER BY id
    if len(rows) == 0 { return 0, nil }

    if err := r.pub.Publish(ctx, toMessages(rows)); err != nil {
        return 0, err               // nothing marked: the same rows are retried next round
    }
    _ = q.MarkPublished(ctx, ids)   // sent but not marked => re-sent later (at-least-once)
    return len(rows), tx.Commit(ctx)
}
```

Why each piece:

- **Advisory transaction lock** (`pg_try_advisory_xact_lock(727001)`): only one relay across all replicas runs at a time, which keeps `id` order. The lock releases automatically when the transaction ends, even on a crash.
- **Synchronous publish** with an **idempotent producer** and `acks=all` (franz-go): the relay knows the broker has the message before marking it.
- **Key = order id**: Kafka keeps order within a partition, so one order's events stay in sequence.
- **Backoff on failure** (1 s growing to 30 s) with a log line. Booking keeps serving orders while Kafka is down; events accumulate in the table and drain later.

### Kafka in one page

A **topic** is split into **partitions**; each is an ordered log. A **consumer group** shares a topic's partitions among its members; each partition is read by one member at a time. An **offset** is a consumer's position. **Committing** an offset says "I have handled everything before this". Ordering is guaranteed per partition, not per topic, which is why we key by order id.

Dev setup in `docker-compose.yml`: a single `apache/kafka` node in **KRaft** mode (no ZooKeeper), 3 partitions, host listener `localhost:9092`. One broker means no fault tolerance: dev only; production uses a managed cluster.

## Build it

1. Migration `outbox_events` (above), then `queries/outbox.sql`: `EmitOrderEvent`, `TryLockRelay`, `PickUnpublished`, `MarkPublished`.
2. `reservation/events.go`: `emit(ctx, q, orderID, type)` and the four type constants. Call it in each transition **inside the existing transaction**.
3. `outbox/relay.go`: `Relay.RunOnce`, `Relay.Run` (loop with backoff, context-aware).
4. `outbox/kafka.go`: a `Publisher` over franz-go with headers `event_id`, `type`.
5. In `main.go`: if `KAFKA_BROKERS` is set, start `go relay.Run(ctx, 500*time.Millisecond)`; if unset, log a loud warning (events accumulate).

## Prove it

- One event per state transition; confirm twice emits one.
- The payload is a **snapshot**: change the order afterwards and the event still shows the old values.
- A rolled-back `Reserve` leaves no outbox row.
- Relay publishes in `id` order and marks rows.
- **Kafka down**: orders still return `201`; outbox backlog grows; after Kafka returns it drains to zero (check with `SELECT count(*) FROM outbox_events WHERE published_at IS NULL`).
- Two relays racing do not duplicate events.

```bash
docker exec deploy-kafka-1 /opt/kafka/bin/kafka-console-consumer.sh \
  --bootstrap-server localhost:9092 --topic order.events --from-beginning --property print.headers=true
```

## Pitfalls

!!! warning "No retention (yet)"
    Published rows are never deleted. Add a cleanup job (delete rows older than N days that are published) before this table becomes your largest.

!!! warning "A poison row blocks the relay"
    The payload is built by our own SQL so it should always encode. If one row ever could not, it would block everything behind it. A dead-letter path is a known gap.

## Exercises

1. Run the relay with `kill -9` between publish and mark (add a test hook) and show a consumer receives a duplicate with the **same** `event_id`.
2. Add `order.refunded`. Which service emits it, and from which transaction?
3. Replace payment's synchronous HTTP call to booking with an event-driven handshake. What new failure modes appear? (This is one of the "What next" options.)
