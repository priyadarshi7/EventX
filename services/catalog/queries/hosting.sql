-- name: CreateHostingRequest :one
-- Only the event's organiser (admin: any non-movie event) may ask. No row = not theirs,
-- missing, or a movie (movies need no consent: exhibitors schedule them directly).
INSERT INTO hosting_requests (event_id, screen_id, starts_at, language, format, prices, requested_by)
SELECT e.id, sqlc.arg(screen_id), sqlc.arg(starts_at)::timestamptz, sqlc.arg(language), sqlc.arg(format),
       sqlc.arg(prices)::jsonb, sqlc.arg(requested_by)::uuid
FROM events e
WHERE e.id = sqlc.arg(event_id) AND e.category <> 'movie' AND e.status = 'approved'
  AND EXISTS (SELECT 1 FROM screens sc JOIN venues v ON v.id = sc.venue_id
              WHERE sc.id = sqlc.arg(screen_id) AND v.status = 'approved')
  AND (sqlc.narg(owner)::uuid IS NULL OR e.organiser_id = sqlc.narg(owner)::uuid)
RETURNING *;

-- name: ListHostingRequests :many
-- box 'incoming': requests for screens in venues the caller owns (admin: all).
-- box 'outgoing': requests the caller made.
SELECT hr.id, hr.event_id, hr.screen_id, hr.starts_at, hr.language, hr.format, hr.prices, hr.status,
       hr.requested_by, hr.decision_note, hr.show_id, hr.created_at, hr.decided_at,
       e.title AS event_title, e.category AS event_category, e.duration_minutes AS event_duration_minutes,
       sc.name AS screen_name, v.id AS venue_id, v.name AS venue_name
FROM hosting_requests hr
JOIN events e ON e.id = hr.event_id
JOIN screens sc ON sc.id = hr.screen_id
JOIN venues v ON v.id = sc.venue_id
WHERE (sqlc.narg(status)::text IS NULL OR hr.status = sqlc.narg(status)::text)
  AND CASE WHEN sqlc.arg(box)::text = 'incoming'
           THEN (sqlc.narg(owner)::uuid IS NULL OR v.partner_id = sqlc.narg(owner)::uuid)
           ELSE hr.requested_by = sqlc.arg(me)::uuid END
ORDER BY hr.created_at DESC, hr.id DESC
LIMIT 100;

-- name: GetHostingRequest :one
-- Visible to the venue owner (admin: any) and to whoever asked.
SELECT hr.* FROM hosting_requests hr
JOIN screens sc ON sc.id = hr.screen_id
JOIN venues v ON v.id = sc.venue_id
WHERE hr.id = sqlc.arg(id)
  AND (sqlc.narg(owner)::uuid IS NULL OR v.partner_id = sqlc.narg(owner)::uuid OR hr.requested_by = sqlc.arg(me)::uuid);

-- name: ApproveHostingRequest :one
-- ONE statement: lock the pending request, create the show and its prices, mark it
-- approved. If the screen is busy the EXCLUDE constraint fails and nothing changes.
WITH r AS (
    SELECT hr.* FROM hosting_requests hr
    JOIN screens sc ON sc.id = hr.screen_id
    JOIN venues v ON v.id = sc.venue_id AND v.status = 'approved'
    JOIN events ev ON ev.id = hr.event_id AND ev.status = 'approved'
    WHERE hr.id = sqlc.arg(id) AND hr.status = 'pending' AND hr.starts_at > now()
      AND (sqlc.narg(owner)::uuid IS NULL OR v.partner_id = sqlc.narg(owner)::uuid)
    FOR UPDATE OF hr
), s AS (
    INSERT INTO shows (event_id, screen_id, starts_at, ends_at, language, format)
    SELECT r.event_id, r.screen_id, r.starts_at, r.starts_at + (e.duration_minutes * interval '1 minute'), r.language, r.format
    FROM r JOIN events e ON e.id = r.event_id
    RETURNING *
), p AS (
    INSERT INTO show_prices (show_id, tier, price_paise)
    SELECT s.id, t.key, t.value::int FROM s, r, jsonb_each_text(r.prices) AS t
)
UPDATE hosting_requests h
SET status = 'approved', show_id = (SELECT id FROM s), decision_note = sqlc.narg(note), decided_at = now()
FROM r
WHERE h.id = r.id
RETURNING h.*;

-- name: RejectHostingRequest :one
UPDATE hosting_requests h
SET status = 'rejected', decision_note = sqlc.narg(note), decided_at = now()
FROM screens sc, venues v
WHERE h.id = sqlc.arg(id) AND h.status = 'pending'
  AND sc.id = h.screen_id AND v.id = sc.venue_id
  AND (sqlc.narg(owner)::uuid IS NULL OR v.partner_id = sqlc.narg(owner)::uuid)
RETURNING h.*;

-- name: CancelHostingRequest :one
UPDATE hosting_requests SET status = 'cancelled', decided_at = now()
WHERE id = sqlc.arg(id) AND requested_by = sqlc.arg(me)::uuid AND status = 'pending'
RETURNING *;
