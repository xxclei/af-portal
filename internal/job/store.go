package job

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

var ErrNotFound = errors.New("record not found")

// Store 定义求职助手持久化契约，支持 MySQL（生产）与内存（测试/本地预览）。
type Store interface {
	BackendName() string
	Ping(ctx context.Context) error
	GetProfile(ctx context.Context) (Profile, error)
	SaveProfile(ctx context.Context, p Profile) error

	UpsertJob(ctx context.Context, j Job) (Job, bool, error)
	UpdateJobScore(ctx context.Context, id int64, status, filterReason string, score int, aiReason, aiGreeting, scoredBy string) error
	UpdateJobStatus(ctx context.Context, id int64, status string) error
	GetJob(ctx context.Context, id int64) (Job, error)
	ListJobs(ctx context.Context, statusFilter, query string, minScore int, limit int) ([]Job, error)

	UpsertChat(ctx context.Context, c ChatThread) (ChatThread, bool, error)
	ResolveChat(ctx context.Context, id int64, stage string) error
	MarkChatFollowupSent(ctx context.Context, id int64, message string) error
	ResetChatFollowups(ctx context.Context, stage string) (int64, error)
	ListChats(ctx context.Context, stageFilter string, onlyUnread bool, limit int) ([]ChatThread, error)

	EnqueueApply(ctx context.Context, jobID int64, greeting string) (ApplyTask, error)
	ClaimNextTask(ctx context.Context) (*ApplyTask, error)
	ReportTask(ctx context.Context, taskID int64, status, note string) error
	ListTasks(ctx context.Context, limit int) ([]ApplyTask, error)
	CountAppliedToday(ctx context.Context) (int, error)

	GetCircuit(ctx context.Context) (CircuitState, error)
	SetCircuit(ctx context.Context, state CircuitState) error
	GetStats(ctx context.Context) (DashboardStats, error)
}

// -------------------- 内存存储（单测 & 无 MySQL 本地预览） --------------------

type MemoryStore struct {
	mu         sync.Mutex
	profile    Profile
	circuit    CircuitState
	nextJobID  int64
	nextChatID int64
	nextTaskID int64
	jobs       map[int64]*Job
	jobsByExt  map[string]int64
	chats      map[int64]*ChatThread
	chatsByKey map[string]int64
	tasks      map[int64]*ApplyTask
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		profile:    DefaultProfile(),
		nextJobID:  1,
		nextChatID: 1,
		nextTaskID: 1,
		jobs:       make(map[int64]*Job),
		jobsByExt:  make(map[string]int64),
		chats:      make(map[int64]*ChatThread),
		chatsByKey: make(map[string]int64),
		tasks:      make(map[int64]*ApplyTask),
	}
}

func (m *MemoryStore) BackendName() string        { return "memory" }
func (m *MemoryStore) Ping(context.Context) error { return nil }

func (m *MemoryStore) GetProfile(context.Context) (Profile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.profile, nil
}

func (m *MemoryStore) SaveProfile(_ context.Context, p Profile) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p.UpdatedAt = time.Now()
	m.profile = p
	return nil
}

func (m *MemoryStore) UpsertJob(_ context.Context, in Job) (Job, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if id, ok := m.jobsByExt[in.ExternalID]; ok {
		cur := m.jobs[id]
		if in.Title != "" {
			cur.Title = in.Title
		}
		if in.Company != "" {
			cur.Company = in.Company
		}
		if in.CompanyScale != "" {
			cur.CompanyScale = in.CompanyScale
		}
		if in.SalaryText != "" {
			cur.SalaryText = in.SalaryText
			cur.SalaryMinK = in.SalaryMinK
			cur.SalaryMaxK = in.SalaryMaxK
		}
		if in.City != "" {
			cur.City = in.City
		}
		if in.Experience != "" {
			cur.Experience = in.Experience
		}
		if in.Degree != "" {
			cur.Degree = in.Degree
		}
		if in.HRName != "" {
			cur.HRName = in.HRName
		}
		if in.HRTitle != "" {
			cur.HRTitle = in.HRTitle
		}
		if in.HRActive != "" {
			cur.HRActive = in.HRActive
		}
		if in.JobURL != "" {
			cur.JobURL = in.JobURL
		}
		if len(in.Description) > len(cur.Description) {
			cur.Description = in.Description
		}
		if in.Tags != "" {
			cur.Tags = in.Tags
		}
		cur.UpdatedAt = now
		return *cur, false, nil
	}

	in.ID = m.nextJobID
	m.nextJobID++
	if in.Status == "" {
		in.Status = StatusNew
	}
	in.CreatedAt = now
	in.UpdatedAt = now
	cp := in
	m.jobs[in.ID] = &cp
	m.jobsByExt[in.ExternalID] = in.ID
	return cp, true, nil
}

func (m *MemoryStore) UpdateJobScore(_ context.Context, id int64, status, filterReason string, score int, aiReason, aiGreeting, scoredBy string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.jobs[id]
	if !ok {
		return ErrNotFound
	}
	// 不覆盖已经进入投递流程或已投递的岗位状态
	if cur.Status == StatusNew || cur.Status == StatusPendingReview || cur.Status == StatusFilteredOut {
		cur.Status = status
	}
	cur.FilterReason = filterReason
	cur.AIScore = score
	cur.AIReason = aiReason
	if aiGreeting != "" {
		cur.AIGreeting = aiGreeting
	}
	cur.ScoredBy = scoredBy
	cur.UpdatedAt = time.Now()
	return nil
}

func (m *MemoryStore) UpdateJobStatus(_ context.Context, id int64, status string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.jobs[id]
	if !ok {
		return ErrNotFound
	}
	cur.Status = status
	now := time.Now()
	if status == StatusApplied && cur.AppliedAt == nil {
		cur.AppliedAt = &now
	}
	cur.UpdatedAt = now
	return nil
}

func (m *MemoryStore) GetJob(_ context.Context, id int64) (Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.jobs[id]
	if !ok {
		return Job{}, ErrNotFound
	}
	return *cur, nil
}

