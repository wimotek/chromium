package notify

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wimotek/chromium-sync-saas/internal/store"
	"github.com/wimotek/hubcore/pkg/edgeagent"
)

const (
	// DefaultNotifyBaseURL is the default wimotek/notify server endpoint.
	DefaultNotifyBaseURL = "https://ntfy.wimotek.com"
	// DefaultSourceName is sent in the JSON payload source field.
	DefaultSourceName = "Chromium Sync SaaS"
	// NotifyTimeout enforces the 8-second non-blocking timeout requirement.
	NotifyTimeout = 8 * time.Second
)

// NotifyPayload is the JSON request body sent to wimotek/notify (POST /send/{NOTIFY_SENDKEY}).
type NotifyPayload struct {
	Title    string `json:"title"`
	Content  string `json:"content"`
	Priority string `json:"priority,omitempty"` // low | normal | high | critical
	Source   string `json:"source,omitempty"`
}

// NotifyClient sends a message to a wimotek/notify Push Key endpoint with an 8s timeout.
// It logs errors without panicking or blocking main business flows.
//
// Endpoint: POST ${NOTIFY_BASE_URL}/send/${NOTIFY_SENDKEY} (also supports GET query params on the server).
// Environment variables: NOTIFY_BASE_URL, NOTIFY_SENDKEY (no hardcoded secrets).
func NotifyClient(ctx context.Context, baseURL, sendKey string, payload NotifyPayload) error {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = strings.TrimRight(strings.TrimSpace(os.Getenv("NOTIFY_BASE_URL")), "/")
	}
	if base == "" {
		base = DefaultNotifyBaseURL
	}
	key := strings.TrimSpace(sendKey)
	if key == "" {
		key = strings.TrimSpace(os.Getenv("NOTIFY_SENDKEY"))
	}
	if key == "" {
		err := errors.New("NOTIFY_SENDKEY 未配置")
		log.Printf("[NotifyClient] skipped: %v", err)
		return err
	}

	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		err := fmt.Errorf("无效的 NOTIFY_BASE_URL: %s", base)
		log.Printf("[NotifyClient] invalid base url: %v", err)
		return err
	}

	priority := strings.ToLower(strings.TrimSpace(payload.Priority))
	switch priority {
	case "low", "normal", "high", "critical":
	default:
		priority = "normal"
	}
	source := strings.TrimSpace(payload.Source)
	if source == "" {
		source = DefaultSourceName
	}
	title := strings.TrimSpace(payload.Title)
	if title == "" {
		title = source + " 通知"
	}

	bodyBytes, err := json.Marshal(NotifyPayload{
		Title:    title,
		Content:  payload.Content,
		Priority: priority,
		Source:   source,
	})
	if err != nil {
		log.Printf("[NotifyClient] marshal payload error: %v", err)
		return err
	}

	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, NotifyTimeout)
	defer cancel()

	endpoint := fmt.Sprintf("%s/send/%s", base, url.PathEscape(key))
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		log.Printf("[NotifyClient] create request error: %v", err)
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: NotifyTimeout}
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("[NotifyClient] push failed (%s): %v", base, err)
		return err
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	if resp.StatusCode >= 400 {
		err := fmt.Errorf("notify HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
		log.Printf("[NotifyClient] push rejected: %v", err)
		return err
	}
	return nil
}

// ChannelDescriptor describes a pluggable notification channel for the Vue Admin UI.
// Includes both legacy (id/name) and UI-standard (channel_id/display_name) fields for compatibility.
type ChannelDescriptor struct {
	ID           string           `json:"id"`
	ChannelID    string           `json:"channel_id"`
	Name         string           `json:"name"`
	DisplayName  string           `json:"display_name"`
	Description  string           `json:"description"`
	Enabled      bool             `json:"enabled"`
	SupportsTest bool             `json:"supports_test"`
	EnvFallback  bool             `json:"env_fallback,omitempty"`
	LastTestAt   string           `json:"last_test_at,omitempty"`
	LastTestOk   bool             `json:"last_test_ok"`
	LastTestMsg  string           `json:"last_test_msg,omitempty"`
	Config       map[string]any   `json:"config"`
	Fields       []map[string]any `json:"fields"`
}

