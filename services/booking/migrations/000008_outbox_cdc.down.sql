-- Stop and delete the Debezium connector and drop its replication slot FIRST
-- (python scripts/cdc.py remove), or the slot keeps retaining WAL.
DROP PUBLICATION IF EXISTS eventx_outbox;
DROP INDEX IF EXISTS outbox_events_created_idx;
DROP TRIGGER IF EXISTS outbox_events_envelope ON outbox_events;
DROP FUNCTION IF EXISTS outbox_events_envelope();
ALTER TABLE outbox_events DROP COLUMN envelope;
