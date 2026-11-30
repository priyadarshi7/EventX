Title: Booking I: never sell a seat twice
Part: Booking
Time: 4 hours
Summary: The hardest problem in the system: a schema that makes double-booking impossible, an all-or-nothing hold, lazy expiry, idempotent retries, and the concurrency tests that prove it.

## Goal

`Reserve(user, show, seats, idempotencyKey)` that either holds **all** the requested seats or **none**, survives 500 goroutines fighting for the same seat, never deadlocks, and is safe to retry.

## The idea

### The invariant

> A seat is never confirmed for two orders.

Everything in this chapter exists to make that sentence true under concurrency. The three rules of thumb:

1. **Put the truth in one place.** Postgres decides who holds a seat. Redis or any cache may *display* availability but never *decides* it.
2. **Let the database refuse illegal states** (constraints), then let it **serialise competing writers** (row locks).
3. **Make the operation all-or-nothing** in a single statement/transaction.

### A schema where bad states cannot exist

```sql
CREATE TABLE seats (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    show_id     UUID NOT NULL REFERENCES shows(id) ON DELETE CASCADE,
    label       TEXT NOT NULL,                       -- "A12"
    price_paise INTEGER NOT NULL CHECK (price_paise >= 0),
    status      TEXT NOT NULL DEFAULT 'available',
    order_id    UUID REFERENCES orders(id),          -- NULL while available
    held_until  TIMESTAMPTZ,                         -- NULL unless held
    CONSTRAINT seats_label_unique_per_show UNIQUE (show_id, label),
    CONSTRAINT seats_status_valid CHECK (status IN ('available','held','booked')),
    -- status decides which other columns must be set:
    CONSTRAINT seats_state_consistent CHECK (
        (status = 'available' AND order_id IS NULL     AND held_until IS NULL) OR
        (status = 'held'      AND order_id IS NOT NULL AND held_until IS NOT NULL) OR
        (status = 'booked'    AND order_id IS NOT NULL AND held_until IS NULL))
);
```

Try to `INSERT` a seat that is `held` with no `order_id`: Postgres refuses. The application can have a bug and still cannot create a corrupt row. Prove it in `psql` with bad inserts.

