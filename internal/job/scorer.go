package job

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	reSalaryRange = regexp.MustCompile(`(\d+)\s*[-~至]\s*(\d+)\s*[kK]`)
	reTrailingSal = regexp.MustCompile(`[\s]*\d+\s*[-~至]\s*\d+\s*[kK](?:\s*[·•.]\s*\d+\s*薪)?\s*$`)
)

// DecodeBossFont 将 BOSS 直聘字体反爬的 Unicode 私有区码位（U+E031..U+E03A）还原为标准 ASCII 数字 0..9。
func DecodeBossFont(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	changed := false
	for _, r := range s {
		if r >= 0xE031 && r <= 0xE03A {
			b.WriteByte(byte('0' + (r - 0xE031)))
			changed = true
		} else {
			b.WriteRune(r)
		}
	}
	if !changed {
		return s
	}
	return b.String()
}

// CleanJobTitle 还原标题中的 BOSS 字体编码，并剥离 DOM 抓取时末尾粘连的薪资文本（如 "18-25K·14薪"）。
func CleanJobTitle(title, salary string) string {
	t := strings.TrimSpace(DecodeBossFont(title))
	sal := strings.TrimSpace(DecodeBossFont(salary))
	if sal != "" && strings.HasSuffix(t, sal) {
		t = strings.TrimSpace(strings.TrimSuffix(t, sal))
	}
	t = strings.TrimSpace(reTrailingSal.ReplaceAllString(t, ""))
	return t
}

// ParseSalaryK 从 BOSS 薪资文本（如 "20-35K·14薪"）解析最低与最高月薪（单位 K）。
func ParseSalaryK(text string) (int, int) {
	m := reSalaryRange.FindStringSubmatch(DecodeBossFont(text))
	if len(m) != 3 {
		return 0, 0
	}
	lo, _ := strconv.Atoi(m[1])
	hi, _ := strconv.Atoi(m[2])
	return lo, hi
}

// LLMConfig 配置 OpenAI 兼容的任意大模型接口（DeepSeek / Qwen / OpenAI / Gemini OpenAI-compat）。
type LLMConfig struct {
	BaseURL string
	APIKey  string
	Model   string
}

// Scorer 负责两级筛选：1) 零成本硬规则过滤；2) LLM（或本地启发式回退）打分与招呼语生成。
type Scorer struct {
	cfg    LLMConfig
	client *http.Client
}

func NewScorer(cfg LLMConfig) *Scorer {
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.deepseek.com/v1"
	}
	if strings.TrimSpace(cfg.Model) == "" {
		cfg.Model = "deepseek-chat"
	}
	return &Scorer{
		cfg:    cfg,
		client: &http.Client{Timeout: 35 * time.Second},
	}
}

func (s *Scorer) LLMEnabled() bool {
	return strings.TrimSpace(s.cfg.APIKey) != ""
}

// ScoreResult 是单个岗位的评估结果。
type ScoreResult struct {
	FilteredOut  bool
	FilterReason string
	Score        int
	Reason       string
	Greeting     string
	ScoredBy     string
}

// Evaluate 对岗位执行硬规则过滤与 AI/启发式评分。
func (s *Scorer) Evaluate(ctx context.Context, profile Profile, j Job) ScoreResult {
	if reason := checkHardFilters(profile, j); reason != "" {
		return ScoreResult{
			FilteredOut:  true,
			FilterReason: reason,
			Score:        0,
			Reason:       "硬规则自动淘汰：" + reason,
			ScoredBy:     "rule",
		}
	}

	if s.LLMEnabled() {
		if res, err := s.scoreWithLLM(ctx, profile, j); err == nil {
			return res
		}
	}
	return scoreHeuristic(profile, j)
}

func checkHardFilters(profile Profile, j Job) string {
	companyLower := strings.ToLower(j.Company)
	for _, blk := range splitCSV(profile.BlacklistCompany) {
		if strings.Contains(companyLower, strings.ToLower(blk)) {
			return "命中黑名单公司：" + blk
		}
	}

	fullText := strings.ToLower(j.Title + " " + j.Company + " " + j.Description + " " + j.Tags)
	for _, ex := range splitCSV(profile.ExcludeKeywords) {
		if strings.Contains(fullText, strings.ToLower(ex)) {
			return "命中排除词：" + ex
		}
	}

	if profile.MinSalaryK > 0 && j.SalaryMaxK > 0 && j.SalaryMaxK < profile.MinSalaryK {
		return fmt.Sprintf("薪资上限 %dK 低于期望 %dK", j.SalaryMaxK, profile.MinSalaryK)
	}

	if profile.RequireActiveHR && j.HRActive != "" {
		inactiveHints := []string{"半年前", "半月前", "月前", "年活跃", "近半年"}
		for _, h := range inactiveHints {
			if strings.Contains(j.HRActive, h) {
				return "HR 活跃度过低：" + j.HRActive
			}
		}
	}
	return ""
}

