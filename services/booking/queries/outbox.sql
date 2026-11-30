-- name: EmitOrderEvent :exec
-- Snapshot the order AS IT IS NOW (call after the status change, in the same transaction).
-- Built in SQL so the event can never disagree with the row it describes.
INSERT INTO outbox_events (topic, key, type, request_id, payload)
SELECT 'order.events', o.id::text, @type::text, @request_id::text,
       jsonb_build_object(
         'order_id',    o.id,
         'user_id',     o.user_id,
         'show_id',     o.show_id,
         'event_id',    s.event_id,
         'venue',       s.venue,
         'starts_at',   s.starts_at,
         'status',      o.status,
         'total_paise', o.total_paise,
         'expires_at',  o.expires_at,
         'seats',       (SELECT coalesce(jsonb_agg(jsonb_build_object('id', st.id, 'label', st.label, 'price_paise', st.price_paise) ORDER BY st.label), '[]'::jsonb)
                         FROM order_items oi JOIN seats st ON st.id = oi.seat_id WHERE oi.order_id = o.id)
       )
FROM orders o JOIN shows s ON s.id = o.show_id
WHERE o.id = @order_id;

-- name: TryLockRelay :one
-- One relay at a time across all replicas: a transaction-scoped advisory lock that frees
-- itself on commit, rollback or crash. Keeps publishing in id order.
SELECT pg_try_advisory_xact_lock(727001)::bool;

-- name: PickUnpublished :many
-- envelope is the complete message, built by the database (migration 000008). The relay sends it
-- unchanged, exactly as Debezium does.
SELECT id, event_id, topic, key, type, request_id, envelope
FROM outbox_events
WHERE published_at IS NULL
ORDER BY id
LIMIT $1;

-- name: MarkPublished :exec
UPDATE outbox_events SET published_at = now() WHERE id = ANY(@ids::bigint[]);

-- name: OutboxBacklog :one
SELECT count(*) FROM outbox_events WHERE published_at IS NULL;

-- name: OutboxStats :one
-- Backlog size and age of the oldest unpublished event, for the metrics endpoint.
-- Cheap: the partial index holds only unpublished rows.
SELECT count(*)::bigint AS pending,
       coalesce(extract(epoch FROM now() - min(created_at)), 0)::float8 AS oldest_seconds
FROM outbox_events WHERE published_at IS NULL;

-- name: RecentEventCounts :many
-- Events written lately, by type: the order funnel, whichever publisher is in use.
SELECT type, count(*)::bigint AS n FROM outbox_events
WHERE created_at > now() - interval '5 minutes' GROUP BY type;

-- name: DeleteOldEvents :execrows
-- Keeps the table small. published_only is for the polling relay, which knows what it has sent.
DELETE FROM outbox_events WHERE id IN (
    SELECT o.id FROM outbox_events o
    WHERE o.created_at < now() - make_interval(secs => @age_secs::float8)
      AND (NOT @published_only::bool OR o.published_at IS NOT NULL)
    ORDER BY o.created_at
    LIMIT @batch
    FOR UPDATE SKIP LOCKED
);
