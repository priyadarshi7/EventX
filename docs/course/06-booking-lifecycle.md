Title: Booking II: confirm, cancel, expire, and the HTTP API
Part: Booking
Time: 3 hours
Summary: The order state machine, the sweeper, the internal API only payment may call, and the public HTTP surface with idempotency and ownership.

## Goal

Orders move `pending → confirmed | cancelled | expired`, safely, from any number of concurrent actors, and the service exposes a small HTTP API on `:8082`.

!!! note "Later changed"
    This chapter builds the call over HTTP, which is the simplest way to learn the seam. Chapter 18 converts it to gRPC; the rules about verdicts and failures stay exactly the same.

## The idea

### A state machine written as conditional updates

```
            confirm (payment)
  pending ─────────────────────▶ confirmed
     │  \
     │   \ cancel (user)       ─▶ cancelled
     │    \ hold lapsed (sweeper) ▶ expired
```

Each transition is **one conditional `UPDATE`**, so two actors racing cannot both win:

```sql
-- name: ConfirmOrder :one
UPDATE orders SET status = 'confirmed'
WHERE id = $1 AND status = 'pending'
RETURNING *;
```

If zero rows come back, the order was not pending (already confirmed, cancelled, expired, or missing) and a follow-up read tells you which one. Rules we settled on:

- **Confirm** succeeds iff every item of the order is still held by that order. It may succeed *even past `expires_at`* provided nobody took the seats (the customer paid, we honour it if we can). If a seat was re-sold, return `409 hold_expired`, and payment will refund.
- **Confirm is idempotent.** Confirming a confirmed order returns success and emits **nothing** a second time.
- **Cancel** releases seats and is idempotent too. (A *confirmed* order is cancellable until a cutoff before the show; chapter 17 adds that, with the refund.)
- **ExpireStale** (the sweeper) finds pending orders past `expires_at` with `FOR UPDATE SKIP LOCKED`, so several replicas never fight over the same row, and never frees a seat someone else has re-taken.

!!! note "`SKIP LOCKED`"
    `FOR UPDATE SKIP LOCKED` means "give me rows nobody else has locked, and skip the rest". It turns a table into a work queue that many workers can drain concurrently without blocking each other. You will see it again in the payment reconciler.

### The sweeper

A goroutine on a ticker, wired in `main`:

```go
go func() {
    t := time.NewTicker(30 * time.Second)
    defer t.Stop()
    for {
        select {
        case <-ctx.Done(): return
        case <-t.C:
            n, err := store.ExpireStale(ctx, 100)
            if err != nil { slog.Error("sweeper", "error", err) }
            if n > 0 { slog.Info("expired holds", "count", n) }
        }
    }
}()
```

Because expiry is lazy (chapter 5), a slow or dead sweeper only delays the *bookkeeping*, never correctness.

## Build it

### The HTTP API

| Method and path | Auth | Purpose |
|---|---|---|
| `GET /shows/{id}/seats` | public | seat map: id, label, tier, price, status |
| `POST /orders` | user JWT, `Idempotency-Key` | hold seats → `201` |
| `GET /orders/{id}` | owner | one order |
| `GET /orders?limit=&cursor=` | user | my bookings, keyset pagination |
| `POST /orders/{id}/cancel` | owner | release a hold; or (chapter 17) cancel a confirmed booking before the cutoff |
| `POST /internal/orders/{id}/begin-payment` | service token | verify owner, stretch the hold |
| `POST /internal/orders/{id}/confirm` | service token | confirm after payment |

Design points that matter:

- **Confirm is never reachable by a user.** Only the payment flow can call it, through `/internal/...` guarded by a shared secret `X-Internal-Token` compared with `subtle.ConstantTimeCompare`. A user JWT is *not* a service credential. The `/internal` routes are only mounted when `INTERNAL_TOKEN` is set.
- **Ownership returns `404`, not `403`.** If user A asks for user B's order, answer "not found". Otherwise you confirm that the id exists.
- **Verify JWTs with the public key only** (`internal/jwtverify`). Booking never holds the signing seed.
- **Total price is computed by the server** from stored seat prices. The client never sends an amount.
- **`begin-payment` stretches the hold** by 15 minutes (never shortens), so a slow bank OTP does not lose the seats mid-payment.

The seat map is the most-read endpoint. Cache it **in process for 1.5 seconds** with shared loads (200 simultaneous viewers cause one database read), and invalidate it on this replica after a reserve, a refused reserve (the refusal proves the cache was stale), and a cancel. Reserving **never reads this cache**.

### Order listing with keyset pagination

Same technique as chapter 2, with a covering index:

```sql
CREATE INDEX orders_user_created_idx ON orders (user_id, created_at DESC, id DESC);
```

Scope by `user_id` in the SQL itself (`WHERE user_id = $1`), so a bug in a handler cannot leak another user's orders. A pending order past `expires_at` is returned as `expired` (lazy expiry again). Send `Cache-Control: private, no-store`.

## Prove it

HTTP-level tests on top of the store tests:

- 200 different users, one seat: exactly one `201`, the rest `409`.
- 25 parallel `POST /orders` with the same key: one order, all responses identical.
- Same key, different users: two different orders (keys are per user).
- Another user's order → `404`. No token → `401`. Internal route without the token → `401` **and also with a user JWT**.
- A hold lapses with the sweeper turned off: the seat is reservable by someone else anyway.
- Pagination: 5 orders, page size 2 → every order exactly once, newest first.

## Exercises

1. Add a per-user cap of active holds (say 3 pending orders). Where does the check go so two concurrent requests cannot both pass it?
2. Make `Confirm` refuse when the show has already started. What do you return, and what does payment do?
3. Replay of an idempotent request currently returns `201`, same as the first call. Return `200` instead for replays. What does that cost the client in complexity?
