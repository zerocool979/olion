//go:build integration

package database

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zerocool979/olion/pkg/outbox"
)

func testEvent(t *testing.T) outbox.Event {
	t.Helper()
	event, err := outbox.Build(
		"discussion.created",
		outbox.ProducerDiscussion,
		"discussion",
		uuid.NewString(),
		"act_"+strings.Repeat("a", 26),
		strings.Repeat("f", 32),
		map[string]any{"discussion_id": uuid.NewString()},
		time.Now().UTC(),
	)
	if err != nil {
		t.Fatalf("build event: %v", err)
	}
	return event
}

func TestOutboxWriteIsAtomicWithDomainTransaction(t *testing.T) {
	pool := poolFromEnv(t, "TEST_ADMIN_DATABASE_URL")
	defer pool.Close()
	ctx := context.Background()
	writer, err := outbox.NewWriter("discussion.outbox_events")
	if err != nil {
		t.Fatalf("new writer: %v", err)
	}

	// Rollback path: neither the domain row nor the outbox row may survive.
	rollbackEvent := testEvent(t)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin rollback tx: %v", err)
	}
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE etl_probe (id uuid PRIMARY KEY) ON COMMIT DROP`); err != nil {
		t.Fatalf("create temp table: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO etl_probe (id) VALUES ($1)`, rollbackEvent.AggregateID); err != nil {
		t.Fatalf("insert domain probe: %v", err)
	}
	if err := writer.Write(ctx, tx, rollbackEvent); err != nil {
		t.Fatalf("write outbox in rollback tx: %v", err)
	}
	var inTx int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM etl_probe`).Scan(&inTx); err != nil || inTx != 1 {
		t.Fatalf("domain probe in tx = %d, err = %v", inTx, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("rollback tx: %v", err)
	}
	var afterRollback int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM discussion.outbox_events WHERE event_id = $1`, rollbackEvent.EventID).Scan(&afterRollback); err != nil {
		t.Fatalf("count after rollback: %v", err)
	}
	if afterRollback != 0 {
		t.Fatalf("outbox row survived rollback: %d", afterRollback)
	}

	// Commit path: both writes must be visible together.
	commitEvent := testEvent(t)
	tx, err = pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin commit tx: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE etl_probe (id uuid PRIMARY KEY) ON COMMIT DROP`); err != nil {
		t.Fatalf("create temp table: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO etl_probe (id) VALUES ($1)`, commitEvent.AggregateID); err != nil {
		t.Fatalf("insert domain probe: %v", err)
	}
	if err := writer.Write(ctx, tx, commitEvent); err != nil {
		t.Fatalf("write outbox in commit tx: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit tx: %v", err)
	}
	var afterCommit int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM discussion.outbox_events WHERE event_id = $1`, commitEvent.EventID).Scan(&afterCommit); err != nil {
		t.Fatalf("count after commit: %v", err)
	}
	if afterCommit != 1 {
		t.Fatalf("outbox row after commit = %d, want 1", afterCommit)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM discussion.outbox_events WHERE event_id = $1`, commitEvent.EventID); err != nil {
		t.Fatalf("cleanup outbox: %v", err)
	}

	// The writer must reject invalid tables and nil transactions.
	if _, err := outbox.NewWriter("public.outbox_events"); err == nil {
		t.Fatal("writer accepted a table outside the three operational schemas")
	}
	if err := writer.Write(ctx, nil, commitEvent); err == nil {
		t.Fatal("writer accepted a nil transaction")
	}
}
