package job

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// FlexString 兼容 JSON 字符串、数字时间戳（自动格式化为 MM-DD HH:MM）及 null，防止上游接口字段类型漂移导致解码失败。
type FlexString string

func (f *FlexString) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*f = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		*f = FlexString(s)
		return nil
	}
	var n int64
	if err := json.Unmarshal(data, &n); err == nil {
		*f = FlexString(formatMaybeTimestamp(n))
		return nil
	}
	var fl float64
	if err := json.Unmarshal(data, &fl); err == nil {
		*f = FlexString(formatMaybeTimestamp(int64(fl)))
		return nil
	}
	*f = FlexString(strings.Trim(trimmed, `"`))
	return nil
}

var chinaTZ = time.FixedZone("CST", 8*3600)

func formatMaybeTimestamp(n int64) string {
	// 13 位毫秒或 10 位秒时间戳转北京时间（兼容 FROM scratch 无 tzdata 镜像）
	if n >= 1_000_000_000_000 {
		return time.UnixMilli(n).In(chinaTZ).Format("01-02 15:04")
	}
	if n >= 1_000_000_000 {
		return time.Unix(n, 0).In(chinaTZ).Format("01-02 15:04")
	}
	return strconv.FormatInt(n, 10)
}

// 岗位状态常量
const (
	StatusNew           = "new"
	StatusFilteredOut   = "filtered_out"
	StatusPendingReview = "pending_review"
	StatusQueued        = "queued"
	StatusApplied       = "applied"
	StatusReplied       = "replied"
	StatusInterview     = "interview"
	StatusRejected      = "rejected"
)

// 投递任务状态常量
const (
	TaskQueued    = "queued"
	TaskRunning   = "running"
	TaskSuccess   = "success"
	TaskSkipped   = "skipped"
	TaskFailed    = "failed"
	TaskRiskPause = "risk_paused"
)

// 沟通阶段常量（对应 BOSS 直聘「已沟通 / 已读 / 已交换 / 约面 / 已结束」）
const (
	StageCommunicated = "communicated" // 已沟通 / 已送达
	StageRead         = "read"         // 已读 / HR 已看或已回复
	StageExchanged    = "exchanged"    // 已交换微信/电话 或 已发简历
	StageInterview    = "interview"    // 已约面 / 待面试
	StageRejected     = "rejected"     // 不合适 / 已结束
)

// HR 回复意图常量
const (
	IntentNormal          = "normal"
	IntentAskResume       = "ask_resume"
	IntentInviteInterview = "invite_interview"
	IntentSalaryTalk      = "salary_talk"
	IntentRejected        = "rejected"
)

// Profile 保存 af 的简历内容、硬过滤规则、AI 提示偏好与安全限速参数。
type Profile struct {
	ResumeMD         string    `json:"resume_md"`
	SearchCity       string    `json:"search_city"`       // 目标搜索城市，如 "成都" / "杭州" / "北京" / "全国"
	SearchJobType    string    `json:"search_job_type"`   // 搜索类型：all | intern | fulltime | campus
	SearchPages      int       `json:"search_pages"`      // 兼容旧字段
	SearchLimit      int       `json:"search_limit"`      // 单次搜索目标抓取岗位数量上限（10-500，默认 60）
	TargetKeywords   string    `json:"target_keywords"`   // 逗号分隔，如 "Go,Kubernetes,后端,云原生"
	ExcludeKeywords  string    `json:"exclude_keywords"`  // 逗号分隔，如 "外包,驻场,派遣,电销"
	BlacklistCompany string    `json:"blacklist_company"` // 逗号分隔黑名单公司
	MinSalaryK       int       `json:"min_salary_k"`      // 期望最低月薪（单位 K，0 表示不限）
	RequireActiveHR  bool      `json:"require_active_hr"` // 是否过滤长期不活跃 HR
	AutoQueueScore   int       `json:"auto_queue_score"`  // >= 此分自动入待投队列（0 表示关闭全自动，仅人工勾选）
	DailyApplyLimit  int       `json:"daily_apply_limit"` // 每日硬上限（默认 30）
	MinDelaySec      int       `json:"min_delay_sec"`     // 单次投递最小随机间隔秒数（默认 15）
	MaxDelaySec      int       `json:"max_delay_sec"`     // 单次投递最大随机间隔秒数（默认 35）
	GreetingTemplate string    `json:"greeting_template"` // 无 LLM 时的招呼语回退模板
	UpdatedAt        time.Time `json:"updated_at"`
}

