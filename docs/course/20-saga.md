Title: The booking saga (orchestration)
Part: Distributed systems
Time: 6 hours
Summary: Make one service responsible for the whole reserve, pay, confirm flow, write its decisions and its compensations in the same transaction, and deliver them until they are done.

## Goal

At any moment you can answer "where is this order, and is anyone's money in limbo?" with one query, and no crash or outage can lose a refund.

## The idea

### A transaction that spans services

Reserve (booking), pay (payment, plus a gateway), confirm (booking). No database transaction covers all of it. A **saga** is a sequence of local transactions in which every step that can be followed by failure has a **compensation**:

| Step | Compensation |
|---|---|
| hold seats | release them |
| take payment | refund |
| confirm seats | cancel the booking (then refund) |

Compensation is not rollback. The money really did move; a refund is a new action that undoes its effect.

### Orchestration or choreography

| | Orchestration | Choreography |
|---|---|---|
| who decides the next step | one coordinator | each service, reacting to events |
| where is the flow written | one place | spread across services |
| "where is order X?" | one table | reconstruct from several |
| risk | coordinator grows into a god service | cycles and forgotten branches |

Chapters 11 and 17 were a mix: payment decided whether to refund, and later *also* reacted to `order.cancelled`. Two places decided about money. We now make **booking the coordinator**, because it owns the thing everything depends on: whether the seats are still yours.

### The states

```
seats_held ──▶ awaiting_payment ──▶ confirmed
     │                │                  │ customer cancels
  expired/cancel  expired/cancel         ▼
     ▼                ▼              refunding ──▶ compensated
 compensated      compensated            ▲
              money arrives for a dead order
```

Notice what is **missing**: there is no `payment_received` state. Booking confirms the seats in the very transaction that learns of the payment, so nothing can be observed in between. **Only steps that cross a service boundary need saga state.**

### The pivot: one question, one answer

Payment no longer says "confirm this order". It says "money arrived", and booking **decides**:

```protobuf
rpc ReportPayment(ReportPaymentRequest) returns (ReportPaymentResponse);
// decision: CONFIRMED (keep the money) | REFUND (reason)
```

| Order when the money arrives | Decision |
|---|---|
| pending, seats still yours, right amount | confirm |
| pending, wrong amount | refund this payment; the order stays payable |
| pending, a seat re-sold | end the order, refund |
| cancelled or expired | refund |
| confirmed by this same payment | confirm (a repeat) |
| confirmed by another payment | refund (`superseded`) |

The same payment always gets the same answer, so payment can ask as often as it likes. An error, a timeout, or a decision value it does not recognise is **not** a decision: payment keeps the money and asks again.

### Commands are an outbox

When booking decides to give money back, it writes a **command row** in the same transaction as the order change:

```go
// inside the transaction that cancels a paid order
q.ReleaseBookedSeats(ctx, &ord.ID)
addRefund(ctx, q, ord.ID, saga.PaymentID, ReasonCustomerCancelled, 0)   // the command
setSaga(ctx, q, ord.ID, SagaRefunding, nil)
emit(ctx, q, ord.ID, EventOrderCancelled)
```

It is impossible to cancel without ordering the refund. A **worker** delivers the commands:

```
claim due rows (FOR UPDATE SKIP LOCKED + push next_attempt_at: a lease)
  └─▶ payment.RequestRefund(order, payment)      idempotent
        REFUNDED / NOTHING  -> done; if no commands remain: saga compensated
        PENDING / error     -> attempts++, back off 5s, 10s ... 5m
```

- **A crash after claiming** loses nothing: the lease expires and another worker sends it.
- **Money is never abandoned.** After 8 attempts a command counts as *stuck*, an alert fires, and it keeps retrying.
- The reply `REFUNDED` is read back from payment's row, so it is only said once it is true.

For a refund decided in a `ReportPayment` reply, payment is also told directly and usually refunds at once. The worker's first attempt is delayed five seconds and then confirms it. Two roads to one idempotent action is deliberate: the reply is fast, the command is guaranteed.

### Surplus money is not a failed order

A wrong amount or a second payment produces a refund command, but the **order's** saga state does not change: a confirmed order stays confirmed. State describes the order; the command table describes money owed.

## Build it

1. Migration: `booking_sagas`, `saga_refunds`, and a **backfill** so every existing order has a saga.
2. Update `Reserve`, `BeginPayment`, `Confirm`, `Cancel` and the sweeper to move the saga in their own transactions.
3. `PaymentReceived` in the reservation store (the decision table above). Take the **order lock first, then the saga**, everywhere.
4. Proto: replace `ConfirmOrder` with `ReportPayment`; add `payment.v1.PaymentInternalService.RequestRefund`.
5. Payment: report money and obey the decision; serve `RequestRefund` on gRPC `:9083`; **delete its Kafka consumer**, which was the second decision maker.
6. `internal/saga`: the worker and its scrape-time metrics.
7. Alerts: `SagaRefundStuck`, `SagaRefundsSlow`. Dashboard row "Booking saga".

```sql
-- where is everything?
SELECT state, count(*) FROM booking_sagas GROUP BY state;
-- who is waiting for money?
SELECT order_id, reason, attempts, last_error FROM saga_refunds WHERE state = 'pending';
```

## Deploying it

This change is **not** backward compatible: `ConfirmOrder` disappeared. We stop payment and booking and start both on the new version after migrating. With live traffic you would do it in steps: add `ReportPayment` beside `ConfirmOrder`, move payment over, make sure no `order.cancelled` events are unconsumed before removing the consumer, then delete the old method.

1. Apply booking migration `000007`.
2. Restart payment, then booking (booking needs `PAYMENT_GRPC_ADDR`; without it, refunds are ordered but wait, and it logs a loud warning).

## Prove it

- Each row of the decision table, and the same answer when asked again.
- 20 concurrent reports of one payment: one confirmation. Two payments racing: exactly one kept.
- Cancelling a paid order creates exactly one command; a refused cancel creates none.
- Worker: settled closes the saga; pending and errors back off; stuck still retries; six replicas send each command once; a claimed-then-crashed command is sent again; the migration backfills.
- Payment: the command is idempotent, refuses a payment named with the wrong order, answers `PENDING` while the gateway is down, and beats a late "keep it".
- Live: pay, cancel, watch `refunding → compensated`; stop payment, cancel another, watch it wait; start payment and watch it finish.

## Known gaps

- Booking is now needed for refunds: if it is down, nothing orders them (they resume when it returns).
- No admin screen for sagas; you query the database.
- A stuck command has no "give up and record a manual refund" tool.
- The amount refunded is always the full payment.
- Old dead-letter and consumer topics for the payment group remain in the dev broker.

## Exercises

1. Add show cancellation: one command per order. How do you keep the transaction small for 5,000 orders?
2. Booking confirms, then the notification fails. Is that part of the saga? Why not?
3. Rewrite the diagram as choreography. Which service would notice a refund that never happened?
