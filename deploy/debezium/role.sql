-- The database login Debezium uses. Run by an administrator against the booking database, after
-- the migrations:  python scripts/cdc.py setup
--
-- It may open a replication connection and read the outbox table, nothing else. Note that the
-- REPLICATION attribute is powerful (with a matching pg_hba rule it can copy the whole server), so
-- in production restrict where this user may connect from and keep the password in a secret store.
SELECT format('CREATE ROLE debezium LOGIN REPLICATION PASSWORD %L', :'password')
WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'debezium') \gexec

ALTER ROLE debezium LOGIN REPLICATION PASSWORD :'password';
GRANT CONNECT ON DATABASE booking TO debezium;
GRANT USAGE ON SCHEMA public TO debezium;
GRANT SELECT ON outbox_events TO debezium;
