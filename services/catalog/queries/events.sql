-- name: GetEvent :one
-- Public read: only approved events exist as far as the public is concerned.
SELECT * FROM events WHERE id = $1 AND status = 'approved';

-- name: GetOwnEvent :one
-- The owner's (or admin's) view of an event in ANY review state.
SELECT * FROM events
WHERE id = sqlc.arg(id) AND (sqlc.narg(owner)::uuid IS NULL OR organiser_id = sqlc.narg(owner)::uuid);

-- name: DeleteEvent :execrows
-- owner NULL = caller may delete any event (admin); otherwise only their own.
-- An event that has shows is NOT deletable: shows may hold customers' bookings, and booking
-- lives in another service. It has to be wound down (cancel shows) first.
DELETE FROM events
WHERE events.id = sqlc.arg(id)
  AND (sqlc.narg(owner)::uuid IS NULL OR events.organiser_id = sqlc.narg(owner)::uuid)
  AND NOT EXISTS (SELECT 1 FROM shows s WHERE s.event_id = events.id);

-- name: CreateEvent :one
-- status: 'pending' for a partner (an admin reviews the listing), 'approved' when an admin adds it.
-- poster_url is never set here: it comes from an uploaded, approved picture (images.sql).
INSERT INTO events (title, description, category, language, duration_minutes, organiser_id, status)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: ListEvents :many
-- Keyset pagination: the cursor is the (created_at, id) of the last row seen.
-- Row-value comparison walks the (created_at DESC, id DESC) index directly,
-- unlike OFFSET which must read and discard every skipped row.
SELECT * FROM events
WHERE status = 'approved'
  AND (sqlc.narg('category')::text IS NULL OR category = sqlc.narg('category')::text)
  AND (
    sqlc.narg('cursor_created_at')::timestamptz IS NULL
    OR (created_at, id) < (sqlc.narg('cursor_created_at')::timestamptz, sqlc.narg('cursor_id')::uuid)
  )
ORDER BY created_at DESC, id DESC
LIMIT $1;

-- name: ListEventsByOrganiser :many
-- "My events": the caller's own (admin: everything, newest first).
SELECT * FROM events
WHERE sqlc.narg(owner)::uuid IS NULL OR organiser_id = sqlc.narg(owner)::uuid
ORDER BY created_at DESC, id DESC
LIMIT 100;

-- name: ListEventsForReview :many
SELECT * FROM events WHERE status = $1 ORDER BY created_at, id LIMIT 100;

-- name: ReviewEvent :one
UPDATE events SET status = $2, review_note = $3, reviewed_at = now()
WHERE id = $1 AND status = 'pending'
RETURNING *;
