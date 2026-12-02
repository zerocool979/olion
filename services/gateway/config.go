package main

import (
	"fmt"
	"time"

	"github.com/zerocool979/olion/pkg/config"
)

// RateLimit is one gateway policy.
type RateLimit struct {
	Limit  int
	Window time.Duration
}

// Config is the API Gateway configuration.
type Config struct {
	Addr     string
	AppEnv   string
	LogLevel string

	AuthURL       string
	DiscussionURL string
	ModerationURL string
	AnalyticsURL  string

	JWKSURL  string
	Issuer   string
	Audience string

	AllowedOrigins []string
	TrustProxy     bool
	ProxyTimeout   time.Duration

	AuthRate   RateLimit
	EmailRate  RateLimit
	WriteRate  RateLimit
	SearchRate RateLimit
	ReadRate   RateLimit

	KafkaBrokers  []string
	KafkaLogTopic string
}

// LoadConfig reads and validates gateway configuration.
func LoadConfig() (Config, error) {
	var cfg Config
	var err error
	cfg.AppEnv = config.Environment()
	cfg.Addr = config.String("GATEWAY_HTTP_ADDR", ":8080")
	cfg.LogLevel = config.String("LOG_LEVEL", "INFO")
	cfg.AuthURL = config.String("AUTH_URL", "http://auth:8081")
	cfg.DiscussionURL = config.String("DISCUSSION_URL", "http://discussion:8082")
	cfg.ModerationURL = config.String("MODERATION_URL", "http://moderation:8083")
	cfg.AnalyticsURL = config.String("ANALYTICS_URL", "")
	cfg.JWKSURL = config.String("AUTH_JWKS_URL", cfg.AuthURL+"/.well-known/jwks.json")
	cfg.Issuer = config.String("JWT_ISSUER", "olion-auth")
	cfg.Audience = config.String("JWT_AUDIENCE", "olion-api")
	cfg.AllowedOrigins = config.List("CORS_ALLOWED_ORIGINS", []string{"http://localhost:3000"})
	if cfg.TrustProxy, err = config.Bool("TRUST_PROXY", false); err != nil {
		return cfg, err
	}
	if cfg.ProxyTimeout, err = config.Duration("PROXY_TIMEOUT", 15*time.Second); err != nil {
		return cfg, err
	}

	cfg.AuthRate = RateLimit{Limit: 10, Window: 15 * time.Minute}
	cfg.EmailRate = RateLimit{Limit: 5, Window: 15 * time.Minute}
	cfg.WriteRate = RateLimit{Limit: 30, Window: time.Minute}
	cfg.SearchRate = RateLimit{Limit: 30, Window: time.Minute}
	cfg.ReadRate = RateLimit{Limit: 120, Window: time.Minute}
	if cfg.AuthRate.Limit, err = config.Int("RATE_AUTH_LIMIT", cfg.AuthRate.Limit); err != nil {
		return cfg, err
	}
	if cfg.AuthRate.Window, err = config.Duration("RATE_AUTH_WINDOW", cfg.AuthRate.Window); err != nil {
		return cfg, err
	}
	if cfg.EmailRate.Limit, err = config.Int("RATE_EMAIL_LIMIT", cfg.EmailRate.Limit); err != nil {
		return cfg, err
	}
	if cfg.EmailRate.Window, err = config.Duration("RATE_EMAIL_WINDOW", cfg.EmailRate.Window); err != nil {
		return cfg, err
	}
	if cfg.WriteRate.Limit, err = config.Int("RATE_WRITE_LIMIT", cfg.WriteRate.Limit); err != nil {
		return cfg, err
	}
	if cfg.WriteRate.Window, err = config.Duration("RATE_WRITE_WINDOW", cfg.WriteRate.Window); err != nil {
		return cfg, err
	}
	if cfg.SearchRate.Limit, err = config.Int("RATE_SEARCH_LIMIT", cfg.SearchRate.Limit); err != nil {
		return cfg, err
	}
	if cfg.SearchRate.Window, err = config.Duration("RATE_SEARCH_WINDOW", cfg.SearchRate.Window); err != nil {
		return cfg, err
	}
	if cfg.ReadRate.Limit, err = config.Int("RATE_READ_LIMIT", cfg.ReadRate.Limit); err != nil {
		return cfg, err
	}
	if cfg.ReadRate.Window, err = config.Duration("RATE_READ_WINDOW", cfg.ReadRate.Window); err != nil {
		return cfg, err
	}
	for name, rl := range map[string]RateLimit{"auth": cfg.AuthRate, "email": cfg.EmailRate, "write": cfg.WriteRate, "search": cfg.SearchRate, "read": cfg.ReadRate} {
		if rl.Limit < 1 || rl.Window <= 0 {
			return cfg, fmt.Errorf("rate limit %s tidak valid", name)
		}
	}
	cfg.KafkaBrokers = config.List("KAFKA_BROKERS", nil)
	cfg.KafkaLogTopic = config.String("KAFKA_LOG_TOPIC", "olion.system.logs.v1")
	return cfg, nil
}
