Title: Cancel a booking and refund it
Part: Money
Time: 3 hours
Summary: A change that crosses three services: booking frees the seats, payment refunds because an event told it to, and the page promises only what is true.

## Goal

A customer cancels a **paid** booking and gets their money back, even if payment was busy, the gateway is down, or the event is delivered twice. This chapter is the first feature built *on top of* the outbox, so it shows why we built it.

!!! note "Later changed"
    Chapter 20 replaces payment's `order.cancelled` consumer with a refund command from booking's saga.

## The idea

### Who owns what

- **Booking** owns seats and orders: it decides *whether* a booking can be cancelled and frees the seats.
- **Payment** owns money: it decides *whether a refund is owed* and sends it.
- Neither calls the other. Booking states a fact (`order.cancelled`); payment reacts.

```
user ── POST /orders/{id}/cancel ──▶ booking
                                        │  one transaction:
                                        │    order -> cancelled, seats -> available,
                                        │    INSERT outbox order.cancelled
                                        ▼
                                      Kafka ──▶ payment (consumer group "payment")
                                                   │ UPDATE payments SET refund_pending
                                                   │   WHERE order_id=? AND status IN (paid, confirmed)
                                                   ▼
                                                reconciler / Finalize ──▶ gateway refund ──▶ refunded
```

### Policy: a cutoff, judged by the database

A confirmed booking can be cancelled until `CANCEL_CUTOFF` before the show (default 2 hours). After that: `409 too_late_to_cancel`. The check lives **in SQL, inside the transaction that already holds the order lock**:

```sql
SELECT (s.starts_at < now() + make_interval(secs => @cutoff_secs::float8)) AS too_late
FROM orders o JOIN shows s ON s.id = o.show_id WHERE o.id = @order_id;
```

If Go read `starts_at` and compared it to `time.Now()` you would mix two clocks, and a show could cross the cutoff between the check and the write.

### Booking: freeing seats that were `booked`

`ReleaseSeats` only freed `held` seats. A confirmed order's seats are `booked`, so there is a second query that locks them **in id order** (same deadlock rule as chapter 5) and clears `order_id` **and** `held_until` together, because the `seats_state_consistent` CHECK refuses anything else.

```go
case "confirmed":
    late, err := q.CancelWindowClosed(ctx, ...)
    if late { return ErrTooLateToCancel }
    if err := q.ReleaseBookedSeats(ctx, &ord.ID); err != nil { return err }
default:
    if err := q.ReleaseSeats(ctx, &ord.ID); err != nil { return err }
}
// then: set status 'cancelled' and emit order.cancelled, in the same transaction
```

Repeating the cancel returns success and emits **nothing** (the `cancelled` case returns early), so 20 concurrent cancels still produce one event.

### Payment: decide from your own state

Payment does not need a "refund_due" flag in the event. It already knows whether it took money:

```sql
-- name: MarkRefundOwedForOrder :one
UPDATE payments
SET status = 'refund_pending', failure_reason = 'order_cancelled', attempts = 0, next_attempt_at = now()
WHERE order_id = $1 AND status IN ('paid', 'confirmed')
RETURNING *;
```

- No payment, or an open checkout (`created`): zero rows, nothing to do. A checkout captured *later* hits the existing "seats are gone" refund path.
- `paid` **and** `confirmed`: both. A cancel can overtake payment's own bookkeeping (booking confirmed, so the customer cancelled, but payment has not yet recorded `confirmed`). The refund must win, and payment's stale `paid → confirmed` step is itself a conditional update (`WHERE status='paid'`), so it cannot undo the refund.
- The event is **done** once the debt is recorded. The refund itself is retried by the reconciler, so a gateway outage does not make Kafka redeliver the event forever.

**No dedupe table needed.** The notification service needed a ledger because sending an email has no undo. Here the only effect is a conditional UPDATE, so a duplicate event finds nothing left to match. Ask of each consumer: *is my action already naturally idempotent?*

### The consumer

The same shape as chapter 13: a Kafka consumer group (`payment`), manual commit after handling, `AtStart`, and a handler that returns `nil` for "finished, ignored, or hopeless" and an error only when retrying could help. It ignores every event type except `order.cancelled`, and drops unreadable records instead of blocking the partition.

!!! warning "If Kafka is not configured, nothing refunds"
    Without `KAFKA_BROKERS`, payment cannot hear about cancellations. It logs a loud warning at startup. A later hardening step would expose this as a health signal and an alert.

### The page

The order page only promises what is true:

- A **confirmed** booking shows "Cancel booking"; it opens an inline confirmation stating the amount and that refunds take 5 to 7 working days. The safe button ("Keep booking") has focus.
- `409 too_late_to_cancel` explains why and re-reads the order.
- Cancelling an **unpaid** hold says nothing about money.

## Build it

1. Booking: `WithCancelCutoff` option, `ErrTooLateToCancel`, `CancelWindowClosed` and `ReleaseBookedSeats` queries, the `confirmed` branch in `Cancel`, the `409 too_late_to_cancel` mapping, `CANCEL_CUTOFF` in `main.go`.
2. Payment: `MarkRefundOwedForOrder`, `Service.OnOrderCancelled`, `internal/events` (parse the envelope, filter by type), a copy of the consumer, started in `main.go` next to the reconciler.
3. Web: the two-step cancel and the refund note.

## Prove it

Booking (real Postgres):

- Confirmed order, show far away: order `cancelled`, seats `available` with `order_id` and `held_until` both `NULL`, exactly one `order.cancelled`.
- Inside the cutoff: `ErrTooLateToCancel`, nothing changes, **no event**.
- The cutoff is configurable; only the owner can cancel (someone else gets `404`); repeats and 20 concurrent cancels emit one event; freed seats can be bought again.

Payment:

- Confirmed payment → `refunded`, one gateway refund, reason `order_cancelled`.
- Duplicate and 10 concurrent events → still one refund.
- Gateway down → `refund_pending` and the event is finished; the reconciler completes it later.
- Cancel while payment is still `paid` → `refunded`, and a late confirm cannot resurrect it.

Mutation checks: delete the cutoff check and three tests fail; drop `paid` from the SQL and the overtaking test fails.

Live drill: pay with the mock gateway, cancel through the gateway, watch `order.created > order.confirmed > order.cancelled`, the payment end `refunded / order_cancelled`, and the seat go back to `available`. The request id you send on the cancel appears on the event.

## Known gaps

- No cancellation or refund **email** (the notification service ignores `order.cancelled`).
- Refund is always the **full** amount; no cancellation fee, no partial refund, no convenience-fee handling.
- Once the page is reloaded, a cancelled order no longer says whether a refund is pending (it would need payment's status).
- Payment learns of cancellations only through Kafka; there is no periodic cross-check that every cancelled order with a confirmed payment was refunded. A reconciliation job comparing the two would close that.
- The consumer package is copied between notification and payment. At a third consumer, move it into a shared module.

## Exercises

1. Add the cancellation email: what does notification need from the event, and what must it look up?
2. Write the reconciliation check described above as a metric (`cancelled orders with an unrefunded payment`) and an alert.
3. Add a cancellation fee of ₹X. Which service computes the refund amount, and what changes in the `Refund` call?
