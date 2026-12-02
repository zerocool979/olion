#!/bin/sh
# Run formatting, build, vet, unit tests and all tagged integration tests.
# Environment variables: TEST_*_DATABASE_URL as documented in .env.example /
# docs/testing-report.md. Missing integration DSNs cause those tests to skip.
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
echo "== go test -tags=integration ./... =="
go test -tags=integration -count=1 ./...
echo "PASS: all Go checks completed"
