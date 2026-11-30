-- Change data capture. Debezium reads the INSERTs of outbox_events from the write-ahead log and
-- sends them to Kafka. It copies one column as the message, so the complete message must exist in
-- the row. The database builds it, so the polling relay and Debezium ship identical bytes.
ALTER TABLE outbox_events ADD COLUMN envelope JSONB;

CREATE FUNCTION outbox_events_envelope() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.envelope := jsonb_build_object(
        'event_id',    NEW.event_id,
        'type',        NEW.type,
        'request_id',  NEW.request_id,
        'occurred_at', NEW.created_at,
        'data',        NEW.payload
    );
    RETURN NEW;
END $$;

-- A trigger, not application code: no INSERT, from any version of booking, can skip it.
CREATE TRIGGER outbox_events_envelope BEFORE INSERT ON outbox_events
    FOR EACH ROW EXECUTE FUNCTION outbox_events_envelope();

UPDATE outbox_events SET envelope = jsonb_build_object(
    'event_id', event_id, 'type', type, 'request_id', request_id, 'occurred_at', created_at, 'data', payload
) WHERE envelope IS NULL;

ALTER TABLE outbox_events ALTER COLUMN envelope SET NOT NULL;

-- For deleting old rows, and for counting recent ones.
CREATE INDEX outbox_events_created_idx ON outbox_events (created_at);

-- What Debezium is allowed to see: new rows of this one table. Updates (the relay marking rows) and
-- deletes (the cleanup) are not events, so they are not published at all.
CREATE PUBLICATION eventx_outbox FOR TABLE outbox_events WITH (publish = 'insert');