func (m *MemoryStore) ListJobs(_ context.Context, statusFilter, query string, minScore int, limit int) ([]Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]Job, 0, len(m.jobs))
	for _, j := range m.jobs {
		if statusFilter != "" && statusFilter != "all" && j.Status != statusFilter {
			continue
		}
		if minScore > 0 && j.AIScore < minScore {
			continue
		}
		if q != "" {
			hay := strings.ToLower(j.Title + " " + j.Company + " " + j.City + " " + j.Tags + " " + j.Description)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, *j)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AIScore != out[j].AIScore {
			return out[i].AIScore > out[j].AIScore
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemoryStore) UpsertChat(_ context.Context, in ChatThread) (ChatThread, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if in.Stage == "" {
		in.Stage = StageCommunicated
	}
	if id, ok := m.chatsByKey[in.ThreadKey]; ok {
		cur := m.chats[id]
		effMsg := firstNonEmpty(in.LastMessage, cur.LastMessage)
		effTime := firstNonEmpty(in.LastTimeText, cur.LastTimeText)
		effSig := chatMessageSig(effMsg, effTime)
		effNeedHuman := in.NeedHuman
		effUnread := in.UnreadCount
		effResolvedSig := cur.ResolvedSig
		if cur.ResolvedSig != "" {
			hrSentNew := in.LastSender != "me" && effSig != cur.ResolvedSig && (strings.TrimSpace(in.LastMessage) != "" || in.UnreadCount > 0)
			if hrSentNew {
				effResolvedSig = ""
				effNeedHuman = in.NeedHuman || in.LastSender == "hr" || in.UnreadCount > 0
			} else {
				effNeedHuman = false
				effUnread = 0
			}
		}
		changed := cur.LastMessage != effMsg || cur.UnreadCount != effUnread || cur.Stage != mergeStage(cur.Stage, in.Stage)
		cur.JobExternalID = firstNonEmpty(in.JobExternalID, cur.JobExternalID)
		cur.JobTitle = firstNonEmpty(in.JobTitle, cur.JobTitle)
		cur.Company = firstNonEmpty(in.Company, cur.Company)
		cur.SalaryText = firstNonEmpty(in.SalaryText, cur.SalaryText)
		cur.City = firstNonEmpty(in.City, cur.City)
		cur.JobURL = firstNonEmpty(in.JobURL, cur.JobURL)
		cur.HRName = firstNonEmpty(in.HRName, cur.HRName)
		cur.HRTitle = firstNonEmpty(in.HRTitle, cur.HRTitle)
		cur.Stage = mergeStage(cur.Stage, in.Stage)
		cur.ExchangedContact = cur.ExchangedContact || in.ExchangedContact
		cur.ResumeSent = cur.ResumeSent || in.ResumeSent
		cur.InterviewTime = firstNonEmpty(in.InterviewTime, cur.InterviewTime)
		cur.LastMessage = effMsg
		cur.LastSender = firstNonEmpty(in.LastSender, cur.LastSender)
		cur.UnreadCount = effUnread
		cur.LastTimeText = effTime
		if cur.ReadTimeText == "" && stageRank(cur.Stage) >= stageRank(StageRead) {
			cur.ReadTimeText = firstNonEmpty(in.ReadTimeText, now.In(chinaTZ).Format("01-02 15:04"))
		}
		cur.Intent = in.Intent
		cur.SuggestedReply = in.SuggestedReply
		cur.NeedHuman = effNeedHuman
		cur.ResolvedSig = effResolvedSig
		if in.LastSender == "hr" && effMsg != "" && effMsg != cur.LastMessage {
			cur.FollowupSentAt = nil
		}
		cur.UpdatedAt = now
		return *cur, changed, nil
	}
	in.ID = m.nextChatID
	m.nextChatID++
	in.CreatedAt = now
	in.UpdatedAt = now
	if in.ReadTimeText == "" && stageRank(in.Stage) >= stageRank(StageRead) {
		in.ReadTimeText = now.In(chinaTZ).Format("01-02 15:04")
	}
	cp := in
	m.chats[in.ID] = &cp
	m.chatsByKey[in.ThreadKey] = in.ID
	return cp, true, nil
}

func (m *MemoryStore) ResolveChat(_ context.Context, id int64, stage string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.chats[id]
	if !ok {
		return ErrNotFound
	}
	cur.NeedHuman = false
	cur.UnreadCount = 0
	cur.ResolvedSig = chatMessageSig(cur.LastMessage, cur.LastTimeText)
	if stage != "" {
		cur.Stage = stage
		if cur.ReadTimeText == "" && stageRank(stage) >= stageRank(StageRead) {
			cur.ReadTimeText = time.Now().In(chinaTZ).Format("01-02 15:04")
		}
	}
	cur.UpdatedAt = time.Now()
	return nil
}

func (m *MemoryStore) MarkChatFollowupSent(_ context.Context, id int64, message string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.chats[id]
	if !ok {
		return ErrNotFound
	}
	now := time.Now()
	cur.FollowupSentAt = &now
	if strings.TrimSpace(message) != "" {
		cur.LastMessage = strings.TrimSpace(message)
	}
	cur.LastSender = "me"
	cur.LastTimeText = now.In(chinaTZ).Format("01-02 15:04")
	cur.UpdatedAt = now
	return nil
}

func (m *MemoryStore) ResetChatFollowups(_ context.Context, stage string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, c := range m.chats {
		if stage != "" && stage != "all" && c.Stage != stage {
			continue
		}
		if c.FollowupSentAt != nil {
			c.FollowupSentAt = nil
			n++
		}
	}
	return n, nil
}

func (m *MemoryStore) ListChats(_ context.Context, stageFilter string, onlyUnread bool, limit int) ([]ChatThread, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ChatThread, 0, len(m.chats))
	for _, c := range m.chats {
		if stageFilter != "" && stageFilter != "all" && c.Stage != stageFilter {
			continue
		}
		if onlyUnread && c.UnreadCount <= 0 {
			continue
		}
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool {
		if stageRank(out[i].Stage) != stageRank(out[j].Stage) {
			return stageRank(out[i].Stage) > stageRank(out[j].Stage)
		}
		if out[i].NeedHuman != out[j].NeedHuman {
			return out[i].NeedHuman
		}
		if (out[i].UnreadCount > 0) != (out[j].UnreadCount > 0) {
			return out[i].UnreadCount > 0
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemoryStore) EnqueueApply(_ context.Context, jobID int64, greeting string) (ApplyTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[jobID]
	if !ok {
		return ApplyTask{}, ErrNotFound
	}
	// 防重复入队：如果已有排队中/执行中/已成功任务，直接返回已有任务
	for _, t := range m.tasks {
		if t.JobID == jobID && (t.Status == TaskQueued || t.Status == TaskRunning || t.Status == TaskSuccess) {
			return *t, nil
		}
	}
	if strings.TrimSpace(greeting) == "" {
		greeting = j.AIGreeting
	}
	task := ApplyTask{
		ID:            m.nextTaskID,
		JobID:         j.ID,
		JobExternalID: j.ExternalID,
		JobTitle:      j.Title,
		Company:       j.Company,
		JobURL:        j.JobURL,
		Greeting:      greeting,
		Status:        TaskQueued,
		CreatedAt:     time.Now(),
	}
	m.nextTaskID++
	cp := task
	m.tasks[task.ID] = &cp
	j.Status = StatusQueued
	j.AIGreeting = greeting
	j.UpdatedAt = time.Now()
	return cp, nil
}

func (m *MemoryStore) ClaimNextTask(_ context.Context) (*ApplyTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var chosen *ApplyTask
	for _, t := range m.tasks {
		if t.Status != TaskQueued {
			continue
		}
		if chosen == nil || t.ID < chosen.ID {
			chosen = t
		}
	}
	if chosen == nil {
		return nil, nil
	}
	chosen.Status = TaskRunning
	cp := *chosen
	return &cp, nil
}

func (m *MemoryStore) ReportTask(_ context.Context, taskID int64, status, note string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok {
		return ErrNotFound
	}
	now := time.Now()
	t.Status = status
	t.ResultNote = note
	t.ExecutedAt = &now
	if j, ok := m.jobs[t.JobID]; ok {
		switch status {
		case TaskSuccess, TaskSkipped:
			j.Status = StatusApplied
			j.AppliedAt = &now
		case TaskRiskPause:
			// 风控暂停时把任务恢复为 queued，待人工解除熔断后继续
			t.Status = TaskQueued
			t.ExecutedAt = nil
			j.Status = StatusQueued
		case TaskFailed:
			j.Status = StatusPendingReview
		}
		j.UpdatedAt = now
	}
	return nil
}

func (m *MemoryStore) ListTasks(_ context.Context, limit int) ([]ApplyTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ApplyTask, 0, len(m.tasks))
	for _, t := range m.tasks {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func isTodayChatTime(s string, now time.Time) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	// BOSS 今日消息常见格式："13:12"（纯 HH:MM）、"12-24 13:12"、"2026-12-24 ..."、"今天 ..."
	if len(s) == 5 && s[2] == ':' && s[0] >= '0' && s[0] <= '2' {
		return true
	}
	t := now.In(chinaTZ)
	mmdd := t.Format("01-02")
	ymd := t.Format("2006-01-02")
	return strings.HasPrefix(s, mmdd) || strings.HasPrefix(s, ymd) || strings.HasPrefix(s, "今天") || strings.Contains(s, "刚刚")
}

func (m *MemoryStore) CountAppliedToday(_ context.Context) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().In(chinaTZ)
	y, mo, d := now.Date()
	autoToday := 0
	for _, t := range m.tasks {
		if t.Status == TaskSuccess && t.ExecutedAt != nil {
			ty, tm, td := t.ExecutedAt.In(chinaTZ).Date()
			if ty == y && tm == mo && td == d {
				autoToday++
			}
		}
	}
	chatToday := 0
	for _, c := range m.chats {
		if isTodayChatTime(c.LastTimeText, now) {
			chatToday++
		}
	}
	if chatToday > autoToday {
		return chatToday, nil
	}
	return autoToday, nil
}

func (m *MemoryStore) GetCircuit(_ context.Context) (CircuitState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.circuit, nil
}

func (m *MemoryStore) SetCircuit(_ context.Context, state CircuitState) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.circuit = state
	return nil
}

func (m *MemoryStore) GetStats(ctx context.Context) (DashboardStats, error) {
	today, _ := m.CountAppliedToday(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	st := DashboardStats{
		TotalJobs:      len(m.jobs),
		AppliedToday:   today,
		DailyLimit:     m.profile.DailyApplyLimit,
		Circuit:        m.circuit,
		StorageBackend: "memory",
	}
	for _, j := range m.jobs {
		switch j.Status {
		case StatusPendingReview, StatusNew:
			st.PendingReview++
		case StatusApplied, StatusReplied, StatusInterview:
			st.AppliedTotal++
		}
	}
	if len(m.chats) > st.AppliedTotal {
		st.AppliedTotal = len(m.chats)
	}
	for _, t := range m.tasks {
		if t.Status == TaskQueued || t.Status == TaskRunning {
			st.QueuedTasks++
		}
	}
	for _, c := range m.chats {
		switch c.Stage {
		case StageInterview:
			st.InterviewCnt++
		case StageExchanged:
			st.ExchangedCnt++
		case StageRead:
			st.ReadCnt++
		case StageCommunicated:
			st.CommunicatedCnt++
		}
		if c.UnreadCount > 0 {
			st.UnreadChats++
		}
		if c.NeedHuman {
			st.NeedHumanChats++
		}
	}
	return st, nil
}

// -------------------- MySQL 8 存储（生产连 k8s-4 :3306） --------------------

type MySQLStore struct {
	db *sql.DB
}

// NewMySQLStore 连接 MySQL 8 并自动初始化全部表结构。
func NewMySQLStore(ctx context.Context, dsn string) (*MySQLStore, error) {
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, fmt.Errorf("open mysql: %w", err)
	}
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(30 * time.Minute)

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping mysql: %w", err)
	}

	s := &MySQLStore{db: db}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *MySQLStore) Close() error                   { return s.db.Close() }
