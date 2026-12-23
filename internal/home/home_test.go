package home

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHomeRoutes(t *testing.T) {
	h, err := New()
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	mux := http.NewServeMux()
	h.Register(mux)

	t.Run("index renders author and module links", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{"af", `href="/games"`, `href="/tool"`, "/posts/"} {
			if !strings.Contains(body, want) {
				t.Fatalf("index page missing %q", want)
			}
		}
	})

	t.Run("tag filter works", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/?tag=Kubernetes", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})

	t.Run("post detail and 404", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/posts/welcome-k8s-homelab", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for existing post, got %d", rec.Code)
		}

		req404 := httptest.NewRequest(http.MethodGet, "/posts/not-exists", nil)
		rec404 := httptest.NewRecorder()
		mux.ServeHTTP(rec404, req404)
		if rec404.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for unknown post, got %d", rec404.Code)
		}
	})

	t.Run("api returns json posts", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/posts", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		var payload struct {
			Author string `json:"author"`
			Count  int    `json:"count"`
			Posts  []Post `json:"posts"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("invalid json: %v", err)
		}
		if payload.Author != "af" || payload.Count == 0 || len(payload.Posts) != payload.Count {
			t.Fatalf("unexpected payload: %+v", payload)
		}
	})
}

func TestMarkdownSanitization(t *testing.T) {
	htmlOut := string(renderMarkdown("hello [bad](javascript:alert(1)) and <script>x</script> and **bold** `code`"))
	if strings.Contains(htmlOut, "javascript:") || strings.Contains(htmlOut, "<script>") {
		t.Fatalf("unsafe markdown output: %s", htmlOut)
	}
	if !strings.Contains(htmlOut, "<strong>bold</strong>") || !strings.Contains(htmlOut, "<code>code</code>") {
		t.Fatalf("missing expected formatting: %s", htmlOut)
	}
}
