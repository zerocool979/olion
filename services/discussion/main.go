package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/zerocool979/olion/pkg/authn"
	"github.com/zerocool979/olion/pkg/db"
	"github.com/zerocool979/olion/pkg/logx"
	"github.com/zerocool979/olion/pkg/outbox"
	"github.com/zerocool979/olion/pkg/server"
)

func main() {
	if err := run(); err != nil {
		_, _ = os.Stderr.WriteString("discussion-service: " + err.Error() + "\n")
		os.Exit(1)
	}
}

func run() error {
	cfg, err := LoadConfig()
	if err != nil {
		return err
	}
	logger := logx.New(logx.Config{
		Service: "discussion-service", Environment: cfg.AppEnv, Level: cfg.LogLevel,
		KafkaBrokers: cfg.KafkaBrokers, KafkaTopic: cfg.KafkaLogTopic,
	})
	defer logger.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.Open(ctx, db.Options{DSN: cfg.DBDSN, MaxConns: int32(cfg.DBMaxConn), AppName: "discussion-service"})
	if err != nil {
		return err
	}
	defer pool.Close()

	writer, err := outbox.NewWriter("discussion.outbox_events")
	if err != nil {
		return err
	}
	store := NewStore(pool)
	svc := NewService(cfg, store, writer, logger)
	handler := NewHandler(cfg, svc, logger)
	verifier := authn.NewVerifier(cfg.JWKSURL, cfg.Issuer, cfg.Audience)

	publicRoot := http.NewServeMux()
	publicRoot.Handle("GET /healthz", server.Liveness())
	publicRoot.Handle("GET /readyz", server.Readiness(func(ctx context.Context) error { return pool.Ping(ctx) }))
	publicRoot.Handle("/", server.PublicHandler(logx.Middleware(logger, handler.Router(verifier))))

	internalRoot := http.NewServeMux()
	internalRoot.Handle("GET /healthz", server.Liveness())
	internalRoot.Handle("GET /readyz", server.Readiness(func(ctx context.Context) error { return pool.Ping(ctx) }))
	internalRoot.Handle("/", server.PublicHandler(handler.InternalRouter()))

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	errCh := make(chan error, 2)
	go func() { errCh <- server.Run(runCtx, cfg.Addr, publicRoot) }()
	go func() { errCh <- server.Run(runCtx, cfg.InternalAddr, internalRoot) }()
	logger.Info(ctx, "discussion-service started", map[string]any{"addr": cfg.Addr, "internal_addr": cfg.InternalAddr})

	select {
	case <-ctx.Done():
		cancel()
		<-errCh
		<-errCh
		return nil
	case err := <-errCh:
		cancel()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		select {
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
		}
		return nil
	}
}
