#!/bin/sh
# Verify that every operational migration can be rolled back and reapplied.
# Run inside a container/network that can reach the test PostgreSQL instance:
#
#   ADMIN_DATABASE_URL='postgres://postgres:postgres@olion-postgres:5432/olion_ops?sslmode=disable' \
#     sh tests/database/migration_up_down.sh /src
#
# WARNING: this drops and recreates all operational domain tables. Run only
# against a disposable test database, never production.

set -eu

ROOT="${1:-.}"
DB="${ADMIN_DATABASE_URL:?ADMIN_DATABASE_URL wajib diisi}"
MIGRATIONS="$ROOT/db/operational/migrations"
SEED="$ROOT/db/operational/seed/000001_categories.sql"

psql_exec() {
  psql -X -q -v ON_ERROR_STOP=1 "$DB" "$@"
}

assert_absent() {
  result=$(psql -X -At -v ON_ERROR_STOP=1 "$DB" -c "SELECT to_regclass('$1') IS NULL")
  if [ "$result" != "t" ]; then
    echo "FAIL: $1 masih ada setelah rollback" >&2
    exit 1
  fi
}

assert_present() {
  result=$(psql -X -At -v ON_ERROR_STOP=1 "$DB" -c "SELECT to_regclass('$1') IS NOT NULL")
  if [ "$result" != "t" ]; then
    echo "FAIL: $1 tidak ada setelah migrate up" >&2
    exit 1
  fi
}

# Rollback in dependency order. There are no cross-schema foreign keys, but
# reversing the application order keeps the test deterministic.
for schema in moderation discussion auth; do
  psql_exec -f "$MIGRATIONS/$schema/000001_init.down.sql"
done

for table in moderation.outbox_events moderation.moderation_actions moderation.reports \
             discussion.outbox_events discussion.votes discussion.comments discussion.discussions discussion.categories \
             auth.outbox_events auth.auth_tokens auth.pseudonyms auth.users; do
  assert_absent "$table"
done

for schema in auth discussion moderation; do
  psql_exec -f "$MIGRATIONS/$schema/000001_init.up.sql"
done

for table in auth.users auth.pseudonyms auth.auth_tokens auth.outbox_events \
             discussion.categories discussion.discussions discussion.comments discussion.votes discussion.outbox_events \
             moderation.reports moderation.moderation_actions moderation.outbox_events; do
  assert_present "$table"
done

psql_exec -f "$SEED"

echo "PASS: migration down/up berhasil untuk auth, discussion, moderation"
