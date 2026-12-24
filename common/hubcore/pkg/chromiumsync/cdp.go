package chromiumsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// TunnelCommander abstracts Hub-side reverse/public WSS node RPC execution.
type TunnelCommander interface {
	IsConnected(nodeID int64) bool
	SendCommand(ctx context.Context, nodeID int64, action string, payload map[string]any, timeout time.Duration) (map[string]any, error)
}

// NodeDescriptor carries the minimal connection metadata needed to reach a node's CDP.
type NodeDescriptor struct {
	ID              int64
	ConnType        string
	IsLocal         bool
	DirectHost      string
	RemoteCDPPort   int
	LocalBindPort   int
	NetworkMode     string
	RecommendedAddr string
}

// ResolveCDPEndpoint computes the direct HTTP host:port for local, direct, or SSH-forwarded nodes.
func ResolveCDPEndpoint(node NodeDescriptor) (string, int) {
	if node.ConnType == "direct" {
		host := strings.TrimSpace(node.DirectHost)
		if host == "" {
			host = "127.0.0.1"
		}
		port := node.RemoteCDPPort
		if port <= 0 {
			port = 9222
		}
		return host, port
	}
	if node.IsLocal {
		port := node.RemoteCDPPort
		if port <= 0 {
			port = 9222
		}
		return "127.0.0.1", port
	}
	port := node.LocalBindPort
	if port <= 0 {
		port = 9222
	}
	return "127.0.0.1", port
}

func formatHTTPHostPort(host string, port int) string {
	h := strings.Trim(strings.TrimSpace(host), "[]")
	if strings.Contains(h, ":") {
		return fmt.Sprintf("[%s]:%d", h, port)
	}
	return fmt.Sprintf("%s:%d", h, port)
}

func fetchBrowserWSURL(ctx context.Context, host string, port int) (string, error) {
	url := fmt.Sprintf("http://%s/json/version", formatHTTPHostPort(host, port))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("cdp /json/version HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var payload struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", err
	}
	if payload.WebSocketDebuggerURL == "" {
		return "", errors.New("missing webSocketDebuggerUrl in /json/version")
	}
	return payload.WebSocketDebuggerURL, nil
}

func sendDirectCDPCommand(ctx context.Context, wsURL string, method string, params map[string]any) (json.RawMessage, error) {
	dialer := websocket.Dialer{HandshakeTimeout: 8 * time.Second}
	conn, _, err := dialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(20 * time.Second)
	}
	_ = conn.SetReadDeadline(deadline)
	_ = conn.SetWriteDeadline(deadline)

	reqPayload := map[string]any{
		"id":     1,
		"method": method,
	}
	if params != nil {
		reqPayload["params"] = params
	}
	if err := conn.WriteJSON(reqPayload); err != nil {
		return nil, err
	}

	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return nil, err
		}
		var resp struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			continue
		}
		if resp.ID != 1 {
			continue
		}
		if resp.Error != nil {
			return nil, fmt.Errorf("CDP error %d: %s", resp.Error.Code, resp.Error.Message)
		}
		return resp.Result, nil
	}
}

