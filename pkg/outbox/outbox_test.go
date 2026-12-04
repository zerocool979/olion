package outbox

import (
	"strings"
	"testing"
	"time"
)

func validEvent(t *testing.T) Event {
	t.Helper()
	event, err := Build(
		"discussion.created",
		ProducerDiscussion,
		"discussion",
		"0192f1a4-2222-7000-8000-000000000001",
		"act_"+strings.Repeat("a", 26),
		strings.Repeat("f", 32),
		map[string]any{"discussion_id": "0192f1a4-2222-7000-8000-000000000002"},
		time.Now().UTC(),
	)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return event
}

func TestBuildRejectsPrivatePayloadFields(t *testing.T) {
	forbidden := []map[string]any{
		{"email": "a@example.com"},
		{"nested": map[string]any{"token": "secret"}},
		{"items": []any{map[string]any{"password": "secret"}}},
	}
	for _, payload := range forbidden {
		_, err := Build("discussion.created", ProducerDiscussion, "discussion",
			"0192f1a4-2222-7000-8000-000000000001", "act_"+strings.Repeat("a", 26),
			strings.Repeat("f", 32), payload, time.Now().UTC())
		if err == nil {
			t.Fatalf("Build accepted forbidden payload %v", payload)
		}
		if !strings.Contains(err.Error(), "field privat") {
			t.Fatalf("unexpected error: %v", err)
		}
	}
}

func TestValidateRejectsProducerMismatch(t *testing.T) {
	event := validEvent(t)
	event.Producer = ProducerAuth
	if err := event.Validate(); err == nil || !strings.Contains(err.Error(), "tidak berhak") {
		t.Fatalf("Validate error = %v", err)
	}
}

func TestValidateRejectsBadActorRefAndTrace(t *testing.T) {
	event := validEvent(t)
	event.ActorRef = ptr("not-an-actor")
	if err := event.Validate(); err == nil {
		t.Fatal("invalid actor_ref accepted")
	}
	event = validEvent(t)
	event.TraceID = ptr("xyz")
	if err := event.Validate(); err == nil {
		t.Fatal("invalid trace_id accepted")
	}
}

func TestValidateRejectsBadAggregate(t *testing.T) {
	event := validEvent(t)
	event.AggregateType = "not_an_aggregate"
	if err := event.Validate(); err == nil || !strings.Contains(err.Error(), "aggregate_type tidak valid") {
		t.Fatalf("Validate error = %v", err)
	}
}

func TestNewWriterOnlyAllowsOperationalOutboxTables(t *testing.T) {
	for _, table := range []string{"auth.outbox_events", "discussion.outbox_events", "moderation.outbox_events"} {
		if _, err := NewWriter(table); err != nil {
			t.Fatalf("NewWriter(%q): %v", table, err)
		}
	}
	for _, table := range []string{"public.outbox_events", "auth.users", "", "discussion.outbox_events;DROP TABLE auth.users"} {
		if _, err := NewWriter(table); err == nil {
			t.Fatalf("NewWriter accepted %q", table)
		}
	}
}

func ptr(s string) *string { return &s }
