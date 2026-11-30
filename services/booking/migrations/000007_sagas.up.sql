-- The booking saga. One row per order says how far the order has got; saga_refunds holds the
-- compensation commands booking still has to get done by the payment service. Both are written in
-- the SAME transaction as the order change that causes them, so a crash cannot lose a refund.
CREATE TABLE booking_sagas (
    order_id   UUID PRIMARY KEY REFERENCES orders(id) ON DELETE CASCADE,
    state      TEXT NOT NULL,
    payment_id UUID,                         -- the payment that confirmed the order
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT booking_sagas_state_valid
        CHECK (state IN ('seats_held', 'awaiting_payment', 'confirmed', 'refunding', 'compensated'))
);
CREATE INDEX booking_sagas_state_idx ON booking_sagas (state, updated_at);

CREATE TABLE saga_refunds (
    order_id        UUID NOT NULL REFERENCES booking_sagas(order_id) ON DELETE CASCADE,
    -- all zeros: "whichever payment holds this order's money" (orders confirmed before sagas)
    payment_id      UUID NOT NULL,
    reason          TEXT NOT NULL,
    state           TEXT NOT NULL DEFAULT 'pending',
    attempts        INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_error      TEXT NOT NULL DEFAULT '',
    request_id      TEXT NOT NULL DEFAULT '', -- the request that caused it, for tracing
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at    TIMESTAMPTZ,
    PRIMARY KEY (order_id, payment_id),
    CONSTRAINT saga_refunds_state_valid CHECK (state IN ('pending', 'done'))
);
CREATE INDEX saga_refunds_due_idx ON saga_refunds (next_attempt_at) WHERE state = 'pending';

-- Orders that already exist get a saga, so none is left without one.
INSERT INTO booking_sagas (order_id, state)
SELECT id, CASE status WHEN 'pending' THEN 'seats_held' WHEN 'confirmed' THEN 'confirmed' ELSE 'compensated' END
FROM orders;
