package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Config 描述无状态 HTTP 服务的运行参数。
type Config struct {
	ServiceName     string
	Addr            string
	MetricsAddr     string
	DrainDelay      time.Duration
	ShutdownTimeout time.Duration
	Logger          *slog.Logger
}

// Probes 管理 /health 存活探针与 /ready 就绪探针，并在优雅退出期间自动将 /ready 置为 503。
type Probes struct {
	draining atomic.Bool
}

// NewProbes 创建探针控制器。
func NewProbes() *Probes {
	return &Probes{}
}

// StartDraining 标记服务进入摘流排空阶段，后续 /ready 返回 503。
func (p *Probes) StartDraining() {
	p.draining.Store(true)
}

// Register 在指定 mux 上注册 /health 与 /ready 端点。
func (p *Probes) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("GET /ready", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if p.draining.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"status":"draining"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ready"}`))
	})
}

type metricKey struct {
	method string
	status string
}

// Metrics 提供零外部依赖的轻量 Prometheus 文本格式指标采集。
type Metrics struct {
	service   string
	startTime time.Time

	mu       sync.RWMutex
	counts   map[metricKey]uint64
	durSum   map[metricKey]float64
	inFlight atomic.Int64
}

// NewMetrics 创建指标采集器。
func NewMetrics(service string) *Metrics {
	return &Metrics{
		service:   service,
		startTime: time.Now(),
		counts:    make(map[metricKey]uint64),
		durSum:    make(map[metricKey]float64),
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

// Wrap 包装业务 Handler：补充基础安全响应头、采集请求数/耗时指标，并输出精简结构化日志。
func (m *Metrics) Wrap(next http.Handler, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		m.inFlight.Add(1)
		defer m.inFlight.Add(-1)

		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")

		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)

		dur := time.Since(start)
		key := metricKey{
			method: sanitizeLabel(r.Method),
			status: strconv.Itoa(rec.status),
		}
		m.mu.Lock()
		m.counts[key]++
		m.durSum[key] += dur.Seconds()
		m.mu.Unlock()

		// 过滤高频健康探针日志，避免刷屏
		if logger != nil && r.URL.Path != "/health" && r.URL.Path != "/ready" {
			logger.Info("http_request",
				"method", r.Method,
				"path", r.URL.Path,
				"status", rec.status,
				"duration_ms", dur.Milliseconds(),
			)
		}
	})
}

// Handler 返回标准 Prometheus text exposition 格式的 /metrics 处理器。
func (m *Metrics) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		var b strings.Builder

		svc := sanitizeLabel(m.service)
		fmt.Fprintf(&b, "# HELP app_uptime_seconds Seconds since the service started.\n")
		fmt.Fprintf(&b, "# TYPE app_uptime_seconds gauge\n")
		fmt.Fprintf(&b, "app_uptime_seconds{service=%q} %.3f\n", svc, time.Since(m.startTime).Seconds())

		fmt.Fprintf(&b, "# HELP app_goroutines Current number of goroutines.\n")
		fmt.Fprintf(&b, "# TYPE app_goroutines gauge\n")
		fmt.Fprintf(&b, "app_goroutines{service=%q} %d\n", svc, runtime.NumGoroutine())

		fmt.Fprintf(&b, "# HELP http_requests_in_flight Current number of in-flight HTTP requests.\n")
		fmt.Fprintf(&b, "# TYPE http_requests_in_flight gauge\n")
		fmt.Fprintf(&b, "http_requests_in_flight{service=%q} %d\n", svc, m.inFlight.Load())

		fmt.Fprintf(&b, "# HELP http_requests_total Total number of HTTP requests handled.\n")
		fmt.Fprintf(&b, "# TYPE http_requests_total counter\n")
		m.mu.RLock()
		for k, v := range m.counts {
			fmt.Fprintf(&b, "http_requests_total{service=%q,method=%q,status=%q} %d\n", svc, k.method, k.status, v)
		}
		fmt.Fprintf(&b, "# HELP http_request_duration_seconds_sum Total HTTP request duration in seconds.\n")
		fmt.Fprintf(&b, "# TYPE http_request_duration_seconds_sum counter\n")
		for k, v := range m.durSum {
			fmt.Fprintf(&b, "http_request_duration_seconds_sum{service=%q,method=%q,status=%q} %.6f\n", svc, k.method, k.status, v)
		}
		m.mu.RUnlock()

		_, _ = w.Write([]byte(b.String()))
	})
}

func sanitizeLabel(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "unknown"
	}
	return s
}

// ParseDurationEnv 从环境变量解析时间间隔，未设置或无效时回退至默认值。
func ParseDurationEnv(key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		return fallback
	}
	return d
}

// ListenAndServe 启动业务 HTTP 服务及可选的 :9090/metrics 监控服务，并在 ctx 取消时执行两阶段优雅退出。
func ListenAndServe(ctx context.Context, cfg Config, mux *http.ServeMux, probes *Probes) error {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.Addr == "" {
		cfg.Addr = ":8080"
	}
	if cfg.ShutdownTimeout <= 0 {
		cfg.ShutdownTimeout = 10 * time.Second
	}

	metrics := NewMetrics(cfg.ServiceName)
	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           metrics.Wrap(mux, logger),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       90 * time.Second,
	}

	var metricsSrv *http.Server
	if strings.TrimSpace(cfg.MetricsAddr) != "" {
		mMux := http.NewServeMux()
		mMux.Handle("GET /metrics", metrics.Handler())
		metricsSrv = &http.Server{
			Addr:              cfg.MetricsAddr,
			Handler:           mMux,
			ReadHeaderTimeout: 5 * time.Second,
		}
		go func() {
			logger.Info("metrics_server_started", "addr", cfg.MetricsAddr)
			if err := metricsSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("metrics_server_error", "err", err)
			}
		}()
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("http_server_started", "service", cfg.ServiceName, "addr", cfg.Addr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		logger.Info("shutdown_signal_received", "drain_delay", cfg.DrainDelay.String())
		if probes != nil {
			probes.StartDraining()
		}
		if cfg.DrainDelay > 0 {
			timer := time.NewTimer(cfg.DrainDelay)
			<-timer.C
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()

		var errs []error
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			errs = append(errs, err)
		}
		if metricsSrv != nil {
			if err := metricsSrv.Shutdown(shutdownCtx); err != nil {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}
}
