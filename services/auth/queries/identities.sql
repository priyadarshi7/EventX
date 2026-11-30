-- name: GetUserByIdentity :one
SELECT u.*
FROM users u
JOIN identities i ON i.user_id = u.id
WHERE i.provider = $1 AND i.subject = $2;

-- name: CreateIdentity :exec
INSERT INTO identities (user_id, provider, subject, email)
VALUES ($1, $2, $3, $4);
