package home

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"sort"
	"strings"
	"unicode/utf8"
)

//go:embed content/posts/*.md templates/*.html
var assets embed.FS

// Post 表示一篇解析完成的内嵌 Markdown 博客文章。
type Post struct {
	Slug        string        `json:"slug"`
	Title       string        `json:"title"`
	Date        string        `json:"date"`
	Summary     string        `json:"summary"`
	Tags        []string      `json:"tags"`
	Pinned      bool          `json:"pinned"`
	ReadMinutes int           `json:"read_minutes"`
	HTML        template.HTML `json:"-"`
}

// Module 表示个人首页上可点击进入的子应用模块卡片。
type Module struct {
	ID          string
	Badge       string
	Namespace   string
	Title       string
	Description string
	Href        string
	ActionText  string
	Accent      string
	Features    []string
}

// Handler 承载 af 的个人博客主页、文章详情页与 JSON 接口。
type Handler struct {
	posts      []Post
	postsByKey map[string]int
	allTags    []string
	modules    []Module
	indexTmpl  *template.Template
	postTmpl   *template.Template
}

// New 加载内嵌文章与页面模板，构造无状态博客处理器。
func New() (*Handler, error) {
	posts, err := loadEmbeddedPosts()
	if err != nil {
		return nil, err
	}

	postsByKey := make(map[string]int, len(posts))
	tagSet := make(map[string]struct{})
	for i, p := range posts {
		postsByKey[p.Slug] = i
		for _, t := range p.Tags {
			tagSet[t] = struct{}{}
		}
	}
	allTags := make([]string, 0, len(tagSet))
	for t := range tagSet {
		allTags = append(allTags, t)
	}
	sort.Strings(allTags)

	indexTmpl, err := template.ParseFS(assets, "templates/layout.html", "templates/index.html")
	if err != nil {
		return nil, fmt.Errorf("parse index template: %w", err)
	}
	postTmpl, err := template.ParseFS(assets, "templates/layout.html", "templates/post.html")
	if err != nil {
		return nil, fmt.Errorf("parse post template: %w", err)
	}

	modules := []Module{
		{
			ID:          "game",
			Badge:       "NS: game · 分布式联机平台",
			Namespace:   "game",
			Title:       "云原生游戏中心",
			Description: "基于 Go 权威对局服、Open Match 思路匹配系统、Garage S3 静态分发与 K8s StatefulSet 热备池构建的多人游戏门户。",
			Href:        "/games",
			ActionText:  "进入游戏中心",
			Accent:      "amber",
			Features:    []string{"WebAssembly 浏览器直玩", "Win / Linux / macOS 下载", "30Hz 权威同步"},
		},
		{
			ID:          "tool",
			Badge:       "NS: tool · 零依赖在线工具",
			Namespace:   "tool",
			Title:       "af 常用工具箱",
			Description: "纯前端零延迟运行的开发者与日常高频工具集合：JSON 格式化、编解码、时间戳、正则测试、JWT 解码、文本对比与配色转换。",
			Href:        "/tool",
			ActionText:  "打开常用工具箱",
			Accent:      "cyan",
			Features:    []string{"8 款高频工具合一", "浏览器本地计算", "独立 Namespace 隔离"},
		},
		{
			ID:          "job",
			Badge:       "NS: job · 本机采集 + AI 筛岗",
			Namespace:   "job",
			Title:       "BOSS 求职助手",
			Description: "配合本机 Chrome 扩展只读同步岗位与已沟通/已交换/约面进度，由云端 Go + MySQL + LLM 完成简历匹配打分与受控低频投递队列。",
			Href:        "/job",
			ActionText:  "进入求职看板",
			Accent:      "cyan",
			Features:    []string{"已沟通/已交换/约面追踪", "AI 匹配与招呼语", "风控自动熔断"},
		},
	}

	return &Handler{
		posts:      posts,
		postsByKey: postsByKey,
		allTags:    allTags,
		modules:    modules,
		indexTmpl:  indexTmpl,
		postTmpl:   postTmpl,
	}, nil
}

// Register 注册博客全部公开路由。
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", h.handleIndex)
	mux.HandleFunc("GET /posts/{slug}", h.handlePost)
	mux.HandleFunc("GET /api/posts", h.handlePostsAPI)
}

type indexPageData struct {
	PageTitle string
	ActiveNav string
	ActiveTag string
	PostCount int
	Modules   []Module
	AllTags   []string
	Posts     []Post
}