Other columns worth noting: `orders.total_paise BIGINT` (integer paise), `orders` has `UNIQUE (user_id, idempotency_key)`, and `shows.event_id` is a plain UUID with **no foreign key** (the event lives in the catalog's database).

### Lazy expiry: correctness must not depend on a timer

A hold lasts 10 minutes. The naive design runs a job that frees expired holds. If the job is late, seats stay blocked; if it crashes, they stay blocked forever.

Instead, **a held seat whose `held_until` has passed counts as available**, at read time and at reserve time:

```sql
... AND (status = 'available' OR (status = 'held' AND held_until <= now()))
```

The sweeper still exists, but only to tidy up (and emit `order.expired` events). Correctness never depends on it.

!!! tip "One clock"
    Use the **database's** `now()` for expiry everywhere. If you compare the app server's clock in one place and Postgres's in another, a few seconds of skew creates seats that are both free and held.

### The all-or-nothing hold: one statement

```sql
-- name: ReserveSeats :many
WITH picked AS (
    SELECT seats.id FROM seats
    WHERE seats.show_id = @show_id
      AND seats.id = ANY(@seat_ids::uuid[])
      AND (status = 'available' OR (status = 'held' AND held_until <= now()))
    ORDER BY seats.id          -- lock in a fixed order: no deadlocks
    FOR UPDATE                 -- take row locks
)
UPDATE seats s
SET status = 'held', order_id = @order_id,
    held_until = (SELECT expires_at FROM orders WHERE id = @order_id)
FROM picked WHERE s.id = picked.id
RETURNING s.id, s.price_paise;
```

Then in Go:

```go
rows, err := q.ReserveSeats(ctx, params)
if err != nil { return err }
if len(rows) != len(wanted) {
    return ErrSeatsUnavailable      // some seat was taken: ROLLBACK the transaction, hold nothing
}
```

Why this is correct, step by step:

- Two buyers want seat A1. Both run the statement. One acquires the row lock; the other **waits**.
- When the first commits (A1 is now `held` with a future `held_until`), the waiting statement **re-checks its `WHERE`** (this is how `READ COMMITTED` behaves for locked rows), no longer matches A1, and returns fewer rows than requested.
- Row count != requested count means "someone beat me to at least one seat". Roll back: the seats the statement did flip are released with the transaction. All or nothing.

!!! warning "Why ORDER BY matters: deadlocks"
    Buyer 1 wants {A1, A2}, buyer 2 wants {A2, A1}. Without ordering, each locks one seat and waits for the other: **deadlock**, and Postgres kills one with error `40P01`. Sorting by id means everybody locks in the same order, so no cycles. In Go we also sort the IDs and **retry on `40P01`/`40001`** (up to five attempts) as a belt-and-braces measure.

### Idempotency: retries must not create two orders

Mobile networks drop responses. A client that never saw the reply retries. Without protection, you hold the seats twice (or confirm two charges). The client sends an `Idempotency-Key` header; the database enforces it:

```sql
CONSTRAINT orders_user_idempotency_unique UNIQUE (user_id, idempotency_key)
```

`Reserve` logic:

1. Try to `INSERT` the order. If the unique constraint fires, **load the existing order** for that `(user, key)`.
2. If the request body (the seat set) differs from the stored one, that is a client bug: `422 idempotency_conflict`. Same key, same request: return the **same** order (replay).
3. Otherwise proceed to hold seats.

The key is scoped **per user**, so one user can never replay or collide with another's keys.

## Build it

Create these in order, running tests after each:

1. Migration `000001`: `shows`, `orders`, `seats` as above, with indexes `seats (show_id, status)`, `seats (order_id)`, and a **partial** index `seats (held_until) WHERE status='held'` for the sweeper.
2. `queries/reservation.sql`: `InsertOrder`, `GetOrderByKey`, `ReserveSeats`, `SetOrderTotal`.
3. `internal/reservation/store.go`: `Reserve` that validates input (1 to 10 seats, no duplicates, non-empty key), sorts IDs, runs `reserveOnce` in a transaction, and retries on deadlock.
4. Migration `000002` `order_items`. A lesson we learned from a failing test: `seats.order_id` is **overwritten** when a lapsed hold is re-taken by someone else, so an order's permanent record of which seats it wanted must live in its own table.

## Prove it

This is the most important test suite in the project. Write each one before you trust the code.

| Test | What it proves |
|---|---|
| 500 goroutines, one seat | exactly **one** wins; 499 get `ErrSeatsUnavailable` |
| Two buyers, overlapping sets in opposite order | no deadlock error escapes (retries absorb it) |
| Hold, wait past `held_until`, someone else reserves | lazy expiry works **without** the sweeper running |
| Same key twice | second call returns the same order, only one set of seats held |
| Same key, different seats | `ErrIdempotencyConflict` |
| Reserve 3 seats where 1 is taken | nothing held (all-or-nothing) |
| 25 parallel calls with one key | exactly one order created |

Then **mutation-check your tests**: temporarily delete `FOR UPDATE` and confirm the double-booking test fails. Reorder the locks and confirm the deadlock test fails. A test you have never seen fail proves nothing.

```bash
TESTCONTAINERS_RYUK_DISABLED=true go test -p 1 ./internal/reservation/ -run Concurrency -count=1
```

## Pitfalls

!!! warning "Do not read-then-write"
    `SELECT status ... ; if available { UPDATE ... }` has a gap between the two statements where someone else wins. Conditional `UPDATE ... WHERE status='available'` closes it, because the check and the write are one atomic step.

!!! warning "Redis locks are not the answer here"
    A distributed Redis lock adds a second source of truth and a failure mode (lock expires mid-operation). Postgres row locks already give you exactly what you need, in the same transaction as the write.

## Exercises

1. Reproduce a deadlock deliberately with two `psql` sessions and `SELECT ... FOR UPDATE` in opposite orders. Read the Postgres log message.
2. Change `READ COMMITTED` to `SERIALIZABLE` for one test. What new error codes appear, and why does retry still save you?
3. A user holds seats in 50 different shows at once. How would you cap that? (We left it as a known gap; design it.)
