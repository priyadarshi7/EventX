-- name: ShowExists :one
SELECT EXISTS (SELECT 1 FROM shows WHERE id = $1);

-- name: ProvisionShow :one
-- The booking show id IS the catalog show id. Zero rows (ErrNoRows) means it
-- already exists, e.g. another request provisioned it first.
INSERT INTO shows (id, event_id, venue, starts_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (id) DO NOTHING
RETURNING id;
