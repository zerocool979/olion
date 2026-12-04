//go:build integration

package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zerocool979/olion/pkg/outbox"
)

// faultSession wraps a real claim session and runs a hook immediately before
// the publisher writes the published marker. The hook is used to terminate the
// underlying database connection, simulating a mid-transaction network/DB
// interruption.
type faultSession struct {
	inner     Session
	onPublish func() error
}

func (s *faultSession) Events() []Claimed { return s.inner.Events() }

func (s *faultSession) MarkPublished(ctx context.Context, c Claimed) error {
	if s.onPublish != nil {
		if err := s.onPublish(); err != nil {
			return err
		}
	}
	return s.inner.MarkPublished(ctx, c)
}

func (s *faultSession) MarkFailed(ctx context.Context, c Claimed, attempts int, lastError string) error {
	return s.inner.MarkFailed(ctx, c, attempts, lastError)
}

func (s *faultSession) Commit() error   { return s.inner.Commit() }
func (s *faultSession) Rollback() error { return s.inner.Rollback() }

type faultStore struct {
	inner Store
	hooks []func() error
}

func (s *faultStore) Claim(ctx context.Context, limit int) (Session, error) {
	inner, err := s.inner.Claim(ctx, limit)
	if err != nil {
		return nil, err
	}
	var hook func() error
	if len(s.hooks) > 0 {
		hook = s.hooks[0]
		s.hooks = s.hooks[1:]
	}
	return &faultSession{inner: inner, onPublish: hook}, nil
}

// TestOutboxIntegrationDBUnavailable exercises the database-unavailable row of
// the fault matrix: Claim must fail fast with a wrapped error, return zero
// published, and never panic.
func TestOutboxIntegrationDBUnavailable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, "postgres://outbox_pub:unused@127.0.0.1:1/olion_ops?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatalf("create unavailable pool: %v", err)
	}
	defer pool.Close()

	producer := &integrationProducer{}
	publisher := newTestPublisher(Config{BatchSize: 10, KafkaTopic: outboxTestTopic}, NewStore(pool), producer)

	published, err := publisher.PublishOnce(ctx)
	if err == nil {
		t.Fatal("PublishOnce succeeded against an unavailable database")
	}
	if !strings.Contains(err.Error(), "claim outbox") {
		t.Fatalf("error = %q, want it to wrap 'claim outbox'", err.Error())
	}
	if published != 0 {
		t.Fatalf("published = %d, want 0", published)
	}
	if calls := producer.snapshot(); len(calls) != 0 {
		t.Fatalf("producer calls = %d, want 0", len(calls))
	}
}

