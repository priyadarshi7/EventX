-- Reshape toward the marketplace model: cities, partner-owned venues, screens
-- with seat layouts, shows with language/format and per-tier prices.

CREATE TABLE cities (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name       VARCHAR(100) NOT NULL UNIQUE,
    state      VARCHAR(100) NOT NULL,
    created_at TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CONSTRAINT cities_name_not_empty CHECK (LENGTH(TRIM(name)) > 0)
);

INSERT INTO cities (name, state) VALUES
    ('Mumbai', 'Maharashtra'), ('Delhi NCR', 'Delhi'), ('Bengaluru', 'Karnataka'),
    ('Hyderabad', 'Telangana'), ('Chennai', 'Tamil Nadu'), ('Pune', 'Maharashtra'),
    ('Kolkata', 'West Bengal')
ON CONFLICT (name) DO NOTHING;

-- Keep any venue rows from the earlier model: turn their city text into cities.
INSERT INTO cities (name, state)
SELECT DISTINCT city, 'Unknown' FROM venues
ON CONFLICT (name) DO NOTHING;

ALTER TABLE venues ADD COLUMN city_id UUID REFERENCES cities(id);
ALTER TABLE venues ADD COLUMN partner_id UUID;  -- owner (auth user id); NULL = admin-managed
UPDATE venues v SET city_id = c.id FROM cities c WHERE c.name = v.city;
ALTER TABLE venues ALTER COLUMN city_id SET NOT NULL;
ALTER TABLE venues DROP CONSTRAINT venues_name_city_unique;
ALTER TABLE venues DROP COLUMN city;
ALTER TABLE venues DROP COLUMN capacity;  -- capacity now comes from screens
ALTER TABLE venues ADD CONSTRAINT venues_name_city_unique UNIQUE (name, city_id);
CREATE INDEX idx_venues_city ON venues (city_id);
CREATE INDEX idx_venues_partner ON venues (partner_id);

-- A screen (auditorium) has a seat layout:
--   [{"row":"A","seats":12,"tier":"prime"}, ...]
-- validated in Go; capacity is the total seat count.
CREATE TABLE screens (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    venue_id   UUID NOT NULL REFERENCES venues(id) ON DELETE CASCADE,
    name       VARCHAR(100) NOT NULL,
    layout     JSONB   NOT NULL,
    capacity   INTEGER NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT screens_capacity_positive CHECK (capacity > 0),
    CONSTRAINT screens_name_unique UNIQUE (venue_id, name)
);

ALTER TABLE events ADD COLUMN poster_url TEXT;

-- Shows change shape (screen instead of venue, language, format). The earlier
-- table held only development data, so it is rebuilt rather than migrated.
DROP TABLE shows;

CREATE TABLE shows (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    event_id   UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    screen_id  UUID NOT NULL REFERENCES screens(id) ON DELETE RESTRICT,
    starts_at  TIMESTAMPTZ NOT NULL,
    ends_at    TIMESTAMPTZ NOT NULL,
    language   VARCHAR(50) NOT NULL,
    format     VARCHAR(20) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT shows_end_after_start CHECK (ends_at > starts_at),
    CONSTRAINT shows_format_valid CHECK (format IN ('standard', '2d', '3d', 'imax', '4dx')),
    -- one screen cannot run two overlapping shows
    CONSTRAINT shows_no_screen_overlap
        EXCLUDE USING gist (screen_id WITH =, tstzrange(starts_at, ends_at) WITH &&)
);
CREATE INDEX idx_shows_event_starts ON shows (event_id, starts_at);

-- One price per seat tier per show (tiers are named in the screen layout).
CREATE TABLE show_prices (
    show_id     UUID NOT NULL REFERENCES shows(id) ON DELETE CASCADE,
    tier        VARCHAR(30) NOT NULL,
    price_paise INTEGER NOT NULL,
    PRIMARY KEY (show_id, tier),
    CONSTRAINT show_prices_positive CHECK (price_paise > 0)
);
