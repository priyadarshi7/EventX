-- Transactional outbox. A state change and the event announcing it are written in the
-- SAME database transaction, so they commit or vanish together. A relay later copies
-- unpublished rows to Kafka. This is what removes the "saved to the DB but the publish
-- failed" (or the reverse) window that a direct Kafka call from the handler would have.
CREATE TABLE outbox_events (
    id           BIGSERIAL PRIMARY KEY,                 -- relay order; per order this is also commit order
    event_id     UUID NOT NULL DEFAULT gen_random_uuid() UNIQUE, -- consumers de-duplicate on this
    topic        TEXT NOT NULL,
    key          TEXT NOT NULL,                         -- Kafka partition key: all events of one order stay in order
    type         TEXT NOT NULL,                         -- e.g. order.confirmed
    payload      JSONB NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    published_at TIMESTAMPTZ
);

-- Only the backlog is indexed, so the index stays tiny however much history the table holds.
CREATE INDEX outbox_events_unpublished_idx ON outbox_events (id) WHERE published_at IS NULL;
