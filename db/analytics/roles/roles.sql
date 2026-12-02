-- Analytics DB roles (D-10): processor writes, API reads.
-- Run as admin/superuser. Example:
-- psql "$ANALYTICS_ADMIN_DATABASE_URL" \
--   -v analytics_writer_password="$ANALYTICS_WRITER_DB_PASSWORD" \
--   -v analytics_reader_password="$ANALYTICS_READER_DB_PASSWORD" \
--   -f db/analytics/roles/roles.sql

\set ON_ERROR_STOP on

SELECT format('CREATE ROLE analytics_writer LOGIN PASSWORD %L', :'analytics_writer_password')
WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'analytics_writer')\gexec

SELECT format('CREATE ROLE analytics_reader LOGIN PASSWORD %L', :'analytics_reader_password')
WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'analytics_reader')\gexec

REVOKE ALL ON SCHEMA public FROM PUBLIC;
GRANT USAGE ON SCHEMA public TO analytics_writer, analytics_reader;

GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO analytics_writer;
GRANT USAGE, SELECT, UPDATE ON ALL SEQUENCES IN SCHEMA public TO analytics_writer;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO analytics_writer;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT USAGE, SELECT, UPDATE ON SEQUENCES TO analytics_writer;

GRANT SELECT ON ALL TABLES IN SCHEMA public TO analytics_reader;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT ON TABLES TO analytics_reader;
