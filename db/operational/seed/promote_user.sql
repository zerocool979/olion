-- Role changes are operational, not a public API (assumption A-10).
-- Usage:
--   psql "$ADMIN_DATABASE_URL" -v email='mod@example.com' -v role='MODERATOR' \
--     -f db/operational/seed/promote_user.sql
--
-- Allowed roles: USER, EXPERT, MODERATOR, ADMIN.
\set ON_ERROR_STOP on

UPDATE auth.users
SET role = :'role', updated_at = now()
WHERE email = :'email'::citext;

SELECT id, email, role, status FROM auth.users WHERE email = :'email'::citext;
