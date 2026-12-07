#!/usr/bin/env bash
set -euo pipefail
# Run analytics migrations as admin.
# Usage: ANALYTICS_ADMIN_DATABASE_URL=... ./db/analytics/migrate.sh up
# Requires psql.

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
CMD="${1:-up}"
: "${ANALYTICS_ADMIN_DATABASE_URL:?set ANALYTICS_ADMIN_DATABASE_URL}"

if [ "$CMD" = "up" ]; then
  psql "$ANALYTICS_ADMIN_DATABASE_URL" -v ON_ERROR_STOP=1 -f "$DIR/migrations/000001_init.up.sql"
  psql "$ANALYTICS_ADMIN_DATABASE_URL" -v ON_ERROR_STOP=1 -f "$DIR/migrations/000002_audit_trail.up.sql"
  echo "analytics up ok"
elif [ "$CMD" = "down" ]; then
  psql "$ANALYTICS_ADMIN_DATABASE_URL" -v ON_ERROR_STOP=1 -f "$DIR/migrations/000002_audit_trail.down.sql"
  psql "$ANALYTICS_ADMIN_DATABASE_URL" -v ON_ERROR_STOP=1 -f "$DIR/migrations/000001_init.down.sql"
  echo "analytics down ok"
else
  echo "usage: $0 up|down" >&2
  exit 1
fi
