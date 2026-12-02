package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/zerocool979/olion/pkg/outbox"
)

type fakeFailure struct {
	attempts  int
	lastError string
}

type fakeSession struct {
	events         []Claimed
	published      []string
	failures       map[string]fakeFailure
	committed      bool
	rolledBack     bool
	markPublishErr error
	markFailedErr  error
}

func (s *fakeSession) Events() []Claimed { return s.events }

func (s *fakeSession) MarkPublished(_ context.Context, c Claimed) error {
	if s.markPublishErr != nil {
		return s.markPublishErr
	}
	s.published = append(s.published, c.Event.EventID)
	return nil
}

func (s *fakeSession) MarkFailed(_ context.Context, c Claimed, attempts int, lastError string) error {
	if s.markFailedErr != nil {
		return s.markFailedErr
	}
	if s.failures == nil {
		s.failures = make(map[string]fakeFailure)
	}
	s.failures[c.Event.EventID] = fakeFailure{attempts: attempts, lastError: lastError}
	return nil
}

func (s *fakeSession) Commit() error {
	s.committed = true
	return nil
}

func (s *fakeSession) Rollback() error {
	s.rolledBack = true
	return nil
}

type fakeStore struct {
	session *fakeSession
	err     error
	limit   int
}

func (s *fakeStore) Claim(_ context.Context, limit int) (Session, error) {
	s.limit = limit
	if s.err != nil {
		return nil, s.err
	}
	return s.session, nil
}

type produceCall struct {
	topic string
	key   string
	event outbox.Event
}

type fakeProducer struct {
	calls      []produceCall
	errByID    map[string]error
	defaultErr error
}

func (p *fakeProducer) Produce(_ context.Context, topic, key string, event outbox.Event) error {
	p.calls = append(p.calls, produceCall{topic: topic, key: key, event: event})
	if err, ok := p.errByID[event.EventID]; ok {
		return err
	}
	return p.defaultErr
}

func (p *fakeProducer) Close() {}

func validEvent(t *testing.T) outbox.Event {
	t.Helper()
	event, err := outbox.Build(
		"discussion.created",
		outbox.ProducerDiscussion,
		"discussion",
		uuid.NewString(),
		"",
		strings.Repeat("f", 32),
		map[string]any{"discussion_id": uuid.NewString()},
		time.Now().UTC(),
	)
	if err != nil {
		t.Fatalf("build event: %v", err)
	}
	return event
}

func claimed(event outbox.Event, attempts int) Claimed {
	return Claimed{ID: 1, Schema: "discussion", Attempts: attempts, Event: event}
}

func testConfig() Config {
	return Config{BatchSize: 10, KafkaTopic: "olion.domain.events.v1"}
}

func TestPublishOnceMarksPublished(t *testing.T) {
	one, two := validEvent(t), validEvent(t)
	session := &fakeSession{events: []Claimed{claimed(one, 0), claimed(two, 3)}}
	store := &fakeStore{session: session}
	producer := &fakeProducer{}
	publisher := NewPublisher(testConfig(), store, producer, nil)

	count, err := publisher.PublishOnce(context.Background())
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if count != 2 {
		t.Fatalf("published = %d, want 2", count)
	}
	if len(producer.calls) != 2 {
		t.Fatalf("produce calls = %d, want 2", len(producer.calls))
	}
	wantKeys := []string{one.AggregateID, two.AggregateID}
	for i, call := range producer.calls {
		if call.topic != "olion.domain.events.v1" {
			t.Fatalf("topic = %q", call.topic)
		}
		if call.key != wantKeys[i] {
			t.Fatalf("key = %q, want aggregate_id %q", call.key, wantKeys[i])
		}
	}
	if len(session.published) != 2 || session.failures != nil {
		t.Fatalf("published=%v failures=%v", session.published, session.failures)
	}
	if !session.committed || session.rolledBack {
		t.Fatalf("committed=%v rolled=%v", session.committed, session.rolledBack)
	}
	if store.limit != 10 {
		t.Fatalf("claim limit = %d", store.limit)
	}
}