// DefaultProfile 返回保守安全的默认配置。
func DefaultProfile() Profile {
	return Profile{
		ResumeMD:         "# af 个人简历\n\n- 方向：Go 后端 / 云原生 / Kubernetes / 分布式系统\n- 熟悉：Go、MySQL、Redis、gRPC、Docker、Kubernetes、Argo CD、Linux\n- 项目：云原生分布式联机游戏服务端、多 Namespace GitOps 个人平台\n",
		SearchCity:       "成都",
		SearchJobType:    "all",
		SearchPages:      2,
		SearchLimit:      60,
		TargetKeywords:   "Go,Golang,Kubernetes,K8s,后端,云原生,分布式,微服务",
		ExcludeKeywords:  "外包,驻场,劳务派遣,人力外包,电销,培训",
		BlacklistCompany: "",
		MinSalaryK:       0,
		RequireActiveHR:  true,
		AutoQueueScore:   0,
		DailyApplyLimit:  30,
		MinDelaySec:      15,
		MaxDelaySec:      35,
		GreetingTemplate: "您好！看到贵司在招{{title}}，我主要深耕 Go 后端与 Kubernetes 云原生分布式系统开发，和岗位需求很契合，期待有机会进一步沟通并发送简历~",
		UpdatedAt:        time.Now(),
	}
}

