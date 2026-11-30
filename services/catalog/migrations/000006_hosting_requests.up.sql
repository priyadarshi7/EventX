-- A live event is the organiser's, a screen is the venue's. Neither may put the
-- other on sale without consent, so the organiser REQUESTS a slot and the venue
-- owner approves it; approval creates the show (and its prices) atomically.
CREATE TABLE hosting_requests (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    event_id     UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    screen_id    UUID NOT NULL REFERENCES screens(id) ON DELETE CASCADE,
    starts_at    TIMESTAMPTZ NOT NULL,
    language     TEXT NOT NULL,
    format       TEXT NOT NULL,
    prices       JSONB NOT NULL,            -- tier -> paise, validated against the screen layout
    status       TEXT NOT NULL DEFAULT 'pending',
    requested_by UUID NOT NULL,
    decision_note TEXT,
    show_id      UUID REFERENCES shows(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    decided_at   TIMESTAMPTZ,
    CONSTRAINT hosting_status_valid CHECK (status IN ('pending', 'approved', 'rejected', 'cancelled'))
);

-- One open request per event + screen + start time.
CREATE UNIQUE INDEX hosting_one_pending ON hosting_requests (event_id, screen_id, starts_at) WHERE status = 'pending';
CREATE INDEX hosting_by_screen ON hosting_requests (screen_id, status);
CREATE INDEX hosting_by_requester ON hosting_requests (requested_by, created_at DESC);
