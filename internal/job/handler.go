package job

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

//go:embed static/index.html
var dashboardHTML []byte

const sessionCookieName = "af_job_session"

// Config 配置 job 服务的安全凭据、LLM 与推送。
type Config struct {
	AdminPassword string
	APIToken      string
	SessionSecret string
	LLM           LLMConfig
	WebhookURL    string
	Logger        *slog.Logger
}

// Handler 提供 /job 看板与 /job/api/* 全部接口。
type Handler struct {
	store    Store
	scorer   *Scorer
	notifier *Notifier
	cfg      Config
	logger   *slog.Logger
}

func NewHandler(store Store, cfg Config) *Handler {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if strings.TrimSpace(cfg.SessionSecret) == "" {
		cfg.SessionSecret = cfg.AdminPassword + ":" + cfg.APIToken + ":af-job-fallback"
	}
	return &Handler{
		store:    store,
		scorer:   NewScorer(cfg.LLM),
		notifier: NewNotifier(cfg.WebhookURL),
		cfg:      cfg,
		logger:   cfg.Logger,
	}
}

// Register 注册页面与 API 路由（同时兼容本地根路径 / 与集群 /job 前缀）。
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", h.handlePage)
	mux.HandleFunc("GET /job", h.handlePage)
	mux.HandleFunc("GET /job/{$}", h.handlePage)

	// 统一处理 /job/api/* 的 CORS 预检
	mux.HandleFunc("OPTIONS /job/api/{rest...}", func(w http.ResponseWriter, r *http.Request) {
		h.writeCORS(w, r)
		w.WriteHeader(http.StatusNoContent)
	})

	// 登录与鉴权状态（无需预先鉴权）
	mux.HandleFunc("GET /job/api/auth/status", h.withCORS(h.handleAuthStatus))
	mux.HandleFunc("POST /job/api/auth/login", h.withCORS(h.handleLogin))
	mux.HandleFunc("POST /job/api/auth/logout", h.withCORS(h.handleLogout))
	mux.HandleFunc("GET /job/api/auth/binding", h.protected(h.handleAuthBinding))

	// 受保护的看板与扩展 API
	mux.HandleFunc("GET /job/api/stats", h.protected(h.handleStats))
	mux.HandleFunc("GET /job/api/profile", h.protected(h.handleGetProfile))
	mux.HandleFunc("PUT /job/api/profile", h.protected(h.handleSaveProfile))

	mux.HandleFunc("POST /job/api/sync/jobs", h.protected(h.handleSyncJobs))
	mux.HandleFunc("GET /job/api/jobs", h.protected(h.handleListJobs))
	mux.HandleFunc("POST /job/api/jobs/{id}/rescore", h.protected(h.handleRescoreJob))
	mux.HandleFunc("POST /job/api/jobs/{id}/status", h.protected(h.handleUpdateJobStatus))
	mux.HandleFunc("POST /job/api/jobs/{id}/queue", h.protected(h.handleQueueJob))

	mux.HandleFunc("POST /job/api/sync/chats", h.protected(h.handleSyncChats))
	mux.HandleFunc("GET /job/api/chats", h.protected(h.handleListChats))
	mux.HandleFunc("POST /job/api/chats/reset-followup", h.protected(h.handleResetChatFollowups))
	mux.HandleFunc("POST /job/api/chats/{id}/resolve", h.protected(h.handleResolveChat))
	mux.HandleFunc("POST /job/api/chats/{id}/followup-sent", h.protected(h.handleMarkChatFollowupSent))

	mux.HandleFunc("GET /job/api/tasks", h.protected(h.handleListTasks))
	mux.HandleFunc("POST /job/api/tasks/claim", h.protected(h.handleClaimTask))
	mux.HandleFunc("POST /job/api/tasks/{id}/report", h.protected(h.handleReportTask))

	mux.HandleFunc("POST /job/api/circuit/trip", h.protected(h.handleTripCircuit))
	mux.HandleFunc("POST /job/api/circuit/reset", h.protected(h.handleResetCircuit))
}

