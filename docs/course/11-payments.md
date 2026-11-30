Title: Payments with Razorpay
Part: Money
Time: 5 hours
Summary: A payment state machine that survives duplicates and outages: durable "money arrived" records, signed webhooks, a reconciler, automatic refunds.

## Goal

A payment service that takes a booking from `pending` to `confirmed` or refunds the customer, correctly, even if the browser closes, the webhook arrives twice, or booking is down for a minute.

!!! note "Later changed"
    This chapter builds the call over HTTP, which is the simplest way to learn the seam. Chapter 18 converts it to gRPC; the rules about verdicts and failures stay exactly the same.
    Chapter 20 moves the keep-or-refund decision into booking's saga.

## The idea

### The three rules

1. **The amount is booking's, never the browser's.** The client can only say *which order*. Unknown JSON fields are rejected, so a forged `amount_paise` is `400`.
2. **Record "money arrived" durably first**, *then* retry confirm or refund until one succeeds. Never the reverse: if you call confirm first and crash, you took money for nothing.
3. **Every entry point is concurrent, repeatable, and reorderable.** The browser's verify call, the webhook and the reconciler can all run at once, twice, out of order. So each step is a **conditional `UPDATE`** and each external call is idempotent.

### The state machine

```
created ──paid──▶ paid ──confirm ok──▶ confirmed          (happy path)
   │                │
   │                └─ seats gone / hold expired ─▶ refund_pending ─▶ refunded
   └─ declined / abandoned ─▶ failed        (a LATE capture can still move failed -> paid)
```

Write the transitions as SQL:

```sql
-- name: MarkPaid :one
UPDATE payments SET status = 'paid', gateway_payment_id = $2, paid_at = now()
WHERE id = $1 AND status IN ('created','failed')
RETURNING *;
```

A partial unique index allows **one live payment per order**: `UNIQUE (order_id) WHERE status IN ('created','paid','confirmed')`. `refund_pending` is deliberately outside it so a replacement attempt can proceed while a refund is owed.

!!! warning "A bug our tests found"
    A *late* capture arrived for an attempt already replaced by a newer live payment. Marking it `paid` hit the one-live-payment index and failed silently, leaving the customer's money kept with nothing recorded. The fix: such a capture is **refunded** with reason `superseded`. Test the unhappy interleavings, not just the happy path.

### The provider seam

```go
type Provider interface {
    Name() string                                   // stored on each payment: "razorpay", "mock"
    PublicKey() string                              // what the browser checkout needs (not a secret)
    CreateOrder(ctx context.Context, amountPaise int64, currency, receipt string) (providerOrderID string, err error)
    VerifyCheckout(providerOrderID, providerPaymentID, signature string) bool
    VerifyWebhook(body []byte, signature string) bool             // over the RAW bytes
    PaidForOrder(ctx context.Context, providerOrderID string) (*PaidPayment, error) // reconciliation
    Refund(ctx context.Context, providerPaymentID string, amountPaise int64) (refundID string, err error) // ErrAlreadyRefunded if repeated
}
```

The `receipt` is our payment id, so the reconciler can find a checkout later. `PaidForOrder` is how we recover from a lost webhook **and** a closed tab.

Two implementations: **Razorpay** (basic auth, integer paise, HMAC-SHA256 signatures) and **Mock** (identical signatures and behaviour, plus a dev-only `POST /payments/{id}/mock-pay` that triggers the same code a webhook would). The mock **refuses to start when `APP_ENV=production`** and its route is not mounted there.

Signatures (never roll your own crypto, but you must verify these exactly):

- Checkout: `HMAC_SHA256(key_secret, order_id + "|" + payment_id)`, hex.
- Webhook: `HMAC_SHA256(webhook_secret, RAW REQUEST BODY)`, hex. Verify over the **raw bytes before parsing**; re-serialising JSON changes bytes and breaks the signature.

