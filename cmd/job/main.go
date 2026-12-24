package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/xxclei/af-portal/internal/job"
	"github.com/xxclei/af-portal/internal/server"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil)).With("service", "job")
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var store job.Store
	if dsn := strings.TrimSpace(os.Getenv("MYSQL_DSN")); dsn != "" {
		ms, err := job.NewMySQLStore(ctx, dsn)
		if err != nil {
			logger.Error("connect_mysql_failed", "err", err)
			os.Exit(1)
		}
		defer ms.Close()
		store = ms
		logger.Info("job_store_initialized", "backend", "mysql")
	} else {
		store = job.NewMemoryStore()
		logger.Warn("job_store_fallback_memory", "hint", "set MYSQL_DSN to enable MySQL persistence")
	}

	h := job.NewHandler(store, job.Config{
		AdminPassword: os.Getenv("JOB_ADMIN_PASSWORD"),
		APIToken:      os.Getenv("JOB_API_TOKEN"),
		SessionSecret: os.Getenv("JOB_SESSION_SECRET"),
		LLM: job.LLMConfig{
			BaseURL: os.Getenv("LLM_BASE_URL"),
			APIKey:  os.Getenv("LLM_API_KEY"),
			Model:   os.Getenv("LLM_MODEL"),
		},
		WebhookURL: os.Getenv("NOTIFY_WEBHOOK_URL"),
		Logger:     logger,
	})

	probes := server.NewProbes()
	mux := http.NewServeMux()
	probes.Register(mux)
	h.Register(mux)

	listenAddr := os.Getenv("LISTEN_ADDR")
	if listenAddr == "" {
		listenAddr = "127.0.0.1:8082"
	}

	cfg := server.Config{
		ServiceName:     "job",
		Addr:            listenAddr,
		MetricsAddr:     os.Getenv("METRICS_ADDR"),
		DrainDelay:      server.ParseDurationEnv("DRAIN_DELAY", 2*time.Second),
		ShutdownTimeout: 10 * time.Second,
		Logger:          logger,
	}

	if err := server.ListenAndServe(ctx, cfg, mux, probes); err != nil {
		logger.Error("job_server_exited_with_error", "err", err)
		os.Exit(1)
	}
	logger.Info("job_server_stopped_cleanly")
}