// DeliveryLog records a recent notification dispatch attempt.
type DeliveryLog struct {
	Time     string `json:"time"`
	Channel  string `json:"channel"`
	Event    string `json:"event"`
	Priority string `json:"priority"`
	Title    string `json:"title"`
	Ok       bool   `json:"ok"`
	Message  string `json:"message"`
}

// RoutingRules controls which system events trigger alert dispatches.
type RoutingRules struct {
	NodeOffline    bool   `json:"node_offline"`
	RechargePaid   bool   `json:"recharge_paid"`
	SecurityAlert  bool   `json:"security_alert"`
	BackupFailed   bool   `json:"backup_failed"`
	DefaultSource  string `json:"default_source"`
}

// Service manages pluggable notification channels (wimotek_notify, email, webhook).
type Service struct {
	store          *store.Store
	envBaseURL     string
	envSendKey     string
	defaultSource  string
	logsMu         sync.Mutex
}

func NewService(st *store.Store) *Service {
	return &Service{
		store:         st,
		envBaseURL:    strings.TrimRight(strings.TrimSpace(os.Getenv("NOTIFY_BASE_URL")), "/"),
		envSendKey:    strings.TrimSpace(os.Getenv("NOTIFY_SENDKEY")),
		defaultSource: DefaultSourceName,
	}
}

func (s *Service) SetEnvDefaults(baseURL, sendKey, source string) {
	if strings.TrimSpace(baseURL) != "" {
		s.envBaseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	}
	if strings.TrimSpace(sendKey) != "" {
		s.envSendKey = strings.TrimSpace(sendKey)
	}
	if strings.TrimSpace(source) != "" {
		s.defaultSource = strings.TrimSpace(source)
	}
}

func isAllowedChannel(id string) bool {
	return id == "wimotek_notify" || id == "email" || id == "webhook"
}

func (s *Service) channelKey(id string) string {
	return "notify_channel_" + id
}

func (s *Service) loadConfig(id string) (bool, map[string]any, string, bool, string) {
	raw := s.store.GetSettingDefault(s.channelKey(id), "{}")
	var saved struct {
		Enabled     bool           `json:"enabled"`
		Config      map[string]any `json:"config"`
		LastTestAt  string         `json:"last_test_at"`
		LastTestOk  bool           `json:"last_test_ok"`
		LastTestMsg string         `json:"last_test_msg"`
	}
	_ = json.Unmarshal([]byte(raw), &saved)
	if saved.Config == nil {
		saved.Config = map[string]any{}
	}
	return saved.Enabled, saved.Config, saved.LastTestAt, saved.LastTestOk, saved.LastTestMsg
}

func (s *Service) saveChannelState(id string, enabled bool, cfg map[string]any, lastTestAt string, lastTestOk bool, lastTestMsg string) error {
	payload := map[string]any{
		"enabled":       enabled,
		"config":        cfg,
		"last_test_at":  lastTestAt,
		"last_test_ok":  lastTestOk,
		"last_test_msg": lastTestMsg,
	}
	raw, _ := json.Marshal(payload)
	return s.store.SetSetting(s.channelKey(id), string(raw))
}

func (s *Service) SaveChannel(id string, enabled bool, cfg map[string]any) error {
	id = strings.TrimSpace(id)
	if !isAllowedChannel(id) {
		return errors.New("不支持的通知渠道: " + id)
	}
	if cfg == nil {
		cfg = map[string]any{}
	}
	_, existingCfg, lastAt, lastOk, lastMsg := s.loadConfig(id)
	merged := make(map[string]any, len(existingCfg)+len(cfg))
	for k, v := range existingCfg {
		merged[k] = v
	}

	secretFields := map[string]bool{
		"smtp_pass": true,
		"send_key":  true,
		"secret":    true,
	}
	for k, v := range cfg {
		if k == "enabled" || k == "config" || strings.HasSuffix(k, "_configured") || k == "env_sendkey_configured" {
			continue
		}
		if strings.HasPrefix(k, "clear_") {
			if b, ok := v.(bool); ok && b {
				targetKey := strings.TrimPrefix(k, "clear_")
				delete(merged, targetKey)
			}
			continue
		}
		if secretFields[k] {
			strVal, _ := v.(string)
			if strings.TrimSpace(strVal) == "" {
				continue // Preserve saved secret when omitted/blank.
			}
			merged[k] = strings.TrimSpace(strVal)
			continue
		}
		merged[k] = v
	}

	if id == "wimotek_notify" {
		if bu, _ := merged["base_url"].(string); strings.TrimSpace(bu) != "" {
			merged["base_url"] = strings.TrimRight(strings.TrimSpace(bu), "/")
		}
		if pri, _ := merged["default_priority"].(string); pri != "low" && pri != "normal" && pri != "high" && pri != "critical" {
			merged["default_priority"] = "normal"
		}
	}
	if id == "webhook" {
		if rawURL, _ := merged["url"].(string); enabled && strings.TrimSpace(rawURL) != "" {
			if err := validatePublicWebhookURL(rawURL); err != nil {
				return err
			}
		}
	}

	return s.saveChannelState(id, enabled, merged, lastAt, lastOk, lastMsg)
}

