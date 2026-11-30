-- A payment is one attempt to pay for one booking order. Money is integer paise.
CREATE TABLE payments (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    order_id            UUID NOT NULL,                 -- booking's order; no FK (other database)
    user_id             UUID NOT NULL,                 -- auth's user; no FK (other database)
    amount_paise        BIGINT NOT NULL,               -- decided by booking, never by the browser
    currency            TEXT NOT NULL DEFAULT 'INR',
    provider            TEXT NOT NULL,                 -- 'razorpay' | 'mock'
    provider_order_id   TEXT NOT NULL,
    provider_payment_id TEXT,                          -- set when the money arrives
    refund_id           TEXT,
    status              TEXT NOT NULL DEFAULT 'created',
    failure_reason      TEXT,
    attempts            INT NOT NULL DEFAULT 0,        -- reconciler tries so far (drives backoff)
    next_attempt_at     TIMESTAMPTZ,                   -- when the reconciler should look again
    last_error          TEXT,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT payments_amount_positive CHECK (amount_paise > 0),
    -- created: checkout open, nothing paid.   paid: money arrived, booking not confirmed yet.
    -- confirmed: seats booked (the happy end).   failed: the attempt failed or was abandoned.
    -- refund_pending: money arrived but the seats are gone, refund owed.   refunded: refund done.
    CONSTRAINT payments_status_valid CHECK (status IN ('created', 'paid', 'confirmed', 'failed', 'refund_pending', 'refunded'))
);

CREATE UNIQUE INDEX payments_provider_order_unique ON payments (provider_order_id);
CREATE UNIQUE INDEX payments_provider_payment_unique ON payments (provider_payment_id) WHERE provider_payment_id IS NOT NULL;
-- One live payment per order: this is what makes "pay" safe to click twice, from two tabs, or after a retry.
-- refund_pending is deliberately NOT live: money we are handing back must never block, or be blocked by, the order's real payment.
CREATE UNIQUE INDEX payments_one_live_per_order ON payments (order_id) WHERE status IN ('created', 'paid', 'confirmed');
-- The reconciler's work list.
CREATE INDEX payments_due_idx ON payments (next_attempt_at) WHERE status IN ('created', 'paid', 'refund_pending');
CREATE INDEX payments_user_idx ON payments (user_id, created_at DESC);

-- Providers deliver every webhook at least once, and retry on any non-2xx.
-- Recording the event id makes a duplicate delivery a no-op.
CREATE TABLE webhook_events (
    event_id    TEXT PRIMARY KEY,
    kind        TEXT NOT NULL,
    received_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