// Job 表示一条从 BOSS 直聘同步上来的去重职位记录。
type Job struct {
	ID           int64      `json:"id"`
	ExternalID   string     `json:"external_id"` // BOSS encryptJobId 或稳定唯一 ID
	Title        string     `json:"title"`
	Company      string     `json:"company"`
	CompanyScale string     `json:"company_scale"`
	SalaryText   string     `json:"salary_text"`
	SalaryMinK   int        `json:"salary_min_k"`
	SalaryMaxK   int        `json:"salary_max_k"`
	City         string     `json:"city"`
	Experience   string     `json:"experience"`
	Degree       string     `json:"degree"`
	HRName       string     `json:"hr_name"`
	HRTitle      string     `json:"hr_title"`
	HRActive     string     `json:"hr_active"`
	JobURL       string     `json:"job_url"`
	Description  string     `json:"description"`
	Tags         string     `json:"tags"`
	Status       string     `json:"status"`
	FilterReason string     `json:"filter_reason"`
	AIScore      int        `json:"ai_score"`
	AIReason     string     `json:"ai_reason"`
	AIGreeting   string     `json:"ai_greeting"`
	ScoredBy     string     `json:"scored_by"` // "llm" | "heuristic" | ""
	AppliedAt    *time.Time `json:"applied_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// ChatThread 表示 BOSS 直聘「沟通 / 已交换 / 约面」中的一条会话记录。
type ChatThread struct {
	ID               int64     `json:"id"`
	ThreadKey        string    `json:"thread_key"` // 唯一键（encryptBossId/securityId 或 company+hr+title 哈希）
	JobExternalID    string    `json:"job_external_id"`
	JobTitle         string    `json:"job_title"`
	Company          string    `json:"company"`
	SalaryText       string    `json:"salary_text"`
	City             string    `json:"city"`
	JobURL           string    `json:"job_url"`
	HRName           string    `json:"hr_name"`
	HRTitle          string    `json:"hr_title"`
	Stage            string    `json:"stage"`             // communicated | exchanged | interview | rejected
	ExchangedContact bool      `json:"exchanged_contact"` // 是否已交换微信/电话
	ResumeSent       bool      `json:"resume_sent"`       // 是否已发送附件简历
	InterviewTime    string    `json:"interview_time"`    // 约面时间/方式（如有）
	LastMessage      string    `json:"last_message"`
	LastSender       string    `json:"last_sender"` // "hr" | "me" | "unknown"
	UnreadCount      int       `json:"unread_count"`
	Intent           string    `json:"intent"`
	SuggestedReply   string    `json:"suggested_reply"`
	NeedHuman        bool      `json:"need_human"`
	ResolvedSig      string    `json:"-"` // 用户点击“已处理”时对应的消息指纹，除非对方发来新消息否则保持无需处理
	LastTimeText     string     `json:"last_time_text"`
	ReadTimeText     string     `json:"read_time_text"` // 首次检测到已读/被查看的时间（北京时间）
	FollowupSentAt   *time.Time `json:"followup_sent_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// ApplyTask 表示一条下发给本机 Chrome 扩展执行的受控投递任务。
type ApplyTask struct {
	ID            int64      `json:"id"`
	JobID         int64      `json:"job_id"`
	JobExternalID string     `json:"job_external_id"`
	JobTitle      string     `json:"job_title"`
	Company       string     `json:"company"`
	JobURL        string     `json:"job_url"`
	Greeting      string     `json:"greeting"`
	Status        string     `json:"status"`
	ResultNote    string     `json:"result_note"`
	CreatedAt     time.Time  `json:"created_at"`
	ExecutedAt    *time.Time `json:"executed_at,omitempty"`
}

// CircuitState 记录风控熔断器状态（一旦插件遇到滑块/验证码/风控弹窗，即刻置为 Open 停止下发任务）。
type CircuitState struct {
	Open      bool       `json:"open"`
	Reason    string     `json:"reason"`
	TrippedAt *time.Time `json:"tripped_at,omitempty"`
}

// DashboardStats 汇总看板顶部统计指标。
type DashboardStats struct {
	TotalJobs       int          `json:"total_jobs"`
	PendingReview   int          `json:"pending_review"`
	QueuedTasks     int          `json:"queued_tasks"`
	AppliedTotal    int          `json:"applied_total"`
	AppliedToday    int          `json:"applied_today"`
	DailyLimit      int          `json:"daily_limit"`
	CommunicatedCnt int          `json:"communicated_count"`
	ReadCnt         int          `json:"read_count"`
	ExchangedCnt    int          `json:"exchanged_count"`
	InterviewCnt    int          `json:"interview_count"`
	UnreadChats     int          `json:"unread_chats"`
	NeedHumanChats  int          `json:"need_human_chats"`
	Circuit         CircuitState `json:"circuit"`
	LLMEnabled      bool         `json:"llm_enabled"`
	StorageBackend  string       `json:"storage_backend"`
}

// SyncJobInput 是扩展上报的单条职位数据。
type SyncJobInput struct {
	ExternalID     string `json:"external_id"`
	Title          string `json:"title"`
	Company        string `json:"company"`
	CompanyScale   string `json:"company_scale"`
	SalaryText     string `json:"salary_text"`
	City           string `json:"city"`
	Experience     string `json:"experience"`
	Degree         string `json:"degree"`
	HRName         string `json:"hr_name"`
	HRTitle        string `json:"hr_title"`
	HRActive       string `json:"hr_active"`
	JobURL         string `json:"job_url"`
	Description    string `json:"description"`
	Tags           string `json:"tags"`
	AlreadyChatted bool   `json:"already_chatted"` // 页面显示“继续沟通”说明已在 BOSS 沟通过，防重复投递
}

// SyncChatInput 是扩展上报的单条沟通/已交换/约面会话。
type SyncChatInput struct {
	ThreadKey        FlexString `json:"thread_key"`
	JobExternalID    FlexString `json:"job_external_id"`
	JobTitle         FlexString `json:"job_title"`
	Company          FlexString `json:"company"`
	SalaryText       FlexString `json:"salary_text"`
	City             FlexString `json:"city"`
	JobURL           FlexString `json:"job_url"`
	HRName           FlexString `json:"hr_name"`
	HRTitle          FlexString `json:"hr_title"`
	Stage            FlexString `json:"stage"` // communicated | exchanged | interview | rejected
	ExchangedContact bool       `json:"exchanged_contact"`
	ResumeSent       bool       `json:"resume_sent"`
	InterviewTime    FlexString `json:"interview_time"`
	LastMessage      FlexString `json:"last_message"`
	LastSender       FlexString `json:"last_sender"`
	UnreadCount      int        `json:"unread_count"`
	LastTimeText     FlexString `json:"last_time_text"`
}
