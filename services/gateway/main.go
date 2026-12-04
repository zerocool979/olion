package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/zerocool979/olion/pkg/authn"
	"github.com/zerocool979/olion/pkg/logx"
	"github.com/zerocool979/olion/pkg/server"
)

func main() {
	if err := run(); err != nil {
		_, _ = os.Stderr.WriteString("gateway: " + err.Error() + "\n")
		os.Exit(1)
	}
}

func run() error {
	cfg, err := LoadConfig()
	if err != nil {
		return err
	}
	logger := logx.New(logx.Config{
		Service: "gateway", Environment: cfg.AppEnv, Level: cfg.LogLevel,
		KafkaBrokers: cfg.KafkaBrokers, KafkaTopic: cfg.KafkaLogTopic,
	})
	defer logger.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	verifier := authn.NewVerifier(cfg.JWKSURL, cfg.Issuer, cfg.Audience)
	gw, err := NewGateway(cfg, logger, verifier)
	if err != nil {
		return err
	}

	root := http.NewServeMux()
	root.Handle("GET /healthz", server.Liveness())
	root.Handle("GET /readyz", server.Readiness(jwksReadiness(cfg.JWKSURL)))
	root.Handle("/", gw.Handler())

	logger.Info(ctx, "gateway started", map[string]any{
		"addr":       cfg.Addr,
		"auth":       cfg.AuthURL,
		"discussion": cfg.DiscussionURL,
		"moderation": cfg.ModerationURL,
		"analytics":  cfg.AnalyticsURL != "",
	})
	return server.Run(ctx, cfg.Addr, root)
}

// jwksReadiness verifies that the Auth Service key endpoint is reachable. The
// gateway can still serve public traffic while Auth starts, but protected
// routes need this dependency.
func jwksReadiness(jwksURL string) func(context.Context) error {
	return func(ctx context.Context) error {
		if jwksURL == "" {
			return fmt.Errorf("JWKS URL kosong")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURL, nil)
		if err != nil {
			return err
		}
		client := &http.Client{Timeout: 3 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("JWKS status %d", resp.StatusCode)
		}
		return nil
	}
}
