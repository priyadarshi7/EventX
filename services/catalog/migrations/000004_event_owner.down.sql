DROP INDEX IF EXISTS idx_events_organiser;
ALTER TABLE events DROP COLUMN IF EXISTS organiser_id;