func (h *Handler) handlePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(dashboardHTML)
}

func (h *Handler) writeCORS(w http.ResponseWriter, r *http.Request) {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return
	}
	allowed := origin == "https://www.zhipin.com" ||
		strings.HasPrefix(origin, "chrome-extension://") ||
		strings.HasPrefix(origin, "http://127.0.0.1") ||
		strings.HasPrefix(origin, "http://localhost")
	if !allowed {
		return
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Access-Control-Allow-Credentials", "true")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-API-Token")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, OPTIONS")
	w.Header().Set("Vary", "Origin")
}

func (h *Handler) withCORS(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.writeCORS(w, r)
		next(w, r)
	}
}

func (h *Handler) authRequired() bool {
	return strings.TrimSpace(h.cfg.AdminPassword) != "" || strings.TrimSpace(h.cfg.APIToken) != ""
}

func (h *Handler) isAuthenticated(r *http.Request) bool {
	if !h.authRequired() {
		return true
	}
	if token := strings.TrimSpace(r.Header.Get("X-API-Token")); token != "" && h.cfg.APIToken != "" {
		if subtle.ConstantTimeCompare([]byte(token), []byte(h.cfg.APIToken)) == 1 {
			return true
		}
	}
	if c, err := r.Cookie(sessionCookieName); err == nil && h.verifySessionToken(c.Value) {
		return true
	}
	return false
}

func (h *Handler) protected(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.writeCORS(w, r)
		if !h.isAuthenticated(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		next(w, r)
	}
}

func (h *Handler) signSessionToken() string {
	exp := time.Now().Add(7 * 24 * time.Hour).Unix()
	payload := fmt.Sprintf("af:%d", exp)
	mac := hmac.New(sha256.New, []byte(h.cfg.SessionSecret))
	mac.Write([]byte(payload))
	return payload + "." + hex.EncodeToString(mac.Sum(nil))
}

func (h *Handler) verifySessionToken(tok string) bool {
	payload, sigHex, ok := strings.Cut(tok, ".")
	if !ok {
		return false
	}
	_, expStr, ok := strings.Cut(payload, ":")
	if !ok {
		return false
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	mac := hmac.New(sha256.New, []byte(h.cfg.SessionSecret))
	mac.Write([]byte(payload))
	expected := hex.EncodeToString(mac.Sum(nil))
	return subtle.ConstantTimeCompare([]byte(sigHex), []byte(expected)) == 1
}

func (h *Handler) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": h.isAuthenticated(r),
		"auth_required": h.authRequired(),
	})
}

func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_json"})
		return
	}
	if h.cfg.AdminPassword != "" && subtle.ConstantTimeCompare([]byte(body.Password), []byte(h.cfg.AdminPassword)) != 1 {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "wrong_password"})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    h.signSessionToken(),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   7 * 24 * 3600,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleAuthBinding 仅向已通过管理员登录的看板页面返回扩展一键绑定所需的 API Token。
func (h *Handler) handleAuthBinding(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"api_token": h.cfg.APIToken,
	})
}

func (h *Handler) handleStats(w http.ResponseWriter, r *http.Request) {
	st, err := h.store.GetStats(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	st.LLMEnabled = h.scorer.LLMEnabled()
	st.StorageBackend = h.store.BackendName()
	writeJSON(w, http.StatusOK, st)
}

func (h *Handler) handleGetProfile(w http.ResponseWriter, r *http.Request) {
	p, err := h.store.GetProfile(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (h *Handler) handleSaveProfile(w http.ResponseWriter, r *http.Request) {
	var p Profile
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024)).Decode(&p); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_json"})
		return
	}
	if p.DailyApplyLimit <= 0 {
		p.DailyApplyLimit = 30
	}
	if p.DailyApplyLimit > 150 {
		p.DailyApplyLimit = 150
	}
	if p.MinDelaySec < 5 {
		p.MinDelaySec = 5
	}
	if p.MaxDelaySec < p.MinDelaySec {
		p.MaxDelaySec = p.MinDelaySec + 10
	}
	if err := h.store.SaveProfile(r.Context(), p); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "profile": p})
}

