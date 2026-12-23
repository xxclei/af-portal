package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/xxclei/af-portal/internal/home"
	"github.com/xxclei/af-portal/internal/server"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil)).With("service", "home")
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	handler, err := home.New()
	if err != nil {
		logger.Error("init_home_failed", "err", err)
		os.Exit(1)
	}

	probes := server.NewProbes()
	mux := http.NewServeMux()
	probes.Register(mux)
	handler.Register(mux)

	listenAddr := os.Getenv("LISTEN_ADDR")
	if listenAddr == "" {
		listenAddr = "127.0.0.1:8080"
	}
	metricsAddr := os.Getenv("METRICS_ADDR")

	cfg := server.Config{
		ServiceName:     "home",
		Addr:            listenAddr,
		MetricsAddr:     metricsAddr,
		DrainDelay:      server.ParseDurationEnv("DRAIN_DELAY", 2*time.Second),
		ShutdownTimeout: 10 * time.Second,
		Logger:          logger,
	}

	if err := server.ListenAndServe(ctx, cfg, mux, probes); err != nil {
		logger.Error("home_server_exited_with_error", "err", err)
		os.Exit(1)
	}
	logger.Info("home_server_stopped_cleanly")
}
