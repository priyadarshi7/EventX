-- btree_gist lets an EXCLUDE constraint combine equality (venue_id =) with
-- range overlap (&&) in one GiST index.
CREATE EXTENSION IF NOT EXISTS btree_gist;

CREATE TABLE venues (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name       VARCHAR(255) NOT NULL,
    city       VARCHAR(100) NOT NULL,
    address    TEXT         NOT NULL,
    capacity   INTEGER      NOT NULL,
    created_at TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ  NOT NULL DEFAULT NOW(),

    CONSTRAINT venues_name_not_empty CHECK (LENGTH(TRIM(name)) > 0),
    CONSTRAINT venues_capacity_positive CHECK (capacity > 0),
    CONSTRAINT venues_name_city_unique UNIQUE (name, city)
);

CREATE TRIGGER venues_set_updated_at
    BEFORE UPDATE ON venues
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- A show is one screening/performance of an event at a venue.
-- ends_at is starts_at + the event's duration, stored so the database itself
-- can forbid two shows overlapping in the same venue.
CREATE TABLE shows (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    event_id   UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    venue_id   UUID NOT NULL REFERENCES venues(id) ON DELETE RESTRICT,
    starts_at  TIMESTAMPTZ NOT NULL,
    ends_at    TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    CONSTRAINT shows_end_after_start CHECK (ends_at > starts_at),
    CONSTRAINT shows_no_venue_overlap
        EXCLUDE USING gist (venue_id WITH =, tstzrange(starts_at, ends_at) WITH &&)
);

CREATE INDEX idx_shows_event_starts ON shows (event_id, starts_at);
