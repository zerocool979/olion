package main

import (
	"fmt"
	"time"

	"github.com/zerocool979/olion/pkg/config"
)

// Config is the Moderation Service configuration.
type Config struct {
	Addr      string
	DBDSN     string
	DBMaxConn int
	AppEnv    string

	JWKSURL  string
	Issuer   string
	Audience string

	InternalKey       string
	DiscussionURL     string
	DiscussionTimeout time.Duration

	KafkaBrokers  []string
	KafkaLogTopic string
	LogLevel      string
}

// LoadConfig reads and validates environment configuration.
func LoadConfig() (Config, error) {
	var cfg Config
	var err error
	cfg.AppEnv = config.Environment()
	cfg.Addr = config.String("MODERATION_HTTP_ADDR", ":8083")
	cfg.DBDSN, err = config.Required("MODERATION_DATABASE_URL")
	if err != nil {
		return cfg, err
	}
	if cfg.DBMaxConn, err = config.Int("MODERATION_DB_MAX_CONNS", 10); err != nil {
		return cfg, err
	}
	cfg.JWKSURL = config.String("AUTH_JWKS_URL", "http://auth:8081/.well-known/jwks.json")
	cfg.Issuer = config.String("JWT_ISSUER", "olion-auth")
	cfg.Audience = config.String("JWT_AUDIENCE", "olion-api")
	cfg.InternalKey = config.String("INTERNAL_API_KEY", "")
	if len(cfg.InternalKey) < 32 {
		return cfg, fmt.Errorf("INTERNAL_API_KEY minimal 32 karakter")
	}
	cfg.DiscussionURL = config.String("DISCUSSION_INTERNAL_URL", "http://discussion:8092")
	if cfg.DiscussionTimeout, err = config.Duration("DISCUSSION_TIMEOUT", 5*time.Second); err != nil {
		return cfg, err
	}
	cfg.KafkaBrokers = config.List("KAFKA_BROKERS", nil)
	cfg.KafkaLogTopic = config.String("KAFKA_LOG_TOPIC", "olion.system.logs.v1")
	cfg.LogLevel = config.String("LOG_LEVEL", "INFO")
	return cfg, nil
}
