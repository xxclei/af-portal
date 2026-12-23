package tool

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestToolRoutes(t *testing.T) {
	mux := http.NewServeMux()
	New().Register(mux)

	for _, path := range []string{"/", "/tool", "/tool/"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d", path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "af 常用工具箱") {
			t.Fatalf("GET %s missing expected title", path)
		}
	}

	reqRedir := httptest.NewRequest(http.MethodGet, "/tools", nil)
	recRedir := httptest.NewRecorder()
	mux.ServeHTTP(recRedir, reqRedir)
	if recRedir.Code != http.StatusMovedPermanently || recRedir.Header().Get("Location") != "/tool" {
		t.Fatalf("expected 301 -> /tool, got %d (%s)", recRedir.Code, recRedir.Header().Get("Location"))
	}

	reqInfo := httptest.NewRequest(http.MethodGet, "/tool/api/info", nil)
	recInfo := httptest.NewRecorder()
	mux.ServeHTTP(recInfo, reqInfo)
	if recInfo.Code != http.StatusOK {
		t.Fatalf("GET /tool/api/info expected 200, got %d", recInfo.Code)
	}
	var info struct {
		Name  string   `json:"name"`
		Tools []string `json:"tools"`
	}
	if err := json.Unmarshal(recInfo.Body.Bytes(), &info); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if info.Name != "af-toolbox" || len(info.Tools) < 8 {
		t.Fatalf("unexpected info payload: %+v", info)
	}
}
