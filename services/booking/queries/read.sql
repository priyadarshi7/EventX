-- name: GetOrder :one
SELECT * FROM orders WHERE id = $1;

-- name: ListOrderSeatLabels :many
-- The names printed on a ticket. An order answers this itself: its owner must be able to read
-- it even when the show's seat map is closed to them (a show behind the waiting room).
SELECT s.label
FROM order_items i
JOIN seats s ON s.id = i.seat_id
WHERE i.order_id = $1
ORDER BY s.label;

-- name: ListShowSeats :many
-- Lazy expiry in the read path too: a lapsed hold is shown as available.
SELECT id, label, price_paise, tier,
       (CASE WHEN status = 'held' AND held_until <= now() THEN 'available' ELSE status END)::text AS status
FROM seats
WHERE show_id = $1
ORDER BY label;

-- name: ListUserOrders :many
-- The caller's orders, newest first. A pending order whose hold has lapsed is
-- shown as expired (the sweeper may not have run yet). Keyset pagination: the
-- cursor is the last row's (created_at, id).
SELECT o.id, o.show_id,
       (CASE WHEN o.status = 'pending' AND o.expires_at <= now() THEN 'expired' ELSE o.status END)::text AS status,
       o.total_paise, o.expires_at, o.created_at,
       (SELECT count(*) FROM order_items i WHERE i.order_id = o.id)::int AS seat_count
FROM orders o
WHERE o.user_id = sqlc.arg(user_id)
  AND (sqlc.narg(cursor_at)::timestamptz IS NULL
       OR (o.created_at, o.id) < (sqlc.narg(cursor_at)::timestamptz, sqlc.narg(cursor_id)::uuid))
ORDER BY o.created_at DESC, o.id DESC
LIMIT sqlc.arg(row_limit);
