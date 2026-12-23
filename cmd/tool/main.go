package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/xxclei/af-portal/internal/server"
	"github.com/xxclei/af-portal/internal/tool"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil)).With("service", "tool")
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	probes := server.NewProbes()
	mux := http.NewServeMux()
	probes.Register(mux)
	tool.New().Register(mux)

	listenAddr := os.Getenv("LISTEN_ADDR")
	if listenAddr == "" {
		listenAddr = "127.0.0.1:8081"
	}
	metricsAddr := os.Getenv("METRICS_ADDR")

	cfg := server.Config{
		ServiceName:     "tool",
		Addr:            listenAddr,
		MetricsAddr:     metricsAddr,
		DrainDelay:      server.ParseDurationEnv("DRAIN_DELAY", 2*time.Second),
		ShutdownTimeout: 10 * time.Second,
		Logger:          logger,
	}

	if err := server.ListenAndServe(ctx, cfg, mux, probes); err != nil {
		logger.Error("tool_server_exited_with_error", "err", err)
		os.Exit(1)
	}
	logger.Info("tool_server_stopped_cleanly")
}
