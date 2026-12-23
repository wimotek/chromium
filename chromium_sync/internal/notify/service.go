package notify

import (
	"crypto/tls"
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

	"github.com/wimotek/chromium-sync-hub/internal/store"
)

// Service sends operational alerts via native Go SMTP (SSL 465 / STARTTLS 587) and ServerChan webhooks.
type Service struct {
	store *store.Store
}

// NewService constructs a notification service backed by DB settings.
func NewService(st *store.Store) *Service {
	return &Service{store: st}
}

// SendAlert dispatches an alert asynchronously to all enabled channels.
func (s *Service) SendAlert(title, content string) {
	go func() {
		if s.store.GetSettingDefault("notify_email_enabled", "0") == "1" {
			_ = s.SendEmail(title, content)
		}
		if s.store.GetSettingDefault("notify_serverchan_enabled", "0") == "1" {
			_ = s.SendServerChan(title, content)
		}
	}()
}

// SendEmail sends a plain/UTF-8 email using configured SMTP settings.
func (s *Service) SendEmail(subject, body string) error {
	host := strings.TrimSpace(s.store.GetSettingDefault("notify_smtp_host", ""))
	portStr := strings.TrimSpace(s.store.GetSettingDefault("notify_smtp_port", "465"))
	user := strings.TrimSpace(s.store.GetSettingDefault("notify_smtp_user", ""))
	pass := s.store.GetSettingDefault("notify_smtp_pass", "")
	to := strings.TrimSpace(s.store.GetSettingDefault("notify_email_to", ""))

	if host == "" || user == "" || to == "" {
		return errors.New("SMTP host, user, and recipient email are required")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 {
		port = 465
	}

	addr := net.JoinHostPort(host, strconv.Itoa(port))
	msg := strings.Join([]string{
		fmt.Sprintf("From: %s", user),
		fmt.Sprintf("To: %s", to),
		fmt.Sprintf("Subject: %s", subject),
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8",
		"",
		body,
	}, "\r\n")

	auth := smtp.PlainAuth("", user, pass, host)
	recipients := strings.Split(to, ",")
	for i := range recipients {
		recipients[i] = strings.TrimSpace(recipients[i])
	}

	if port == 465 {
		tlsCfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
		dialer := &net.Dialer{Timeout: 10 * time.Second}
		conn, err := tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
		if err != nil {
			return fmt.Errorf("smtp tls dial: %w", err)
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
		for _, rcpt := range recipients {
			if rcpt != "" {
				if err := client.Rcpt(rcpt); err != nil {
					return err
				}
			}
		}
		w, err := client.Data()
		if err != nil {
			return err
		}
		if _, err := w.Write([]byte(msg)); err != nil {
			return err
		}
		return w.Close()
	}

	return smtp.SendMail(addr, auth, user, recipients, []byte(msg))
}

// SendServerChan pushes a notification via Server酱 (sctapi.ftqq.com).
func (s *Service) SendServerChan(title, desp string) error {
	sendKey := strings.TrimSpace(s.store.GetSettingDefault("notify_serverchan_key", ""))
	if sendKey == "" {
		return errors.New("ServerChan SendKey is not configured")
	}
	endpoint := fmt.Sprintf("https://sctapi.ftqq.com/%s.send", url.PathEscape(sendKey))
	form := url.Values{}
	form.Set("title", title)
	form.Set("desp", desp)

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.PostForm(endpoint, form)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("ServerChan HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}
