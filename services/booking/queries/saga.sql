-- name: StartSaga :exec
INSERT INTO booking_sagas (order_id, state) VALUES (@order_id, 'seats_held')
ON CONFLICT (order_id) DO NOTHING;

-- name: LockSaga :one
SELECT * FROM booking_sagas WHERE order_id = $1 FOR UPDATE;

-- name: MarkSagaAwaitingPayment :exec
UPDATE booking_sagas SET state = 'awaiting_payment', updated_at = now()
WHERE order_id = $1 AND state = 'seats_held';

-- name: SetSagaState :exec
UPDATE booking_sagas
SET state = @state, payment_id = COALESCE(sqlc.narg(payment_id), payment_id), updated_at = now()
WHERE order_id = @order_id;

-- name: GetRefund :one
SELECT * FROM saga_refunds WHERE order_id = @order_id AND payment_id = @payment_id;

-- name: AddRefund :exec
-- Idempotent: asking twice for the same refund is one command. delay_secs postpones the first
-- attempt when the payment service was just told to do it itself.
INSERT INTO saga_refunds (order_id, payment_id, reason, request_id, next_attempt_at)
VALUES (@order_id, @payment_id, @reason, @request_id, now() + make_interval(secs => @delay_secs::float8))
ON CONFLICT (order_id, payment_id) DO NOTHING;

-- name: ClaimRefunds :many
-- A lease: push next_attempt_at into the future so replicas never work the same command, and a
-- worker that crashes simply lets the lease expire.
UPDATE saga_refunds r
SET next_attempt_at = now() + interval '60 seconds'
WHERE (r.order_id, r.payment_id) IN (
    SELECT s.order_id, s.payment_id FROM saga_refunds s
    WHERE s.state = 'pending' AND s.next_attempt_at <= now()
    ORDER BY s.next_attempt_at
    LIMIT $1
    FOR UPDATE SKIP LOCKED
)
RETURNING r.*;

-- name: CompleteRefund :exec
UPDATE saga_refunds SET state = 'done', completed_at = now(), last_error = ''
WHERE order_id = @order_id AND payment_id = @payment_id AND state = 'pending';

-- name: RetryRefund :exec
UPDATE saga_refunds
SET attempts = attempts + 1, next_attempt_at = now() + make_interval(secs => @delay_secs::float8), last_error = @last_error
WHERE order_id = @order_id AND payment_id = @payment_id AND state = 'pending';

-- name: FinishCompensation :exec
-- The order's compensation is complete once nothing is left to refund.
UPDATE booking_sagas b SET state = 'compensated', updated_at = now()
WHERE b.order_id = $1 AND b.state = 'refunding'
  AND NOT EXISTS (SELECT 1 FROM saga_refunds r WHERE r.order_id = b.order_id AND r.state = 'pending');

-- name: SagaCounts :many
SELECT state, count(*) AS total FROM booking_sagas GROUP BY state;

-- name: RefundBacklog :one
SELECT count(*) AS pending,
       COALESCE(extract(epoch FROM now() - min(created_at)), 0)::float8 AS oldest_seconds,
       count(*) FILTER (WHERE attempts >= @stuck_after::int) AS stuck
FROM saga_refunds WHERE state = 'pending';
