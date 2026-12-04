//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zerocool979/olion/pkg/db"
	"github.com/zerocool979/olion/pkg/outbox"
)

const (
	outboxAdminDSNFallback = "postgres://postgres:postgres@olion-postgres:5432/olion_ops?sslmode=disable"
	outboxPubDSNFallback   = "postgres://outbox_pub:outboxpass@olion-postgres:5432/olion_ops?sslmode=disable"
	outboxTestTopic        = "olion.domain.events.v1"
)

// outboxIntegrationDSN prefers an explicit test DSN but falls back to the
// documented local container DSNs.
func outboxIntegrationDSN(t *testing.T, env, fallback string) string {
	t.Helper()
	if value := os.Getenv(env); value != "" {
		return value
	}
	return fallback
}

func outboxAdminDSN(t *testing.T) string {
	return outboxIntegrationDSN(t, "TEST_ADMIN_DATABASE_URL", outboxAdminDSNFallback)
}

func outboxPublisherDSN(t *testing.T) string {
	return outboxIntegrationDSN(t, "TEST_OUTBOX_DATABASE_URL", outboxPubDSNFallback)
}

type outboxHarness struct {
	admin *pgxpool.Pool
	pub   *pgxpool.Pool
	store Store

	mu       sync.Mutex
	eventIDs []string
}

func newOutboxHarness(t *testing.T) *outboxHarness {
	t.Helper()
	ctx := context.Background()
	admin, err := db.Open(ctx, db.Options{DSN: outboxAdminDSN(t), MaxConns: 5, AppName: "outbox-integration-admin"})
	if err != nil {
		t.Fatalf("open admin pool: %v", err)
	}
	pub, err := db.Open(ctx, db.Options{DSN: outboxPublisherDSN(t), MaxConns: 5, AppName: "outbox-integration-pub"})
	if err != nil {
		admin.Close()
		t.Fatalf("open outbox_pub pool: %v", err)
	}
	h := &outboxHarness{admin: admin, pub: pub, store: NewStore(pub)}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		h.mu.Lock()
		ids := append([]string(nil), h.eventIDs...)
		h.mu.Unlock()
		for _, table := range outboxTables {
			if len(ids) == 0 {
				break
			}
			_, _ = admin.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE event_id::text = ANY($1::text[])`, table), ids)
		}
		pub.Close()
		admin.Close()
	})
	return h
}

var outboxTables = map[string]string{
	"auth":       "auth.outbox_events",
	"discussion": "discussion.outbox_events",
	"moderation": "moderation.outbox_events",
}

// insertEvent writes a valid envelope directly as the admin role. publishAttempts
// lets failure tests start from a non-zero counter.
func (h *outboxHarness) insertEvent(t *testing.T, schema string, event outbox.Event, publishAttempts int) {
	t.Helper()
	table, ok := outboxTables[schema]
	if !ok {
		t.Fatalf("unknown schema %q", schema)
	}
	if err := event.Validate(); err != nil {
		t.Fatalf("invalid test event: %v", err)
	}
	_, err := h.admin.Exec(context.Background(), fmt.Sprintf(`INSERT INTO %s
		(event_id, event_type, schema_version, producer, aggregate_type, aggregate_id,
		 actor_ref, trace_id, occurred_at, payload, publish_attempts)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, table),
		event.EventID, event.EventType, event.SchemaVersion, event.Producer, event.AggregateType,
		event.AggregateID, event.ActorRef, event.TraceID, event.OccurredAt, event.Payload, publishAttempts)
	if err != nil {
		t.Fatalf("insert %s outbox event: %v", schema, err)
	}
	h.mu.Lock()
	h.eventIDs = append(h.eventIDs, event.EventID)
	h.mu.Unlock()
}

type outboxRowState struct {
	published bool
	attempts  int
	lastError *string
	eventType string
}

func (h *outboxHarness) rowStates(t *testing.T, schema string, eventIDs []string) map[string]outboxRowState {
	t.Helper()
	table, ok := outboxTables[schema]
	if !ok {
		t.Fatalf("unknown schema %q", schema)
	}
	rows, err := h.admin.Query(context.Background(), fmt.Sprintf(`SELECT event_id::text, published_at IS NOT NULL,
		publish_attempts, last_error, event_type FROM %s WHERE event_id::text = ANY($1::text[])`, table), eventIDs)
	if err != nil {
		t.Fatalf("query %s outbox rows: %v", schema, err)
	}
	defer rows.Close()
	out := make(map[string]outboxRowState)
	for rows.Next() {
		var id, eventType string
		var state outboxRowState
		if err := rows.Scan(&id, &state.published, &state.attempts, &state.lastError, &eventType); err != nil {
			t.Fatalf("scan outbox row: %v", err)
		}
		state.eventType = eventType
		out[id] = state
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate outbox rows: %v", err)
	}
	return out
}

// scopedStore wraps the real pgxStore but only exposes our own inserted rows to
// the Publisher. Unrelated unpublished rows stay locked only for the duration
// of the claim transaction and are left untouched.
type scopedStore struct {
	inner   Store
	allowed map[string]struct{}
}

