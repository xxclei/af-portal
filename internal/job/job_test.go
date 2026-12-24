package job

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestJobSyncScoreQueueAndCircuitBreaker(t *testing.T) {
	store := NewMemoryStore()
	h := NewHandler(store, Config{
		AdminPassword: "secret-password",
		APIToken:      "ext-token-123",
	})
	mux := http.NewServeMux()
	h.Register(mux)

	// 1. 未认证请求被 401 拒绝（含一键绑定接口）
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/job/api/stats", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/job/api/auth/binding", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /job/api/auth/binding without auth, got %d", rec.Code)
	}
	// 登录后可获取一键绑定 Token
	loginReq := httptest.NewRequest(http.MethodPost, "/job/api/auth/login", bytes.NewBufferString(`{"password":"secret-password"}`))
	loginRec := httptest.NewRecorder()
	mux.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK || len(loginRec.Result().Cookies()) == 0 {
		t.Fatalf("login failed: %d", loginRec.Code)
	}
	bindReq := httptest.NewRequest(http.MethodGet, "/job/api/auth/binding", nil)
	bindReq.AddCookie(loginRec.Result().Cookies()[0])
	bindRec := httptest.NewRecorder()
	mux.ServeHTTP(bindRec, bindReq)
	var bindResp struct {
		OK       bool   `json:"ok"`
		APIToken string `json:"api_token"`
	}
	_ = json.Unmarshal(bindRec.Body.Bytes(), &bindResp)
	if bindRec.Code != http.StatusOK || !bindResp.OK || bindResp.APIToken != "ext-token-123" {
		t.Fatalf("unexpected binding response: %d %+v", bindRec.Code, bindResp)
	}

	// 2. 通过 X-API-Token 同步岗位（含一个命中外包排除词 + 一个高匹配 Go/K8s + 一个已沟通过）
	syncPayload := `{
		"jobs": [
			{"external_id":"j1","title":"Go 云原生后端工程师","company":"星辰科技","salary_text":"25-40K","city":"杭州","hr_name":"张女士","hr_active":"刚刚活跃","job_url":"https://www.zhipin.com/job_detail/j1.html","description":"负责 Go 与 Kubernetes 分布式服务端开发"},
			{"external_id":"j2","title":"Java 驻场外包开发","company":"某某人力外包","salary_text":"15-20K","city":"杭州","hr_active":"今日活跃"},
			{"external_id":"j3","title":"高级 Golang 工程师","company":"云图","salary_text":"28-45K","already_chatted":true}
		]
	}`
	req := httptest.NewRequest(http.MethodPost, "/job/api/sync/jobs", bytes.NewBufferString(syncPayload))
	req.Header.Set("X-API-Token", "ext-token-123")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sync jobs expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// 检查待审批岗只有 j1（j2 被硬筛淘汰，j3 已沟通过）
	req = httptest.NewRequest(http.MethodGet, "/job/api/jobs?status=pending_review", nil)
	req.Header.Set("X-API-Token", "ext-token-123")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var listResp struct {
		Jobs []Job `json:"jobs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Jobs) != 1 || listResp.Jobs[0].ExternalID != "j1" || listResp.Jobs[0].AIScore < 70 {
		t.Fatalf("unexpected pending jobs: %+v", listResp.Jobs)
	}
	j1ID := listResp.Jobs[0].ID

	// 3. 同步「已沟通 / 已交换 / 约面」沟通进度（含数字毫秒时间戳 last_time_text 兼容性验证）
	chatPayload := `{
		"chats": [
			{"thread_key":"c1","company":"星辰科技","job_title":"Go 工程师","hr_name":"张女士","last_message":"已交换微信，发份简历看看","last_sender":"hr","exchanged_contact":true,"unread_count":1,"last_time_text":1766553120000},
			{"thread_key":"c2","company":"云图","job_title":"K8s 开发","hr_name":"李先生","last_message":"周四下午2点视频一面方便吗？","last_sender":"hr","interview_time":"12-26 14:00","unread_count":2,"last_time_text":"13:12"},
			{"thread_key":"c3","company":"普通公司","job_title":"后端","hr_name":"王女士","last_message":"您好，已打招呼","last_sender":"me","unread_count":0,"last_time_text":null}
		]
	}`
	req = httptest.NewRequest(http.MethodPost, "/job/api/sync/chats", bytes.NewBufferString(chatPayload))
	req.Header.Set("X-API-Token", "ext-token-123")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sync chats failed: %d %s", rec.Code, rec.Body.String())
	}

	// 核验漏斗统计：1 已沟通 / 1 已交换 / 1 已约面
	req = httptest.NewRequest(http.MethodGet, "/job/api/stats", nil)
	req.Header.Set("X-API-Token", "ext-token-123")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var st DashboardStats
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.CommunicatedCnt != 1 || st.ExchangedCnt != 1 || st.InterviewCnt != 1 || st.NeedHumanChats != 2 {
		t.Fatalf("unexpected funnel stats: %+v", st)
	}

	// 4. 人工入队 -> 扩展领取 -> 模拟遇到验证码触发 risk_paused -> 熔断器自动打开阻断后续领取
	req = httptest.NewRequest(http.MethodPost, "/job/api/jobs/1/queue", bytes.NewBufferString(`{"greeting":"定制开场白"}`))
	if j1ID != 1 {
		t.Fatalf("expected j1ID=1, got %d", j1ID)
	}
	req.Header.Set("X-API-Token", "ext-token-123")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("queue failed: %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/job/api/tasks/claim", nil)
	req.Header.Set("X-API-Token", "ext-token-123")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var claimResp struct {
		Task *ApplyTask `json:"task"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &claimResp)
	if claimResp.Task == nil || claimResp.Task.Greeting != "定制开场白" {
		t.Fatalf("expected claimed task, got %+v", claimResp)
	}

	// 上报遇到滑块验证 -> 应自动打开熔断器并将任务恢复为 queued
	req = httptest.NewRequest(http.MethodPost, "/job/api/tasks/1/report", bytes.NewBufferString(`{"status":"risk_paused","note":"检测到滑块验证弹窗"}`))
	req.Header.Set("X-API-Token", "ext-token-123")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("report risk_paused failed: %d", rec.Code)
	}

	// 再次领取应被 circuit_open 拦住
	req = httptest.NewRequest(http.MethodPost, "/job/api/tasks/claim", nil)
	req.Header.Set("X-API-Token", "ext-token-123")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var blockedResp struct {
		Blocked string `json:"blocked"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &blockedResp)
	if blockedResp.Blocked != "circuit_open" {
		t.Fatalf("expected circuit_open block, got %+v", blockedResp)
	}

	// 人工解除熔断后可重新领取并成功汇报
	req = httptest.NewRequest(http.MethodPost, "/job/api/circuit/reset", nil)
	req.Header.Set("X-API-Token", "ext-token-123")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("reset circuit failed: %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/job/api/tasks/claim", nil)
	req.Header.Set("X-API-Token", "ext-token-123")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	claimResp.Task = nil
	_ = json.Unmarshal(rec.Body.Bytes(), &claimResp)
	if claimResp.Task == nil {
		t.Fatalf("expected task re-claimable after circuit reset")
	}

	req = httptest.NewRequest(http.MethodPost, "/job/api/tasks/1/report", bytes.NewBufferString(`{"status":"success","note":"已打招呼"}`))
	req.Header.Set("X-API-Token", "ext-token-123")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("report success failed: %d", rec.Code)
	}
}

func TestDecodeBossFontAndCleanTitle(t *testing.T) {
	rawSal := "\uE032\uE036-\uE033\uE036K·\uE032\uE035薪"
	gotSal := DecodeBossFont(rawSal)
	if gotSal != "15-25K·14薪" {
		t.Fatalf("DecodeBossFont want 15-25K·14薪, got %q", gotSal)
	}
	lo, hi := ParseSalaryK(rawSal)
	if lo != 15 || hi != 25 {
		t.Fatalf("ParseSalaryK want 15,25 got %d,%d", lo, hi)
	}
	gotTitle := CleanJobTitle("平台工程师（Platform Infra）\uE032\uE039-\uE033\uE036K", "\uE032\uE039-\uE033\uE036K")
	if gotTitle != "平台工程师（Platform Infra）" {
		t.Fatalf("CleanJobTitle got %q", gotTitle)
	}
}

func TestSyncChatsSkipsEmptyGhostRows(t *testing.T) {
	store := NewMemoryStore()
	h := NewHandler(store, Config{
		APIToken: "tok-123",
	})
	mux := http.NewServeMux()
	h.Register(mux)

	body := `{"chats":[
		{"thread_key":"630231269","last_time_text":"12-24 15:41"},
		{"thread_key":"enc-boss-1","company":"字节跳动","hr_name":"张女士","stage":"read","last_time_text":"12-24 15:41"}
	]}`
	req := httptest.NewRequest(http.MethodPost, "/job/api/sync/chats", bytes.NewBufferString(body))
	req.Header.Set("X-API-Token", "tok-123")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sync chats failed: %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Synced int `json:"synced"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Synced != 1 {
		t.Fatalf("expected 1 real chat synced (skipping ghost uid row), got %d", resp.Synced)
	}
}

