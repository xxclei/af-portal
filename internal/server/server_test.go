package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProbesHealthAndDrain(t *testing.T) {
	probes := NewProbes()
	mux := http.NewServeMux()
	probes.Register(mux)

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /health, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/ready", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /ready before drain, got %d", rec.Code)
	}

	probes.StartDraining()
	req = httptest.NewRequest(http.MethodGet, "/ready", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on /ready after drain, got %d", rec.Code)
	}
}

func TestMetricsMiddlewareAndExposition(t *testing.T) {
	m := NewMetrics("home")
	h := m.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}), nil)

	req := httptest.NewRequest(http.MethodGet, "/posts", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", rec.Code)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security header")
	}

	mReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	mRec := httptest.NewRecorder()
	m.Handler().ServeHTTP(mRec, mReq)
	body := mRec.Body.String()
	if !strings.Contains(body, `http_requests_total{service="home",method="GET",status="201"} 1`) {
		t.Fatalf("metrics missing counter line:\n%s", body)
	}
}
