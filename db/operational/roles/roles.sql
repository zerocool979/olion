-- OLION operational database bootstrap: extensions, schemas and roles.
-- Run once as a PostgreSQL superuser before golang-migrate:
--
--   psql "$ADMIN_DATABASE_URL" \
--     -v auth_password="$AUTH_DB_PASSWORD" \
--     -v discussion_password="$DISCUSSION_DB_PASSWORD" \
--     -v moderation_password="$MODERATION_DB_PASSWORD" \
--     -v outbox_password="$OUTBOX_DB_PASSWORD" \
--     -f db/operational/roles/roles.sql
--
-- This file is intentionally outside golang-migrate: creating roles requires
-- superuser rights, while service migrations run with the owner role and must
-- never be able to create database principals.

\set ON_ERROR_STOP on

CREATE EXTENSION IF NOT EXISTS citext;
CREATE EXTENSION IF NOT EXISTS pgcrypto;
CREATE EXTENSION IF NOT EXISTS "uuid-ossp";
CREATE EXTENSION IF NOT EXISTS pg_trgm;

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'auth_svc') THEN
    CREATE ROLE auth_svc LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'discussion_svc') THEN
    CREATE ROLE discussion_svc LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'moderation_svc') THEN
    CREATE ROLE moderation_svc LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'outbox_pub') THEN
    CREATE ROLE outbox_pub LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE;
  END IF;
END
$$;

ALTER ROLE auth_svc PASSWORD :'auth_password';
ALTER ROLE discussion_svc PASSWORD :'discussion_password';
ALTER ROLE moderation_svc PASSWORD :'moderation_password';
ALTER ROLE outbox_pub PASSWORD :'outbox_password';

CREATE SCHEMA IF NOT EXISTS auth;
CREATE SCHEMA IF NOT EXISTS discussion;
CREATE SCHEMA IF NOT EXISTS moderation;

REVOKE ALL ON SCHEMA auth FROM PUBLIC;
REVOKE ALL ON SCHEMA discussion FROM PUBLIC;
REVOKE ALL ON SCHEMA moderation FROM PUBLIC;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;

GRANT USAGE ON SCHEMA auth TO auth_svc;
GRANT USAGE ON SCHEMA discussion TO discussion_svc;
GRANT USAGE ON SCHEMA moderation TO moderation_svc;
GRANT USAGE ON SCHEMA auth, discussion, moderation TO outbox_pub;

-- Do not rely on PUBLIC CONNECT. Only the four service roles (plus the
-- migration/admin role) may connect to the operational database.
DO $$
DECLARE
  db text := current_database();
BEGIN
  EXECUTE format('REVOKE ALL ON DATABASE %I FROM PUBLIC', db);
  EXECUTE format('GRANT CONNECT ON DATABASE %I TO auth_svc, discussion_svc, moderation_svc, outbox_pub', db);
END
$$;
