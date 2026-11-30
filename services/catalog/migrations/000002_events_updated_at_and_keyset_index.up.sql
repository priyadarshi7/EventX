-- Keep updated_at honest: set it in the database on every UPDATE,
-- so no application code can forget.
CREATE OR REPLACE FUNCTION set_updated_at() RETURNS trigger AS $$
BEGIN
    NEW.updated_at = NOW();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_events_updated_at
    BEFORE UPDATE ON events
    FOR EACH ROW
    EXECUTE FUNCTION set_updated_at();

-- Keyset pagination orders by (created_at DESC, id DESC); a matching composite
-- index lets Postgres walk straight to the cursor position.
CREATE INDEX idx_events_created_at_id
    ON events (created_at DESC, id DESC);

-- The single-column index is now redundant (the composite one serves it).
DROP INDEX idx_events_created_at;
