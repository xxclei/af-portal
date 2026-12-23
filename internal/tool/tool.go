package tool

import (
	_ "embed"
	"encoding/json"
	"net/http"
)

//go:embed static/index.html
var indexHTML []byte

// Handler 承载 af 常用工具箱的静态页与元信息接口。
type Handler struct{}

// New 创建工具箱处理器。
func New() *Handler {
	return &Handler{}
}

// Register 注册 /tool 主入口、/tools 兼容跳转以及本地开发根路径 /。
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", h.handlePage)
	mux.HandleFunc("GET /tool", h.handlePage)
	mux.HandleFunc("GET /tool/{$}", h.handlePage)
	mux.HandleFunc("GET /tools", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/tool", http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /tools/{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/tool", http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /tool/api/info", h.handleInfo)
}

func (h *Handler) handlePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(indexHTML)
}

func (h *Handler) handleInfo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"name":      "af-toolbox",
		"namespace": "tool",
		"tools": []string{
			"json", "codec", "timestamp", "gen-hash",
			"regex", "diff-stats", "jwt", "color",
		},
	})
}
