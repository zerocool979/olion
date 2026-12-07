// Package logx provides structured JSON logging to stdout and a best-effort,
// non-blocking Kafka log producer. stdout logging always works when Kafka is
// unavailable; request handling never waits for the log topic.
package logx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/zerocool979/olion/pkg/httpx"
)

// Level values follow the contract.
const (
	LevelDebug = "DEBUG"
	LevelInfo  = "INFO"
	LevelWarn  = "WARN"
	LevelError = "ERROR"
)

// Config controls a Logger.
type Config struct {
	Service        string
	Environment    string
	Level          string
	KafkaBrokers   []string
	KafkaTopic     string
	KafkaClientID  string
	Output         io.Writer
	KafkaQueueSize int
}

// Envelope is the log schema from section 8.3 of the contract.
type Envelope struct {
	LogID       string         `json:"log_id"`
	LoggedAt    string         `json:"logged_at"`
	Level       string         `json:"level"`
	Service     string         `json:"service"`
	Environment string         `json:"environment"`
	Message     string         `json:"message"`
	TraceID     *string        `json:"trace_id"`
	RequestID   *string        `json:"request_id"`
	Fields      map[string]any `json:"fields"`
}

// Logger writes JSON lines and optionally enqueues the same envelope to Kafka.
type Logger struct {
	service     string
	environment string
	level       int
	out         io.Writer
	sink        *kafkaSink
}

var levels = map[string]int{LevelDebug: 0, LevelInfo: 1, LevelWarn: 2, LevelError: 3}

// New creates a logger. It never blocks on Kafka connectivity.
func New(cfg Config) *Logger {
	if cfg.Service == "" {
		cfg.Service = "unknown-service"
	}
	if cfg.Environment == "" {
		cfg.Environment = "development"
	}
	if cfg.Output == nil {
		cfg.Output = os.Stdout
	}
	if cfg.KafkaTopic == "" {
		cfg.KafkaTopic = "olion.system.logs.v1"
	}
	if cfg.KafkaClientID == "" {
		cfg.KafkaClientID = cfg.Service
	}
	if cfg.KafkaQueueSize <= 0 {
		cfg.KafkaQueueSize = 10000
	}
	l := &Logger{
		service:     cfg.Service,
		environment: cfg.Environment,
		level:       levels[strings.ToUpper(cfg.Level)],
		out:         cfg.Output,
	}
	if len(cfg.KafkaBrokers) > 0 {
		l.sink = newKafkaSink(cfg)
	}
	return l
}

// Service returns the deployable name.
func (l *Logger) Service() string { return l.service }

// Debug logs a debug message.
func (l *Logger) Debug(ctx context.Context, msg string, fields map[string]any) {
	l.log(ctx, LevelDebug, msg, fields)
}

// Info logs an info message.
func (l *Logger) Info(ctx context.Context, msg string, fields map[string]any) {
	l.log(ctx, LevelInfo, msg, fields)
}

// Warn logs a warning.
func (l *Logger) Warn(ctx context.Context, msg string, fields map[string]any) {
	l.log(ctx, LevelWarn, msg, fields)
}

// Error logs an error. The err is rendered as a short string; callers must
// not pass secrets in the error text.
func (l *Logger) Error(ctx context.Context, msg string, err error, fields map[string]any) {
	if fields == nil {
		fields = map[string]any{}
	}
	if err != nil {
		fields["error"] = err.Error()
	}
	l.log(ctx, LevelError, msg, fields)
}

func (l *Logger) log(ctx context.Context, level, msg string, fields map[string]any) {
	if l == nil || levels[level] < l.level {
		return
	}
	c := httpx.FromContext(ctx)
	env := Envelope{
		LogID:       newID(),
		LoggedAt:    time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		Level:       level,
		Service:     l.service,
		Environment: l.environment,
		Message:     truncate(msg, 2048),
		Fields:      sanitizeFields(fields),
	}
	if c.TraceID != "" {
		t := c.TraceID
		env.TraceID = &t
	}
	if c.RequestID != "" {
		r := c.RequestID
		env.RequestID = &r
	}
	b, err := json.Marshal(env)
	if err != nil {
		return
	}
	// stdout is the source of truth and must never depend on Kafka.
	_, _ = l.out.Write(append(b, '\n'))
	if l.sink != nil {
		l.sink.enqueue(b)
	}
}

