DROP TABLE IF EXISTS partner_applications;
-- Fails if any partner exists: demote them first.
ALTER TABLE users DROP CONSTRAINT users_role_valid;
ALTER TABLE users ADD CONSTRAINT users_role_valid CHECK (role IN ('user', 'admin'));