// FetchCookiesNative retrieves all cookies from an edge node (via tunnel) or direct/SSH CDP endpoint.
func FetchCookiesNative(ctx context.Context, node NodeDescriptor, commander TunnelCommander) ([]Cookie, error) {
	if node.ConnType == "reverse" || node.ConnType == "edge_agent" || node.ConnType == "public_wss" {
		if commander == nil || !commander.IsConnected(node.ID) {
			return nil, fmt.Errorf("node %d edge tunnel offline", node.ID)
		}
		res, err := commander.SendCommand(ctx, node.ID, "fetch_cookies", map[string]any{}, 25*time.Second)
		if err != nil {
			return nil, err
		}
		return extractCookieSlice(res["cookies"]), nil
	}

	host, port := ResolveCDPEndpoint(node)
	wsURL, err := fetchBrowserWSURL(ctx, host, port)
	if err != nil {
		return nil, err
	}
	raw, err := sendDirectCDPCommand(ctx, wsURL, "Storage.getCookies", nil)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Cookies []Cookie `json:"cookies"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	return parsed.Cookies, nil
}

// InjectCookiesNative pushes a cookie batch into an edge node or direct/SSH CDP browser.
func InjectCookiesNative(ctx context.Context, node NodeDescriptor, cookies []Cookie, commander TunnelCommander) (int, error) {
	if len(cookies) == 0 {
		return 0, nil
	}
	normalized := make([]Cookie, 0, len(cookies))
	for _, c := range cookies {
		if n, ok := NormalizeCookieForCDP(c); ok {
			normalized = append(normalized, n)
		}
	}
	if len(normalized) == 0 {
		return 0, nil
	}

	if node.ConnType == "reverse" || node.ConnType == "edge_agent" || node.ConnType == "public_wss" {
		if commander == nil || !commander.IsConnected(node.ID) {
			return 0, fmt.Errorf("node %d edge tunnel offline", node.ID)
		}
		res, err := commander.SendCommand(ctx, node.ID, "inject_cookies", map[string]any{
			"payload": map[string]any{
				"cookies": normalized,
			},
			"cookies": normalized,
		}, 30*time.Second)
		if err != nil {
			return 0, err
		}
		if cnt, ok := res["injected_count"].(float64); ok {
			return int(cnt), nil
		}
		if cnt, ok := res["injected"].(float64); ok {
			return int(cnt), nil
		}
		return len(normalized), nil
	}

	host, port := ResolveCDPEndpoint(node)
	wsURL, err := fetchBrowserWSURL(ctx, host, port)
	if err != nil {
		return 0, err
	}
	_, err = sendDirectCDPCommand(ctx, wsURL, "Storage.setCookies", map[string]any{
		"cookies": normalized,
	})
	if err != nil {
		return 0, err
	}
	return len(normalized), nil
}

// PurgeStaleCookies deletes cookies matching policy on either an edge node or direct CDP endpoint.
func PurgeStaleCookies(ctx context.Context, node NodeDescriptor, policy CookiePolicyConfig, commander TunnelCommander) (int, error) {
	if !policy.CleanupEnabled {
		return 0, nil
	}
	if node.ConnType == "reverse" || node.ConnType == "edge_agent" || node.ConnType == "public_wss" {
		if commander == nil || !commander.IsConnected(node.ID) {
			return 0, fmt.Errorf("node %d edge tunnel offline", node.ID)
		}
		cleanupRules := map[string]any{
			"max_age_days": policy.CleanupMaxAgeDays,
			"domains":      policy.CleanupDomains,
			"keywords":     policy.CleanupKeywords,
			"session_only": policy.CleanupSession,
		}
		res, err := commander.SendCommand(ctx, node.ID, "purge_cookies", map[string]any{
			"payload": map[string]any{
				"exclude_domains": []string{},
				"cleanup_rules":   cleanupRules,
				"targets":         []map[string]any{},
			},
			"rules": cleanupRules,
		}, 30*time.Second)
		if err != nil {
			return 0, err
		}
		if cnt, ok := res["purged_count"].(float64); ok {
			return int(cnt), nil
		}
		if cnt, ok := res["deleted"].(float64); ok {
			return int(cnt), nil
		}
		return 0, nil
	}

	cookies, err := FetchCookiesNative(ctx, node, commander)
	if err != nil {
		return 0, err
	}
	targets := BuildCleanupTargets(cookies, policy)
	if len(targets) == 0 {
		return 0, nil
	}

	host, port := ResolveCDPEndpoint(node)
	wsURL, err := fetchBrowserWSURL(ctx, host, port)
	if err != nil {
		return 0, err
	}
	deleted := 0
	for _, c := range targets {
		params := map[string]any{
			"name":   strField(c, "name"),
			"domain": strField(c, "domain"),
			"path":   strField(c, "path"),
		}
		if _, err := sendDirectCDPCommand(ctx, wsURL, "Network.deleteCookies", params); err == nil {
			deleted++
		}
	}
	return deleted, nil
}

// ProbeNodeCookies checks reachability and returns current cookie count.
func ProbeNodeCookies(ctx context.Context, node NodeDescriptor, commander TunnelCommander) (int, error) {
	cookies, err := FetchCookiesNative(ctx, node, commander)
	if err != nil {
		return 0, err
	}
	return len(cookies), nil
}

func extractCookieSlice(raw any) []Cookie {
	if raw == nil {
		return nil
	}
	if existing, ok := raw.([]Cookie); ok {
		return existing
	}
	items, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]Cookie, 0, len(items))
	for _, item := range items {
		if m, ok := item.(map[string]any); ok {
			out = append(out, Cookie(m))
		}
	}
	return out
}
