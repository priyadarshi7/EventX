-- Ops-reviewed marketplace. A venue or a live event created by a partner starts
-- 'pending' and is invisible to the public (and cannot get shows) until an admin
-- approves it. Everything that exists today was already live, so it is backfilled
-- as approved; only the DEFAULT for new rows is 'pending'.
ALTER TABLE venues ADD COLUMN status TEXT NOT NULL DEFAULT 'approved';
ALTER TABLE venues ALTER COLUMN status SET DEFAULT 'pending';
ALTER TABLE venues ADD COLUMN review_note TEXT;
ALTER TABLE venues ADD COLUMN reviewed_at TIMESTAMPTZ;
ALTER TABLE venues ADD CONSTRAINT venues_status_valid CHECK (status IN ('pending', 'approved', 'rejected'));
CREATE INDEX venues_review_idx ON venues (status, created_at) WHERE status = 'pending';

ALTER TABLE events ADD COLUMN status TEXT NOT NULL DEFAULT 'approved';
ALTER TABLE events ALTER COLUMN status SET DEFAULT 'pending';
ALTER TABLE events ADD COLUMN review_note TEXT;
ALTER TABLE events ADD COLUMN reviewed_at TIMESTAMPTZ;
ALTER TABLE events ADD CONSTRAINT events_status_valid CHECK (status IN ('pending', 'approved', 'rejected'));
CREATE INDEX events_review_idx ON events (status, created_at) WHERE status = 'pending';
