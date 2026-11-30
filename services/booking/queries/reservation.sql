-- name: CreateOrder :one
-- expires_at comes from the DB clock; the same clock later judges expiry.
-- DO NOTHING returns zero rows when (user_id, idempotency_key) already exists.
INSERT INTO orders (user_id, show_id, total_paise, expires_at, idempotency_key)
VALUES (
    @user_id,
    @show_id,
    0,
    now() + make_interval(secs => @hold_secs::float8),
    @idempotency_key
)
ON CONFLICT (user_id, idempotency_key) DO NOTHING
RETURNING *;

-- name: GetOrderByIdempotencyKey :one
SELECT * FROM orders WHERE user_id = $1 AND idempotency_key = $2;

-- name: ReserveSeats :many
-- Lock in id order (deadlock-free), re-check status under the lock, flip all
-- picked rows in the same statement. Lazy expiry: an elapsed hold is free.
WITH picked AS (
    SELECT seats.id FROM seats
    WHERE seats.show_id = @show_id
      AND seats.id = ANY(@seat_ids::uuid[])
      AND (status = 'available' OR (status = 'held' AND held_until <= now()))
    ORDER BY seats.id
    FOR UPDATE
)
UPDATE seats s
SET status = 'held',
    order_id = @order_id,
    held_until = (SELECT expires_at FROM orders WHERE id = @order_id)
FROM picked
WHERE s.id = picked.id
RETURNING s.id, s.price_paise;

-- name: SetOrderTotal :exec
UPDATE orders SET total_paise = $2 WHERE id = $1;

-- name: ListOrderSeatIDs :many
SELECT seat_id FROM order_items WHERE order_id = $1 ORDER BY seat_id;

-- name: AddOrderItems :exec
INSERT INTO order_items (order_id, seat_id)
SELECT @order_id, unnest(@seat_ids::uuid[]);
