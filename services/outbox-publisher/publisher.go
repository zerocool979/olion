package main

import (
	"context"
	"fmt"
	"time"

	"github.com/zerocool979/olion/pkg/logx"
)

// Publisher moves rows from the transactional outbox to Kafka. It is the only
// component that writes domain events to Kafka and it never touches domain
// tables.
type Publisher struct {
	cfg      Config
	store    Store
	producer Producer
	logger   *logx.Logger
}

func NewPublisher(cfg Config, store Store, producer Producer, logger *logx.Logger) *Publisher {
	return &Publisher{cfg: cfg, store: store, producer: producer, logger: logger}
}

// PublishOnce claims a batch, produces every event, records the result inside
// the same transaction, and commits. A Kafka timeout or DB commit failure can
// produce duplicates; delivery is deliberately at-least-once.
func (p *Publisher) PublishOnce(ctx context.Context) (int, error) {
	session, err := p.store.Claim(ctx, p.cfg.BatchSize)
	if err != nil {
		return 0, fmt.Errorf("claim outbox: %w", err)
	}
	events := session.Events()
	if len(events) == 0 {
		_ = session.Rollback()
		return 0, nil
	}

	results := make([]error, len(events))
	for i, claimed := range events {
		if err := claimed.Event.Validate(); err != nil {
			results[i] = fmt.Errorf("validasi event: %w", err)
			continue
		}
		results[i] = p.producer.Produce(ctx, p.cfg.KafkaTopic, claimed.Event.AggregateID, claimed.Event)
	}

	published := 0
	for i, claimed := range events {
		if results[i] == nil {
			if err := session.MarkPublished(ctx, claimed); err != nil {
				_ = session.Rollback()
				return published, fmt.Errorf("tandai published: %w", err)
			}
			published++
			continue
		}
		if p.logger != nil {
			p.logger.Error(ctx, "outbox publish failed", results[i], map[string]any{
				"event_id": claimed.Event.EventID,
				"schema":   claimed.Schema,
				"attempts": claimed.Attempts + 1,
			})
		}
		if err := session.MarkFailed(ctx, claimed, claimed.Attempts+1, results[i].Error()); err != nil {
			_ = session.Rollback()
			return published, fmt.Errorf("tandai gagal: %w", err)
		}
	}
	if err := session.Commit(); err != nil {
		return 0, fmt.Errorf("commit outbox: %w", err)
	}
	return published, nil
}

// Run polls continuously. Failures use exponential backoff from 200 ms to
// 30 s; a successful batch returns to the base delay.
func (p *Publisher) Run(ctx context.Context) error {
	consecutiveFailures := 0
	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}

		published, err := p.PublishOnce(ctx)
		delay := p.cfg.PollInterval
		switch {
		case err != nil:
			consecutiveFailures++
			delay = backoff(p.cfg.BaseBackoff, p.cfg.MaxBackoff, consecutiveFailures)
			if p.logger != nil {
				p.logger.Error(ctx, "outbox cycle failed", err, map[string]any{"next_delay_ms": delay.Milliseconds()})
			}
		case published > 0:
			consecutiveFailures = 0
			delay = p.cfg.BaseBackoff
		default:
			consecutiveFailures = 0
		}

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}

func backoff(base, max time.Duration, failures int) time.Duration {
	if failures < 1 {
		return base
	}
	delay := base
	for i := 1; i < failures && delay < max; i++ {
		if delay > max/2 {
			return max
		}
		delay *= 2
	}
	if delay > max {
		return max
	}
	return delay
}
