package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zerocool979/olion/pkg/outbox"
)

// Claimed is one outbox row locked by a publisher session.
type Claimed struct {
	ID       int64
	Schema   string
	Attempts int
	Event    outbox.Event
}

// Session owns the transaction that holds the locked outbox rows until the
// publish result has been recorded.
type Session interface {
	Events() []Claimed
	MarkPublished(ctx context.Context, c Claimed) error
	MarkFailed(ctx context.Context, c Claimed, attempts int, lastError string) error
	Commit() error
	Rollback() error
}

// Store claims unpublished rows. Implementations must only touch outbox tables.
type Store interface {
	Claim(ctx context.Context, limit int) (Session, error)
}

type pgxStore struct {
	pool *pgxpool.Pool
}

func NewStore(pool *pgxpool.Pool) Store { return &pgxStore{pool: pool} }

var outboxSchemas = []string{"auth", "discussion", "moderation"}

func outboxTable(schema string) (string, error) {
	for _, allowed := range outboxSchemas {
		if schema == allowed {
			return schema + ".outbox_events", nil
		}
	}
	return "", fmt.Errorf("schema outbox tidak diizinkan: %s", schema)
}

// claimQuery uses row-level locking with SKIP LOCKED so multiple publisher
// instances never process the same row. The advisory lock is transaction
// scoped and serialises work for the same aggregate across schemas.
const claimQuery = `SELECT id,
       event_id::text,
       event_type,
       schema_version,
       producer,
       aggregate_type,
       aggregate_id,
       actor_ref,
       btrim(trace_id::text),
       occurred_at,
       payload::text,
       publish_attempts
  FROM %s
 WHERE published_at IS NULL
   AND pg_advisory_xact_lock(hashtext(aggregate_id)::bigint) IS NOT NULL
 ORDER BY id
 LIMIT $1
   FOR UPDATE SKIP LOCKED`

func (s *pgxStore) Claim(ctx context.Context, limit int) (Session, error) {
	return s.claim(ctx, limit, nil)
}

// claimAllowed is used by integration tests to scope a publisher to rows it
// inserted. Filtering in SQL is essential: filtering after SELECT ... FOR
// UPDATE SKIP LOCKED would lock unrelated rows and could make concurrent
// publishers falsely observe an empty batch.
func (s *pgxStore) claimAllowed(ctx context.Context, limit int, eventIDs []string) (Session, error) {
	return s.claim(ctx, limit, eventIDs)
}

func (s *pgxStore) claim(ctx context.Context, limit int, eventIDs []string) (Session, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("pool outbox kosong")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	session := &pgxSession{tx: tx, ctx: ctx}

	for _, schema := range outboxSchemas {
		remaining := limit - len(session.events)
		if remaining <= 0 {
			break
		}
		table, err := outboxTable(schema)
		if err != nil {
			_ = session.Rollback()
			return nil, err
		}
		query := fmt.Sprintf(claimQuery, table)
		args := []any{remaining}
		if eventIDs != nil {
			query = strings.Replace(query, "WHERE published_at IS NULL",
				"WHERE published_at IS NULL AND event_id::text = ANY($2::text[])", 1)
			args = append(args, eventIDs)
		}
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			_ = session.Rollback()
			return nil, err
		}
		for rows.Next() {
			claimed, err := scanClaimed(rows, schema)
			if err != nil {
				rows.Close()
				_ = session.Rollback()
				return nil, err
			}
			session.events = append(session.events, claimed)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			_ = session.Rollback()
			return nil, err
		}
		rows.Close()
	}
	return session, nil
}

func scanClaimed(rows pgx.Rows, schema string) (Claimed, error) {
	var (
		c          Claimed
		eventID    string
		eventType  string
		version    int
		producer   string
		aggType    string
		aggID      string
		actorRef   *string
		traceID    *string
		occurredAt time.Time
		payload    string
		attempts   int
	)
	if err := rows.Scan(&c.ID, &eventID, &eventType, &version, &producer, &aggType, &aggID,
		&actorRef, &traceID, &occurredAt, &payload, &attempts); err != nil {
		return Claimed{}, err
	}
	c.Schema = schema
	c.Attempts = attempts
	c.Event = outbox.Event{
		EventID:       eventID,
		EventType:     eventType,
		SchemaVersion: version,
		OccurredAt:    occurredAt.UTC().Format("2006-01-02T15:04:05.000Z"),
		Producer:      producer,
		AggregateType: aggType,
		AggregateID:   aggID,
		ActorRef:      actorRef,
		TraceID:       traceID,
		Payload:       []byte(payload),
	}
	return c, nil
}

type pgxSession struct {
	ctx    context.Context
	tx     pgx.Tx
	events []Claimed
}

func (s *pgxSession) Events() []Claimed { return s.events }

func (s *pgxSession) MarkPublished(ctx context.Context, c Claimed) error {
	table, err := outboxTable(c.Schema)
	if err != nil {
		return err
	}
	_, err = s.tx.Exec(ctx, fmt.Sprintf(`UPDATE %s
	   SET published_at = now(), last_error = NULL
	 WHERE id = $1`, table), c.ID)
	return err
}

func (s *pgxSession) MarkFailed(ctx context.Context, c Claimed, attempts int, lastError string) error {
	table, err := outboxTable(c.Schema)
	if err != nil {
		return err
	}
	_, err = s.tx.Exec(ctx, fmt.Sprintf(`UPDATE %s
	   SET publish_attempts = $2, last_error = $3
	 WHERE id = $1`, table), c.ID, attempts, truncateError(lastError))
	return err
}

func (s *pgxSession) Commit() error   { return s.tx.Commit(s.ctx) }
func (s *pgxSession) Rollback() error { return s.tx.Rollback(s.ctx) }

func truncateError(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 2000 {
		return s[:2000]
	}
	return s
}
