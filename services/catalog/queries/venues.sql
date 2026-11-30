-- name: CreateVenue :one
-- status: 'pending' for a partner (an admin must verify the venue), 'approved' when an admin creates it.
INSERT INTO venues (name, city_id, address, partner_id, status)
VALUES ($1, $2, $3, $4, $5)
RETURNING *;

-- name: GetVenue :one
-- Public read: only verified venues exist as far as the public is concerned.
SELECT * FROM venues WHERE id = $1 AND status = 'approved';

-- name: CreateScreen :one
-- owner NULL = admin (any venue); otherwise the venue must belong to owner.
-- No row means venue missing or not the caller venue (indistinguishable on purpose).
INSERT INTO screens (venue_id, name, layout, capacity)
SELECT v.id, sqlc.arg(name), sqlc.arg(layout)::jsonb, sqlc.arg(capacity)::int
FROM venues v
WHERE v.id = sqlc.arg(venue_id)
  AND (sqlc.narg(owner)::uuid IS NULL OR v.partner_id = sqlc.narg(owner)::uuid)
RETURNING *;

-- name: GetScreen :one
SELECT * FROM screens WHERE id = $1;

-- name: ListScreens :many
SELECT * FROM screens WHERE venue_id = $1 ORDER BY name;

-- name: ListVenuesByOwner :many
-- A partner's own venues; owner NULL = admin sees all (capped).
SELECT * FROM venues
WHERE sqlc.narg(owner)::uuid IS NULL OR partner_id = sqlc.narg(owner)::uuid
ORDER BY name, id
LIMIT 200;

-- name: ListCityVenues :many
-- Venues in a city for organisers choosing where to host (public data).
SELECT v.id, v.name, v.address, v.city_id,
       (SELECT count(*) FROM screens s WHERE s.venue_id = v.id)::int AS screen_count
FROM venues v
WHERE v.city_id = $1 AND v.status = 'approved'
ORDER BY v.name, v.id
LIMIT 200;

-- name: ListVenuesForReview :many
SELECT v.*, c.name AS city_name
FROM venues v JOIN cities c ON c.id = v.city_id
WHERE v.status = $1
ORDER BY v.created_at, v.id
LIMIT 100;

-- name: ReviewVenue :one
-- Only a pending venue can be decided; a second admin gets no row (409 upstream).
UPDATE venues SET status = $2, review_note = $3, reviewed_at = now()
WHERE id = $1 AND status = 'pending'
RETURNING *;