func (s scopedStore) Claim(ctx context.Context, limit int) (Session, error) {
	if postgres, ok := s.inner.(*pgxStore); ok {
		ids := make([]string, 0, len(s.allowed))
		for id := range s.allowed {
			ids = append(ids, id)
		}
		return postgres.claimAllowed(ctx, limit, ids)
	}

	inner, err := s.inner.Claim(ctx, limit)
	if err != nil {
		return nil, err
	}
	events := make([]Claimed, 0, len(s.allowed))
	for _, claimed := range inner.Events() {
		if _, ok := s.allowed[claimed.Event.EventID]; ok {
			events = append(events, claimed)
		}
	}
	return &scopedSession{inner: inner, events: events}, nil
}

type scopedSession struct {
	inner  Session
	events []Claimed
}

func (s *scopedSession) Events() []Claimed { return s.events }
func (s *scopedSession) MarkPublished(ctx context.Context, c Claimed) error {
	return s.inner.MarkPublished(ctx, c)
}
func (s *scopedSession) MarkFailed(ctx context.Context, c Claimed, attempts int, lastError string) error {
	return s.inner.MarkFailed(ctx, c, attempts, lastError)
}
func (s *scopedSession) Commit() error   { return s.inner.Commit() }
func (s *scopedSession) Rollback() error { return s.inner.Rollback() }

type integrationProduced struct {
	topic  string
	key    string
	event  outbox.Event
	header map[string]string
}

type integrationProducer struct {
	mu      sync.Mutex
	calls   []integrationProduced
	errByID map[string]error
}

func (p *integrationProducer) Produce(_ context.Context, topic, key string, event outbox.Event) error {
	headers := map[string]string{}
	for _, h := range kafkaHeaders(event) {
		headers[h.Key] = string(h.Value)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, integrationProduced{topic: topic, key: key, event: event, header: headers})
	if err, ok := p.errByID[event.EventID]; ok {
		return err
	}
	return nil
}

func (p *integrationProducer) Close() {}

func (p *integrationProducer) snapshot() []integrationProduced {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]integrationProduced(nil), p.calls...)
}

func newTestEvent(t *testing.T, schema, eventType, producer, aggregateType string) outbox.Event {
	t.Helper()
	event, err := outbox.Build(eventType, producer, aggregateType, uuid.NewString(),
		"act_"+strings.Repeat("p", 26), strings.Repeat("a", 32),
		map[string]any{"marker": "integration-" + uuid.NewString()}, time.Now().UTC())
	if err != nil {
		t.Fatalf("build %s event: %v", schema, err)
	}
	return event
}

func newTestPublisher(cfg Config, store Store, producer Producer) *Publisher {
	return NewPublisher(cfg, store, producer, nil)
}

func jsonEqual(a, b []byte) bool {
	var left, right bytes.Buffer
	if err := json.Compact(&left, a); err != nil {
		return false
	}
	if err := json.Compact(&right, b); err != nil {
		return false
	}
	return left.String() == right.String()
}

func TestOutboxIntegrationClaimPublishAllSchemas(t *testing.T) {
	h := newOutboxHarness(t)
	specs := []struct {
		schema        string
		eventType     string
		producer      string
		aggregateType string
	}{
		{"auth", "user.registered", outbox.ProducerAuth, "user"},
		{"discussion", "discussion.created", outbox.ProducerDiscussion, "discussion"},
		{"moderation", "report.submitted", outbox.ProducerModeration, "report"},
	}
	events := make([]outbox.Event, 0, len(specs))
	allowed := make(map[string]struct{}, len(specs))
	for _, spec := range specs {
		event := newTestEvent(t, spec.schema, spec.eventType, spec.producer, spec.aggregateType)
		h.insertEvent(t, spec.schema, event, 0)
		events = append(events, event)
		allowed[event.EventID] = struct{}{}
	}

	producer := &integrationProducer{}
	cfg := Config{BatchSize: 100000, KafkaTopic: outboxTestTopic}
	publisher := newTestPublisher(cfg, scopedStore{inner: h.store, allowed: allowed}, producer)

	published, err := publisher.PublishOnce(context.Background())
	if err != nil {
		t.Fatalf("publish once: %v", err)
	}
	if published != len(events) {
		t.Fatalf("published = %d, want %d", published, len(events))
	}

	calls := producer.snapshot()
	if len(calls) != len(events) {
		t.Fatalf("produce calls = %d, want %d", len(calls), len(events))
	}
	byID := make(map[string]integrationProduced, len(calls))
	for _, call := range calls {
		byID[call.event.EventID] = call
	}
	traceID := strings.Repeat("a", 32)
	for _, event := range events {
		call, ok := byID[event.EventID]
		if !ok {
			t.Errorf("event %s was not produced", event.EventID)
			continue
		}
		if call.topic != outboxTestTopic {
			t.Errorf("topic = %q, want %q", call.topic, outboxTestTopic)
		}
		if call.key != event.AggregateID {
			t.Errorf("key = %q, want %q", call.key, event.AggregateID)
		}
		if call.event.EventType != event.EventType || call.event.Producer != event.Producer {
			t.Errorf("event = %+v, want type/producer %s/%s", call.event, event.EventType, event.Producer)
		}
		if !jsonEqual(call.event.Payload, event.Payload) {
			t.Errorf("payload = %s, want %s", call.event.Payload, event.Payload)
		}
		wantHeaders := map[string]string{
			"content-type":   "application/json",
			"event_type":     event.EventType,
			"schema_version": "1",
			"trace_id":       traceID,
			"event_id":       event.EventID,
		}
		for key, want := range wantHeaders {
			if call.header[key] != want {
				t.Errorf("header %s = %q, want %q", key, call.header[key], want)
			}
		}
	}

	for _, spec := range specs {
		ids := make([]string, 0, len(events))
		for _, event := range events {
			ids = append(ids, event.EventID)
		}
		for id, state := range h.rowStates(t, spec.schema, ids) {
			if !state.published {
				t.Errorf("%s event %s: published_at not set", spec.schema, id)
			}
			if state.attempts != 0 {
				t.Errorf("%s event %s: publish_attempts = %d, want 0", spec.schema, id, state.attempts)
			}
			if state.lastError != nil {
				t.Errorf("%s event %s: last_error = %q, want NULL", spec.schema, id, *state.lastError)
			}
		}
	}
}

