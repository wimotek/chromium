package healthcheck

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/wimotek/url/internal/db"
)

type Result struct {
	Status    string    `json:"status"` // "healthy" | "invalid"
	HTTPCode  int       `json:"httpCode"`
	Error     string    `json:"error"`
	LatencyMs int64     `json:"latencyMs"`
	CheckedAt time.Time `json:"checkedAt"`
}

type BatchItemResult struct {
	ID        string `json:"id"`
	Slug      string `json:"slug"`
	Status    string `json:"status"`
	HTTPCode  int    `json:"httpCode"`
	Error     string `json:"error"`
	CheckedAt string `json:"checkedAt"`
}

type BatchSummary struct {
	Checked int               `json:"checked"`
	Healthy int               `json:"healthy"`
	Invalid int               `json:"invalid"`
	Results []BatchItemResult `json:"results"`
}

var (
	cgnatNet    *net.IPNet
	benchNet    *net.IPNet
	reservedNet *net.IPNet
)

func init() {
	_, cgnatNet, _ = net.ParseCIDR("100.64.0.0/10")
	_, benchNet, _ = net.ParseCIDR("198.18.0.0/15")
	_, reservedNet, _ = net.ParseCIDR("240.0.0.0/4")
}

func NormalizeTimeoutSec(sec int) int {
	if sec < 2 {
		if sec <= 0 {
			return 5
		}
		return 2
	}
	if sec > 15 {
		return 15
	}
	return sec
}

// IsBlockedIP returns true for loopback, RFC1918 private, link-local/cloud-metadata,
// CGNAT, multicast, unspecified, and reserved IP ranges.
func IsBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	if cgnatNet != nil && cgnatNet.Contains(ip) {
		return true
	}
	if benchNet != nil && benchNet.Contains(ip) {
		return true
	}
	if reservedNet != nil && reservedNet.Contains(ip) {
		return true
	}
	return false
}

func IsBlockedHost(rawHost string) bool {
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rawHost), "."))
	host = strings.Trim(host, "[]")
	if host == "" {
		return true
	}
	if host == "localhost" ||
		strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") ||
		host == "metadata" ||
		host == "metadata.google.internal" ||
		host == "host.docker.internal" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return IsBlockedIP(ip)
	}
	return false
}

func ClassifyHTTPStatus(code int) (string, string) {
	if code >= 200 && code < 400 {
		return "healthy", ""
	}
	// 401/403/429 indicate the destination host is online and responding (auth/WAF/rate limit).
	if code == http.StatusUnauthorized || code == http.StatusForbidden || code == http.StatusTooManyRequests {
		return "healthy", ""
	}
	if code == http.StatusNotFound {
		return "invalid", "HTTP 404 页面不存在"
	}
	if code == http.StatusGone {
		return "invalid", "HTTP 410 资源已失效"
	}
	if code >= 400 && code < 500 {
		return "invalid", fmt.Sprintf("HTTP %d 目标地址异常", code)
	}
	if code >= 500 && code < 600 {
		return "invalid", fmt.Sprintf("HTTP %d 目标服务器错误", code)
	}
	return "invalid", fmt.Sprintf("HTTP %d 响应异常", code)
}

var errBlockedDestination = errors.New("blocked internal destination")
var errTooManyRedirects = errors.New("too many redirects")

func classifyProbeError(err error, timeoutSec int) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, errBlockedDestination) {
		return "禁止探测内网或本机地址"
	}
	if errors.Is(err, errTooManyRedirects) {
		return "目标网址重定向次数过多 (>5)"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Sprintf("连接超时 (%ds)", timeoutSec)
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return fmt.Sprintf("连接超时 (%ds)", timeoutSec)
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "DNS 解析失败（域名不存在）"
	}
	lower := strings.ToLower(err.Error())
	switch {
	case strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline exceeded"):
		return fmt.Sprintf("连接超时 (%ds)", timeoutSec)
	case strings.Contains(lower, "no such host") || strings.Contains(lower, "server misbehaving"):
		return "DNS 解析失败（域名不存在）"
	case strings.Contains(lower, "connection refused"):
		return "目标端口拒绝连接"
	case strings.Contains(lower, "connection reset") || strings.Contains(lower, "eof"):
		return "连接被目标主机重置"
	case strings.Contains(lower, "x509") || strings.Contains(lower, "tls") || strings.Contains(lower, "certificate"):
		return "SSL/TLS 证书校验失败"
	default:
		return "无法连接到目标网址"
	}
}

func newSafeHTTPClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{
		Timeout:   timeout,
		KeepAlive: 0,
	}
	transport := &http.Transport{
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if IsBlockedHost(host) {
				return nil, errBlockedDestination
			}
			if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
				if IsBlockedIP(ip) {
					return nil, errBlockedDestination
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
			}
			var selected net.IP
			for _, ipAddr := range ips {
				if IsBlockedIP(ipAddr.IP) {
					return nil, errBlockedDestination
				}
				if selected == nil {
					selected = ipAddr.IP
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(selected.String(), port))
		},
	}

	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errTooManyRedirects
			}
			scheme := strings.ToLower(req.URL.Scheme)
			if scheme != "http" && scheme != "https" {
				return errBlockedDestination
			}
			if IsBlockedHost(req.URL.Hostname()) {
				return errBlockedDestination
			}
			return nil
		},
	}
}

