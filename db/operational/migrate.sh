#!/bin/sh
# Apply or roll back operational migrations with golang-migrate.
#
# Prerequisites:
#   - db/operational/roles/roles.sql already applied as a superuser
#   - golang-migrate v4 CLI available as `migrate`
#
# Usage:
#   ADMIN_DATABASE_URL=... sh db/operational/migrate.sh up
#
# Migrations run as the schema owner/admin role, not as a service role: the
# service roles intentionally cannot CREATE the public.schema_migrations table.
# Set ROOT if the script is run from outside the repository root.

set -eu

ACTION="${1:-up}"
ROOT="${ROOT:-.}"
MIGRATIONS="$ROOT/db/operational/migrations"

case "$ACTION" in
  up|down) ;;
  *) echo "usage: $0 {up|down}" >&2; exit 2 ;;
esac

ADMIN_URL="${ADMIN_DATABASE_URL:-${MIGRATION_DATABASE_URL:-}}"
if [ -z "$ADMIN_URL" ]; then
  echo "ADMIN_DATABASE_URL wajib diisi" >&2
  exit 1
fi

apply() {
  schema="$1"
  case "$ADMIN_URL" in
    *\?*) sep='&' ;;
    *) sep='?' ;;
  esac
  url="$ADMIN_URL${sep}x-migrations-table=${schema}_schema_migrations"
  echo "$schema: migrate $ACTION"
  if [ "$ACTION" = "down" ]; then
    migrate -path "$MIGRATIONS/$schema" -database "$url" down 1
  else
    migrate -path "$MIGRATIONS/$schema" -database "$url" up
  fi
}

apply auth
apply discussion
apply moderation

echo "PASS: golang-migrate $ACTION untuk auth, discussion, moderation"
