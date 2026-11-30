-- name: CreateCity :one
INSERT INTO cities (name, state) VALUES ($1, $2) RETURNING *;

-- name: ListCities :many
SELECT * FROM cities ORDER BY name;

-- name: ListEventCities :many
-- The cities whose listing pages can show an event: where it has shows.
SELECT DISTINCT v.city_id FROM shows s
JOIN screens sc ON sc.id = s.screen_id
JOIN venues v ON v.id = sc.venue_id
WHERE s.event_id = $1;

-- name: ListCityEvents :many
-- Titles with at least one upcoming show in the city (the "Movies in Mumbai" page).
SELECT e.* FROM events e
WHERE e.status = 'approved'
  AND (sqlc.narg('category')::text IS NULL OR e.category = sqlc.narg('category')::text)
  AND EXISTS (
    SELECT 1 FROM shows s
    JOIN screens sc ON sc.id = s.screen_id
    JOIN venues v ON v.id = sc.venue_id
    WHERE s.event_id = e.id AND v.city_id = sqlc.arg('city_id') AND s.starts_at > now())
ORDER BY e.created_at DESC, e.id DESC
LIMIT 100;
