package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/bangbang/server-go/internal/bootstrap"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/config"
)

func main() {
	cfg, err := config.Load(os.Args[1:], os.Getenv)
	if err != nil {
		slog.Error("invalid configuration", slog.Any("err", err))
		os.Exit(1)
	}

	level, err := config.ParseLogLevel(cfg.LogLevel)
	if err != nil {
		slog.Error("invalid log level", slog.Any("err", err))
		os.Exit(1)
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: level,
	}))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	err = bootstrap.Run(ctx, bootstrap.Options{
		Config: cfg,
		Clock:  clock.NewReal(),
		Logger: logger,
	})
	if err != nil {
		logger.Error("server exited with error", slog.Any("err", err))
		os.Exit(1)
	}
}
