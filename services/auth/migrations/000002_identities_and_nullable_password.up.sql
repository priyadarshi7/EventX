-- Social login: a user may have no password (Google-only), and external
-- identities are linked to users by (provider, subject).

ALTER TABLE users ALTER COLUMN password_hash DROP NOT NULL;

CREATE TABLE identities (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    provider   TEXT NOT NULL,
    subject    TEXT NOT NULL,          -- the provider's stable user id ("sub"); NEVER the email
    email      CITEXT NOT NULL,        -- email at link time, informational only
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT identities_provider_valid CHECK (provider IN ('google')),
    CONSTRAINT identities_provider_subject_unique UNIQUE (provider, subject)
);

CREATE INDEX identities_user_id_idx ON identities (user_id);
