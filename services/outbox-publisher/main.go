package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/zerocool979/olion/pkg/db"
	"github.com/zerocool979/olion/pkg/logx"
	"github.com/zerocool979/olion/pkg/server"
)

func main() {
	if err := run(); err != nil {
		_, _ = os.Stderr.WriteString("outbox-publisher: " + err.Error() + "\n")
		os.Exit(1)
	}
}

func run() error {
	cfg, err := LoadConfig()
	if err != nil {
		return err
	}
	logger := logx.New(logx.Config{
		Service: "outbox-publisher", Environment: cfg.AppEnv, Level: cfg.LogLevel,
		KafkaBrokers: cfg.KafkaBrokers, KafkaTopic: cfg.KafkaLogTopic,
	})
	defer logger.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.Open(ctx, db.Options{
		DSN: cfg.DatabaseURL, MaxConns: int32(cfg.DBMaxConn), AppName: "outbox-publisher",
	})
	if err != nil {
		return err
	}
	defer pool.Close()

	producer, err := newKafkaProducer(cfg)
	if err != nil {
		return err
	}
	defer producer.Close()

	publisher := NewPublisher(cfg, NewStore(pool), producer, logger)

	root := http.NewServeMux()
	root.Handle("GET /healthz", server.Liveness())
	root.Handle("GET /readyz", server.Readiness(func(ctx context.Context) error { return pool.Ping(ctx) }))

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	errCh := make(chan error, 2)
	go func() { errCh <- server.Run(runCtx, cfg.Addr, root) }()
	go func() { errCh <- publisher.Run(runCtx) }()

	logger.Info(ctx, "outbox-publisher started", map[string]any{
		"addr": cfg.Addr, "topic": cfg.KafkaTopic, "batch_size": cfg.BatchSize,
	})
	select {
	case <-ctx.Done():
		cancel()
		<-errCh
		<-errCh
		return nil
	case err := <-errCh:
		cancel()
		<-errCh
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
