-- name: CreatePartnerApplication :one
INSERT INTO partner_applications (user_id, org_name, kind, note)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: ListUserApplications :many
SELECT * FROM partner_applications WHERE user_id = $1 ORDER BY created_at DESC;

-- name: ListApplicationsByStatus :many
SELECT a.*, u.email AS user_email, u.name AS user_name
FROM partner_applications a
JOIN users u ON u.id = a.user_id
WHERE a.status = $1
ORDER BY a.created_at, a.id
LIMIT 100;

-- name: LockApplication :one
-- Serialises two admins deciding the same application.
SELECT * FROM partner_applications WHERE id = $1 FOR UPDATE;

-- name: DecideApplication :one
UPDATE partner_applications
SET status = $2, decided_by = $3, decision_note = $4, decided_at = now()
WHERE id = $1
RETURNING *;

-- name: PromoteToPartner :execrows
-- Only plain users are promoted; an admin is never demoted by an approval.
UPDATE users SET role = 'partner' WHERE id = $1 AND role = 'user';

-- name: ListPartners :many
-- Everyone with the partner role, with the organisation they were approved as.
SELECT u.id, u.email, u.name, u.created_at,
       COALESCE(a.org_name, '') AS org_name, COALESCE(a.kind, '') AS kind
FROM users u
LEFT JOIN LATERAL (
    SELECT org_name, kind FROM partner_applications
    WHERE user_id = u.id AND status = 'approved'
    ORDER BY decided_at DESC NULLS LAST LIMIT 1
) a ON true
WHERE u.role = 'partner'
ORDER BY u.created_at, u.id
LIMIT 200;

-- name: DemotePartner :execrows
-- Only a partner is demoted: an admin is never touched by this.
UPDATE users SET role = 'user' WHERE id = $1 AND role = 'partner';

-- name: RevokeUserRefreshTokens :exec
-- Ends every session that could mint a new access token (a demoted partner must not
-- keep refreshing into the old role; the access token already issued lives <= 15 min).
UPDATE refresh_tokens SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL;
