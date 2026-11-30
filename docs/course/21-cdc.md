Title: Change data capture with Debezium
Part: Distributed systems
Time: 6 hours
Summary: Replace the polling relay with a reader of the write-ahead log, switch over without losing an event, and learn the ways a replication slot can fail quietly.

## Goal

Booking's events reach Kafka without booking publishing them, with the same bytes, keys and order as before; any outage delays events and never loses them; and an operator is told when the pipeline stops.

## The idea

### Reading the log instead of the table

The polling relay (chapter 12) asks the table "anything new?" three times a second. Postgres already writes every change, in commit order, to its **write-ahead log** (WAL). **Change data capture** (CDC) reads that log.

| | Polling relay | Debezium |
|---|---|---|
| finds new events by | querying the table | reading the WAL |
| load when idle | constant queries | almost none |
| order | by row id | by commit |
| who runs it | a goroutine in booking | a Kafka Connect worker |
| new things to operate | none | Connect, a replication slot, a publication |

CDC is not free. For one low-volume table the relay was perfectly good. You move to CDC for volume, for many tables, or to take publishing out of the application.

### The pieces

```
booking ──INSERT──▶ outbox_events ──▶ WAL ──▶ replication slot ──▶ Debezium (Kafka Connect) ──▶ order.events
                          │                        ▲
                    publication: only        remembers how far the
                    INSERTs of this table    reader has confirmed
```

- **`wal_level=logical`** makes the log carry enough to reconstruct rows.
- A **publication** says what may be read: here, inserts of one table. The relay marking rows and the cleanup deleting them are not events.
- A **replication slot** makes Postgres **keep** the log until the reader confirms it.

!!! warning "A stopped reader fills your disk"
    The slot keeps the log for as long as nobody reads it. `max_slot_wal_keep_size` bounds that (2 GB here). Past the limit the slot is **lost**, and events must be re-sent from the table. Alert long before.

### The same message from either publisher

Debezium copies one column as the message, so the complete envelope has to exist in the row. A `BEFORE INSERT` trigger builds it:

```sql
NEW.envelope := jsonb_build_object('event_id', NEW.event_id, 'type', NEW.type,
    'request_id', NEW.request_id, 'occurred_at', NEW.created_at, 'data', NEW.payload);
```

The relay was changed to send that column too. Both publishers now ship **identical bytes**, with the same key, headers and partition, so consumers cannot tell which one sent a message, and you can switch in either direction.

Debezium's **outbox event router** turns the row change into that message: the `key` column becomes the Kafka key, `envelope` the value, `topic` the destination, and `event_id`, `type`, `request_id` become headers.

### Heartbeats: progress when nothing happens

The slot only moves forward when the reader confirms something. In a quiet database there is nothing to confirm, while other databases on the server keep writing log that the slot holds on to. So every 10 s Debezium writes a tiny **logical message** and reads it back:

```sql
SELECT pg_logical_emit_message(true, 'eventx_heartbeat', now()::text)
```

On Debezium 3.0 both details mattered, and we had both wrong:

- We **excluded** those messages from the output. The saved position then stopped moving after a restart with no orders: the "no progress" alert fired on a healthy system.
- Excluding was not the whole story: the message also had to be **transactional** (`true`), so that each heartbeat was a commit the connector could record.

On the version we run now (3.6) the tests pass with either setting, so we keep them as a cheap defence rather than a proven need. The heartbeat messages land in the topic `eventx.booking.message`, which nothing consumes.

### Losing the position

If the slot is dropped or lost, the events written in the gap are no longer readable from the log. What the connector does next is its **snapshot mode**:

| `snapshot.mode` | After the position is lost |
|---|---|
| `no_data` | logs a warning, creates a new slot, carries on: **the gap is silently gone**, status `RUNNING` |
| `when_needed` | re-sends every row still in the table, then streams |

We use `when_needed`, ordered by row id, so an order's events are re-sent in sequence. Consumers see some events twice and de-duplicate on `event_id`. This also makes the first start safe: whatever is stored gets sent.

!!! warning "Check what your version calls lost"
    Debezium 3.0 and 3.1 treat the position as lost unless the slot's `restart_lsn` is **strictly** older than the saved position. On an idle slot they can be equal, so an ordinary restart re-sent the whole table. Version 3.2 changed the comparison to "older or equal". We run 3.6, and a test restarts the connector after a quiet spell to catch a regression.

    3.6 also logs `offset mismatch strategy 'no_validation' ... Slot recreation is not detected`. That is a newer, separate option. With our settings a dropped **and** a recreated slot are both noticed, because the test proves it. Re-run that test after every upgrade.

