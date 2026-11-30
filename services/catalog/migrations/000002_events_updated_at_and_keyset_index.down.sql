CREATE INDEX idx_events_created_at ON events (created_at DESC);
DROP INDEX IF EXISTS idx_events_created_at_id;
DROP TRIGGER IF EXISTS trg_events_updated_at ON events;
DROP FUNCTION IF EXISTS set_updated_at();
