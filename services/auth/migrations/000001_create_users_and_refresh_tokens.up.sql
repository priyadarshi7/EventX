-- citext: case-INsensitive text, so A@x.com and a@x.com are the same email
CREATE EXTENSION IF NOT EXISTS citext;

-- Automatically update updated_at whenever a row changes
CREATE OR REPLACE FUNCTION set_updated_at()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = NOW();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- users table
CREATE TABLE users (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),

    email CITEXT UNIQUE NOT NULL,
    password_hash TEXT NOT NULL,
    name TEXT NOT NULL,
    role TEXT NOT NULL DEFAULT 'user',

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    CONSTRAINT users_role_valid CHECK (role IN ('user', 'admin'))
);

CREATE TRIGGER set_users_updated_at
BEFORE UPDATE ON users
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

-- refresh token table
CREATE TABLE refresh_tokens (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),

    user_id UUID NOT NULL
        REFERENCES users(id) ON DELETE CASCADE,

    -- SHA-256 of the opaque token (32 raw bytes); the token itself is never stored
    token_hash BYTEA NOT NULL UNIQUE,

    -- all tokens descended from one login share a family; reuse revokes the family
    family_id UUID NOT NULL,

    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,

    -- the token that replaced this one on rotation
    replaced_by UUID REFERENCES refresh_tokens(id) ON DELETE SET NULL,

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    user_agent TEXT,
    ip INET
);

-- find all tokens belonging to a user (e.g. "log out everywhere")
CREATE INDEX idx_refresh_tokens_user_id
ON refresh_tokens(user_id);

-- find all tokens belonging to a token family (reuse detection)
CREATE INDEX idx_refresh_tokens_family_id
ON refresh_tokens(family_id);

-- efficiently locate expired tokens for cleanup
CREATE INDEX idx_refresh_tokens_expires_at
ON refresh_tokens(expires_at);