### Retention

Rows are no longer marked as sent, so a cleaner deletes rows older than `OUTBOX_RETENTION` (7 days). The rule is **never delete what may be needed**: in CDC mode it deletes nothing unless the slot exists, is being read and is not lost. Retention is also how far back a rebuild can reach.

### Failing and noticing

| Failure | What happens | Alert |
|---|---|---|
| Connect down | slot unread; events wait in the log | `CdcSlotInactive` |
| Kafka down | slot may still look active, but nothing is confirmed | `CdcNoProgress` |
| slot dropped | connector creates a new one and re-sends the table | `CdcSlotMissing` (if it stays missing) |
| reader far behind | log piles up on the database disk | `CdcRetainingWal`, then `CdcSlotLost` |

!!! note "Five minutes of nothing"
    After a Kafka outage, Connect rejoined within seconds and then waited **5 minutes** before restarting the connector: `scheduled.rebalance.max.delay.ms`, which avoids shuffling tasks between workers during a rolling restart. With one worker it only delays tickets, so we set 10 s.

## Build it

1. Postgres: `wal_level=logical`, `max_slot_wal_keep_size=2GB` in compose.
2. Migration `000008`: the `envelope` column and trigger, backfill, an index on `created_at`, the publication.
3. Relay: send `envelope` instead of building the JSON in Go.
4. Compose: a `connect` service (Debezium image). Its REST API has **no authentication**: publish it on `127.0.0.1` only.
5. `deploy/debezium/booking-outbox.json` (connector) and `role.sql` (a login that may replicate and read one table). The password comes from the environment, not the config.
6. `scripts/cdc.py`: `setup`, `status`, `restart`, `rebuild`, `remove`.
7. Booking: `OUTBOX_PUBLISHER=cdc|poll`, slot metrics, the cleaner. Alerts and dashboard.

## Switching over

Run both for a moment, then turn the old one off. Duplicates are harmless; gaps are not.

1. Apply migration `000008` (the old booking keeps working: the trigger fills the new column).
2. Run the new booking with `OUTBOX_PUBLISHER=poll`.
3. `docker compose -f deploy/docker-compose.yml up -d --wait` then `python scripts/cdc.py setup`.
4. Restart booking with `OUTBOX_PUBLISHER=cdc` (the runner's default).

An interrupted `rebuild` can leave the connector stopped: run `python scripts/cdc.py setup` again.

**Going back:** restart booking with `poll`. Rows sent by Debezium are not marked, so the relay sends them all again (up to the retention period). That is safe for idempotent consumers; to limit it, first mark old rows: `UPDATE outbox_events SET published_at = now() WHERE created_at < ...`. Then `python scripts/cdc.py remove --yes`, or the unused slot retains log.

## Prove it

```bash
cd services/booking
go test ./...                                           # database side, no Connect needed
CDC_TEST_CONNECT=http://localhost:8093 go test ./internal/outbox -run Connect -v   # the real connector config
```

The second test creates a throw-away database and topic, registers the real configuration file against it, and checks:

- the message is byte for byte the stored envelope; key, headers and per-order order are right;
- Connect and the Go producer put a key on the **same partition**;
- updates and deletes emit nothing;
- progress is confirmed while the database is completely quiet, including right after a restart;
- an ordinary restart re-sends nothing; rows written while stopped arrive;
- after the slot is dropped, the events from the gap arrive, in order;
- the same when a slot of that name has been recreated in the meantime.

Live drills, with the mock payment provider and the log mailer:

- stop `connect`, buy a seat, wait for the alert, start it: the ticket goes out;
- stop `kafka`, same;
- restart the database;
- drop the slot while `connect` is stopped.

!!! try "Try it"
    Stop `connect`, place a few orders, and watch `eventx_cdc_slot_retained_bytes` and `docker exec deploy-db-1 psql -U eventx -d booking -c "select * from pg_replication_slots"`. Before starting it again, predict what each consumer will receive.

## Known gaps

- Connect itself is not scraped (no JMX exporter): a failed task shows up only through the slot.
- The secured Kafka broker (chapter 19) has no principal or access test for Connect; its ACLs still describe booking publishing.
- No TLS between Debezium, Postgres and Kafka; one Connect worker.
- A database failover loses a replication slot unless failover slots are configured (Postgres 17).
- The replication login can, with a permissive `pg_hba.conf`, copy the whole server: restrict where it connects from.

## Exercises

1. Why is deleting old outbox rows safe for the slot, but unsafe for a rebuild?
2. Add a second outbox table in payment. What do you need per database?
3. The heartbeat writes to the database every 10 s. What breaks on a read replica, and what would you do?