func (s *Service) maskConfig(id string, cfg map[string]any) map[string]any {
	out := make(map[string]any, len(cfg)+4)
	for k, v := range cfg {
		out[k] = v
	}
	for _, secretKey := range []string{"smtp_pass", "send_key", "secret"} {
		val, _ := cfg[secretKey].(string)
		out[secretKey+"_configured"] = strings.TrimSpace(val) != ""
		out[secretKey] = ""
	}
	if id == "wimotek_notify" {
		if bu, _ := out["base_url"].(string); strings.TrimSpace(bu) == "" {
			if s.envBaseURL != "" {
				out["base_url"] = s.envBaseURL
			} else {
				out["base_url"] = DefaultNotifyBaseURL
			}
		}
		if pri, _ := out["default_priority"].(string); strings.TrimSpace(pri) == "" {
			out["default_priority"] = "normal"
		}
		if src, _ := out["source"].(string); strings.TrimSpace(src) == "" {
			out["source"] = s.defaultSource
		}
		out["env_sendkey_configured"] = s.envSendKey != ""
	}
	if id == "email" {
		if _, ok := out["smtp_port"]; !ok {
			out["smtp_port"] = 465
		}
		if _, ok := out["smtp_ssl"]; !ok {
			out["smtp_ssl"] = true
		}
		if fn, _ := out["from_name"].(string); strings.TrimSpace(fn) == "" {
			out["from_name"] = "Wimotek SaaS Hub"
		}
	}
	return out
}