func (h *Handler) handleSyncJobs(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Jobs []SyncJobInput `json:"jobs"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*1024*1024)).Decode(&req); err != nil {
		h.logger.Warn("sync_jobs_decode_failed", "err", err)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_json: " + err.Error()})
		return
	}
	profile, err := h.store.GetProfile(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	inserted, updated, autoQueued := 0, 0, 0
	var toScore []Job
	for _, in := range req.Jobs {
		extID := strings.TrimSpace(in.ExternalID)
		if extID == "" {
			extID = fallbackExternalID(in.Company, in.Title, in.City)
		}
		if extID == "" {
			continue
		}
		salText := strings.TrimSpace(DecodeBossFont(in.SalaryText))
		cleanTitle := CleanJobTitle(in.Title, salText)
		lo, hi := ParseSalaryK(salText)
		initStatus := StatusNew
		if in.AlreadyChatted {
			initStatus = StatusApplied
		}
		saved, isNew, err := h.store.UpsertJob(r.Context(), Job{
			ExternalID:   extID,
			Title:        cleanTitle,
			Company:      strings.TrimSpace(DecodeBossFont(in.Company)),
			CompanyScale: strings.TrimSpace(DecodeBossFont(in.CompanyScale)),
			SalaryText:   salText,
			SalaryMinK:   lo,
			SalaryMaxK:   hi,
			City:         strings.TrimSpace(DecodeBossFont(in.City)),
			Experience:   strings.TrimSpace(DecodeBossFont(in.Experience)),
			Degree:       strings.TrimSpace(DecodeBossFont(in.Degree)),
			HRName:       strings.TrimSpace(DecodeBossFont(in.HRName)),
			HRTitle:      strings.TrimSpace(DecodeBossFont(in.HRTitle)),
			HRActive:     strings.TrimSpace(DecodeBossFont(in.HRActive)),
			JobURL:       strings.TrimSpace(in.JobURL),
			Description:  strings.TrimSpace(DecodeBossFont(in.Description)),
			Tags:         strings.TrimSpace(DecodeBossFont(in.Tags)),
			Status:       initStatus,
		})
		if err != nil {
			continue
		}
		if in.AlreadyChatted && saved.Status != StatusApplied && saved.Status != StatusInterview && saved.Status != StatusReplied {
			_ = h.store.UpdateJobStatus(r.Context(), saved.ID, StatusApplied)
			saved.Status = StatusApplied
		}
		if isNew {
			inserted++
		} else {
			updated++
		}
		// 对新增或尚未打分的岗位执行评估
		if isNew || saved.ScoredBy == "" {
			if h.scorer.LLMEnabled() {
				// 有外部 LLM 时先执行硬筛，通过的放后台异步打分，避免阻塞插件同步请求
				if reason := checkHardFilters(profile, saved); reason != "" {
					_ = h.store.UpdateJobScore(r.Context(), saved.ID, StatusFilteredOut, reason, 0, "硬规则自动淘汰："+reason, "", "rule")
				} else {
					toScore = append(toScore, saved)
				}
			} else {
				res := h.scorer.Evaluate(r.Context(), profile, saved)
				nextStatus := StatusPendingReview
				if res.FilteredOut {
					nextStatus = StatusFilteredOut
				}
				_ = h.store.UpdateJobScore(r.Context(), saved.ID, nextStatus, res.FilterReason, res.Score, res.Reason, res.Greeting, res.ScoredBy)
				if !res.FilteredOut && profile.AutoQueueScore > 0 && res.Score >= profile.AutoQueueScore {
					if _, err := h.store.EnqueueApply(r.Context(), saved.ID, res.Greeting); err == nil {
						autoQueued++
					}
				}
			}
		}
	}

	if len(toScore) > 0 {
		go h.scoreBatchAsync(profile, toScore)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"received":    len(req.Jobs),
		"inserted":    inserted,
		"updated":     updated,
		"async_llm":   len(toScore),
		"auto_queued": autoQueued,
	})
}

func (h *Handler) scoreBatchAsync(profile Profile, jobs []Job) {
	for _, j := range jobs {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		res := h.scorer.Evaluate(ctx, profile, j)
		nextStatus := StatusPendingReview
		if res.FilteredOut {
			nextStatus = StatusFilteredOut
		}
		_ = h.store.UpdateJobScore(ctx, j.ID, nextStatus, res.FilterReason, res.Score, res.Reason, res.Greeting, res.ScoredBy)
		if !res.FilteredOut && profile.AutoQueueScore > 0 && res.Score >= profile.AutoQueueScore {
			_, _ = h.store.EnqueueApply(ctx, j.ID, res.Greeting)
		}
		if !res.FilteredOut && res.Score >= 85 {
			h.notifier.Send(ctx, "发现高匹配岗位 ("+strconv.Itoa(res.Score)+"分)",
				fmt.Sprintf("%s · %s (%s)\n匹配分析：%s\n链接：%s", j.Title, j.Company, j.SalaryText, res.Reason, j.JobURL))
		}
		cancel()
	}
}

func (h *Handler) handleListJobs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	status := q.Get("status")
	search := q.Get("q")
	minScore, _ := strconv.Atoi(q.Get("min_score"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 {
		limit = 100
	}
	list, err := h.store.ListJobs(r.Context(), status, search, minScore, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": list, "count": len(list)})
}

func (h *Handler) handleRescoreJob(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_id"})
		return
	}
	j, err := h.store.GetJob(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	profile, err := h.store.GetProfile(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	res := h.scorer.Evaluate(r.Context(), profile, j)
	nextStatus := StatusPendingReview
	if res.FilteredOut {
		nextStatus = StatusFilteredOut
	}
	if err := h.store.UpdateJobScore(r.Context(), id, nextStatus, res.FilterReason, res.Score, res.Reason, res.Greeting, res.ScoredBy); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	updated, _ := h.store.GetJob(r.Context(), id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "job": updated})
}

func (h *Handler) handleUpdateJobStatus(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_id"})
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_json"})
		return
	}
	switch req.Status {
	case StatusPendingReview, StatusFilteredOut, StatusApplied, StatusReplied, StatusInterview, StatusRejected:
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_status"})
		return
	}
	if err := h.store.UpdateJobStatus(r.Context(), id, req.Status); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Handler) handleQueueJob(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_id"})
		return
	}
	var req struct {
		Greeting string `json:"greeting"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req)

	task, err := h.store.EnqueueApply(r.Context(), id, strings.TrimSpace(req.Greeting))
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "task": task})
}