Compare with `hmac.Equal` (constant time). Test your signature code against vectors computed **independently** (Python's `hmac`), not against itself.

### Webhooks

`POST /webhooks/razorpay`:

1. Read raw body (capped). Verify signature → `401` if bad.
2. Record the **event id** for dedupe: a duplicate is a no-op returning `200`.
3. Handle `payment.captured`, `payment.failed`, `refund.processed`; acknowledge and ignore the rest.
4. If processing fails, **forget** the event id and return `500` so the gateway's retry is not skipped.

### Talking to booking: what is a verdict and what is not

`bookingclient` encodes one distinction that matters more than anything else in this file:

| Booking replies | Meaning | Payment does |
|---|---|---|
| `200` | confirmed | mark `confirmed` |
| `409 hold_expired` | **definitive**: the seats are gone | refund |
| timeout, `5xx`, `401`, network error | **not a verdict** | keep the money, retry with backoff (5 s … 5 min) |

Refunding on a timeout would refund a customer whose booking actually succeeded. Keeping the money on a definitive "gone" would take money for nothing.

### The reconciler

A goroutine (every 15 s) that **claims** due payments with a lease: `SELECT ... FOR UPDATE SKIP LOCKED` and push `next_attempt_at` forward, so replicas never process the same row and a crash just makes it due again. It finishes `paid`-but-unconfirmed payments, issues owed refunds, **asks the gateway** about old `created` checkouts (lost webhook *and* closed tab), and abandons checkouts older than 2 hours. After 8 failed attempts it logs "needs a human" (later: an alert).

## Build it

1. Migration: `payments` (order, user, amount, status, gateway ids, attempts, `next_attempt_at`), `webhook_events (event_id PK)`, the partial unique index.
2. `provider` package: interface, Razorpay (use `net/http`, `Content-Type: application/json`, **idempotency key on refunds**, map "already refunded" to success), Mock.
3. `bookingclient`: `BeginPayment`, `Confirm`, classifying responses as above.
4. `service`: `Start(order)` (calls booking `begin-payment`, creates the gateway order, reuses a live payment instead of creating a second), `Verify` (browser callback), `OnCaptured` (shared by verify, webhook, mock-pay and reconciler), `OnFailed`, `Refund`.
5. HTTP: `POST /payments` `{order_id}`, `GET /payments/{id}` (owner only), `POST /payments/{id}/verify`, the webhook, the mock-pay route (non-production).
6. Frontend: the pay panel **only opens checkout and then waits**, polling the payment until the *server* says `confirmed`, `refunded` or `failed`. The browser's own success callback is never trusted.

### Razorpay test mode

Create a free account, switch to Test mode, copy `Key Id` and `Key Secret`, and generate a **webhook secret** (any random string you also enter in the dashboard). Put them in the root `.env`:

```
PAYMENT_PROVIDER=razorpay
RAZORPAY_KEY_ID=rzp_test_xxxxxxxx
RAZORPAY_KEY_SECRET=xxxxxxxx
RAZORPAY_WEBHOOK_SECRET=xxxxxxxx
```

Test card: **4111 1111 1111 1111**, any future expiry, any CVV, OTP `1234` (or choose Success / Failure on the test bank page). UPI: `success@razorpay` or `failure@razorpay`. Real webhooks need a public URL: tunnel to the **gateway** port (8000) with a tool like ngrok or Cloudflare Tunnel and register `https://<tunnel>/webhooks/razorpay`.

!!! warning "Never commit keys"
    `.env` is in `.gitignore`. The runner only passes `RAZORPAY_*` to the payment service. If a secret ever lands in git history, rotate it; deleting the file is not enough.

## Prove it

- Happy path: order confirmed, seats booked. A second click on Pay returns the **same** payment.
- Forged `amount_paise` → `400`. Another user's payment → `404`. Booking's internal API with no token → `401`, and with a user JWT → `401`.
- Unsigned or forged webhook → `401`. The same signed webhook twice → one effect.
- Customer cancels mid-checkout, then pays → payment refunded automatically; order stays cancelled.
- Declined, then retry → a **new** payment opens and confirms.
- Kill booking mid-confirm; bring it back; the reconciler finishes the job.
- Known-answer signature vectors pass.

## Exercises

1. Refunding a **confirmed** booking the customer cancels later is built in chapter 17. Before reading it, design it: what state does payment need, and how should booking's `order.cancelled` event feed it?
2. Add a convenience fee and GST. Where is the amount computed, and what must the receipt show?
3. Write the metric that tells you "customers who paid and are still waiting" (chapter 15 does this).