func TestResolveChatPersistsUntilNewHRMessage(t *testing.T) {
	store := NewMemoryStore()
	h := NewHandler(store, Config{APIToken: "tok-123"})
	mux := http.NewServeMux()
	h.Register(mux)

	syncChat := func(payload string) {
		req := httptest.NewRequest(http.MethodPost, "/job/api/sync/chats", bytes.NewBufferString(payload))
		req.Header.Set("X-API-Token", "tok-123")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("sync failed: %d %s", rec.Code, rec.Body.String())
		}
	}
	getFirst := func() ChatThread {
		chats, err := store.ListChats(t.Context(), "all", false, 10)
		if err != nil || len(chats) != 1 {
			t.Fatalf("expected 1 chat, got %d err=%v", len(chats), err)
		}
		return chats[0]
	}

	// 1. HR sends interview invite -> need_human = true
	syncChat(`{"chats":[{"thread_key":"hr-1","company":"泛联信息","hr_name":"廖女士","last_sender":"hr","last_message":"请问最近在成都吗？我们面试需要到现场哦","last_time_text":"12-08 11:09","unread_count":1}]}`)
	c := getFirst()
	if !c.NeedHuman {
		t.Fatalf("expected need_human=true initially")
	}

	// 2. User marks resolved -> need_human = false
	req := httptest.NewRequest(http.MethodPost, "/job/api/chats/1/resolve", bytes.NewBufferString(`{}`))
	req.Header.Set("X-API-Token", "tok-123")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("resolve failed: %d", rec.Code)
	}
	if getFirst().NeedHuman {
		t.Fatalf("expected need_human=false after resolve")
	}

	// 3. Re-syncing the SAME message must NOT re-trigger need_human or unread
	syncChat(`{"chats":[{"thread_key":"hr-1","company":"泛联信息","hr_name":"廖女士","last_sender":"hr","last_message":"请问最近在成都吗？我们面试需要到现场哦","last_time_text":"12-08 11:09","unread_count":1}]}`)
	c = getFirst()
	if c.NeedHuman || c.UnreadCount != 0 {
		t.Fatalf("expected resolved chat to stay resolved on same message, got need_human=%v unread=%d", c.NeedHuman, c.UnreadCount)
	}

	// 4. HR sends a BRAND NEW reply -> need_human flips back to true!
	syncChat(`{"chats":[{"thread_key":"hr-1","company":"泛联信息","hr_name":"廖女士","last_sender":"hr","last_message":"好的，那明天下午两点方便吗？","last_time_text":"12-24 16:30","unread_count":1}]}`)
	c = getFirst()
	if !c.NeedHuman {
		t.Fatalf("expected need_human=true after HR sends a new message")
	}

	// 5. Mark followup sent -> sets followup_sent_at and persists across same-message sync
	fuReq := httptest.NewRequest(http.MethodPost, "/job/api/chats/1/followup-sent", bytes.NewBufferString(`{"message":"您好！方便的话我可以先发一份完整简历"}`))
	fuReq.Header.Set("X-API-Token", "tok-123")
	fuRec := httptest.NewRecorder()
	mux.ServeHTTP(fuRec, fuReq)
	if fuRec.Code != http.StatusOK {
		t.Fatalf("mark followup sent failed: %d %s", fuRec.Code, fuRec.Body.String())
	}
	if getFirst().FollowupSentAt == nil {
		t.Fatalf("expected followup_sent_at to be set")
	}

	// 6. Reset followups for that stage -> clears followup_sent_at
	resetReq := httptest.NewRequest(http.MethodPost, "/job/api/chats/reset-followup", bytes.NewBufferString(`{"stage":"all"}`))
	resetReq.Header.Set("X-API-Token", "tok-123")
	resetRec := httptest.NewRecorder()
	mux.ServeHTTP(resetRec, resetReq)
	if resetRec.Code != http.StatusOK {
		t.Fatalf("reset followup failed: %d %s", resetRec.Code, resetRec.Body.String())
	}
	if getFirst().FollowupSentAt != nil {
		t.Fatalf("expected followup_sent_at to be cleared after reset")
	}
}