func (h *Handler) handleSyncChats(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Chats []SyncChatInput `json:"chats"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*1024*1024)).Decode(&req); err != nil {
		h.logger.Warn("sync_jobs_decode_failed", "err", err)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_json: " + err.Error()})
		return
	}
	synced, alerted := 0, 0
	for _, in := range req.Chats {
		key := strings.TrimSpace(string(in.ThreadKey))
		if key == "" {
			key = fallbackExternalID(string(in.Company), string(in.HRName), string(in.JobTitle))
		}
		if key == "" {
			continue
		}
		sender := strings.TrimSpace(string(in.LastSender))
		if sender == "" {
			sender = "unknown"
		}
		salText := strings.TrimSpace(DecodeBossFont(string(in.SalaryText)))
		lastMsg := strings.TrimSpace(DecodeBossFont(string(in.LastMessage)))
		if strings.HasPrefix(lastMsg, "[已读]") || strings.HasPrefix(lastMsg, "[送达]") || strings.HasPrefix(lastMsg, "您好，我是") || strings.HasPrefix(lastMsg, "你好，我是") || strings.HasPrefix(lastMsg, "您好！方便的话我可以") {
			sender = "me"
		}
		company := strings.TrimSpace(DecodeBossFont(string(in.Company)))
		hrName := strings.TrimSpace(DecodeBossFont(string(in.HRName)))
		jobTitle := CleanJobTitle(string(in.JobTitle), salText)
		if company == "" && hrName == "" && jobTitle == "" && lastMsg == "" {
			// 跳过 BOSS 精简索引接口产生的纯数字 uid 空壳行，防止沟通数量翻倍
			continue
		}
		intent, needHuman, draft := ClassifyChatIntent(sender, lastMsg)
		stage := inferChatStage(in, intent)
		saved, changed, err := h.store.UpsertChat(r.Context(), ChatThread{
			ThreadKey:        key,
			JobExternalID:    strings.TrimSpace(string(in.JobExternalID)),
			JobTitle:         jobTitle,
			Company:          company,
			SalaryText:       salText,
			City:             strings.TrimSpace(DecodeBossFont(string(in.City))),
			JobURL:           strings.TrimSpace(string(in.JobURL)),
			HRName:           hrName,
			HRTitle:          strings.TrimSpace(DecodeBossFont(string(in.HRTitle))),
			Stage:            stage,
			ExchangedContact: in.ExchangedContact || stage == StageExchanged,
			ResumeSent:       in.ResumeSent,
			InterviewTime:    strings.TrimSpace(DecodeBossFont(string(in.InterviewTime))),
			LastMessage:      lastMsg,
			LastSender:       sender,
			UnreadCount:      in.UnreadCount,
			Intent:           intent,
			SuggestedReply:   draft,
			NeedHuman:        needHuman,
			LastTimeText:     strings.TrimSpace(DecodeBossFont(string(in.LastTimeText))),
		})
		if err != nil {
			continue
		}
		synced++
		if changed && saved.NeedHuman && saved.LastSender != "me" {
			alerted++
			go h.notifier.Send(context.Background(), "BOSS 重要 HR 回复（需人工接管）",
				fmt.Sprintf("阶段：%s | 公司：%s | 职位：%s\nHR：%s %s\n最新消息：%s\n识别意图：%s\n建议草稿：%s",
					saved.Stage, saved.Company, saved.JobTitle, saved.HRName, saved.HRTitle,
					saved.LastMessage, saved.Intent, saved.SuggestedReply))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "synced": synced, "alerted": alerted})
}

func inferChatStage(in SyncChatInput, intent string) string {
	switch strings.ToLower(strings.TrimSpace(string(in.Stage))) {
	case StageInterview:
		return StageInterview
	case StageExchanged:
		return StageExchanged
	case StageRejected:
		return StageRejected
	case StageRead:
		if strings.TrimSpace(string(in.InterviewTime)) != "" {
			return StageInterview
		}
		if in.ExchangedContact || in.ResumeSent {
			return StageExchanged
		}
		return StageRead
	case StageCommunicated:
		if strings.TrimSpace(string(in.InterviewTime)) != "" {
			return StageInterview
		}
		if in.ExchangedContact || in.ResumeSent {
			return StageExchanged
		}
		if strings.Contains(string(in.LastMessage), "[已读]") {
			return StageRead
		}
		return StageCommunicated
	}
	msg := strings.ToLower(string(in.LastMessage))
	if strings.TrimSpace(string(in.InterviewTime)) != "" || containsAny(msg, "已接受面试", "面试邀请", "待面试", "面试时间") {
		return StageInterview
	}
	if in.ExchangedContact || in.ResumeSent || containsAny(msg, "已交换微信", "已交换电话", "同意了您的微信", "同意了您的电话", "已发送简历", "发送了附件简历") {
		return StageExchanged
	}
	if strings.Contains(string(in.LastMessage), "[已读]") {
		return StageRead
	}
	if intent == IntentRejected {
		return StageRejected
	}
	return StageCommunicated
}

func (h *Handler) handleListChats(w http.ResponseWriter, r *http.Request) {
	stage := strings.TrimSpace(r.URL.Query().Get("stage"))
	onlyUnread := r.URL.Query().Get("unread") == "1"
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.store.ListChats(r.Context(), stage, onlyUnread, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"chats": list, "count": len(list)})
}

func (h *Handler) handleResolveChat(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_id"})
		return
	}
	var req struct {
		Stage string `json:"stage"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req)
	stage := strings.TrimSpace(req.Stage)
	if stage != "" {
		switch stage {
		case StageCommunicated, StageRead, StageExchanged, StageInterview, StageRejected:
		default:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_stage"})
			return
		}
	}
	if err := h.store.ResolveChat(r.Context(), id, stage); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Handler) handleMarkChatFollowupSent(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_id"})
		return
	}
	var req struct {
		Message string `json:"message"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024)).Decode(&req)
	if err := h.store.MarkChatFollowupSent(r.Context(), id, req.Message); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Handler) handleResetChatFollowups(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Stage string `json:"stage"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024)).Decode(&req)
	stage := strings.TrimSpace(req.Stage)
	if stage == "" {
		stage = StageCommunicated
	}
	n, err := h.store.ResetChatFollowups(r.Context(), stage)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "reset": n, "stage": stage})
}