func (s *MySQLStore) BackendName() string            { return "mysql" }
func (s *MySQLStore) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

func (s *MySQLStore) migrate(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS user_profile (
			id TINYINT PRIMARY KEY,
			resume_md MEDIUMTEXT NOT NULL,
			search_city VARCHAR(64) NOT NULL DEFAULT '成都',
			search_job_type VARCHAR(32) NOT NULL DEFAULT 'all',
			search_pages INT NOT NULL DEFAULT 2,
			search_limit INT NOT NULL DEFAULT 60,
			target_keywords VARCHAR(512) NOT NULL DEFAULT '',
			exclude_keywords VARCHAR(512) NOT NULL DEFAULT '',
			blacklist_company VARCHAR(512) NOT NULL DEFAULT '',
			min_salary_k INT NOT NULL DEFAULT 0,
			require_active_hr BOOLEAN NOT NULL DEFAULT TRUE,
			auto_queue_score INT NOT NULL DEFAULT 0,
			daily_apply_limit INT NOT NULL DEFAULT 30,
			min_delay_sec INT NOT NULL DEFAULT 15,
			max_delay_sec INT NOT NULL DEFAULT 35,
			greeting_template TEXT NOT NULL,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;`,

		`CREATE TABLE IF NOT EXISTS jobs (
			id BIGINT AUTO_INCREMENT PRIMARY KEY,
			external_id VARCHAR(128) NOT NULL UNIQUE,
			title VARCHAR(200) NOT NULL DEFAULT '',
			company VARCHAR(200) NOT NULL DEFAULT '',
			company_scale VARCHAR(64) NOT NULL DEFAULT '',
			salary_text VARCHAR(64) NOT NULL DEFAULT '',
			salary_min_k INT NOT NULL DEFAULT 0,
			salary_max_k INT NOT NULL DEFAULT 0,
			city VARCHAR(64) NOT NULL DEFAULT '',
			experience VARCHAR(64) NOT NULL DEFAULT '',
			degree VARCHAR(64) NOT NULL DEFAULT '',
			hr_name VARCHAR(64) NOT NULL DEFAULT '',
			hr_title VARCHAR(100) NOT NULL DEFAULT '',
			hr_active VARCHAR(64) NOT NULL DEFAULT '',
			job_url VARCHAR(512) NOT NULL DEFAULT '',
			description MEDIUMTEXT NOT NULL,
			tags VARCHAR(512) NOT NULL DEFAULT '',
			status VARCHAR(32) NOT NULL DEFAULT 'new',
			filter_reason VARCHAR(255) NOT NULL DEFAULT '',
			ai_score INT NOT NULL DEFAULT 0,
			ai_reason TEXT NOT NULL,
			ai_greeting TEXT NOT NULL,
			scored_by VARCHAR(32) NOT NULL DEFAULT '',
			applied_at TIMESTAMP NULL DEFAULT NULL,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
			INDEX idx_jobs_status_score (status, ai_score DESC),
			INDEX idx_jobs_updated (updated_at DESC)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;`,

		`CREATE TABLE IF NOT EXISTS chat_threads (
			id BIGINT AUTO_INCREMENT PRIMARY KEY,
			thread_key VARCHAR(160) NOT NULL UNIQUE,
			job_external_id VARCHAR(128) NOT NULL DEFAULT '',
			job_title VARCHAR(200) NOT NULL DEFAULT '',
			company VARCHAR(200) NOT NULL DEFAULT '',
			salary_text VARCHAR(64) NOT NULL DEFAULT '',
			city VARCHAR(64) NOT NULL DEFAULT '',
			job_url VARCHAR(512) NOT NULL DEFAULT '',
			hr_name VARCHAR(64) NOT NULL DEFAULT '',
			hr_title VARCHAR(100) NOT NULL DEFAULT '',
			stage VARCHAR(32) NOT NULL DEFAULT 'communicated',
			exchanged_contact BOOLEAN NOT NULL DEFAULT FALSE,
			resume_sent BOOLEAN NOT NULL DEFAULT FALSE,
			interview_time VARCHAR(128) NOT NULL DEFAULT '',
			last_message TEXT NOT NULL,
			last_sender VARCHAR(16) NOT NULL DEFAULT 'unknown',
			unread_count INT NOT NULL DEFAULT 0,
			intent VARCHAR(32) NOT NULL DEFAULT 'normal',
			suggested_reply TEXT NOT NULL,
			need_human BOOLEAN NOT NULL DEFAULT FALSE,
			resolved_sig VARCHAR(64) NOT NULL DEFAULT '',
			last_time_text VARCHAR(64) NOT NULL DEFAULT '',
			read_time_text VARCHAR(64) NOT NULL DEFAULT '',
			followup_sent_at TIMESTAMP NULL DEFAULT NULL,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
			INDEX idx_chats_stage (stage, updated_at DESC),
			INDEX idx_chats_unread (unread_count, updated_at DESC)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;`,

		`CREATE TABLE IF NOT EXISTS apply_tasks (
			id BIGINT AUTO_INCREMENT PRIMARY KEY,
			job_id BIGINT NOT NULL,
			job_external_id VARCHAR(128) NOT NULL,
			job_title VARCHAR(200) NOT NULL DEFAULT '',
			company VARCHAR(200) NOT NULL DEFAULT '',
			job_url VARCHAR(512) NOT NULL DEFAULT '',
			greeting TEXT NOT NULL,
			status VARCHAR(32) NOT NULL DEFAULT 'queued',
			result_note VARCHAR(512) NOT NULL DEFAULT '',
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			executed_at TIMESTAMP NULL DEFAULT NULL,
			INDEX idx_tasks_status_id (status, id ASC),
			INDEX idx_tasks_job_id (job_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;`,

		`CREATE TABLE IF NOT EXISTS system_state (
			k VARCHAR(64) PRIMARY KEY,
			v TEXT NOT NULL,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;`,
	}

	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate mysql: %w", err)
		}
	}

	// 平滑补列（兼容已建好的旧 user_profile 与 chat_threads 表）
	for _, col := range []struct {
		table string
		name  string
		ddl   string
	}{
		{"user_profile", "search_city", "ALTER TABLE user_profile ADD COLUMN search_city VARCHAR(64) NOT NULL DEFAULT '成都' AFTER resume_md"},
		{"user_profile", "search_job_type", "ALTER TABLE user_profile ADD COLUMN search_job_type VARCHAR(32) NOT NULL DEFAULT 'all' AFTER search_city"},
		{"user_profile", "search_pages", "ALTER TABLE user_profile ADD COLUMN search_pages INT NOT NULL DEFAULT 2 AFTER search_job_type"},
		{"user_profile", "search_limit", "ALTER TABLE user_profile ADD COLUMN search_limit INT NOT NULL DEFAULT 60 AFTER search_pages"},
		{"chat_threads", "read_time_text", "ALTER TABLE chat_threads ADD COLUMN read_time_text VARCHAR(64) NOT NULL DEFAULT '' AFTER last_time_text"},
		{"chat_threads", "resolved_sig", "ALTER TABLE chat_threads ADD COLUMN resolved_sig VARCHAR(64) NOT NULL DEFAULT '' AFTER need_human"},
		{"chat_threads", "followup_sent_at", "ALTER TABLE chat_threads ADD COLUMN followup_sent_at TIMESTAMP NULL DEFAULT NULL AFTER read_time_text"},
		{"chat_threads", "created_at", "ALTER TABLE chat_threads ADD COLUMN created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP AFTER read_time_text"},
	} {
		var cnt int
		if err := s.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ?`,
			col.table, col.name).Scan(&cnt); err == nil && cnt == 0 {
			if _, err := s.db.ExecContext(ctx, col.ddl); err != nil {
				return fmt.Errorf("add column %s.%s: %w", col.table, col.name, err)
			}
		}
	}

	// 确保存在 id=1 默认配置行
	def := DefaultProfile()
	_, err := s.db.ExecContext(ctx,
		`INSERT IGNORE INTO user_profile
		(id, resume_md, search_city, search_job_type, search_pages, search_limit, target_keywords, exclude_keywords, blacklist_company, min_salary_k, require_active_hr, auto_queue_score, daily_apply_limit, min_delay_sec, max_delay_sec, greeting_template)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		def.ResumeMD, def.SearchCity, def.SearchJobType, def.SearchPages, def.SearchLimit, def.TargetKeywords, def.ExcludeKeywords, def.BlacklistCompany,
		def.MinSalaryK, def.RequireActiveHR, def.AutoQueueScore, def.DailyApplyLimit,
		def.MinDelaySec, def.MaxDelaySec, def.GreetingTemplate,
	)
	return err
}

func (s *MySQLStore) GetProfile(ctx context.Context) (Profile, error) {
	var p Profile
	err := s.db.QueryRowContext(ctx,
		`SELECT resume_md, search_city, search_job_type, search_pages, search_limit, target_keywords, exclude_keywords, blacklist_company, min_salary_k,
		        require_active_hr, auto_queue_score, daily_apply_limit, min_delay_sec, max_delay_sec,
		        greeting_template, updated_at
		 FROM user_profile WHERE id = 1`).
		Scan(&p.ResumeMD, &p.SearchCity, &p.SearchJobType, &p.SearchPages, &p.SearchLimit, &p.TargetKeywords, &p.ExcludeKeywords, &p.BlacklistCompany, &p.MinSalaryK,
			&p.RequireActiveHR, &p.AutoQueueScore, &p.DailyApplyLimit, &p.MinDelaySec, &p.MaxDelaySec,
			&p.GreetingTemplate, &p.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultProfile(), nil
	}
	if p.SearchCity == "" {
		p.SearchCity = "成都"
	}
	if p.SearchJobType == "" {
		p.SearchJobType = "all"
	}
	if p.SearchPages <= 0 {
		p.SearchPages = 2
	}
	if p.SearchLimit <= 0 {
		p.SearchLimit = 60
	}
	return p, err
}

func (s *MySQLStore) SaveProfile(ctx context.Context, p Profile) error {
	if strings.TrimSpace(p.SearchCity) == "" {
		p.SearchCity = "成都"
	}
	switch p.SearchJobType {
	case "intern", "fulltime", "campus", "all":
	default:
		p.SearchJobType = "all"
	}
	if p.SearchPages <= 0 {
		p.SearchPages = 2
	}
	if p.SearchLimit < 10 {
		p.SearchLimit = 60
	}
	if p.SearchLimit > 500 {
		p.SearchLimit = 500
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO user_profile
		(id, resume_md, search_city, search_job_type, search_pages, search_limit, target_keywords, exclude_keywords, blacklist_company, min_salary_k, require_active_hr, auto_queue_score, daily_apply_limit, min_delay_sec, max_delay_sec, greeting_template)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
		resume_md=VALUES(resume_md), search_city=VALUES(search_city), search_job_type=VALUES(search_job_type),
		search_pages=VALUES(search_pages), search_limit=VALUES(search_limit),
		target_keywords=VALUES(target_keywords), exclude_keywords=VALUES(exclude_keywords),
		blacklist_company=VALUES(blacklist_company), min_salary_k=VALUES(min_salary_k),
		require_active_hr=VALUES(require_active_hr), auto_queue_score=VALUES(auto_queue_score),
		daily_apply_limit=VALUES(daily_apply_limit), min_delay_sec=VALUES(min_delay_sec),
		max_delay_sec=VALUES(max_delay_sec), greeting_template=VALUES(greeting_template)`,
		p.ResumeMD, p.SearchCity, p.SearchJobType, p.SearchPages, p.SearchLimit, p.TargetKeywords, p.ExcludeKeywords, p.BlacklistCompany,
		p.MinSalaryK, p.RequireActiveHR, p.AutoQueueScore, p.DailyApplyLimit,
		p.MinDelaySec, p.MaxDelaySec, p.GreetingTemplate,
	)
	return err
}

func (s *MySQLStore) UpsertJob(ctx context.Context, j Job) (Job, bool, error) {
	if j.Status == "" {
		j.Status = StatusNew
	}
	var existingID int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM jobs WHERE external_id = ?`, j.ExternalID).Scan(&existingID)
	isNew := errors.Is(err, sql.ErrNoRows)
	if err != nil && !isNew {
		return Job{}, false, err
	}

	if isNew {
		res, err := s.db.ExecContext(ctx,
			`INSERT INTO jobs
			(external_id, title, company, company_scale, salary_text, salary_min_k, salary_max_k, city, experience, degree, hr_name, hr_title, hr_active, job_url, description, tags, status, filter_reason, ai_score, ai_reason, ai_greeting, scored_by)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', 0, '', '', '')`,
			j.ExternalID, j.Title, j.Company, j.CompanyScale, j.SalaryText, j.SalaryMinK, j.SalaryMaxK,
			j.City, j.Experience, j.Degree, j.HRName, j.HRTitle, j.HRActive, j.JobURL, j.Description, j.Tags, j.Status,
		)
		if err != nil {
			return Job{}, false, err
		}
		id, _ := res.LastInsertId()
		saved, err := s.GetJob(ctx, id)
		return saved, true, err
	}

	_, err = s.db.ExecContext(ctx,
		`UPDATE jobs SET
			title = IF(? <> '', ?, title),
			company = IF(? <> '', ?, company),
			company_scale = IF(? <> '', ?, company_scale),
			salary_text = IF(? <> '', ?, salary_text),
			salary_min_k = IF(? > 0, ?, salary_min_k),
			salary_max_k = IF(? > 0, ?, salary_max_k),
			city = IF(? <> '', ?, city),
			experience = IF(? <> '', ?, experience),
			degree = IF(? <> '', ?, degree),
			hr_name = IF(? <> '', ?, hr_name),
			hr_title = IF(? <> '', ?, hr_title),
			hr_active = IF(? <> '', ?, hr_active),
			job_url = IF(? <> '', ?, job_url),
			description = IF(CHAR_LENGTH(?) > CHAR_LENGTH(description), ?, description),
			tags = IF(? <> '', ?, tags)
		 WHERE id = ?`,
		j.Title, j.Title, j.Company, j.Company, j.CompanyScale, j.CompanyScale,
		j.SalaryText, j.SalaryText, j.SalaryMinK, j.SalaryMinK, j.SalaryMaxK, j.SalaryMaxK,
		j.City, j.City, j.Experience, j.Experience, j.Degree, j.Degree,
		j.HRName, j.HRName, j.HRTitle, j.HRTitle, j.HRActive, j.HRActive,
		j.JobURL, j.JobURL, j.Description, j.Description, j.Tags, j.Tags, existingID,
	)
	if err != nil {
		return Job{}, false, err
	}
	saved, err := s.GetJob(ctx, existingID)
	return saved, false, err
}

func (s *MySQLStore) UpdateJobScore(ctx context.Context, id int64, status, filterReason string, score int, aiReason, aiGreeting, scoredBy string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET
			status = IF(status IN ('new','pending_review','filtered_out'), ?, status),
			filter_reason = ?,
			ai_score = ?,
			ai_reason = ?,
			ai_greeting = IF(? <> '', ?, ai_greeting),
			scored_by = ?
		 WHERE id = ?`,
		status, filterReason, score, aiReason, aiGreeting, aiGreeting, scoredBy, id,
	)
	return err
}

func (s *MySQLStore) UpdateJobStatus(ctx context.Context, id int64, status string) error {
	if status == StatusApplied {
		_, err := s.db.ExecContext(ctx, `UPDATE jobs SET status = ?, applied_at = COALESCE(applied_at, NOW()) WHERE id = ?`, status, id)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET status = ? WHERE id = ?`, status, id)
	return err
}

func scanJob(row interface{ Scan(dest ...any) error }) (Job, error) {
	var j Job
	var applied sql.NullTime
	err := row.Scan(
		&j.ID, &j.ExternalID, &j.Title, &j.Company, &j.CompanyScale,
		&j.SalaryText, &j.SalaryMinK, &j.SalaryMaxK, &j.City, &j.Experience, &j.Degree,
		&j.HRName, &j.HRTitle, &j.HRActive, &j.JobURL, &j.Description, &j.Tags,
		&j.Status, &j.FilterReason, &j.AIScore, &j.AIReason, &j.AIGreeting, &j.ScoredBy,
		&applied, &j.CreatedAt, &j.UpdatedAt,
	)
	if applied.Valid {
		t := applied.Time
		j.AppliedAt = &t
	}
	return j, err
}

const jobSelectCols = `id, external_id, title, company, company_scale, salary_text, salary_min_k, salary_max_k,
	city, experience, degree, hr_name, hr_title, hr_active, job_url, description, tags,
	status, filter_reason, ai_score, ai_reason, ai_greeting, scored_by, applied_at, created_at, updated_at`

func (s *MySQLStore) GetJob(ctx context.Context, id int64) (Job, error) {
	j, err := scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobSelectCols+` FROM jobs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	return j, err
}

func (s *MySQLStore) ListJobs(ctx context.Context, statusFilter, query string, minScore int, limit int) ([]Job, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	var where []string
	var args []any
	if statusFilter != "" && statusFilter != "all" {
		where = append(where, "status = ?")
		args = append(args, statusFilter)
	}
	if minScore > 0 {
		where = append(where, "ai_score >= ?")
		args = append(args, minScore)
	}
	if q := strings.TrimSpace(query); q != "" {
		like := "%" + q + "%"
		where = append(where, "(title LIKE ? OR company LIKE ? OR city LIKE ? OR tags LIKE ?)")
		args = append(args, like, like, like, like)
	}
	qStr := "SELECT " + jobSelectCols + " FROM jobs"
	if len(where) > 0 {
		qStr += " WHERE " + strings.Join(where, " AND ")
	}
	qStr += " ORDER BY ai_score DESC, updated_at DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, qStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *MySQLStore) UpsertChat(ctx context.Context, c ChatThread) (ChatThread, bool, error) {
	if c.Stage == "" {
		c.Stage = StageCommunicated
	}
	var oldMsg, oldTime, oldStage, oldResolvedSig string
	var oldUnread int
	err := s.db.QueryRowContext(ctx, `SELECT last_message, last_time_text, unread_count, stage, resolved_sig FROM chat_threads WHERE thread_key = ?`, c.ThreadKey).
		Scan(&oldMsg, &oldTime, &oldUnread, &oldStage, &oldResolvedSig)
	isNew := errors.Is(err, sql.ErrNoRows)
	if err != nil && !isNew {
		return ChatThread{}, false, err
	}
	mergedStage := c.Stage
	if !isNew {
		mergedStage = mergeStage(oldStage, c.Stage)
	}
	effMsg := firstNonEmpty(c.LastMessage, oldMsg)
	effTime := firstNonEmpty(c.LastTimeText, oldTime)
	effSig := chatMessageSig(effMsg, effTime)
	effNeedHuman := c.NeedHuman
	effUnread := c.UnreadCount
	effResolvedSig := oldResolvedSig
	if !isNew && oldResolvedSig != "" {
		hrSentNew := c.LastSender != "me" && effSig != oldResolvedSig && (strings.TrimSpace(c.LastMessage) != "" || c.UnreadCount > 0)
		if hrSentNew {
			effResolvedSig = ""
			effNeedHuman = c.NeedHuman || c.LastSender == "hr" || c.UnreadCount > 0
		} else {
			effNeedHuman = false
			effUnread = 0
		}
	}
	changed := isNew || oldMsg != effMsg || oldUnread != effUnread || oldStage != mergedStage

	readTimeText := strings.TrimSpace(c.ReadTimeText)
	if readTimeText == "" && stageRank(mergedStage) >= stageRank(StageRead) {
		readTimeText = time.Now().In(chinaTZ).Format("01-02 15:04")
	}

	_, err = s.db.ExecContext(ctx,
		`INSERT INTO chat_threads
		(thread_key, job_external_id, job_title, company, salary_text, city, job_url, hr_name, hr_title, stage, exchanged_contact, resume_sent, interview_time, last_message, last_sender, unread_count, intent, suggested_reply, need_human, resolved_sig, last_time_text, read_time_text)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
		job_external_id = IF(VALUES(job_external_id) <> '', VALUES(job_external_id), job_external_id),
		job_title = IF(VALUES(job_title) <> '', VALUES(job_title), job_title),
		company = IF(VALUES(company) <> '', VALUES(company), company),
		salary_text = IF(VALUES(salary_text) <> '', VALUES(salary_text), salary_text),
		city = IF(VALUES(city) <> '', VALUES(city), city),
		job_url = IF(VALUES(job_url) <> '', VALUES(job_url), job_url),
		hr_name = IF(VALUES(hr_name) <> '', VALUES(hr_name), hr_name),
		hr_title = IF(VALUES(hr_title) <> '', VALUES(hr_title), hr_title),
		stage = VALUES(stage),
		exchanged_contact = (exchanged_contact OR VALUES(exchanged_contact)),
		resume_sent = (resume_sent OR VALUES(resume_sent)),
		interview_time = IF(VALUES(interview_time) <> '', VALUES(interview_time), interview_time),
		last_message = IF(VALUES(last_message) <> '', VALUES(last_message), last_message),
		last_sender = VALUES(last_sender),
		unread_count = VALUES(unread_count),
		intent = VALUES(intent),
		suggested_reply = VALUES(suggested_reply),
		need_human = VALUES(need_human),
		resolved_sig = VALUES(resolved_sig),
		followup_sent_at = IF(VALUES(last_sender) = 'hr' AND VALUES(last_message) <> '' AND VALUES(last_message) <> last_message, NULL, followup_sent_at),
		last_time_text = IF(VALUES(last_time_text) <> '', VALUES(last_time_text), last_time_text),
		read_time_text = IF(read_time_text <> '', read_time_text, VALUES(read_time_text))`,
		c.ThreadKey, c.JobExternalID, c.JobTitle, c.Company, c.SalaryText, c.City, c.JobURL,
		c.HRName, c.HRTitle, mergedStage, c.ExchangedContact, c.ResumeSent, c.InterviewTime,
		effMsg, c.LastSender, effUnread, c.Intent, c.SuggestedReply, effNeedHuman, effResolvedSig, effTime, readTimeText,
	)
	if err != nil {
		return ChatThread{}, false, err
	}
	var out ChatThread
	var fuAt sql.NullTime
	err = s.db.QueryRowContext(ctx,
		`SELECT id, thread_key, job_external_id, job_title, company, salary_text, city, job_url, hr_name, hr_title, stage, exchanged_contact, resume_sent, interview_time, last_message, last_sender, unread_count, intent, suggested_reply, need_human, last_time_text, read_time_text, followup_sent_at, created_at, updated_at
		 FROM chat_threads WHERE thread_key = ?`, c.ThreadKey).
		Scan(&out.ID, &out.ThreadKey, &out.JobExternalID, &out.JobTitle, &out.Company, &out.SalaryText, &out.City, &out.JobURL,
			&out.HRName, &out.HRTitle, &out.Stage, &out.ExchangedContact, &out.ResumeSent, &out.InterviewTime,
			&out.LastMessage, &out.LastSender, &out.UnreadCount, &out.Intent, &out.SuggestedReply, &out.NeedHuman, &out.LastTimeText, &out.ReadTimeText, &fuAt, &out.CreatedAt, &out.UpdatedAt)
	if fuAt.Valid {
		t := fuAt.Time
		out.FollowupSentAt = &t
	}
	return out, changed, err
}

func (s *MySQLStore) ResolveChat(ctx context.Context, id int64, stage string) error {
	var lastMsg, lastTime string
	if err := s.db.QueryRowContext(ctx, `SELECT last_message, last_time_text FROM chat_threads WHERE id = ?`, id).Scan(&lastMsg, &lastTime); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	sig := chatMessageSig(lastMsg, lastTime)
	var err error
	nowCST := time.Now().In(chinaTZ).Format("01-02 15:04")
	if stage != "" {
		if stageRank(stage) >= stageRank(StageRead) {
			_, err = s.db.ExecContext(ctx, `UPDATE chat_threads SET need_human = FALSE, unread_count = 0, resolved_sig = ?, stage = ?, read_time_text = IF(read_time_text='', ?, read_time_text) WHERE id = ?`, sig, stage, nowCST, id)
		} else {
			_, err = s.db.ExecContext(ctx, `UPDATE chat_threads SET need_human = FALSE, unread_count = 0, resolved_sig = ?, stage = ? WHERE id = ?`, sig, stage, id)
		}
	} else {
		_, err = s.db.ExecContext(ctx, `UPDATE chat_threads SET need_human = FALSE, unread_count = 0, resolved_sig = ? WHERE id = ?`, sig, id)
	}
	return err
}

func (s *MySQLStore) MarkChatFollowupSent(ctx context.Context, id int64, message string) error {
	nowCST := time.Now().In(chinaTZ).Format("01-02 15:04")
	msg := strings.TrimSpace(message)
	var res sql.Result
	var err error
	if msg != "" {
		res, err = s.db.ExecContext(ctx,
			`UPDATE chat_threads SET followup_sent_at = NOW(), last_message = ?, last_sender = 'me', last_time_text = ? WHERE id = ?`,
			msg, nowCST, id)
	} else {
		res, err = s.db.ExecContext(ctx,
			`UPDATE chat_threads SET followup_sent_at = NOW(), last_sender = 'me' WHERE id = ?`, id)
	}
	if err != nil {
		return err
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		var exists int
		if qErr := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_threads WHERE id = ?`, id).Scan(&exists); qErr == nil && exists == 0 {
			return ErrNotFound
		}
	}
	return nil
}

