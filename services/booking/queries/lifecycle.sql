-- name: LockOrder :one
SELECT * FROM orders WHERE id = $1 FOR UPDATE;

-- name: SetOrderStatus :exec
UPDATE orders SET status = $2 WHERE id = $1;

-- name: BookSeats :many
-- Only seats this order still holds; a seat re-taken by someone else has a
-- different order_id and is never touched.
UPDATE seats
SET status = 'booked', held_until = NULL
WHERE order_id = $1 AND status = 'held'
RETURNING id;

-- name: ReleaseSeats :exec
-- Locked in id order so we cannot deadlock with Reserve.
WITH mine AS (
    SELECT seats.id FROM seats
    WHERE seats.order_id = $1 AND seats.status = 'held'
    ORDER BY seats.id
    FOR UPDATE
)
UPDATE seats s
SET status = 'available', order_id = NULL, held_until = NULL
FROM mine
WHERE s.id = mine.id;

-- name: PickStaleOrders :many
-- SKIP LOCKED: concurrent sweepers take disjoint batches instead of queueing.
SELECT id FROM orders
WHERE status = 'pending' AND expires_at <= now()
ORDER BY expires_at, id
LIMIT $1
FOR UPDATE SKIP LOCKED;

-- name: ExtendOrderHold :one
-- Payment is starting: make sure the hold outlives the checkout. Only a live pending
-- order is extended, judged by the DATABASE clock; GREATEST never shortens a hold.
UPDATE orders SET expires_at = GREATEST(expires_at, $2::timestamptz)
WHERE id = $1 AND status = 'pending' AND expires_at > now()
RETURNING *;

-- name: ExtendSeatHolds :exec
UPDATE seats SET held_until = GREATEST(held_until, $2::timestamptz)
WHERE order_id = $1 AND status = 'held';

-- name: CancelWindowClosed :one
-- True when the show starts sooner than the cutoff from now (database clock).
SELECT (s.starts_at < now() + make_interval(secs => @cutoff_secs::float8))::boolean AS too_late
FROM orders o JOIN shows s ON s.id = o.show_id
WHERE o.id = @order_id;

-- name: ReleaseBookedSeats :exec
-- A confirmed order is being cancelled: its booked seats go back on sale. Locked in id
-- order like ReleaseSeats so concurrent reservers cannot deadlock with us; order_id and
-- held_until are cleared together, as the seats_state_consistent CHECK demands.
WITH mine AS (
    SELECT seats.id FROM seats
    WHERE seats.order_id = $1 AND seats.status = 'booked'
    ORDER BY seats.id
    FOR UPDATE
)
UPDATE seats s
SET status = 'available', order_id = NULL, held_until = NULL
FROM mine
WHERE s.id = mine.id;