func (s *Service) ListChannels() []ChannelDescriptor {
	ntEn, ntCfg, ntAt, ntOk, ntMsg := s.loadConfig("wimotek_notify")
	emailEn, emailCfg, emailAt, emailOk, emailMsg := s.loadConfig("email")
	whEn, whCfg, whAt, whOk, whMsg := s.loadConfig("webhook")

	return []ChannelDescriptor{
		{
			ID:           "wimotek_notify",
			ChannelID:    "wimotek_notify",
			Name:         "notify Push Key",
			DisplayName:  "notify Push Key (wimotek/notify)",
			Description:  "通过 POST ${NOTIFY_BASE_URL}/send/${NOTIFY_SENDKEY} 统一推送告警，由服务端按通知路由规则自动分发至已配置渠道",
			Enabled:      ntEn || (s.envSendKey != "" && s.store.GetSettingDefault(s.channelKey("wimotek_notify"), "") == ""),
			SupportsTest: true,
			EnvFallback:  s.envSendKey != "",
			LastTestAt:   ntAt,
			LastTestOk:   ntOk,
			LastTestMsg:  ntMsg,
			Config:       s.maskConfig("wimotek_notify", ntCfg),
			Fields: []map[string]any{
				{"key": "base_url", "label": "NOTIFY_BASE_URL", "type": "text", "placeholder": DefaultNotifyBaseURL},
				{"key": "send_key", "label": "NOTIFY_SENDKEY (Push Key)", "type": "password", "placeholder": "留空自动读取环境变量 NOTIFY_SENDKEY"},
				{"key": "default_priority", "label": "默认优先级", "type": "select", "options": []map[string]string{
					{"value": "low", "label": "Low (低)"},
					{"value": "normal", "label": "Normal (常规)"},
					{"value": "high", "label": "High (高)"},
					{"value": "critical", "label": "Critical (紧急)"},
				}},
				{"key": "source", "label": "系统来源标识 (source)", "type": "text", "placeholder": DefaultSourceName},
			},
		},
		{
			ID:           "email",
			ChannelID:    "email",
			Name:         "SMTP 邮件通道",
			DisplayName:  "SMTP 邮件通道",
			Description:  "用于发送邮箱注册验证码、余额不足预警与平台运维告警",
			Enabled:      emailEn,
			SupportsTest: true,
			LastTestAt:   emailAt,
			LastTestOk:   emailOk,
			LastTestMsg:  emailMsg,
			Config:       s.maskConfig("email", emailCfg),
			Fields: []map[string]any{
				{"key": "smtp_host", "label": "SMTP 服务器", "type": "text", "placeholder": "smtp.example.com"},
				{"key": "smtp_port", "label": "SMTP 端口", "type": "number", "default": 465, "placeholder": "465 / 587"},
				{"key": "smtp_ssl", "label": "启用 SSL/TLS 直连 (465 端口)", "type": "boolean"},
				{"key": "smtp_user", "label": "发件账号", "type": "text", "placeholder": "noreply@example.com"},
				{"key": "smtp_pass", "label": "授权码 / 密码", "type": "password", "placeholder": "留空保持不变"},
				{"key": "from_name", "label": "发件人名称", "type": "text", "default": "Wimotek SaaS Hub"},
				{"key": "to_email", "label": "管理员接收邮箱", "type": "text", "placeholder": "admin@example.com"},
			},
		},
		{
			ID:           "webhook",
			ChannelID:    "webhook",
			Name:         "通用 Webhook",
			DisplayName:  "通用 Webhook (钉钉/飞书/企微)",
			Description:  "向公网 HTTPS Webhook 发送 JSON 告警事件（自动阻断私网地址防 SSRF）",
			Enabled:      whEn,
			SupportsTest: true,
			LastTestAt:   whAt,
			LastTestOk:   whOk,
			LastTestMsg:  whMsg,
			Config:       s.maskConfig("webhook", whCfg),
			Fields: []map[string]any{
				{"key": "url", "label": "Webhook HTTPS URL", "type": "text", "placeholder": "https://open.feishu.cn/open-apis/bot/v2/hook/..."},
				{"key": "secret", "label": "签名密钥 (可选)", "type": "password", "placeholder": "留空保持不变"},
			},
		},
	}
}

func (s *Service) GetRoutingRules() RoutingRules {
	raw := s.store.GetSettingDefault("notify_routing_rules", "")
	rules := RoutingRules{
		NodeOffline:   true,
		RechargePaid:  true,
		SecurityAlert: true,
		BackupFailed:  true,
		DefaultSource: s.defaultSource,
	}
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &rules)
		if strings.TrimSpace(rules.DefaultSource) == "" {
			rules.DefaultSource = s.defaultSource
		}
	}
	return rules
}

func (s *Service) SaveRoutingRules(rules RoutingRules) error {
	if strings.TrimSpace(rules.DefaultSource) == "" {
		rules.DefaultSource = s.defaultSource
	}
	raw, _ := json.Marshal(rules)
	return s.store.SetSetting("notify_routing_rules", string(raw))
}

func (s *Service) ListLogs() []DeliveryLog {
	raw := s.store.GetSettingDefault("notify_recent_logs", "[]")
	var logs []DeliveryLog
	if err := json.Unmarshal([]byte(raw), &logs); err != nil {
		return []DeliveryLog{}
	}
	return logs
}

func (s *Service) appendLog(entry DeliveryLog) {
	s.logsMu.Lock()
	defer s.logsMu.Unlock()
	logs := s.ListLogs()
	logs = append([]DeliveryLog{entry}, logs...)
	if len(logs) > 50 {
		logs = logs[:50]
	}
	raw, _ := json.Marshal(logs)
	_ = s.store.SetSetting("notify_recent_logs", string(raw))
}

func (s *Service) recordTestResult(id string, ok bool, msg string) {
	en, cfg, _, _, _ := s.loadConfig(id)
	_ = s.saveChannelState(id, en, cfg, time.Now().Format("2006-01-02 15:04:05"), ok, msg)
}

