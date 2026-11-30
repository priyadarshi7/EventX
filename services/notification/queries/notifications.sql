-- name: GetNotification :one
SELECT * FROM notifications WHERE event_id = $1;

-- name: RecordNotification :exec
-- A finished row (sent or skipped) is never changed, so racing consumers both "finish" safely.
-- Only a "failed" row can be overwritten: that is a replayed dead letter getting another chance.
INSERT INTO notifications (event_id, order_id, user_id, kind, status, detail)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (event_id) DO UPDATE SET status = EXCLUDED.status, detail = EXCLUDED.detail
WHERE notifications.status = 'failed';
