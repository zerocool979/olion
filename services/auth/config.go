package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/zerocool979/olion/pkg/config"
)

// Config is the complete Auth Service configuration. Every value has a safe
// development default except the database DSN and, in production, the signing
// key and actor_ref secret.
type Config struct {
	Addr      string
	DBDSN     string
	DBMaxConn int
	AppEnv    string

	Issuer     string
	Audience   string
	KeyID      string
	PrivatePEM string
	AccessTTL  time.Duration
	RefreshTTL time.Duration

	ActorRefSecret    string
	BcryptCost        int
	PseudonymCooldown time.Duration

	CookieName   string
	CookieSecure bool
	CookieDomain string
	CookiePath   string

	AppBaseURL    string
	MailTransport string
	MailDir       string
	SMTPAddr      string
	SMTPUsername  string
	SMTPPassword  string
	SMTPFrom      string

	KafkaBrokers  []string
	KafkaLogTopic string
	LogLevel      string
}

// LoadConfig reads and validates environment configuration.
func LoadConfig() (Config, error) {
	var cfg Config
	var err error

	cfg.AppEnv = config.Environment()
	cfg.Addr = config.String("AUTH_HTTP_ADDR", ":8081")
	cfg.DBDSN, err = config.Required("AUTH_DATABASE_URL")
	if err != nil {
		return cfg, err
	}
	if cfg.DBMaxConn, err = config.Int("AUTH_DB_MAX_CONNS", 10); err != nil {
		return cfg, err
	}

	cfg.Issuer = config.String("JWT_ISSUER", "olion-auth")
	cfg.Audience = config.String("JWT_AUDIENCE", "olion-api")
	cfg.KeyID = config.String("JWT_KEY_ID", "olion-2026-11")
	if cfg.PrivatePEM, err = config.ReadFileOrEnv("JWT_PRIVATE_KEY_FILE", "JWT_PRIVATE_KEY_PEM"); err != nil {
		return cfg, err
	}
	if cfg.AccessTTL, err = config.Duration("JWT_ACCESS_TTL", 15*time.Minute); err != nil {
		return cfg, err
	}
	if cfg.RefreshTTL, err = config.Duration("REFRESH_TTL", 7*24*time.Hour); err != nil {
		return cfg, err
	}

	cfg.ActorRefSecret, err = config.ReadFileOrEnv("ACTOR_REF_SECRET_FILE", "ACTOR_REF_SECRET")
	if err != nil {
		return cfg, err
	}
	if cfg.BcryptCost, err = config.Int("BCRYPT_COST", 12); err != nil {
		return cfg, err
	}
	if cfg.BcryptCost < 10 || cfg.BcryptCost > 14 {
		return cfg, fmt.Errorf("BCRYPT_COST harus antara 10 dan 14")
	}
	if cfg.PseudonymCooldown, err = config.Duration("PSEUDONYM_COOLDOWN", 30*24*time.Hour); err != nil {
		return cfg, err
	}

	cfg.CookieName = config.String("REFRESH_COOKIE_NAME", "olion_rt")
	cfg.CookiePath = config.String("REFRESH_COOKIE_PATH", "/api/v1/auth")
	cfg.CookieDomain = config.String("REFRESH_COOKIE_DOMAIN", "")
	if cfg.CookieSecure, err = config.Bool("REFRESH_COOKIE_SECURE", cfg.AppEnv != "development"); err != nil {
		return cfg, err
	}

	cfg.AppBaseURL = strings.TrimRight(config.String("APP_BASE_URL", "http://localhost:3000"), "/")
	cfg.MailTransport = config.String("MAIL_TRANSPORT", "file")
	cfg.MailDir = config.String("MAIL_DIR", "./.mail")
	cfg.SMTPAddr = config.String("SMTP_ADDR", "")
	cfg.SMTPUsername = config.String("SMTP_USERNAME", "")
	cfg.SMTPPassword = config.String("SMTP_PASSWORD", "")
	cfg.SMTPFrom = config.String("SMTP_FROM", "no-reply@olion.local")

	cfg.KafkaBrokers = config.List("KAFKA_BROKERS", nil)
	cfg.KafkaLogTopic = config.String("KAFKA_LOG_TOPIC", "olion.system.logs.v1")
	cfg.LogLevel = config.String("LOG_LEVEL", "INFO")

	if config.IsProduction() {
		if cfg.PrivatePEM == "" {
			return cfg, fmt.Errorf("JWT_PRIVATE_KEY_FILE atau JWT_PRIVATE_KEY_PEM wajib diisi di production")
		}
		if len(cfg.ActorRefSecret) < 32 {
			return cfg, fmt.Errorf("ACTOR_REF_SECRET minimal 32 karakter di production")
		}
		if !cfg.CookieSecure {
			return cfg, fmt.Errorf("REFRESH_COOKIE_SECURE harus true di production")
		}
		if cfg.MailTransport == "file" {
			return cfg, fmt.Errorf("MAIL_TRANSPORT=file tidak diizinkan di production")
		}
	}
	return cfg, nil
}