func (s *Service) resolveNotifyParams(cfg map[string]any) (baseURL, sendKey, priority, source string) {
	baseURL, _ = cfg["base_url"].(string)
	if strings.TrimSpace(baseURL) == "" {
		baseURL = s.envBaseURL
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultNotifyBaseURL
	}
	sendKey, _ = cfg["send_key"].(string)
	if strings.TrimSpace(sendKey) == "" {
		sendKey = s.envSendKey
	}
	priority, _ = cfg["default_priority"].(string)
	if priority != "low" && priority != "normal" && priority != "high" && priority != "critical" {
		priority = "normal"
	}
	source, _ = cfg["source"].(string)
	if strings.TrimSpace(source) == "" {
		source = s.defaultSource
	}
	return
}

// DispatchAlert asynchronously sends an operational alert across all enabled channels without blocking callers.
func (s *Service) DispatchAlert(event, title, content, priority string) {
	rules := s.GetRoutingRules()
	switch event {
	case "node_offline":
		if !rules.NodeOffline {
			return
		}
	case "recharge_paid":
		if !rules.RechargePaid {
			return
		}
	case "security_alert":
		if !rules.SecurityAlert {
			return
		}
	case "backup_failed":
		if !rules.BackupFailed {
			return
		}
	}

	go func() {
		now := time.Now().Format("2006-01-02 15:04:05")
		ntEn, ntCfg, _, _, _ := s.loadConfig("wimotek_notify")
		if ntEn || (s.envSendKey != "" && s.store.GetSettingDefault(s.channelKey("wimotek_notify"), "") == "") {
			base, key, defPri, src := s.resolveNotifyParams(ntCfg)
			if priority == "" {
				priority = defPri
			}
			err := NotifyClient(context.Background(), base, key, NotifyPayload{
				Title:    title,
				Content:  content,
				Priority: priority,
				Source:   src,
			})
			msg := "推送成功"
			if err != nil {
				msg = err.Error()
			}
			s.appendLog(DeliveryLog{Time: now, Channel: "wimotek_notify", Event: event, Priority: priority, Title: title, Ok: err == nil, Message: msg})
		}

		emailEn, emailCfg, _, _, _ := s.loadConfig("email")
		if emailEn {
			host, _ := emailCfg["smtp_host"].(string)
			user, _ := emailCfg["smtp_user"].(string)
			pass, _ := emailCfg["smtp_pass"].(string)
			to, _ := emailCfg["to_email"].(string)
			port := 465
			if p, ok := emailCfg["smtp_port"].(float64); ok && p > 0 {
				port = int(p)
			}
			err := s.SendEmailDirect(host, port, user, pass, to, title, content)
			msg := "发送成功"
			if err != nil {
				msg = err.Error()
			}
			s.appendLog(DeliveryLog{Time: now, Channel: "email", Event: event, Priority: priority, Title: title, Ok: err == nil, Message: msg})
		}

		whEn, whCfg, _, _, _ := s.loadConfig("webhook")
		if whEn {
			rawURL, _ := whCfg["url"].(string)
			err := s.sendWebhook(rawURL, event, title, content, priority)
			msg := "发送成功"
			if err != nil {
				msg = err.Error()
			}
			s.appendLog(DeliveryLog{Time: now, Channel: "webhook", Event: event, Priority: priority, Title: title, Ok: err == nil, Message: msg})
		}
	}()
}

// SendEmailDirect sends an email with explicit SMTP parameters (used by SetupWizard test-smtp and verification codes).
func (s *Service) SendEmailDirect(host string, port int, user, pass, to, subject, body string) error {
	host = strings.TrimSpace(host)
	user = strings.TrimSpace(user)
	to = strings.TrimSpace(to)
	if host == "" || user == "" || to == "" {
		return errors.New("SMTP host, user, and recipient email are required")
	}
	if port <= 0 {
		port = 465
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	msg := strings.Join([]string{
		"From: " + user,
		"To: " + to,
		"Subject: " + subject,
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8",
		"",
		body,
	}, "\r\n")
	auth := smtp.PlainAuth("", user, pass, host)
	rcpts := strings.Split(to, ",")
	for i := range rcpts {
		rcpts[i] = strings.TrimSpace(rcpts[i])
	}

	if port == 465 {
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 10 * time.Second}, "tcp", addr, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		if err != nil {
			return err
		}
		client, err := smtp.NewClient(conn, host)
		if err != nil {
			_ = conn.Close()
			return err
		}
		defer client.Quit()
		if err := client.Auth(auth); err != nil {
			return err
		}
		if err := client.Mail(user); err != nil {
			return err
		}
		for _, r := range rcpts {
			if r != "" {
				if err := client.Rcpt(r); err != nil {
					return err
				}
			}
		}
		w, err := client.Data()
		if err != nil {
			return err
		}
		_, err = w.Write([]byte(msg))
		if err != nil {
			return err
		}
		return w.Close()
	}
	return smtp.SendMail(addr, auth, user, rcpts, []byte(msg))
}

