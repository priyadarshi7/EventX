DROP TABLE identities;

-- Social-only users cannot satisfy NOT NULL; rolling back removes them.
DELETE FROM users WHERE password_hash IS NULL;
ALTER TABLE users ALTER COLUMN password_hash SET NOT NULL;