func (s *MySQLStore) ResetChatFollowups(ctx context.Context, stage string) (int64, error) {
	var res sql.Result
	var err error
	if stage != "" && stage != "all" {
		res, err = s.db.ExecContext(ctx, `UPDATE chat_threads SET followup_sent_at = NULL WHERE stage = ? AND followup_sent_at IS NOT NULL`, stage)
	} else {
		res, err = s.db.ExecContext(ctx, `UPDATE chat_threads SET followup_sent_at = NULL WHERE followup_sent_at IS NOT NULL`)
	}
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (s *MySQLStore) ListChats(ctx context.Context, stageFilter string, onlyUnread bool, limit int) ([]ChatThread, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	var where []string
	var args []any
	if stageFilter != "" && stageFilter != "all" {
		where = append(where, "stage = ?")
		args = append(args, stageFilter)
	}
	if onlyUnread {
		where = append(where, "unread_count > 0")
	}
	q := `SELECT id, thread_key, job_external_id, job_title, company, salary_text, city, job_url, hr_name, hr_title, stage, exchanged_contact, resume_sent, interview_time, last_message, last_sender, unread_count, intent, suggested_reply, need_human, last_time_text, read_time_text, followup_sent_at, created_at, updated_at FROM chat_threads`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += ` ORDER BY need_human DESC, FIELD(stage,'interview','exchanged','read','communicated','rejected'), (unread_count > 0) DESC, updated_at DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChatThread
	for rows.Next() {
		var c ChatThread
		var fuAt sql.NullTime
		if err := rows.Scan(&c.ID, &c.ThreadKey, &c.JobExternalID, &c.JobTitle, &c.Company, &c.SalaryText, &c.City, &c.JobURL,
			&c.HRName, &c.HRTitle, &c.Stage, &c.ExchangedContact, &c.ResumeSent, &c.InterviewTime,
			&c.LastMessage, &c.LastSender, &c.UnreadCount, &c.Intent, &c.SuggestedReply, &c.NeedHuman, &c.LastTimeText, &c.ReadTimeText, &fuAt, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		if fuAt.Valid {
			t := fuAt.Time
			c.FollowupSentAt = &t
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *MySQLStore) EnqueueApply(ctx context.Context, jobID int64, greeting string) (ApplyTask, error) {
	j, err := s.GetJob(ctx, jobID)
	if err != nil {
		return ApplyTask{}, err
	}
	// 防重复入队
	var existing ApplyTask
	var execAt sql.NullTime
	err = s.db.QueryRowContext(ctx,
		`SELECT id, job_id, job_external_id, job_title, company, job_url, greeting, status, result_note, created_at, executed_at
		 FROM apply_tasks WHERE job_id = ? AND status IN ('queued','running','success') ORDER BY id DESC LIMIT 1`, jobID).
		Scan(&existing.ID, &existing.JobID, &existing.JobExternalID, &existing.JobTitle, &existing.Company, &existing.JobURL,
			&existing.Greeting, &existing.Status, &existing.ResultNote, &existing.CreatedAt, &execAt)
	if err == nil {
		if execAt.Valid {
			t := execAt.Time
			existing.ExecutedAt = &t
		}
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return ApplyTask{}, err
	}

	if strings.TrimSpace(greeting) == "" {
		greeting = j.AIGreeting
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO apply_tasks (job_id, job_external_id, job_title, company, job_url, greeting, status)
		 VALUES (?, ?, ?, ?, ?, ?, 'queued')`,
		j.ID, j.ExternalID, j.Title, j.Company, j.JobURL, greeting,
	)
	if err != nil {
		return ApplyTask{}, err
	}
	tid, _ := res.LastInsertId()
	_, _ = s.db.ExecContext(ctx, `UPDATE jobs SET status = 'queued', ai_greeting = ? WHERE id = ?`, greeting, j.ID)
	return ApplyTask{
		ID:            tid,
		JobID:         j.ID,
		JobExternalID: j.ExternalID,
		JobTitle:      j.Title,
		Company:       j.Company,
		JobURL:        j.JobURL,
		Greeting:      greeting,
		Status:        TaskQueued,
		CreatedAt:     time.Now(),
	}, nil
}