// Close flushes the Kafka queue with a bounded wait.
func (l *Logger) Close() {
	if l != nil && l.sink != nil {
		l.sink.close()
	}
}

var sensitive = map[string]bool{
	"password": true, "password_hash": true, "token": true, "access_token": true,
	"refresh_token": true, "authorization": true, "cookie": true, "email": true,
	"ip": true, "user_agent": true, "secret": true, "private_key": true,
}

func sanitizeFields(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		if sensitive[strings.ToLower(k)] {
			continue
		}
		out[k] = sanitizeValue(v, 0)
	}
	return out
}

func sanitizeValue(v any, depth int) any {
	if depth > 4 {
		return "[truncated]"
	}
	switch x := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, val := range x {
			if sensitive[strings.ToLower(k)] {
				continue
			}
			m[k] = sanitizeValue(val, depth+1)
		}
		return m
	case []any:
		if len(x) > 50 {
			x = x[:50]
		}
		out := make([]any, 0, len(x))
		for _, item := range x {
			out = append(out, sanitizeValue(item, depth+1))
		}
		return out
	case error:
		return truncate(x.Error(), 1024)
	case string:
		return truncate(x, 2048)
	default:
		return v
	}
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}

func newID() string {
	if id, err := uuid.NewV7(); err == nil {
		return id.String()
	}
	return uuid.NewString()
}

// kafkaSink is a bounded, drop-on-full producer. It never blocks callers.
type kafkaSink struct {
	topic string
	ch    chan []byte
	once  sync.Once
	done  chan struct{}
}

func newKafkaSink(cfg Config) *kafkaSink {
	s := &kafkaSink{topic: cfg.KafkaTopic, ch: make(chan []byte, cfg.KafkaQueueSize), done: make(chan struct{})}
	go s.run(cfg)
	return s
}

func (s *kafkaSink) run(cfg Config) {
	defer close(s.done)
	client, err := kgo.NewClient(
		kgo.SeedBrokers(cfg.KafkaBrokers...),
		kgo.ClientID(cfg.KafkaClientID),
		kgo.DefaultProduceTopic(cfg.KafkaTopic),
		kgo.RequiredAcks(kgo.AllISRAcks()),
		kgo.ProducerLinger(20*time.Millisecond),
		kgo.MaxBufferedRecords(10000),
		kgo.RecordRetries(2),
	)
	if err != nil {
		// stdout remains the source of truth; Kafka is best-effort. Write the
		// reason to stderr once so a misconfiguration is not silent.
		_, _ = os.Stderr.WriteString("logx: kafka sink disabled: " + err.Error() + "\n")
		return
	}
	defer client.Close()
	flush := time.NewTicker(500 * time.Millisecond)
	defer flush.Stop()
	for {
		select {
		case msg, ok := <-s.ch:
			if !ok {
				client.Flush(context.Background())
				return
			}
			rec := &kgo.Record{Topic: cfg.KafkaTopic, Key: []byte(cfg.Service), Value: msg}
			client.Produce(context.Background(), rec, func(_ *kgo.Record, _ error) {})
		case <-flush.C:
			client.Flush(context.Background())
		}
	}
}

func (s *kafkaSink) enqueue(msg []byte) {
	select {
	case s.ch <- msg:
	default:
		// Drop rather than delay the request path.
	}
}

func (s *kafkaSink) close() {
	s.once.Do(func() {
		close(s.ch)
		select {
		case <-s.done:
		case <-time.After(3 * time.Second):
		}
	})
}

// ErrUnavailable is returned by tests that require Kafka.
var ErrUnavailable = errors.New("kafka unavailable")
