package main

import (
	"fmt"
	"time"

	"github.com/zerocool979/olion/pkg/config"
)

// Config is the Discussion Service configuration.
type Config struct {
	Addr         string
	InternalAddr string
	DBDSN        string
	DBMaxConn    int
	AppEnv       string

	JWKSURL  string
	Issuer   string
	Audience string

	InternalKey string

	KafkaBrokers  []string
	KafkaLogTopic string
	LogLevel      string
}

// LoadConfig reads and validates environment configuration.
func LoadConfig() (Config, error) {
	var cfg Config
	var err error
	cfg.AppEnv = config.Environment()
	cfg.Addr = config.String("DISCUSSION_HTTP_ADDR", ":8082")
	cfg.InternalAddr = config.String("DISCUSSION_INTERNAL_ADDR", ":8092")
	cfg.DBDSN, err = config.Required("DISCUSSION_DATABASE_URL")
	if err != nil {
		return cfg, err
	}
	if cfg.DBMaxConn, err = config.Int("DISCUSSION_DB_MAX_CONNS", 10); err != nil {
		return cfg, err
	}
	cfg.JWKSURL = config.String("AUTH_JWKS_URL", "http://auth:8081/.well-known/jwks.json")
	cfg.Issuer = config.String("JWT_ISSUER", "olion-auth")
	cfg.Audience = config.String("JWT_AUDIENCE", "olion-api")
	cfg.InternalKey = config.String("INTERNAL_API_KEY", "")
	if len(cfg.InternalKey) < 32 {
		return cfg, fmt.Errorf("INTERNAL_API_KEY minimal 32 karakter")
	}
	cfg.KafkaBrokers = config.List("KAFKA_BROKERS", nil)
	cfg.KafkaLogTopic = config.String("KAFKA_LOG_TOPIC", "olion.system.logs.v1")
	cfg.LogLevel = config.String("LOG_LEVEL", "INFO")
	if _, err := time.ParseDuration(config.String("REQUEST_TIMEOUT", "10s")); err != nil {
		return cfg, fmt.Errorf("REQUEST_TIMEOUT tidak valid: %w", err)
	}
	return cfg, nil
}