func (s *Service) SendVerificationEmail(toEmail, code string) error {
	_, cfg, _, _, _ := s.loadConfig("email")
	host, _ := cfg["smtp_host"].(string)
	user, _ := cfg["smtp_user"].(string)
	pass, _ := cfg["smtp_pass"].(string)
	port := 465
	if p, ok := cfg["smtp_port"].(float64); ok && p > 0 {
		port = int(p)
	}
	return s.SendEmailDirect(host, port, user, pass, toEmail, "Wimotek SaaS 邮箱验证码", fmt.Sprintf("您的邮箱验证码为：%s（10分钟内有效，请勿泄露给他人）。", code))
}

func (s *Service) sendWebhook(rawURL, event, title, content, priority string) error {
	if err := validatePublicWebhookURL(rawURL); err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{
		"event":    event,
		"title":    title,
		"content":  content,
		"message":  content,
		"priority": priority,
		"source":   s.defaultSource,
		"ts":       time.Now().Unix(),
	})
	resp, err := (&http.Client{Timeout: NotifyTimeout}).Post(rawURL, "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("webhook HTTP %d", resp.StatusCode)
	}
	return nil
}

// TestChannel dispatches a test alert to a specific channel ID and records its outcome.
func (s *Service) TestChannel(id, overrideTarget string) error {
	id = strings.TrimSpace(id)
	_, cfg, _, _, _ := s.loadConfig(id)
	now := time.Now().Format("2006-01-02 15:04:05")

	var err error
	title := "Chromium Sync SaaS 测试通知"
	content := fmt.Sprintf("这是一条来自 **%s** 的测试通知。\n\n- 通道：`%s`\n- 时间：`%s`", s.defaultSource, id, now)

	switch id {
	case "wimotek_notify":
		base, key, pri, src := s.resolveNotifyParams(cfg)
		if strings.TrimSpace(overrideTarget) != "" {
			key = strings.TrimSpace(overrideTarget)
		}
		err = NotifyClient(context.Background(), base, key, NotifyPayload{
			Title:    title,
			Content:  content,
			Priority: pri,
			Source:   src,
		})

	case "email":
		host, _ := cfg["smtp_host"].(string)
		user, _ := cfg["smtp_user"].(string)
		pass, _ := cfg["smtp_pass"].(string)
		to, _ := cfg["to_email"].(string)
		if overrideTarget != "" {
			to = overrideTarget
		}
		port := 465
		if p, ok := cfg["smtp_port"].(float64); ok && p > 0 {
			port = int(p)
		}
		err = s.SendEmailDirect(host, port, user, pass, to, title, "Go 原生 SaaS Hub SMTP 通道测试成功。")

	case "webhook":
		rawURL, _ := cfg["url"].(string)
		err = s.sendWebhook(rawURL, "system_test", title, content, "normal")

	default:
		return errors.New("不支持的通知渠道: " + id)
	}

	msg := "测试推送成功"
	if err != nil {
		msg = err.Error()
	}
	s.recordTestResult(id, err == nil, msg)
	s.appendLog(DeliveryLog{
		Time:     now,
		Channel:  id,
		Event:    "system_test",
		Priority: "normal",
		Title:    title,
		Ok:       err == nil,
		Message:  msg,
	})
	return err
}

func validatePublicWebhookURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return errors.New("invalid webhook URL")
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return errors.New("private/local webhook hostnames are blocked")
	}
	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return errors.New("failed to resolve webhook host")
	}
	for _, ip := range ips {
		if !edgeagent.IsPublicIP(ip.String()) {
			return errors.New("non-public webhook IP blocked for security")
		}
	}
	return nil
}
