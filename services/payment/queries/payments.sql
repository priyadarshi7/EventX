-- name: CreatePayment :one
INSERT INTO payments (order_id, user_id, amount_paise, currency, provider, provider_order_id, next_attempt_at)
VALUES ($1, $2, $3, $4, $5, $6, now() + interval '3 minutes')
RETURNING *;

-- name: GetPayment :one
SELECT * FROM payments WHERE id = $1;

-- name: GetLivePaymentForOrder :one
SELECT * FROM payments
WHERE order_id = $1 AND status IN ('created', 'paid', 'confirmed');

-- name: GetPaymentByProviderOrder :one
SELECT * FROM payments WHERE provider_order_id = $1;

-- name: GetPaymentByProviderPayment :one
SELECT * FROM payments WHERE provider_payment_id = $1;

-- name: MarkPaid :one
-- The money arrived. Only from created/failed: a late capture of an abandoned attempt
-- still counts (the customer really paid), and then finalising decides confirm vs refund.
UPDATE payments
SET status = 'paid', provider_payment_id = $2, failure_reason = NULL, attempts = 0,
    next_attempt_at = now(), updated_at = now()
WHERE id = $1 AND status IN ('created', 'failed')
RETURNING *;

-- name: MarkRefundOwed :one
-- Money arrived that must not be kept (seats gone, or the amount is wrong).
UPDATE payments
SET status = 'refund_pending', provider_payment_id = COALESCE(provider_payment_id, $2),
    failure_reason = $3, attempts = 0, next_attempt_at = now(), updated_at = now()
WHERE id = $1 AND status IN ('created', 'failed', 'paid')
RETURNING *;

-- name: MarkConfirmed :one
UPDATE payments SET status = 'confirmed', next_attempt_at = NULL, last_error = NULL, updated_at = now()
WHERE id = $1 AND status = 'paid'
RETURNING *;

-- name: MarkRefunded :one
UPDATE payments SET status = 'refunded', refund_id = $2, next_attempt_at = NULL, last_error = NULL, updated_at = now()
WHERE id = $1 AND status = 'refund_pending'
RETURNING *;

-- name: MarkFailed :one
UPDATE payments SET status = 'failed', failure_reason = $2, next_attempt_at = NULL, updated_at = now()
WHERE id = $1 AND status = 'created'
RETURNING *;

-- name: ScheduleRetry :exec
UPDATE payments
SET attempts = attempts + 1, next_attempt_at = now() + make_interval(secs => $2::int), last_error = $3, updated_at = now()
WHERE id = $1;

-- name: ClaimDue :many
-- The reconciler's lease: claim a batch by pushing its next_attempt_at into the future,
-- so two replicas never work the same payment, and a crashed worker's claim simply expires.
UPDATE payments p
SET next_attempt_at = now() + interval '60 seconds'
WHERE p.id IN (
    SELECT id FROM payments
    WHERE status IN ('created', 'paid', 'refund_pending') AND next_attempt_at <= now()
    ORDER BY next_attempt_at
    LIMIT $1
    FOR UPDATE SKIP LOCKED
)
RETURNING p.*;

-- name: RecordWebhook :execrows
-- 1 row = first time we see this event; 0 = a duplicate delivery.
INSERT INTO webhook_events (event_id, kind) VALUES ($1, $2) ON CONFLICT (event_id) DO NOTHING;

-- name: ForgetWebhook :exec
-- Processing failed after the event was recorded: forget it so the provider's retry is not skipped.
DELETE FROM webhook_events WHERE event_id = $1;

-- name: MarkRefundOwedByID :one
-- The booking saga ordered this money back. Only a payment that is holding money moves.
UPDATE payments
SET status = 'refund_pending', failure_reason = @failure_reason, attempts = 0,
    next_attempt_at = now(), updated_at = now()
WHERE id = @id AND status IN ('paid', 'confirmed')
RETURNING *;

-- name: ListPaymentsForOrder :many
SELECT * FROM payments WHERE order_id = $1 ORDER BY created_at;