func (s *MySQLStore) ClaimNextTask(ctx context.Context) (*ApplyTask, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var t ApplyTask
	err = tx.QueryRowContext(ctx,
		`SELECT id, job_id, job_external_id, job_title, company, job_url, greeting, status, result_note, created_at
		 FROM apply_tasks WHERE status = 'queued' ORDER BY id ASC LIMIT 1 FOR UPDATE`).
		Scan(&t.ID, &t.JobID, &t.JobExternalID, &t.JobTitle, &t.Company, &t.JobURL, &t.Greeting, &t.Status, &t.ResultNote, &t.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE apply_tasks SET status = 'running' WHERE id = ?`, t.ID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	t.Status = TaskRunning
	return &t, nil
}

func (s *MySQLStore) ReportTask(ctx context.Context, taskID int64, status, note string) error {
	var jobID int64
	err := s.db.QueryRowContext(ctx, `SELECT job_id FROM apply_tasks WHERE id = ?`, taskID).Scan(&jobID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if status == TaskRiskPause {
		_, err = s.db.ExecContext(ctx, `UPDATE apply_tasks SET status = 'queued', result_note = ?, executed_at = NULL WHERE id = ?`, note, taskID)
		return err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE apply_tasks SET status = ?, result_note = ?, executed_at = NOW() WHERE id = ?`, status, note, taskID); err != nil {
		return err
	}
	switch status {
	case TaskSuccess, TaskSkipped:
		return s.UpdateJobStatus(ctx, jobID, StatusApplied)
	case TaskFailed:
		return s.UpdateJobStatus(ctx, jobID, StatusPendingReview)
	}
	return nil
}

