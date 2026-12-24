package job

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// Notifier 支持将关键事件（风控熔断、HR 约面试/要简历、高分新岗）推送到飞书或企业微信 Webhook。
type Notifier struct {
	webhookURL string
	client     *http.Client
}

func NewNotifier(webhookURL string) *Notifier {
	return &Notifier{
		webhookURL: strings.TrimSpace(webhookURL),
		client:     &http.Client{Timeout: 8 * time.Second},
	}
}

func (n *Notifier) Enabled() bool {
	return n.webhookURL != ""
}

// Send 异步安全发送纯文本通知（自动识别飞书与企业微信机器人负载格式）。
func (n *Notifier) Send(ctx context.Context, title, body string) {
	if !n.Enabled() {
		return
	}
	text := "[" + title + "]\n" + body
	var payload any
	if strings.Contains(n.webhookURL, "open.feishu.cn") || strings.Contains(n.webhookURL, "larksuite.com") {
		payload = map[string]any{
			"msg_type": "text",
			"content":  map[string]string{"text": text},
		}
	} else {
		// 兼容企业微信群机器人及通用 Webhook
		payload = map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": text},
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.webhookURL, bytes.NewReader(raw))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.client.Do(req)
	if err == nil && resp != nil {
		_ = resp.Body.Close()
	}
}
