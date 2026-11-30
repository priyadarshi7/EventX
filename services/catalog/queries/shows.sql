-- name: CreateShow :one
-- Show and its tier prices are written in ONE statement (atomic). No row means
-- the event/screen is missing or the caller may not schedule it. Allowed if admin,
-- or the caller owns the screen's venue AND either the title is a movie (a shared
-- catalogue: any exhibitor may screen it) or the caller is also the event's organiser.
-- Someone else's live event needs a hosting request (see hosting.sql).
-- Both the event and the venue must have passed review, for everyone including admins.
-- Overlap on a screen violates the EXCLUDE constraint.
WITH s AS (
    INSERT INTO shows (event_id, screen_id, starts_at, ends_at, language, format)
    SELECT e.id, sc.id, sqlc.arg(starts_at)::timestamptz,
           (sqlc.arg(starts_at)::timestamptz + (e.duration_minutes * interval '1 minute')),
           sqlc.arg(language), sqlc.arg(format)
    FROM events e, screens sc
    JOIN venues v ON v.id = sc.venue_id
    WHERE e.id = sqlc.arg(event_id) AND sc.id = sqlc.arg(screen_id)
      AND e.status = 'approved' AND v.status = 'approved'
      AND (sqlc.narg(owner)::uuid IS NULL
           OR (v.partner_id = sqlc.narg(owner)::uuid
               AND (e.category = 'movie' OR e.organiser_id = sqlc.narg(owner)::uuid)))
    RETURNING *
), p AS (
    INSERT INTO show_prices (show_id, tier, price_paise)
    SELECT s.id, t.key, t.value::int
    FROM s, jsonb_each_text(sqlc.arg(prices)::jsonb) AS t
)
SELECT * FROM s;

-- name: GetShowDetail :one
-- A show with the names the booking service and seat-map page display.
SELECT s.id, s.event_id, s.screen_id, s.starts_at, s.ends_at, s.language, s.format, s.created_at,
       sc.name AS screen_name, v.id AS venue_id, v.name AS venue_name, v.city_id
FROM shows s
JOIN screens sc ON sc.id = s.screen_id
JOIN venues v ON v.id = sc.venue_id
WHERE s.id = $1;

-- name: ListShowPrices :many
SELECT * FROM show_prices WHERE show_id = $1 ORDER BY price_paise, tier;

-- name: ListUpcomingShows :many
SELECT s.id, s.event_id, s.screen_id, s.starts_at, s.ends_at, s.language, s.format,
       sc.name AS screen_name, v.id AS venue_id, v.name AS venue_name, v.city_id,
       (SELECT min(p.price_paise) FROM show_prices p WHERE p.show_id = s.id)::int AS min_price_paise
FROM shows s
JOIN screens sc ON sc.id = s.screen_id
JOIN venues v ON v.id = sc.venue_id
WHERE s.event_id = $1 AND s.starts_at > now()
ORDER BY s.starts_at, s.id
LIMIT 500;

-- name: ListVenueShows :many
-- The venue dashboard: shows from yesterday onwards on the caller's venue (admin: any).
SELECT s.id, s.event_id, s.screen_id, s.starts_at, s.ends_at, s.language, s.format,
       e.title AS event_title, e.category AS event_category, sc.name AS screen_name,
       COALESCE((SELECT min(p.price_paise) FROM show_prices p WHERE p.show_id = s.id), 0)::int AS min_price_paise
FROM shows s
JOIN screens sc ON sc.id = s.screen_id
JOIN venues v ON v.id = sc.venue_id
JOIN events e ON e.id = s.event_id
WHERE v.id = sqlc.arg(venue_id)
  AND (sqlc.narg(owner)::uuid IS NULL OR v.partner_id = sqlc.narg(owner)::uuid)
  AND s.starts_at > now() - interval '1 day'
ORDER BY s.starts_at, s.id
LIMIT 200;