func (h *Handler) handleIndex(w http.ResponseWriter, r *http.Request) {
	activeTag := strings.TrimSpace(r.URL.Query().Get("tag"))
	filtered := h.posts
	if activeTag != "" {
		filtered = make([]Post, 0, len(h.posts))
		for _, p := range h.posts {
			for _, t := range p.Tags {
				if strings.EqualFold(t, activeTag) {
					filtered = append(filtered, p)
					break
				}
			}
		}
	}

	data := indexPageData{
		PageTitle: "af 的个人主页 · 博客与云原生实验场",
		ActiveNav: "home",
		ActiveTag: activeTag,
		PostCount: len(h.posts),
		Modules:   h.modules,
		AllTags:   h.allTags,
		Posts:     filtered,
	}
	renderTemplate(w, h.indexTmpl, data)
}

type postPageData struct {
	PageTitle string
	ActiveNav string
	Post      Post
	Prev      *Post
	Next      *Post
}

func (h *Handler) handlePost(w http.ResponseWriter, r *http.Request) {
	slug := strings.TrimSpace(r.PathValue("slug"))
	idx, ok := h.postsByKey[slug]
	if !ok {
		http.NotFound(w, r)
		return
	}

	data := postPageData{
		PageTitle: h.posts[idx].Title + " · af 的博客",
		ActiveNav: "home",
		Post:      h.posts[idx],
	}
	if idx > 0 {
		prev := h.posts[idx-1]
		data.Prev = &prev
	}
	if idx+1 < len(h.posts) {
		next := h.posts[idx+1]
		data.Next = &next
	}
	renderTemplate(w, h.postTmpl, data)
}

func (h *Handler) handlePostsAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"author": "af",
		"count":  len(h.posts),
		"posts":  h.posts,
	})
}

func renderTemplate(w http.ResponseWriter, tmpl *template.Template, data any) {
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		http.Error(w, "template render error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func loadEmbeddedPosts() ([]Post, error) {
	entries, err := fs.ReadDir(assets, "content/posts")
	if err != nil {
		return nil, fmt.Errorf("read posts dir: %w", err)
	}

	var posts []Post
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		raw, err := assets.ReadFile(path.Join("content/posts", entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("read post %s: %w", entry.Name(), err)
		}
		post, err := parsePost(entry.Name(), string(raw))
		if err != nil {
			return nil, fmt.Errorf("parse post %s: %w", entry.Name(), err)
		}
		posts = append(posts, post)
	}

	sort.Slice(posts, func(i, j int) bool {
		if posts[i].Pinned != posts[j].Pinned {
			return posts[i].Pinned
		}
		if posts[i].Date != posts[j].Date {
			return posts[i].Date > posts[j].Date
		}
		return posts[i].Slug < posts[j].Slug
	})
	return posts, nil
}

func parsePost(filename, content string) (Post, error) {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	meta := make(map[string]string)
	body := normalized

	if strings.HasPrefix(normalized, "---\n") {
		rest := strings.TrimPrefix(normalized, "---\n")
		if endIdx := strings.Index(rest, "\n---\n"); endIdx >= 0 {
			header := rest[:endIdx]
			body = strings.TrimSpace(rest[endIdx+5:])
			for _, line := range strings.Split(header, "\n") {
				k, v, ok := strings.Cut(line, ":")
				if !ok {
					continue
				}
				meta[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
			}
		}
	}

	slug := meta["slug"]
	if slug == "" {
		slug = strings.TrimSuffix(filename, ".md")
	}
	title := meta["title"]
	if title == "" {
		title = slug
	}
	var tags []string
	if rawTags := meta["tags"]; rawTags != "" {
		for _, part := range strings.Split(rawTags, ",") {
			if t := strings.TrimSpace(part); t != "" {
				tags = append(tags, t)
			}
		}
	}

	runeCount := utf8.RuneCountInString(body)
	readMin := runeCount / 320
	if readMin < 1 {
		readMin = 1
	}

	return Post{
		Slug:        slug,
		Title:       title,
		Date:        meta["date"],
		Summary:     meta["summary"],
		Tags:        tags,
		Pinned:      strings.EqualFold(meta["pinned"], "true"),
		ReadMinutes: readMin,
		HTML:        renderMarkdown(body),
	}, nil
}
