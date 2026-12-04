#!/bin/sh
# Run formatting, build, vet, unit tests and all tagged integration tests.
# Requires all TEST_*_DATABASE_URL variables documented in docs/testing-report.md.
# Missing DSNs are a configuration failure; integration suites must never silently skip.
set -eu

unformatted="$(gofmt -l pkg services tests)"
if [ -n "$unformatted" ]; then
  echo "gofmt needed:" >&2
  echo "$unformatted" >&2
  exit 1
fi

echo "== go build =="
go build ./...
echo "== go vet =="
go vet ./...
echo "== go test ./... =="
go test -count=1 ./...
echo "== verify integration test database configuration =="
missing=""
[ -n "${TEST_ADMIN_DATABASE_URL:-}" ] || missing="$missing TEST_ADMIN_DATABASE_URL"
[ -n "${TEST_AUTH_DATABASE_URL:-}" ] || missing="$missing TEST_AUTH_DATABASE_URL"
[ -n "${TEST_DISCUSSION_DATABASE_URL:-}" ] || missing="$missing TEST_DISCUSSION_DATABASE_URL"
[ -n "${TEST_MODERATION_DATABASE_URL:-}" ] || missing="$missing TEST_MODERATION_DATABASE_URL"
[ -n "${TEST_OUTBOX_DATABASE_URL:-}" ] || missing="$missing TEST_OUTBOX_DATABASE_URL"
if [ -n "$missing" ]; then
  echo "Missing required integration test DSNs:$missing" >&2
  exit 1
fi

echo "== go test -tags=integration ./... =="
go test -tags=integration -count=1 ./...
echo "PASS: all Go checks completed"