func (s *MySQLStore) ListTasks(ctx context.Context, limit int) ([]ApplyTask, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, job_id, job_external_id, job_title, company, job_url, greeting, status, result_note, created_at, executed_at
		 FROM apply_tasks ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ApplyTask
	for rows.Next() {
		var t ApplyTask
		var execAt sql.NullTime
		if err := rows.Scan(&t.ID, &t.JobID, &t.JobExternalID, &t.JobTitle, &t.Company, &t.JobURL, &t.Greeting, &t.Status, &t.ResultNote, &t.CreatedAt, &execAt); err != nil {
			return nil, err
		}
		if execAt.Valid {
			tm := execAt.Time
			t.ExecutedAt = &tm
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *MySQLStore) CountAppliedToday(ctx context.Context) (int, error) {
	var autoToday int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM apply_tasks WHERE status = 'success' AND DATE(CONVERT_TZ(executed_at,'+00:00','+08:00')) = DATE(CONVERT_TZ(NOW(),'+00:00','+08:00'))`).Scan(&autoToday)
	if err != nil {
		// 兼容未加载 MySQL 时区表的环境
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM apply_tasks WHERE status = 'success' AND DATE(executed_at) = CURDATE()`).Scan(&autoToday)
	}

	now := time.Now().In(chinaTZ)
	mmddLike := now.Format("01-02") + "%"
	ymdLike := now.Format("2006-01-02") + "%"
	var chatToday int
	_ = s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM chat_threads
		 WHERE last_time_text LIKE ?
		    OR last_time_text LIKE ?
		    OR last_time_text LIKE '今天%'
		    OR last_time_text LIKE '%刚刚%'
		    OR last_time_text REGEXP '^[0-2][0-9]:[0-5][0-9]$'`,
		mmddLike, ymdLike).Scan(&chatToday)

	if chatToday > autoToday {
		return chatToday, nil
	}
	return autoToday, nil
}

func (s *MySQLStore) GetCircuit(ctx context.Context) (CircuitState, error) {
	var val string
	var updated time.Time
	err := s.db.QueryRowContext(ctx, `SELECT v, updated_at FROM system_state WHERE k = 'circuit_open'`).Scan(&val, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return CircuitState{}, nil
	}
	if err != nil {
		return CircuitState{}, err
	}
	if val == "" {
		return CircuitState{}, nil
	}
	return CircuitState{Open: true, Reason: val, TrippedAt: &updated}, nil
}

func (s *MySQLStore) SetCircuit(ctx context.Context, state CircuitState) error {
	val := ""
	if state.Open {
		val = state.Reason
		if val == "" {
			val = "triggered_by_risk_guard"
		}
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO system_state (k, v) VALUES ('circuit_open', ?) ON DUPLICATE KEY UPDATE v = VALUES(v)`, val)
	return err
}

