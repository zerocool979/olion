package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/zerocool979/olion/pkg/authn"
	"github.com/zerocool979/olion/pkg/db"
	"github.com/zerocool979/olion/pkg/logx"
	"github.com/zerocool979/olion/pkg/outbox"
	"github.com/zerocool979/olion/pkg/server"
)

func main() {
	if err := run(); err != nil {
		_, _ = os.Stderr.WriteString("moderation-service: " + err.Error() + "\n")
		os.Exit(1)
	}
}

func run() error {
	cfg, err := LoadConfig()
	if err != nil {
		return err
	}
	logger := logx.New(logx.Config{
		Service: "moderation-service", Environment: cfg.AppEnv, Level: cfg.LogLevel,
		KafkaBrokers: cfg.KafkaBrokers, KafkaTopic: cfg.KafkaLogTopic,
	})
	defer logger.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.Open(ctx, db.Options{DSN: cfg.DBDSN, MaxConns: int32(cfg.DBMaxConn), AppName: "moderation-service"})
	if err != nil {
		return err
	}
	defer pool.Close()

	writer, err := outbox.NewWriter("moderation.outbox_events")
	if err != nil {
		return err
	}
	store := NewStore(pool)
	discuss := NewDiscussionClient(cfg.DiscussionURL, cfg.InternalKey, cfg.DiscussionTimeout)
	svc := NewService(cfg, store, discuss, writer, logger)
	handler := NewHandler(cfg, svc, logger)
	verifier := authn.NewVerifier(cfg.JWKSURL, cfg.Issuer, cfg.Audience)

	root := http.NewServeMux()
	root.Handle("GET /healthz", server.Liveness())
	root.Handle("GET /readyz", server.Readiness(func(ctx context.Context) error { return pool.Ping(ctx) }))
	root.Handle("/", server.PublicHandler(logx.Middleware(logger, handler.Router(verifier))))

	logger.Info(ctx, "moderation-service started", map[string]any{"addr": cfg.Addr})
	runErr := server.Run(ctx, cfg.Addr, root)
	if runErr != nil && !errors.Is(runErr, http.ErrServerClosed) {
		return runErr
	}
	return nil
}