func TestPublishOnceRecordsFailure(t *testing.T) {
	good, bad := validEvent(t), validEvent(t)
	boom := errors.New("kafka unavailable")
	session := &fakeSession{events: []Claimed{claimed(good, 0), claimed(bad, 4)}}
	producer := &fakeProducer{errByID: map[string]error{bad.EventID: boom}}
	publisher := NewPublisher(testConfig(), &fakeStore{session: session}, producer, nil)

	count, err := publisher.PublishOnce(context.Background())
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if count != 1 {
		t.Fatalf("published = %d, want 1", count)
	}
	if len(session.published) != 1 || session.published[0] != good.EventID {
		t.Fatalf("published = %v", session.published)
	}
	failure, ok := session.failures[bad.EventID]
	if !ok {
		t.Fatal("failed event was not recorded")
	}
	if failure.attempts != 5 {
		t.Fatalf("attempts = %d, want 5", failure.attempts)
	}
	if !strings.Contains(failure.lastError, "kafka unavailable") {
		t.Fatalf("last_error = %q", failure.lastError)
	}
	if !session.committed || session.rolledBack {
		t.Fatalf("committed=%v rolled=%v", session.committed, session.rolledBack)
	}
}

func TestPublishOnceRejectsInvalidEventWithoutProducing(t *testing.T) {
	bad := validEvent(t)
	bad.EventID = ""
	session := &fakeSession{events: []Claimed{claimed(bad, 1)}}
	producer := &fakeProducer{}
	publisher := NewPublisher(testConfig(), &fakeStore{session: session}, producer, nil)

	count, err := publisher.PublishOnce(context.Background())
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if count != 0 {
		t.Fatalf("published = %d, want 0", count)
	}
	if len(producer.calls) != 0 {
		t.Fatalf("invalid event was produced: %d calls", len(producer.calls))
	}
	if len(session.failures) != 1 {
		t.Fatalf("failures = %v", session.failures)
	}
}

func TestPublishOnceRollsBackOnMarkError(t *testing.T) {
	event := validEvent(t)
	session := &fakeSession{events: []Claimed{claimed(event, 0)}, markPublishErr: errors.New("db down")}
	publisher := NewPublisher(testConfig(), &fakeStore{session: session}, &fakeProducer{}, nil)

	_, err := publisher.PublishOnce(context.Background())
	if err == nil {
		t.Fatal("expected mark error")
	}
	if !session.rolledBack {
		t.Fatal("session was not rolled back")
	}
}

func TestPublishOnceClaimError(t *testing.T) {
	publisher := NewPublisher(testConfig(), &fakeStore{err: errors.New("claim failed")}, &fakeProducer{}, nil)
	_, err := publisher.PublishOnce(context.Background())
	if err == nil || !strings.Contains(err.Error(), "claim failed") {
		t.Fatalf("error = %v", err)
	}
}

func TestKafkaHeaders(t *testing.T) {
	traceID := strings.Repeat("a", 32)
	event := validEvent(t)
	event.TraceID = &traceID
	headers := map[string]string{}
	for _, h := range kafkaHeaders(event) {
		headers[h.Key] = string(h.Value)
	}
	want := map[string]string{
		"content-type":   "application/json",
		"event_type":     event.EventType,
		"schema_version": "1",
		"trace_id":       traceID,
		"event_id":       event.EventID,
	}
	for k, v := range want {
		if headers[k] != v {
			t.Fatalf("header %s = %q, want %q", k, headers[k], v)
		}
	}
}

func TestKafkaHeadersEmptyTrace(t *testing.T) {
	event := validEvent(t)
	event.TraceID = nil
	headers := map[string]string{}
	for _, h := range kafkaHeaders(event) {
		headers[h.Key] = string(h.Value)
	}
	if _, ok := headers["trace_id"]; !ok {
		t.Fatal("trace_id header missing")
	}
	if headers["trace_id"] != "" {
		t.Fatalf("trace_id = %q, want empty", headers["trace_id"])
	}
}

func TestBackoff(t *testing.T) {
	base, max := 200*time.Millisecond, 30*time.Second
	cases := []struct {
		failures int
		want     time.Duration
	}{
		{0, base}, {1, base}, {2, 400 * time.Millisecond}, {3, 800 * time.Millisecond},
		{20, max},
	}
	for _, tc := range cases {
		if got := backoff(base, max, tc.failures); got != tc.want {
			t.Fatalf("backoff(%d) = %s, want %s", tc.failures, got, tc.want)
		}
	}
}

func TestProducerInterfaceUsesKgoRecordHeaders(t *testing.T) {
	// Compile-time check that the Kafka implementation satisfies the worker
	// interface without requiring a live broker.
	var _ Producer = (*kafkaProducer)(nil)
	var _ []kgo.RecordHeader = kafkaHeaders(validEvent(t))
}