func TestOutboxIntegrationProducerFailureAndRetry(t *testing.T) {
	h := newOutboxHarness(t)
	failedEvent := newTestEvent(t, "moderation", "moderation.action_recorded", outbox.ProducerModeration, "moderation_action")
	successEvent := newTestEvent(t, "moderation", "report.submitted", outbox.ProducerModeration, "report")
	h.insertEvent(t, "moderation", failedEvent, 2)
	h.insertEvent(t, "moderation", successEvent, 0)
	allowed := map[string]struct{}{failedEvent.EventID: {}, successEvent.EventID: {}}

	boom := errors.New("fake kafka unavailable")
	producer := &integrationProducer{errByID: map[string]error{failedEvent.EventID: boom}}
	cfg := Config{BatchSize: 100000, KafkaTopic: outboxTestTopic}
	publisher := newTestPublisher(cfg, scopedStore{inner: h.store, allowed: allowed}, producer)

	published, err := publisher.PublishOnce(context.Background())
	if err != nil {
		t.Fatalf("publish once: %v", err)
	}
	if published != 1 {
		t.Fatalf("published = %d, want 1", published)
	}
	states := h.rowStates(t, "moderation", []string{failedEvent.EventID, successEvent.EventID})
	failed := states[failedEvent.EventID]
	if failed.published {
		t.Fatalf("failed event was marked published")
	}
	if failed.attempts != 3 {
		t.Fatalf("publish_attempts = %d, want 3", failed.attempts)
	}
	if failed.lastError == nil || !strings.Contains(*failed.lastError, boom.Error()) {
		t.Fatalf("last_error = %v, want %q", failed.lastError, boom)
	}
	if state := states[successEvent.EventID]; !state.published || state.attempts != 0 || state.lastError != nil {
		t.Fatalf("successful event state = %+v", state)
	}

	// A successful retry clears last_error but keeps the attempt counter.
	producer = &integrationProducer{}
	publisher = newTestPublisher(cfg, scopedStore{inner: h.store, allowed: allowed}, producer)
	published, err = publisher.PublishOnce(context.Background())
	if err != nil {
		t.Fatalf("retry publish: %v", err)
	}
	if published != 1 {
		t.Fatalf("retry published = %d, want 1", published)
	}
	states = h.rowStates(t, "moderation", []string{failedEvent.EventID, successEvent.EventID})
	failed = states[failedEvent.EventID]
	if !failed.published || failed.attempts != 3 || failed.lastError != nil {
		t.Fatalf("retried event state = %+v", failed)
	}
	if calls := producer.snapshot(); len(calls) != 1 || calls[0].event.EventID != failedEvent.EventID {
		t.Fatalf("retry produced calls = %+v", calls)
	}
}

func TestOutboxIntegrationPublisherRoleCannotReadDomainTables(t *testing.T) {
	h := newOutboxHarness(t)
	ctx := context.Background()

	for _, query := range []string{
		`SELECT count(*) FROM auth.users`,
		`SELECT count(*) FROM discussion.discussions`,
		`SELECT count(*) FROM moderation.reports`,
	} {
		_, err := h.pub.Exec(ctx, query)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Errorf("outbox_pub query %q error = %v, want permission denied (42501)", query, err)
		}
	}

	// The publisher role can still read outbox rows (its operational need).
	var count int
	if err := h.pub.QueryRow(ctx, `SELECT count(*) FROM moderation.outbox_events`).Scan(&count); err != nil {
		t.Fatalf("outbox_pub cannot read outbox: %v", err)
	}
}