func (h *Handler) handleListTasks(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.store.ListTasks(r.Context(), limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": list, "count": len(list)})
}

func (h *Handler) handleClaimTask(w http.ResponseWriter, r *http.Request) {
	circuit, err := h.store.GetCircuit(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if circuit.Open {
		writeJSON(w, http.StatusOK, map[string]any{
			"task":    nil,
			"blocked": "circuit_open",
			"reason":  circuit.Reason,
		})
		return
	}

	profile, err := h.store.GetProfile(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	todayCount, err := h.store.CountAppliedToday(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if profile.DailyApplyLimit > 0 && todayCount >= profile.DailyApplyLimit {
		writeJSON(w, http.StatusOK, map[string]any{
			"task":          nil,
			"blocked":       "daily_limit_reached",
			"applied_today": todayCount,
			"daily_limit":   profile.DailyApplyLimit,
		})
		return
	}

	task, err := h.store.ClaimNextTask(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"task":          task,
		"min_delay_sec": profile.MinDelaySec,
		"max_delay_sec": profile.MaxDelaySec,
		"applied_today": todayCount,
		"daily_limit":   profile.DailyApplyLimit,
	})
}

func (h *Handler) handleReportTask(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_id"})
		return
	}
	var req struct {
		Status string `json:"status"`
		Note   string `json:"note"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_json"})
		return
	}
	switch req.Status {
	case TaskSuccess, TaskSkipped, TaskFailed, TaskRiskPause:
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_status"})
		return
	}
	if err := h.store.ReportTask(r.Context(), id, req.Status, req.Note); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if req.Status == TaskRiskPause {
		now := time.Now()
		reason := firstNonEmpty(req.Note, "本机扩展检测到验证码或风控弹窗，已自动熔断")
		_ = h.store.SetCircuit(r.Context(), CircuitState{Open: true, Reason: reason, TrippedAt: &now})
		go h.notifier.Send(context.Background(), "BOSS 投递已触发风控熔断",
			"原因："+reason+"\n请在本机 Chrome 手动处理验证后，在 /job 看板点击「解除熔断」。")
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Handler) handleTripCircuit(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req)
	now := time.Now()
	reason := firstNonEmpty(req.Reason, "检测到验证码/风控异常，已手动或自动暂停投递")
	if err := h.store.SetCircuit(r.Context(), CircuitState{Open: true, Reason: reason, TrippedAt: &now}); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	go h.notifier.Send(context.Background(), "BOSS 风控熔断开启", reason)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "open": true})
}

func (h *Handler) handleResetCircuit(w http.ResponseWriter, r *http.Request) {
	if err := h.store.SetCircuit(r.Context(), CircuitState{Open: false}); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "open": false})
}

func fallbackExternalID(parts ...string) string {
	joined := strings.TrimSpace(strings.Join(parts, "|"))
	if strings.ReplaceAll(joined, "|", "") == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(joined))
	return "h_" + hex.EncodeToString(sum[:12])
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
