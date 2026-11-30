-- One row per event handled. event_id is the idempotency key: Kafka (and the outbox
-- before it) deliver AT LEAST once, so the same event can arrive twice; the primary key
-- is what makes "send the ticket" happen once per event.
CREATE TABLE notifications (
    event_id   UUID PRIMARY KEY,
    order_id   UUID NOT NULL,
    user_id    UUID NOT NULL,
    kind       TEXT NOT NULL,                    -- e.g. ticket
    status     TEXT NOT NULL,                    -- sent | skipped | failed
    detail     TEXT NOT NULL DEFAULT '',         -- why skipped/failed (never the email address)
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT notifications_status_valid CHECK (status IN ('sent', 'skipped', 'failed'))
);
CREATE INDEX notifications_order_idx ON notifications (order_id);
