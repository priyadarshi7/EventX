CREATE TABLE shows (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    event_id   UUID NOT NULL,                    -- catalog's event; no FK (other database)
    venue      TEXT NOT NULL,
    starts_at  TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT shows_venue_not_empty CHECK (length(trim(venue)) > 0)
);

CREATE INDEX shows_event_id_starts_at_idx ON shows (event_id, starts_at);

CREATE TABLE orders (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id         UUID NOT NULL,               -- auth's user; no FK (other database)
    show_id         UUID NOT NULL REFERENCES shows(id),
    status          TEXT NOT NULL DEFAULT 'pending',
    total_paise     BIGINT NOT NULL,             -- money is integer paise, never floats
    expires_at      TIMESTAMPTZ NOT NULL,        -- hold deadline
    idempotency_key TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT orders_status_valid CHECK (status IN ('pending', 'confirmed', 'cancelled', 'expired')),
    CONSTRAINT orders_total_non_negative CHECK (total_paise >= 0),
    -- A UNIQUE constraint, not just an index: this is what makes client retries safe.
    CONSTRAINT orders_user_idempotency_unique UNIQUE (user_id, idempotency_key)
);

CREATE INDEX orders_show_id_idx ON orders (show_id);

CREATE TABLE seats (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    show_id     UUID NOT NULL REFERENCES shows(id) ON DELETE CASCADE,
    label       TEXT NOT NULL,                   -- "A12"
    price_paise INTEGER NOT NULL,
    status      TEXT NOT NULL DEFAULT 'available',
    order_id    UUID REFERENCES orders(id),      -- NULL while available
    held_until  TIMESTAMPTZ,                     -- NULL unless held
    CONSTRAINT seats_label_unique_per_show UNIQUE (show_id, label),
    CONSTRAINT seats_price_non_negative CHECK (price_paise >= 0),
    CONSTRAINT seats_status_valid CHECK (status IN ('available', 'held', 'booked')),
    -- Illegal states are unrepresentable: status decides which columns must be set.
    CONSTRAINT seats_state_consistent CHECK (
        (status = 'available' AND order_id IS NULL     AND held_until IS NULL) OR
        (status = 'held'      AND order_id IS NOT NULL AND held_until IS NOT NULL) OR
        (status = 'booked'    AND order_id IS NOT NULL AND held_until IS NULL)
    )
);

-- Seat map: "all seats of a show, by status".
CREATE INDEX seats_show_id_status_idx ON seats (show_id, status);
-- "All seats of this order" (confirm, cancel, expire).
CREATE INDEX seats_order_id_idx ON seats (order_id);
-- Sweeper: only held seats are indexed, so the index stays tiny.
CREATE INDEX seats_held_until_idx ON seats (held_until) WHERE status = 'held';
