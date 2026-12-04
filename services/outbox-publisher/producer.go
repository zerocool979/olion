package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/zerocool979/olion/pkg/outbox"
)

// maxEventBytes follows the frozen 16 KB envelope limit in section 7.2.
const maxEventBytes = 16 << 10

// Producer is the small interface the worker depends on. It allows contract-
// compatible mocks in unit tests without weakening the Kafka configuration.
type Producer interface {
	Produce(ctx context.Context, topic, key string, event outbox.Event) error
	Close()
}

type kafkaProducer struct {
	client *kgo.Client
}

// newKafkaProducer configures acks=all, idempotent production, lz4, 20 ms
// linger and a 120 s delivery timeout. franz-go enables idempotence by
// default; it is only disabled by an explicit opt-out that we do not pass.
func newKafkaProducer(cfg Config) (*kafkaProducer, error) {
	client, err := kgo.NewClient(
		kgo.SeedBrokers(cfg.KafkaBrokers...),
		kgo.ClientID("olion-outbox-publisher"),
		kgo.RequiredAcks(kgo.AllISRAcks()),
		kgo.ProducerBatchCompression(kgo.Lz4Compression()),
		kgo.ProducerLinger(20*time.Millisecond),
		kgo.RecordDeliveryTimeout(120*time.Second),
	)
	if err != nil {
		return nil, fmt.Errorf("membuat Kafka producer: %w", err)
	}
	return &kafkaProducer{client: client}, nil
}

func (p *kafkaProducer) Produce(ctx context.Context, topic, key string, event outbox.Event) error {
	if p == nil || p.client == nil {
		return errors.New("Kafka producer kosong")
	}
	if topic == "" {
		return errors.New("topic Kafka kosong")
	}
	value, err := json.Marshal(event)
	if err != nil {
		return err
	}
	if len(value) > maxEventBytes {
		return fmt.Errorf("envelope event %d byte melebihi batas 16 KB", len(value))
	}

	record := &kgo.Record{
		Topic:   topic,
		Key:     []byte(key),
		Value:   value,
		Headers: kafkaHeaders(event),
	}
	result := make(chan error, 1)
	p.client.Produce(ctx, record, func(_ *kgo.Record, err error) {
		result <- err
	})
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *kafkaProducer) Close() {
	if p == nil || p.client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = p.client.Flush(ctx)
	p.client.Close()
}

// kafkaHeaders implements the mandatory Kafka header contract in section 7.2.
func kafkaHeaders(event outbox.Event) []kgo.RecordHeader {
	traceID := ""
	if event.TraceID != nil {
		traceID = *event.TraceID
	}
	return []kgo.RecordHeader{
		{Key: "content-type", Value: []byte("application/json")},
		{Key: "event_type", Value: []byte(event.EventType)},
		{Key: "schema_version", Value: []byte(strconv.Itoa(event.SchemaVersion))},
		{Key: "trace_id", Value: []byte(traceID)},
		{Key: "event_id", Value: []byte(event.EventID)},
	}
}
