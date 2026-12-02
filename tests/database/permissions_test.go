//go:build integration

// Package database contains cross-service database isolation tests. They run
// against the operational test database with the same four least-privilege
// roles used by the deployable services.
package database

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func poolFromEnv(t *testing.T, key string) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv(key)
	if dsn == "" {
		t.Skipf("%s belum disetel", key)
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("open pool %s: %v", key, err)
	}
	if err := pool.Ping(context.Background()); err != nil {
		pool.Close()
		t.Fatalf("ping %s: %v", key, err)
	}
	return pool
}

// expectDenied asserts that a role cannot execute a statement. PostgreSQL
// reports insufficient privileges with SQLSTATE 42501.
func expectDenied(t *testing.T, pool *pgxpool.Pool, query string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), query, args...); err == nil {
		t.Fatalf("statement unexpectedly succeeded: %s", query)
	} else if !strings.Contains(err.Error(), "42501") && !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("statement failed with %v, want permission denied", err)
	}
}

func expectAllowed(t *testing.T, pool *pgxpool.Pool, query string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), query, args...); err != nil {
		t.Fatalf("statement unexpectedly failed: %v (query: %s)", err, query)
	}
}

func TestServiceRolesCannotReadOtherSchemas(t *testing.T) {
	cases := []struct {
		name     string
		dsnEnv   string
		ownQuery string
		cross    []string
	}{
		{
			name: "auth_svc", dsnEnv: "TEST_AUTH_DATABASE_URL",
			ownQuery: `SELECT count(*) FROM auth.users`,
			cross: []string{
				`SELECT count(*) FROM discussion.discussions`,
				`SELECT count(*) FROM moderation.reports`,
			},
		},
		{
			name: "discussion_svc", dsnEnv: "TEST_DISCUSSION_DATABASE_URL",
			ownQuery: `SELECT count(*) FROM discussion.discussions`,
			cross: []string{
				`SELECT count(*) FROM auth.users`,
				`SELECT count(*) FROM moderation.reports`,
			},
		},
		{
			name: "moderation_svc", dsnEnv: "TEST_MODERATION_DATABASE_URL",
			ownQuery: `SELECT count(*) FROM moderation.reports`,
			cross: []string{
				`SELECT count(*) FROM auth.users`,
				`SELECT count(*) FROM discussion.discussions`,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pool := poolFromEnv(t, tc.dsnEnv)
			defer pool.Close()
			expectAllowed(t, pool, tc.ownQuery)
			for _, query := range tc.cross {
				expectDenied(t, pool, query)
			}
		})
	}
}

func TestOutboxPublisherIsLimitedToOutboxColumns(t *testing.T) {
	pool := poolFromEnv(t, "TEST_OUTBOX_DATABASE_URL")
	defer pool.Close()

	// Domain tables must be completely invisible to the publisher role.
	expectDenied(t, pool, `SELECT count(*) FROM auth.users`)
	expectDenied(t, pool, `SELECT count(*) FROM discussion.discussions`)
	expectDenied(t, pool, `SELECT count(*) FROM moderation.reports`)

	// The publisher can read all three outbox tables.
	for _, schema := range []string{"auth", "discussion", "moderation"} {
		expectAllowed(t, pool, `SELECT count(*) FROM `+schema+`.outbox_events`)
	}

	// Only the three declared columns may be updated. WHERE false keeps the
	// statements side-effect free while still testing privilege checks.
	expectAllowed(t, pool, `UPDATE auth.outbox_events SET published_at = now() WHERE false`)
	expectAllowed(t, pool, `UPDATE discussion.outbox_events SET publish_attempts = publish_attempts WHERE false`)
	expectAllowed(t, pool, `UPDATE moderation.outbox_events SET last_error = NULL WHERE false`)
	expectDenied(t, pool, `UPDATE auth.outbox_events SET event_type = 'x' WHERE false`)
	expectDenied(t, pool, `UPDATE discussion.outbox_events SET payload = '{}'::jsonb WHERE false`)
	expectDenied(t, pool, `DELETE FROM moderation.outbox_events WHERE false`)
}

func TestPublicHasNoSchemaPrivileges(t *testing.T) {
	pool := poolFromEnv(t, "TEST_ADMIN_DATABASE_URL")
	defer pool.Close()

	for _, schema := range []string{"auth", "discussion", "moderation"} {
		var usage bool
		if err := pool.QueryRow(context.Background(),
			`SELECT has_schema_privilege('public', $1, 'USAGE')`, schema).Scan(&usage); err != nil {
			t.Fatalf("check USAGE on %s: %v", schema, err)
		}
		if usage {
			t.Fatalf("PUBLIC still has USAGE on schema %s", schema)
		}
	}
}