// TestOutboxIntegrationConnectionInterruptedThenRecovered kills the publisher's
// database backend between Claim and MarkPublished. The transaction must roll
// back (row stays unpublished), PublishOnce must return an error, and the next
// attempt after the pool recovers must publish exactly once.
func TestOutboxIntegrationConnectionInterruptedThenRecovered(t *testing.T) {
	h := newOutboxHarness(t)
	event := newTestEvent(t, "moderation", "report.submitted", outbox.ProducerModeration, "report")
	h.insertEvent(t, "moderation", event, 0)
	allowed := map[string]struct{}{event.EventID: {}}

	var terminated atomic.Bool
	store := &faultStore{
		inner: scopedStore{inner: h.store, allowed: allowed},
		hooks: []func() error{func() error {
			hookCtx, hookCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer hookCancel()
			var killed int
			err := h.admin.QueryRow(hookCtx, `
				SELECT count(pg_terminate_backend(pid))
				  FROM pg_stat_activity
				 WHERE application_name = 'outbox-integration-pub'
				   AND pid <> pg_backend_pid()`).Scan(&killed)
			if err != nil {
				return err
			}
			if killed == 0 {
				return fmt.Errorf("no publisher backend found to terminate")
			}
			// pg_terminate_backend only sends the signal. Wait until the
			// backend is really gone so the following MarkPublished cannot
			// race the shutdown and commit successfully.
			for {
				var remaining int
				if err := h.admin.QueryRow(hookCtx, `
					SELECT count(*)
					  FROM pg_stat_activity
					 WHERE application_name = 'outbox-integration-pub'`).Scan(&remaining); err != nil {
					return err
				}
				if remaining == 0 {
					break
				}
				if hookCtx.Err() != nil {
					return fmt.Errorf("publisher backend still alive after termination: %w", hookCtx.Err())
				}
				time.Sleep(20 * time.Millisecond)
			}
			terminated.Store(true)
			return nil
		}},
	}

	firstProducer := &integrationProducer{}
	cfg := Config{BatchSize: 100000, KafkaTopic: outboxTestTopic}
	publisher := newTestPublisher(cfg, store, firstProducer)

	published, err := publisher.PublishOnce(context.Background())
	if err == nil {
		t.Fatal("PublishOnce succeeded despite terminated database connection")
	}
	if published != 0 {
		t.Fatalf("published = %d, want 0 after interruption", published)
	}
	if !terminated.Load() {
		t.Fatal("interruption hook did not run")
	}

	states := h.rowStates(t, "moderation", []string{event.EventID})
	state, ok := states[event.EventID]
	if !ok {
		t.Fatalf("outbox row %s missing", event.EventID)
	}
	if state.published {
		t.Fatalf("row %s was marked published despite transaction interruption", event.EventID)
	}

	// The row was produced before MarkPublished failed; this is expected
	// at-least-once behaviour. The authoritative check is the DB marker.
	if calls := firstProducer.snapshot(); len(calls) != 1 {
		t.Fatalf("first producer calls = %d, want 1 (pre-commit produce)", len(calls))
	}

	// Wait for pgxpool to establish a fresh connection after the termination.
	recovered := false
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		pingCtx, pingCancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := h.pub.Ping(pingCtx)
		pingCancel()
		if err == nil {
			recovered = true
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if !recovered {
		t.Fatal("publisher pool did not recover after connection termination")
	}

	retryProducer := &integrationProducer{}
	retryPublisher := newTestPublisher(cfg, scopedStore{inner: h.store, allowed: allowed}, retryProducer)
	published, err = retryPublisher.PublishOnce(context.Background())
	if err != nil {
		t.Fatalf("retry PublishOnce: %v", err)
	}
	if published != 1 {
		t.Fatalf("retry published = %d, want 1", published)
	}
	states = h.rowStates(t, "moderation", []string{event.EventID})
	state = states[event.EventID]
	if !state.published {
		t.Fatalf("row %s still unpublished after retry", event.EventID)
	}
	if state.attempts != 0 {
		t.Fatalf("publish_attempts = %d, want 0 (failed marker must roll back)", state.attempts)
	}
	if state.lastError != nil {
		t.Fatalf("last_error = %q, want NULL", *state.lastError)
	}
	if calls := retryProducer.snapshot(); len(calls) != 1 || calls[0].event.EventID != event.EventID {
		t.Fatalf("retry producer calls = %+v", calls)
	}
}

// TestOutboxIntegrationConcurrentClaimsNoDuplicateDelivery runs multiple
// publishers against the same scoped outbox rows. FOR UPDATE SKIP LOCKED must
// ensure each row is claimed exactly once; producers collectively observe each
// event exactly once.
func TestOutboxIntegrationConcurrentClaimsNoDuplicateDelivery(t *testing.T) {
	h := newOutboxHarness(t)
	const total = 12
	events := make([]string, 0, total)
	allowed := make(map[string]struct{}, total)
	for i := 0; i < total; i++ {
		event := newTestEvent(t, "moderation", "report.submitted", outbox.ProducerModeration, "report")
		h.insertEvent(t, "moderation", event, 0)
		events = append(events, event.EventID)
		allowed[event.EventID] = struct{}{}
	}

	// Small batches force the workers to contend for the same rows instead of
	// letting one worker claim the entire set in a single transaction.
	const workers = 4
	const batchSize = 2
	producers := make([]*integrationProducer, workers)
	publishers := make([]*Publisher, workers)
	for i := 0; i < workers; i++ {
		producers[i] = &integrationProducer{}
		publishers[i] = newTestPublisher(
			Config{BatchSize: batchSize, KafkaTopic: outboxTestTopic},
			scopedStore{inner: h.store, allowed: allowed},
			producers[i],
		)
	}

	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(p *Publisher) {
			defer wg.Done()
			<-start
			// Keep publishing until the shared outbox is drained. Each
			// PublishOnce claims at most batchSize rows, so multiple workers
			// must cooperate to publish the full set.
			for attempt := 0; attempt < total; attempt++ {
				n, err := p.PublishOnce(context.Background())
				if err != nil {
					errs <- err
					return
				}
				if n == 0 {
					return
				}
			}
			errs <- fmt.Errorf("publisher did not drain after %d attempts", total)
		}(publishers[i])
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent PublishOnce: %v", err)
		}
	}

	produced := make(map[string]int, total)
	for _, p := range producers {
		for _, call := range p.snapshot() {
			produced[call.event.EventID]++
		}
	}
	for _, id := range events {
		if produced[id] != 1 {
			t.Errorf("event %s produced %d times, want exactly 1", id, produced[id])
		}
	}
	states := h.rowStates(t, "moderation", events)
	for _, id := range events {
		state, ok := states[id]
		if !ok || !state.published {
			t.Errorf("event %s not marked published: %+v", id, state)
		}
	}

	// The outbox has no duplicate rows for the same event_id (primary key) and
	// the producer observed each exactly once; drain one more cycle to prove no
	// phantom republishing.
	drainProducer := &integrationProducer{}
	drainPublisher := newTestPublisher(
		Config{BatchSize: total, KafkaTopic: outboxTestTopic},
		scopedStore{inner: h.store, allowed: allowed},
		drainProducer,
	)
	if n, err := drainPublisher.PublishOnce(context.Background()); err != nil || n != 0 {
		t.Fatalf("drain PublishOnce = (%d, %v), want (0, nil)", n, err)
	}
}