func (s *MySQLStore) GetStats(ctx context.Context) (DashboardStats, error) {
	profile, err := s.GetProfile(ctx)
	if err != nil {
		return DashboardStats{}, err
	}
	circuit, err := s.GetCircuit(ctx)
	if err != nil {
		return DashboardStats{}, err
	}
	today, err := s.CountAppliedToday(ctx)
	if err != nil {
		return DashboardStats{}, err
	}
	st := DashboardStats{
		AppliedToday:   today,
		DailyLimit:     profile.DailyApplyLimit,
		Circuit:        circuit,
		StorageBackend: "mysql",
	}
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs`).Scan(&st.TotalJobs)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs WHERE status IN ('new','pending_review')`).Scan(&st.PendingReview)
	var jobsApplied, totalChats int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs WHERE status IN ('applied','replied','interview')`).Scan(&jobsApplied)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_threads`).Scan(&totalChats)
	if totalChats > jobsApplied {
		st.AppliedTotal = totalChats
	} else {
		st.AppliedTotal = jobsApplied
	}
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM apply_tasks WHERE status IN ('queued','running')`).Scan(&st.QueuedTasks)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_threads WHERE stage = 'communicated'`).Scan(&st.CommunicatedCnt)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_threads WHERE stage = 'read'`).Scan(&st.ReadCnt)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_threads WHERE stage = 'exchanged'`).Scan(&st.ExchangedCnt)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_threads WHERE stage = 'interview'`).Scan(&st.InterviewCnt)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_threads WHERE unread_count > 0`).Scan(&st.UnreadChats)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_threads WHERE need_human = TRUE`).Scan(&st.NeedHumanChats)
	return st, nil
}

func stageRank(stage string) int {
	switch stage {
	case StageInterview:
		return 5
	case StageExchanged:
		return 4
	case StageRead:
		return 3
	case StageCommunicated:
		return 2
	case StageRejected:
		return 1
	default:
		return 0
	}
}

func mergeStage(oldStage, newStage string) string {
	if newStage == StageRejected {
		return StageRejected
	}
	if stageRank(newStage) >= stageRank(oldStage) {
		return newStage
	}
	return oldStage
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func chatMessageSig(msg, timeText string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(msg) + "\x00" + strings.TrimSpace(timeText)))
	return "v1:" + hex.EncodeToString(sum[:16])
}
