-- name: GateForShow :one
-- Is this show behind the waiting room? No row means it is open.
SELECT g.event_id, g.max_tickets
FROM shows s
JOIN event_gates g ON g.event_id = s.event_id
WHERE s.id = $1 AND g.expires_at > now();

-- name: ListGates :many
-- Every event that is closed to buyers without a pass, for the admin to see.
SELECT event_id, max_tickets, expires_at FROM event_gates WHERE expires_at > now() ORDER BY expires_at, event_id;

-- name: PutGate :exec
INSERT INTO event_gates (event_id, max_tickets, expires_at)
VALUES ($1, $2, $3)
ON CONFLICT (event_id) DO UPDATE
SET max_tickets = EXCLUDED.max_tickets, expires_at = EXCLUDED.expires_at, updated_at = now();

-- name: DeleteGate :exec
DELETE FROM event_gates WHERE event_id = $1;

-- name: LockBuyerForEvent :exec
-- One purchase at a time per (buyer, event), until the transaction ends. Without it two
-- requests could each count 0 tickets and each take the full limit. The first number names
-- this use of advisory locks (the outbox relay uses 727001).
SELECT pg_advisory_xact_lock(727002, hashtext(@buyer_event::text));

-- name: CountOpenTickets :one
-- Every seat in an order that is, or can still become, a ticket. A pending order whose hold
-- has lapsed still counts until the sweeper closes it: until then a late payment can confirm it.
SELECT count(*)::int
FROM orders o
JOIN shows s ON s.id = o.show_id
JOIN order_items i ON i.order_id = o.id
WHERE o.user_id = @user_id
  AND s.event_id = @event_id
  AND o.status IN ('pending', 'confirmed');
