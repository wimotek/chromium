package notify

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/wimotek/chromium-sync-saas/internal/store"
	"github.com/wimotek/hubcore/pkg/edgeagent"
)

// ChannelDescriptor describes a pluggable notification channel for the Vue UI.
type ChannelDescriptor struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Enabled     bool             `json:"enabled"`
	Config      map[string]any   `json:"config"`
	Fields      []map[string]any `json:"fields"`
}

// Service manages pluggable notification channels (email, serverchan, webhook).
type Service struct {
	store *store.Store
}

func NewService(st *store.Store) *Service {
	return &Service{store: st}
}

func (s *Service) channelKey(id string) string {
	return "notify_channel_" + id
}

func (s *Service) loadConfig(id string) (bool, map[string]any) {
	raw := s.store.GetSettingDefault(s.channelKey(id), "{}")
	var saved struct {
		Enabled bool           `json:"enabled"`
		Config  map[string]any `json:"config"`
	}
	_ = json.Unmarshal([]byte(raw), &saved)
	if saved.Config == nil {
		saved.Config = map[string]any{}
	}
	return saved.Enabled, saved.Config
}

func (s *Service) SaveChannel(id string, enabled bool, cfg map[string]any) error {
	if cfg == nil {
		cfg = map[string]any{}
	}
	payload := map[string]any{
		"enabled": enabled,
		"config":  cfg,
	}
	raw, _ := json.Marshal(payload)
	return s.store.SetSetting(s.channelKey(id), string(raw))
}

func (s *Service) ListChannels() []ChannelDescriptor {
	emailEn, emailCfg := s.loadConfig("email")
	scEn, scCfg := s.loadConfig("serverchan")
	whEn, whCfg := s.loadConfig("webhook")

	return []ChannelDescriptor{
		{
			ID:          "email",
			Name:        "SMTP 邮件通道",
			Description: "用于发送邮箱注册验证码、余额不足预警与平台运维告警",
			Enabled:     emailEn,
			Config:      emailCfg,
			Fields: []map[string]any{
				{"key": "smtp_host", "label": "SMTP 服务器", "type": "text"},
				{"key": "smtp_port", "label": "SMTP 端口", "type": "number", "default": 465},
				{"key": "smtp_user", "label": "发件账号", "type": "text"},
				{"key": "smtp_pass", "label": "授权码 / 密码", "type": "password"},
				{"key": "from_name", "label": "发件人名称", "type": "text", "default": "Wimotek SaaS Hub"},
				{"key": "to_email", "label": "管理员接收邮箱", "type": "text"},
			},
		},
		{
			ID:          "serverchan",
			Name:        "Server酱 微信通知",
			Description: "通过 sctapi.ftqq.com 推送系统告警至管理员微信",
			Enabled:     scEn,
			Config:      scCfg,
			Fields: []map[string]any{
				{"key": "send_key", "label": "SendKey", "type": "password"},
			},
		},
		{
			ID:          "webhook",
			Name:        "通用 Webhook (钉钉/飞书/企微)",
			Description: "向公网 HTTPS Webhook 发送 JSON 告警事件（自动阻断私网地址防 SSRF）",
			Enabled:     whEn,
			Config:      whCfg,
			Fields: []map[string]any{
				{"key": "url", "label": "Webhook HTTPS URL", "type": "text"},
				{"key": "secret", "label": "签名密钥 (可选)", "type": "password"},
			},
		},
	}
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
	_, cfg := s.loadConfig("email")
	host, _ := cfg["smtp_host"].(string)
	user, _ := cfg["smtp_user"].(string)
	pass, _ := cfg["smtp_pass"].(string)
	port := 465
	if p, ok := cfg["smtp_port"].(float64); ok && p > 0 {
		port = int(p)
	}
	return s.SendEmailDirect(host, port, user, pass, toEmail, "Wimotek SaaS 邮箱验证码", fmt.Sprintf("您的邮箱验证码为：%s（10分钟内有效，请勿泄露给他人）。", code))
}

// TestChannel dispatches a test alert to a specific channel ID.
func (s *Service) TestChannel(id, overrideTarget string) error {
	_, cfg := s.loadConfig(id)
	switch id {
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
		return s.SendEmailDirect(host, port, user, pass, to, "Wimotek SaaS Hub 邮件测试", "Go 原生 SaaS Hub SMTP 通道测试成功。")

	case "serverchan":
		key, _ := cfg["send_key"].(string)
		if strings.TrimSpace(key) == "" {
			return errors.New("ServerChan send_key is empty")
		}
		form := url.Values{}
		form.Set("title", "Wimotek SaaS Hub 测试通知")
		form.Set("desp", "Go 原生 SaaS Hub Server酱通道测试成功。")
		resp, err := (&http.Client{Timeout: 10 * time.Second}).PostForm(fmt.Sprintf("https://sctapi.ftqq.com/%s.send", url.PathEscape(key)), form)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
			return fmt.Errorf("ServerChan HTTP %d: %s", resp.StatusCode, string(b))
		}
		return nil

	case "webhook":
		rawURL, _ := cfg["url"].(string)
		if err := validatePublicWebhookURL(rawURL); err != nil {
			return err
		}
		body, _ := json.Marshal(map[string]any{
			"event":   "test",
			"title":   "Wimotek SaaS Hub Webhook Test",
			"message": "Go Native SaaS Hub webhook channel verified.",
			"ts":      time.Now().Unix(),
		})
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Post(rawURL, "application/json", bytes.NewReader(body))
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return fmt.Errorf("webhook HTTP %d", resp.StatusCode)
		}
		return nil

	default:
		return errors.New("unknown notification channel: " + id)
	}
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
