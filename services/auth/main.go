package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/zerocool979/olion/pkg/config"
	"github.com/zerocool979/olion/pkg/db"
	"github.com/zerocool979/olion/pkg/logx"
	"github.com/zerocool979/olion/pkg/outbox"
	"github.com/zerocool979/olion/pkg/server"
)

func main() {
	if err := run(); err != nil {
		_, _ = os.Stderr.WriteString("auth-service: " + err.Error() + "\n")
		os.Exit(1)
	}
}

func run() error {
	cfg, err := LoadConfig()
	if err != nil {
		return err
	}
	logger := logx.New(logx.Config{
		Service: "auth-service", Environment: cfg.AppEnv, Level: cfg.LogLevel,
		KafkaBrokers: cfg.KafkaBrokers, KafkaTopic: cfg.KafkaLogTopic,
	})
	defer logger.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.Open(ctx, db.Options{DSN: cfg.DBDSN, MaxConns: int32(cfg.DBMaxConn), AppName: "auth-service"})
	if err != nil {
		return err
	}
	defer pool.Close()

	signer, err := NewSigner([]byte(cfg.PrivatePEM), cfg.KeyID, cfg.Issuer, cfg.Audience, cfg.AccessTTL, !config.IsProduction())
	if err != nil {
		return err
	}
	if cfg.PrivatePEM == "" {
		logger.Warn(ctx, "menggunakan RSA key sementara; token tidak berlaku setelah restart", map[string]any{"kid": cfg.KeyID})
	}
	mailer, err := NewMailer(cfg)
	if err != nil {
		return err
	}
	writer, err := outbox.NewWriter("auth.outbox_events")
	if err != nil {
		return err
	}
	store := NewStore(pool)
	svc := NewService(cfg, store, signer, mailer, writer, logger)
	handler := NewHandler(cfg, svc, logger)

	root := http.NewServeMux()
	root.Handle("GET /healthz", server.Liveness())
	root.Handle("GET /readyz", server.Readiness(func(ctx context.Context) error { return pool.Ping(ctx) }))
	root.Handle("/", server.PublicHandler(logx.Middleware(logger, handler.Router(signer.Verifier()))))

	logger.Info(ctx, "auth-service started", map[string]any{"addr": cfg.Addr})
	runErr := server.Run(ctx, cfg.Addr, root)
	if runErr != nil && !errors.Is(runErr, http.ErrServerClosed) {
		return runErr
	}
	return nil
}
