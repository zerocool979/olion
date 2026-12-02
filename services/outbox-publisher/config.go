package main

import (
	"fmt"
	"time"

	"github.com/zerocool979/olion/pkg/config"
)

// Config controls the outbox publisher worker.
type Config struct {
	Addr     string
	AppEnv   string
	LogLevel string

	DatabaseURL string
	DBMaxConn   int

	KafkaBrokers  []string
	KafkaTopic    string
	KafkaLogTopic string

	BatchSize    int
	PollInterval time.Duration
	BaseBackoff  time.Duration
	MaxBackoff   time.Duration
}

// LoadConfig reads and validates publisher configuration.
func LoadConfig() (Config, error) {
	var cfg Config
	var err error
	cfg.AppEnv = config.Environment()
	cfg.Addr = config.String("OUTBOX_HTTP_ADDR", ":8085")
	cfg.LogLevel = config.String("LOG_LEVEL", "INFO")
	cfg.DatabaseURL = config.String("OUTBOX_DATABASE_URL", "")
	if cfg.DatabaseURL == "" {
		cfg.DatabaseURL = config.String("PUBLISHER_DATABASE_URL", "")
	}
	if cfg.DatabaseURL == "" {
		return cfg, fmt.Errorf("OUTBOX_DATABASE_URL wajib diisi")
	}

	cfg.KafkaBrokers = config.List("KAFKA_BROKERS", nil)
	if len(cfg.KafkaBrokers) == 0 {
		return cfg, fmt.Errorf("KAFKA_BROKERS wajib diisi")
	}
	cfg.KafkaTopic = config.String("KAFKA_TOPIC", "olion.domain.events.v1")
	cfg.KafkaLogTopic = config.String("KAFKA_LOG_TOPIC", "olion.system.logs.v1")

	if cfg.DBMaxConn, err = config.Int("OUTBOX_DB_MAX_CONN", 8); err != nil {
		return cfg, err
	}
	if cfg.BatchSize, err = config.Int("OUTBOX_BATCH_SIZE", 100); err != nil {
		return cfg, err
	}
	if cfg.PollInterval, err = config.Duration("OUTBOX_POLL_INTERVAL", 200*time.Millisecond); err != nil {
		return cfg, err
	}
	if cfg.BaseBackoff, err = config.Duration("OUTBOX_BASE_BACKOFF", 200*time.Millisecond); err != nil {
		return cfg, err
	}
	if cfg.MaxBackoff, err = config.Duration("OUTBOX_MAX_BACKOFF", 30*time.Second); err != nil {
		return cfg, err
	}

	if cfg.DBMaxConn < 1 || cfg.BatchSize < 1 || cfg.BatchSize > 1000 {
		return cfg, fmt.Errorf("OUTBOX_DB_MAX_CONN dan OUTBOX_BATCH_SIZE harus positif (batch maksimal 1000)")
	}
	if cfg.PollInterval <= 0 || cfg.BaseBackoff <= 0 || cfg.MaxBackoff < cfg.BaseBackoff {
		return cfg, fmt.Errorf("konfigurasi interval/backoff tidak valid")
	}
	return cfg, nil
}
