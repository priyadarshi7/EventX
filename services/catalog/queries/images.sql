-- name: ReserveEventImage :one
-- Takes the lowest free slot of this kind. No row back = the event is at its limit. Two
-- callers picking the same slot collide on the unique constraint, so the limit holds even
-- under concurrency.
INSERT INTO event_images (id, event_id, kind, slot, storage_key, review)
SELECT sqlc.arg(id)::uuid, sqlc.arg(event_id)::uuid, sqlc.arg(kind)::text, free.slot, sqlc.arg(storage_key)::text, sqlc.arg(review)::text
FROM unnest(sqlc.arg(slots)::int[]) AS free(slot)
WHERE NOT EXISTS (
    SELECT 1 FROM event_images i
    WHERE i.event_id = sqlc.arg(event_id)::uuid AND i.kind = sqlc.arg(kind)::text AND i.slot = free.slot)
ORDER BY free.slot
LIMIT 1
RETURNING *;

-- name: GetEventImage :one
SELECT * FROM event_images WHERE id = $1 AND event_id = $2;

-- name: GetEventImageByID :one
SELECT * FROM event_images WHERE id = $1;

-- name: MarkEventImageReady :one
-- url and thumb_url are given only for a picture that is already approved (an admin's own).
UPDATE event_images
SET state = 'ready', file_key = sqlc.arg(file_key)::text,
    url = sqlc.narg(url)::text, thumb_url = sqlc.narg(thumb_url)::text,
    width = sqlc.arg(width)::int, height = sqlc.arg(height)::int, bytes = sqlc.arg(bytes)::bigint
WHERE id = sqlc.arg(id) AND state = 'uploading'
RETURNING *;

-- name: DeleteEventImage :one
DELETE FROM event_images WHERE id = $1 AND event_id = $2 RETURNING *;

-- name: DeleteStaleUploads :many
-- Uploads that were signed but never completed, long after the signature expired: of this
-- event and of every other event of the same partner, so none keeps counting against their
-- storage allowance.
DELETE FROM event_images i
USING events e
WHERE e.id = i.event_id
  AND i.state = 'uploading' AND i.created_at < sqlc.arg(older_than)::timestamptz
  AND (e.id = sqlc.arg(event_id)::uuid
       OR e.organiser_id = (SELECT o.organiser_id FROM events o WHERE o.id = sqlc.arg(event_id)::uuid))
RETURNING i.storage_key;

-- name: LockPartnerStorage :exec
-- Held until the transaction ends: one partner's reservations are counted one at a time.
SELECT pg_advisory_xact_lock(hashtextextended('partner-storage:' || sqlc.arg(owner)::text, 0));

-- name: PartnerStorageBytes :one
-- What a partner's pictures take, counting an upload still in flight as the largest it may be.
SELECT coalesce(sum(CASE WHEN i.state = 'ready' THEN i.bytes ELSE sqlc.arg(reserved_bytes)::bigint END), 0)::bigint
FROM event_images i
JOIN events e ON e.id = i.event_id
WHERE e.organiser_id = sqlc.arg(owner)::uuid;

-- name: ListEventImages :many
-- The owner's (or admin's) view: every picture in every state.
SELECT * FROM event_images WHERE event_id = $1 ORDER BY kind, created_at, id;

-- name: ListPublicEventImages :many
-- Only checked and approved pictures, and only of an event the public can see. Newest poster
-- and banner first (the page uses the first of each); the gallery reads in upload order.
SELECT i.* FROM event_images i
JOIN events e ON e.id = i.event_id AND e.status = 'approved'
WHERE i.event_id = $1 AND i.state = 'ready' AND i.review = 'approved'
ORDER BY i.kind,
  CASE WHEN i.kind = 'gallery' THEN i.created_at END ASC,
  i.created_at DESC, i.id;

-- name: ListImagesForReview :many
-- Pictures added to events that are already live. Pictures of events still in review are
-- decided together with the event.
SELECT sqlc.embed(i), e.title AS event_title FROM event_images i
JOIN events e ON e.id = i.event_id
WHERE i.state = 'ready' AND i.review = sqlc.arg(review) AND e.status = 'approved'
ORDER BY i.created_at, i.id
LIMIT 100;

-- name: PublishEventImage :one
-- Records an approval, after the public copy has been written. Only a still-pending picture:
-- if two requests race, one gets no row and removes the copy it made.
UPDATE event_images
SET review = 'approved', review_note = sqlc.narg(review_note), reviewed_at = now(),
    file_key = sqlc.arg(file_key)::text, url = sqlc.arg(url)::text, thumb_url = sqlc.arg(thumb_url)::text
WHERE id = sqlc.arg(id) AND state = 'ready' AND review = 'pending'
RETURNING *;

-- name: RejectEventImage :one
UPDATE event_images SET review = 'rejected', review_note = sqlc.narg(review_note), reviewed_at = now()
WHERE id = sqlc.arg(id) AND state = 'ready' AND review = 'pending'
RETURNING *;

-- name: SyncEventPoster :exec
-- events.poster_url is a copy of the newest approved poster, so every list and ticket that
-- already shows it needs no join. An event without one gets the category artwork.
UPDATE events SET poster_url = (
    SELECT i.url FROM event_images i
    WHERE i.event_id = events.id AND i.kind = 'poster' AND i.state = 'ready' AND i.review = 'approved'
    ORDER BY i.created_at DESC, i.id DESC
    LIMIT 1)
WHERE events.id = $1;
