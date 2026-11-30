-- "organiser" became "partner" (a theatre or an event organiser). Nothing was
-- using the old name in production, but convert any rows to be safe.
ALTER TABLE users DROP CONSTRAINT users_role_valid;
UPDATE users SET role = 'partner' WHERE role = 'organiser';
ALTER TABLE users ADD CONSTRAINT users_role_valid CHECK (role IN ('user', 'partner', 'admin'));

-- A user applies to become a partner; an admin approves or rejects.
CREATE TABLE partner_applications (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id       UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    org_name      VARCHAR(200) NOT NULL,
    kind          VARCHAR(20)  NOT NULL,
    note          TEXT,
    status        VARCHAR(20)  NOT NULL DEFAULT 'pending',
    decided_by    UUID REFERENCES users(id),
    decision_note TEXT,
    decided_at    TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    CONSTRAINT partner_apps_kind_valid CHECK (kind IN ('theatre', 'organiser')),
    CONSTRAINT partner_apps_status_valid CHECK (status IN ('pending', 'approved', 'rejected')),
    CONSTRAINT partner_apps_org_not_empty CHECK (LENGTH(TRIM(org_name)) > 0),
    -- a decided application must say who decided and when
    CONSTRAINT partner_apps_decision_complete CHECK (
        (status = 'pending' AND decided_by IS NULL AND decided_at IS NULL)
        OR (status <> 'pending' AND decided_by IS NOT NULL AND decided_at IS NOT NULL))
);

-- At most ONE pending application per user (a partial unique index).
CREATE UNIQUE INDEX partner_apps_one_pending_per_user
    ON partner_applications (user_id) WHERE status = 'pending';
CREATE INDEX partner_apps_status_created ON partner_applications (status, created_at);
