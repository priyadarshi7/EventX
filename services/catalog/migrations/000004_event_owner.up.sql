-- Who created the event. NULL for events that predate organisers: only an
-- admin can manage those.
ALTER TABLE events ADD COLUMN organiser_id UUID;
CREATE INDEX idx_events_organiser ON events (organiser_id);
