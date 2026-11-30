
CREATE TABLE events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),

    title VARCHAR(255) NOT NULL,
    description TEXT,

    category VARCHAR(50) NOT NULL,
    language VARCHAR(50) NOT NULL,

    duration_minutes INTEGER NOT NULL,

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    CONSTRAINT event_duration_positive
        CHECK (duration_minutes > 0),

    CONSTRAINT events_title_not_empty
        CHECK (LENGTH(TRIM(title)) > 0),

    CONSTRAINT events_category_valid
        CHECK (
            category IN (
                'movie',
                'concert',
                'sports',
                'theatre',
                'comedy',
                'conference',
                'other'
            )
        )
);

CREATE INDEX idx_events_category
    ON events(category);

CREATE INDEX idx_events_created_at
    ON events(created_at DESC);
