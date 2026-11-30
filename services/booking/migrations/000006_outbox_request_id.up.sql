-- The id of the HTTP request that caused the event, so one customer action can be followed
-- from the gateway, through booking, into Kafka and on into the notification that results.
ALTER TABLE outbox_events ADD COLUMN request_id TEXT NOT NULL DEFAULT '';
