// Package outbox implements the transactional outbox write path. Domain
// services call Writer.Write with the same pgx transaction that contains the
// domain change; no service publishes directly to Kafka.
package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Event is the frozen envelope from section 8.1 of the Phase 0 contract.
type Event struct {
	EventID       string          `json:"event_id"`
	EventType     string          `json:"event_type"`
	SchemaVersion int             `json:"schema_version"`
	OccurredAt    string          `json:"occurred_at"`
	Producer      string          `json:"producer"`
	AggregateType string          `json:"aggregate_type"`
	AggregateID   string          `json:"aggregate_id"`
	ActorRef      *string         `json:"actor_ref"`
	TraceID       *string         `json:"trace_id"`
	Payload       json.RawMessage `json:"payload"`
}

// Producers are frozen by the contract.
const (
	ProducerAuth       = "auth-service"
	ProducerDiscussion = "discussion-service"
	ProducerModeration = "moderation-service"
)

// Event types are frozen by the contract.
var eventTypes = map[string]string{
	"user.registered":            ProducerAuth,
	"user.login_succeeded":       ProducerAuth,
	"pseudonym.changed":          ProducerAuth,
	"discussion.created":         ProducerDiscussion,
	"discussion.updated":         ProducerDiscussion,
	"discussion.deleted":         ProducerDiscussion,
	"comment.created":            ProducerDiscussion,
	"comment.updated":            ProducerDiscussion,
	"comment.deleted":            ProducerDiscussion,
	"vote.cast":                  ProducerDiscussion,
	"report.submitted":           ProducerModeration,
	"moderation.action_recorded": ProducerModeration,
}

var aggregateTypes = map[string]bool{
	"user": true, "pseudonym": true, "discussion": true, "comment": true,
	"vote": true, "report": true, "moderation_action": true,
}

// Forbidden payload keys from section 8.4. They are rejected recursively so
// private data cannot leak into Kafka or analytics by accident.
var forbiddenKeys = map[string]bool{
	"password": true, "token": true, "email": true, "ip": true, "user_id": true,
	"title": true, "content": true, "note": true, "detail": true, "bio": true,
}

var (
	actorRefRe = regexp.MustCompile(`^act_[a-z2-7]{26}$`)
	traceIDRe  = regexp.MustCompile(`^[0-9a-f]{32}$`)
	uuidRe     = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
)

// Validate checks an event against the frozen envelope rules.
func (e *Event) Validate() error {
	if e.EventID == "" {
		return errors.New("event_id wajib ada")
	}
	if !uuidRe.MatchString(strings.ToLower(e.EventID)) {
		return errors.New("event_id harus UUID v7/v1-v8")
	}
	producer, ok := eventTypes[e.EventType]
	if !ok {
		return fmt.Errorf("event_type tidak dikenal: %s", e.EventType)
	}
	if e.Producer != producer {
		return fmt.Errorf("producer %s tidak berhak atas event %s", e.Producer, e.EventType)
	}
	if e.SchemaVersion < 1 {
		return errors.New("schema_version minimal 1")
	}
	if !aggregateTypes[e.AggregateType] {
		return fmt.Errorf("aggregate_type tidak valid: %s", e.AggregateType)
	}
	if e.AggregateID == "" || len(e.AggregateID) > 64 {
		return errors.New("aggregate_id tidak valid")
	}
	if _, err := time.Parse("2006-01-02T15:04:05.000Z", e.OccurredAt); err != nil {
		return errors.New("occurred_at harus UTC ISO 8601 dengan milidetik dan Z")
	}
	if e.ActorRef != nil && !actorRefRe.MatchString(*e.ActorRef) {
		return errors.New("actor_ref tidak valid")
	}
	if e.TraceID != nil && !traceIDRe.MatchString(*e.TraceID) {
		return errors.New("trace_id tidak valid")
	}
	var payload map[string]any
	if err := json.Unmarshal(e.Payload, &payload); err != nil {
		return fmt.Errorf("payload harus object JSON: %w", err)
	}
	if payload == nil {
		return errors.New("payload harus object JSON")
	}
	if err := checkPrivateFields(payload); err != nil {
		return err
	}
	return nil
}

func checkPrivateFields(v any) error {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if forbiddenKeys[strings.ToLower(k)] {
				return fmt.Errorf("payload memuat field privat: %s", k)
			}
			if err := checkPrivateFields(val); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range x {
			if err := checkPrivateFields(item); err != nil {
				return err
			}
		}
	}
	return nil
}

// Writer writes envelopes into a schema-qualified outbox table.
type Writer struct {
	table string
}

// NewWriter accepts only one of the three operational outbox tables.
func NewWriter(table string) (*Writer, error) {
	switch table {
	case "auth.outbox_events", "discussion.outbox_events", "moderation.outbox_events":
		return &Writer{table: table}, nil
	default:
		return nil, fmt.Errorf("tabel outbox tidak diizinkan: %s", table)
	}
}

// Table returns the qualified table name.
func (w *Writer) Table() string { return w.table }

// Write inserts the event inside the caller's transaction.
func (w *Writer) Write(ctx context.Context, tx pgx.Tx, e Event) error {
	if tx == nil {
		return errors.New("outbox write membutuhkan transaksi")
	}
	if e.SchemaVersion == 0 {
		e.SchemaVersion = 1
	}
	if e.EventID == "" {
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		e.EventID = id.String()
	}
	if err := e.Validate(); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, fmt.Sprintf(`INSERT INTO %s
		(event_id, event_type, schema_version, producer, aggregate_type, aggregate_id,
		 actor_ref, trace_id, occurred_at, payload)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, w.table),
		e.EventID, e.EventType, e.SchemaVersion, e.Producer, e.AggregateType, e.AggregateID,
		e.ActorRef, e.TraceID, e.OccurredAt, e.Payload,
	)
	return err
}

// Build creates a validated envelope. payload must be a struct or map that
// marshals to a JSON object.
func Build(eventType, producer, aggregateType, aggregateID, actorRef, traceID string, payload any, occurredAt time.Time) (Event, error) {
	if occurredAt.IsZero() {
		occurredAt = time.Now().UTC()
	}
	eventID, err := uuid.NewV7()
	if err != nil {
		return Event{}, err
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return Event{}, err
	}
	e := Event{
		EventID:       eventID.String(),
		EventType:     eventType,
		SchemaVersion: 1,
		OccurredAt:    occurredAt.UTC().Format("2006-01-02T15:04:05.000Z"),
		Producer:      producer,
		AggregateType: aggregateType,
		AggregateID:   aggregateID,
		Payload:       b,
	}
	if actorRef != "" {
		e.ActorRef = &actorRef
	}
	if traceID != "" {
		e.TraceID = &traceID
	}
	if err := e.Validate(); err != nil {
		return Event{}, err
	}
	return e, nil
}

// WithTx runs fn in a serializable-safe transaction and rolls back on error.
func WithTx(ctx context.Context, pool *pgxpool.Pool, fn func(pgx.Tx) error) error {
	if pool == nil {
		return errors.New("pool nil")
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