func scoreHeuristic(profile Profile, j Job) ScoreResult {
	targets := splitCSV(profile.TargetKeywords)
	hay := strings.ToLower(j.Title + " " + j.Tags + " " + j.Description)
	matched := make([]string, 0, len(targets))
	titleLower := strings.ToLower(j.Title)

	score := 45
	for _, kw := range targets {
		lk := strings.ToLower(kw)
		if strings.Contains(titleLower, lk) {
			score += 14
			matched = append(matched, kw)
		} else if strings.Contains(hay, lk) {
			score += 7
			matched = append(matched, kw)
		}
	}
	if strings.Contains(j.HRActive, "刚刚") || strings.Contains(j.HRActive, "今日") || strings.Contains(j.HRActive, "本周") {
		score += 8
	}
	if score > 96 {
		score = 96
	}
	if len(targets) == 0 {
		score = 65
	}

	reason := "未配置外部 LLM，已用本地关键词规则打分。"
	if len(matched) > 0 {
		reason = fmt.Sprintf("命中核心关键词：%s（本地启发式评分，配置 LLM_API_KEY 后可启用深度语义匹配）", strings.Join(matched, " / "))
	}
	greeting := strings.ReplaceAll(profile.GreetingTemplate, "{{title}}", j.Title)
	greeting = strings.ReplaceAll(greeting, "{{company}}", j.Company)

	return ScoreResult{
		Score:    score,
		Reason:   reason,
		Greeting: greeting,
		ScoredBy: "heuristic",
	}
}

func (s *Scorer) scoreWithLLM(ctx context.Context, profile Profile, j Job) (ScoreResult, error) {
	systemPrompt := `你是严谨的技术求职顾问。请根据候选人简历与招聘 JD 做客观匹配打分，只返回合法 JSON，不要任何 Markdown 代码块包裹。
返回格式：{"score": 0-100整数, "reason": "不超过90字的中文匹配亮点与差距分析", "greeting": "不超过120字的真诚自然中文打招呼语，突出与该JD最契合的1-2项能力，不夸大、不带占位符"}`

	userPrompt := fmt.Sprintf("【候选人简历】\n%s\n\n【岗位信息】\n职位：%s\n公司：%s（%s）\n薪资：%s | 城市：%s | 经验：%s\nHR：%s %s（%s）\n标签：%s\nJD：\n%s",
		truncate(profile.ResumeMD, 2500),
		j.Title, j.Company, j.CompanyScale, j.SalaryText, j.City, j.Experience,
		j.HRName, j.HRTitle, j.HRActive, j.Tags, truncate(j.Description, 2500),
	)

	reqBody := map[string]any{
		"model":       s.cfg.Model,
		"temperature": 0.2,
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": userPrompt},
		},
	}
	rawReq, _ := json.Marshal(reqBody)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.BaseURL+"/chat/completions", bytes.NewReader(rawReq))
	if err != nil {
		return ScoreResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.cfg.APIKey)

	resp, err := s.client.Do(req)
	if err != nil {
		return ScoreResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ScoreResult{}, fmt.Errorf("llm status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return ScoreResult{}, err
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || len(parsed.Choices) == 0 {
		return ScoreResult{}, fmt.Errorf("invalid llm response")
	}

	content := strings.TrimSpace(parsed.Choices[0].Message.Content)
	content = strings.TrimPrefix(content, "```json")
	content = strings.TrimPrefix(content, "```")
	content = strings.TrimSuffix(content, "```")
	content = strings.TrimSpace(content)

	var out struct {
		Score    int    `json:"score"`
		Reason   string `json:"reason"`
		Greeting string `json:"greeting"`
	}
	if err := json.Unmarshal([]byte(content), &out); err != nil {
		return ScoreResult{}, err
	}
	if out.Score < 0 {
		out.Score = 0
	}
	if out.Score > 100 {
		out.Score = 100
	}
	return ScoreResult{
		Score:    out.Score,
		Reason:   strings.TrimSpace(out.Reason),
		Greeting: strings.TrimSpace(out.Greeting),
		ScoredBy: "llm",
	}, nil
}

// ClassifyChatIntent 分析 HR 最新回复意图，并在涉及约面试/谈薪/要简历时触发人工接管提醒。
func ClassifyChatIntent(lastSender, msg string) (intent string, needHuman bool, draft string) {
	if lastSender == "me" {
		return IntentNormal, false, ""
	}
	lower := strings.ToLower(msg)
	switch {
	case containsAny(lower, "面试", "约个时间", "约时间", "电话沟通", "视频面", "一面", "初面", "方便聊聊"):
		return IntentInviteInterview, true, "您好！非常感谢邀请，我这边本周工作日下午或晚间时间比较方便，请问您看哪天合适？"
	case containsAny(lower, "发一份简历", "发份简历", "发下简历", "附件简历", "发个简历", "微信号", "微信", "加个微信", "手机号", "电话"):
		return IntentAskResume, true, "好的，马上把最新附件简历发您，请查收，期待进一步交流~"
	case containsAny(lower, "期望薪资", "薪资", "目前年包", "月薪", "base", "到岗时间", "什么时候能入职"):
		return IntentSalaryTalk, true, "您好，具体薪资期望和到岗时间建议由我亲自结合岗位职责详细沟通（已拦截自动发送）。"
	case containsAny(lower, "不太合适", "暂不匹配", "已经招满", "岗位已关闭", "暂时不考虑"):
		return IntentRejected, false, ""
	default:
		return IntentNormal, false, "您好，已收到消息，稍后详细回复您~"
	}
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func splitCSV(raw string) []string {
	raw = strings.ReplaceAll(raw, "，", ",")
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func truncate(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "..."
}