// Probe performs a fast, bounded, SSRF-safe reachability check against rawURL.
func Probe(parentCtx context.Context, rawURL string, timeoutSec int) Result {
	started := time.Now()
	clamped := NormalizeTimeoutSec(timeoutSec)
	checkedAt := time.Now().UTC()

	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return Result{
			Status:    "invalid",
			HTTPCode:  0,
			Error:     "网址格式无效",
			LatencyMs: time.Since(started).Milliseconds(),
			CheckedAt: checkedAt,
		}
	}
	if IsBlockedHost(u.Hostname()) {
		return Result{
			Status:    "invalid",
			HTTPCode:  0,
			Error:     "禁止探测内网或本机地址",
			LatencyMs: time.Since(started).Milliseconds(),
			CheckedAt: checkedAt,
		}
	}

	timeout := time.Duration(clamped) * time.Second
	ctx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

	client := newSafeHTTPClient(timeout)

	doReq := func(method string) (*http.Response, error) {
		req, reqErr := http.NewRequestWithContext(ctx, method, u.String(), nil)
		if reqErr != nil {
			return nil, reqErr
		}
		req.Header.Set("User-Agent", "wimotek-url-healthcheck/1.0")
		req.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
		if method == http.MethodGet {
			req.Header.Set("Range", "bytes=0-0")
		}
		return client.Do(req)
	}

	resp, err := doReq(http.MethodHead)
	if err != nil {
		return Result{
			Status:    "invalid",
			HTTPCode:  0,
			Error:     classifyProbeError(err, clamped),
			LatencyMs: time.Since(started).Milliseconds(),
			CheckedAt: time.Now().UTC(),
		}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 512))
	_ = resp.Body.Close()

	if resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented {
		resp2, err2 := doReq(http.MethodGet)
		if err2 != nil {
			return Result{
				Status:    "invalid",
				HTTPCode:  0,
				Error:     classifyProbeError(err2, clamped),
				LatencyMs: time.Since(started).Milliseconds(),
				CheckedAt: time.Now().UTC(),
			}
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp2.Body, 512))
		_ = resp2.Body.Close()
		resp = resp2
	}

	status, errMsg := ClassifyHTTPStatus(resp.StatusCode)
	return Result{
		Status:    status,
		HTTPCode:  resp.StatusCode,
		Error:     errMsg,
		LatencyMs: time.Since(started).Milliseconds(),
		CheckedAt: time.Now().UTC(),
	}
}

func SaveLinkHealth(store *db.Store, linkID string, res Result) error {
	if store == nil {
		return nil
	}
	return store.WithWriteLock(func(conn *sql.DB) error {
		_, err := conn.Exec(
			`UPDATE short_links SET health_status = ?, health_http_code = ?, health_error = ?, health_checked_at = ? WHERE id = ?`,
			res.Status, res.HTTPCode, res.Error, res.CheckedAt.UTC(), linkID,
		)
		return err
	})
}

func CheckAndSaveLink(ctx context.Context, store *db.Store, linkID, targetURL string, timeoutSec int) Result {
	res := Probe(ctx, targetURL, timeoutSec)
	_ = SaveLinkHealth(store, linkID, res)
	return res
}

type linkTarget struct {
	ID        string
	Slug      string
	TargetURL string
}

// CheckLinksBatch probes the specified link IDs (or all links if ids is empty) with bounded concurrency.
// If ownerFilter is non-empty, only links owned by ownerFilter are checked.
func CheckLinksBatch(ctx context.Context, store *db.Store, ids []string, ownerFilter string, timeoutSec int) (BatchSummary, error) {
	conn := store.DB()
	if conn == nil {
		return BatchSummary{}, fmt.Errorf("database not initialized")
	}

	var targets []linkTarget
	if len(ids) > 0 {
		for _, id := range ids {
			var t linkTarget
			var ownerID string
			if err := conn.QueryRowContext(ctx, `SELECT id, slug, target_url, owner_id FROM short_links WHERE id = ?`, id).Scan(&t.ID, &t.Slug, &t.TargetURL, &ownerID); err == nil {
				if ownerFilter != "" && ownerID != ownerFilter {
					continue
				}
				targets = append(targets, t)
			}
		}
	} else {
		var rows *sql.Rows
		var err error
		if ownerFilter != "" {
			rows, err = conn.QueryContext(ctx, `SELECT id, slug, target_url FROM short_links WHERE owner_id = ? ORDER BY created_at DESC LIMIT 500`, ownerFilter)
		} else {
			rows, err = conn.QueryContext(ctx, `SELECT id, slug, target_url FROM short_links ORDER BY created_at DESC LIMIT 500`)
		}
		if err != nil {
			return BatchSummary{}, err
		}
		defer rows.Close()
		for rows.Next() {
			var t linkTarget
			if rows.Scan(&t.ID, &t.Slug, &t.TargetURL) == nil {
				targets = append(targets, t)
			}
		}
	}

	summary := BatchSummary{
		Checked: len(targets),
		Results: make([]BatchItemResult, 0, len(targets)),
	}
	if len(targets) == 0 {
		return summary, nil
	}

	workers := 5
	if len(targets) < workers {
		workers = len(targets)
	}
	jobs := make(chan linkTarget, len(targets))
	for _, t := range targets {
		jobs <- t
	}
	close(jobs)

	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				res := CheckAndSaveLink(ctx, store, job.ID, job.TargetURL, timeoutSec)
				mu.Lock()
				if res.Status == "healthy" {
					summary.Healthy++
				} else {
					summary.Invalid++
				}
				summary.Results = append(summary.Results, BatchItemResult{
					ID:        job.ID,
					Slug:      job.Slug,
					Status:    res.Status,
					HTTPCode:  res.HTTPCode,
					Error:     res.Error,
					CheckedAt: res.CheckedAt.UTC().Format(time.RFC3339),
				})
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return summary, nil
}
