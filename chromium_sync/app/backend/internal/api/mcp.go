package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/wimotek/chromium-sync-hub/internal/store"
	"github.com/wimotek/hubcore/pkg/chromiumsync"
	"github.com/wimotek/hubcore/pkg/edgeagent"
	"github.com/wimotek/hubcore/pkg/hubnet"
)

type jsonRPCRequest struct {
	JSONRPC string         `json:"jsonrpc"`
	ID      any            `json:"id,omitempty"`
	Method  string         `json:"method"`
	Params  map[string]any `json:"params,omitempty"`
}

func writeRPCResult(w http.ResponseWriter, id any, result any) {
	writeJSON(w, http.StatusOK, map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	})
}

func writeRPCError(w http.ResponseWriter, id any, code int, msg string) {
	writeJSON(w, http.StatusOK, map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error": map[string]any{
			"code":    code,
			"message": msg,
		},
	})
}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		// Streamable HTTP optional SSE health probe
		w.Header().Set("Content-Type", "application/json")
		writeJSON(w, http.StatusOK, map[string]any{
			"server":   "wimotek-chromium-sync-mcp",
			"protocol": "2025-03-26",
			"engine":   "go-native",
			"status":   "ready",
		})
		return
	}
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	var req jsonRPCRequest
	if err := decodeJSON(r, &req); err != nil {
		writeRPCError(w, nil, -32700, "Parse error: "+err.Error())
		return
	}

	switch req.Method {
	case "initialize":
		sessionID := edgeagent.GeneratePrefixedToken("mcp_", 12)
		w.Header().Set("Mcp-Session-Id", sessionID)
		writeRPCResult(w, req.ID, map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities": map[string]any{
				"tools":     map[string]any{"listChanged": false},
				"resources": map[string]any{"subscribe": false, "listChanged": false},
			},
			"serverInfo": map[string]any{
				"name":    "wimotek-chromium-sync-hub",
				"version": s.cfg.Version,
			},
		})
	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
	case "ping":
		writeRPCResult(w, req.ID, map[string]any{})
	case "tools/list":
		writeRPCResult(w, req.ID, map[string]any{"tools": mcpToolDefinitions()})
	case "resources/list":
		writeRPCResult(w, req.ID, map[string]any{
			"resources": []map[string]any{
				{
					"uri":         "chromium://nodes/online",
					"name":        "Online Chromium Nodes",
					"description": "Live list of online API-enabled Chromium CDP nodes in the cluster",
					"mimeType":    "application/json",
				},
			},
		})
	case "resources/read":
		uri, _ := req.Params["uri"].(string)
		if uri != "chromium://nodes/online" {
			writeRPCError(w, req.ID, -32602, "Unknown resource URI: "+uri)
			return
		}
		nodes := s.collectMCPNodes(r)
		raw, _ := json.MarshalIndent(nodes, "", "  ")
		writeRPCResult(w, req.ID, map[string]any{
			"contents": []map[string]any{
				{
					"uri":      uri,
					"mimeType": "application/json",
					"text":     string(raw),
				},
			},
		})
	case "tools/call":
		toolName, _ := req.Params["name"].(string)
		args, _ := req.Params["arguments"].(map[string]any)
		if args == nil {
			args = map[string]any{}
		}
		content, isErr := s.executeMCPTool(r, toolName, args)
		writeRPCResult(w, req.ID, map[string]any{
			"content": content,
			"isError": isErr,
		})
	default:
		writeRPCError(w, req.ID, -32601, "Method not found: "+req.Method)
	}
}

func mcpToolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"name":        "list_nodes",
			"description": "List all online API-enabled Chromium CDP nodes with group, status, and CDP endpoints.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"group_name": map[string]any{"type": "string"}}},
		},
		{
			"name":        "pick_node",
			"description": "Select a healthy online Chromium node using an observable strategy (random, round_robin, weighted_round_robin, least_connections, health_first) with pre-probe, circuit breaker & sticky session support.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"group_name": map[string]any{"type": "string"},
					"strategy":   map[string]any{"type": "string", "enum": []string{"random", "round_robin", "weighted_round_robin", "least_connections", "health_first"}},
					"session_id": map[string]any{"type": "string"},
				},
			},
		},
		{
			"name":        "browse_page",
			"description": "Navigate to a URL inside an isolated Chromium BrowserContext on a node (omit node_id for unified gateway routing & failover) and extract page title & visible text.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"url"},
				"properties": map[string]any{
					"node_id":      map[string]any{"type": "integer"},
					"group_name":   map[string]any{"type": "string"},
					"strategy":     map[string]any{"type": "string"},
					"session_id":   map[string]any{"type": "string"},
					"url":          map[string]any{"type": "string"},
					"with_cookies": map[string]any{"type": "boolean"},
					"wait_ms":      map[string]any{"type": "integer"},
				},
			},
		},
		{
			"name":        "capture_screenshot",
			"description": "Navigate to a URL in an isolated BrowserContext on a node and return a base64 PNG screenshot.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"url"},
				"properties": map[string]any{
					"node_id":   map[string]any{"type": "integer"},
					"url":       map[string]any{"type": "string"},
					"full_page": map[string]any{"type": "boolean"},
					"wait_ms":   map[string]any{"type": "integer"},
				},
			},
		},
		{
			"name":        "get_cookies",
			"description": "Read cookies from a Chromium node (optionally filtered by domain).",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"node_id"},
				"properties": map[string]any{
					"node_id": map[string]any{"type": "integer"},
					"domain":  map[string]any{"type": "string"},
				},
			},
		},
		{
			"name":        "inject_cookies",
			"description": "Inject a list of CDP cookies into a target Chromium node.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"node_id", "cookies"},
				"properties": map[string]any{
					"node_id": map[string]any{"type": "integer"},
					"cookies": map[string]any{"type": "array"},
				},
			},
		},
		{
			"name":        "trigger_sync",
			"description": "Trigger cookie synchronization across nodes or execute a specific sync policy.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"policy_id":      map[string]any{"type": "integer"},
					"source_node_id": map[string]any{"type": "integer"},
				},
			},
		},
	}
}

func (s *Server) collectMCPNodes(r *http.Request) []map[string]any {
	nodes, _ := s.store.ListNodes()
	access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
	out := make([]map[string]any, 0)
	for _, n := range nodes {
		if n.Enabled != 1 || n.ApprovalStatus != "approved" || n.APIEnabled == 0 || strings.EqualFold(n.ClientType, "android") {
			continue
		}
		online := s.tunnel.IsTunnelActive(n.ID) || n.Status == "online"
		out = append(out, map[string]any{
			"id":           n.ID,
			"name":         n.Name,
			"group_name":   n.GroupName,
			"online":       online,
			"cookie_count": n.CookieCount,
			"cdp_http_url": fmt.Sprintf("%s/cdp/%d", access.BaseURL, n.ID),
			"cdp_ws_url":   fmt.Sprintf("%s/cdp/%d/ws", access.WSBaseURL, n.ID),
		})
	}
	return out
}

func mcpText(v any) []map[string]any {
	if s, ok := v.(string); ok {
		return []map[string]any{{"type": "text", "text": s}}
	}
	raw, _ := json.MarshalIndent(v, "", "  ")
	return []map[string]any{{"type": "text", "text": string(raw)}}
}

func (s *Server) pickEligibleNode(nodeID int64, groupName string) (*store.Node, error) {
	if nodeID > 0 {
		n, err := s.store.GetNode(nodeID)
		if err != nil || n == nil {
			return nil, fmt.Errorf("node %d not found", nodeID)
		}
		if n.Enabled != 1 || n.ApprovalStatus != "approved" || n.APIEnabled == 0 || strings.EqualFold(n.ClientType, "android") {
			return nil, fmt.Errorf("node %d is not permitted for API/MCP access", nodeID)
		}
		return n, nil
	}
	nodes, err := s.store.ListNodes()
	if err != nil {
		return nil, err
	}
	var fallback *store.Node
	for i := range nodes {
		n := &nodes[i]
		if n.Enabled != 1 || n.ApprovalStatus != "approved" || n.APIEnabled == 0 || strings.EqualFold(n.ClientType, "android") {
			continue
		}
		if groupName != "" && n.GroupName != groupName {
			continue
		}
		if s.tunnel.IsTunnelActive(n.ID) || n.Status == "online" {
			return n, nil
		}
		if fallback == nil {
			fallback = n
		}
	}
	if fallback != nil {
		return fallback, nil
	}
	return nil, errors.New("no eligible online Chromium node available")
}

func (s *Server) executeMCPTool(r *http.Request, name string, args map[string]any) ([]map[string]any, bool) {
	ctx, cancel := s.withTimeout(r, 45*time.Second)
	defer cancel()

	switch name {
	case "list_nodes":
		group, _ := args["group_name"].(string)
		all := s.collectMCPNodes(r)
		if group != "" {
			filtered := make([]map[string]any, 0)
			for _, item := range all {
				if item["group_name"] == group {
					filtered = append(filtered, item)
				}
			}
			all = filtered
		}
		return mcpText(all), false

	case "pick_node":
		group, _ := args["group_name"].(string)
		strategy, _ := args["strategy"].(string)
		sid, _ := args["session_id"].(string)
		if sid == "" {
			sid = s.extractSessionID(r)
		}
		n, res, err := s.selectNodeWithRouter(ctx, group, strategy, sid, 0, true)
		if err != nil {
			return mcpText(err.Error()), true
		}
		access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
		return mcpText(map[string]any{
			"id":           n.ID,
			"name":         n.Name,
			"group_name":   n.GroupName,
			"cdp_http_url": fmt.Sprintf("%s/cdp/%d", access.BaseURL, n.ID),
			"cdp_ws_url":   fmt.Sprintf("%s/cdp/%d/ws", access.WSBaseURL, n.ID),
			"routing":      res,
		}), false

	case "get_cookies":
		nodeID := argInt64(args["node_id"])
		n, err := s.pickEligibleNode(nodeID, "")
		if err != nil {
			return mcpText(err.Error()), true
		}
		cookies, err := chromiumsync.FetchCookiesNative(ctx, n.ToDescriptor(), s.tunnel)
		if err != nil {
			return mcpText(err.Error()), true
		}
		if dom, _ := args["domain"].(string); dom != "" {
			cookies = chromiumsync.FilterCookiesByDomains(cookies, "whitelist", []string{dom})
		}
		s.traffic.RecordBytes(n.ID, "mcp", 0, int64(len(cookies)*100), 1, 0)
		return mcpText(map[string]any{"node_id": n.ID, "count": len(cookies), "cookies": cookies}), false

	case "inject_cookies":
		nodeID := argInt64(args["node_id"])
		n, err := s.pickEligibleNode(nodeID, "")
		if err != nil {
			return mcpText(err.Error()), true
		}
		rawList, _ := args["cookies"].([]any)
		cookies := make([]chromiumsync.Cookie, 0, len(rawList))
		for _, item := range rawList {
			if m, ok := item.(map[string]any); ok {
				cookies = append(cookies, chromiumsync.Cookie(m))
			}
		}
		cnt, err := chromiumsync.InjectCookiesNative(ctx, n.ToDescriptor(), cookies, s.tunnel)
		if err != nil {
			return mcpText(err.Error()), true
		}
		s.traffic.RecordBytes(n.ID, "mcp", int64(cnt*100), 0, 1, 0)
		return mcpText(map[string]any{"node_id": n.ID, "injected": cnt}), false

	case "trigger_sync":
		policyID := argInt64(args["policy_id"])
		srcID := argInt64(args["source_node_id"])
		if policyID > 0 {
			res, err := s.syncer.ExecutePolicy(ctx, policyID)
			if err != nil {
				return mcpText(err.Error()), true
			}
			return mcpText(res), false
		}
		if srcID > 0 {
			res, err := s.syncer.ExecuteSyncNodes(ctx, srcID, nil)
			if err != nil {
				return mcpText(err.Error()), true
			}
			return mcpText(res), false
		}
		policies, _ := s.store.ListSyncPolicies()
		for _, p := range policies {
			if p.Enabled == 1 {
				res, err := s.syncer.ExecutePolicy(ctx, p.ID)
				if err != nil {
					return mcpText(err.Error()), true
				}
				return mcpText(res), false
			}
		}
		return mcpText("No enabled sync policy found"), true

	case "browse_page", "capture_screenshot":
		targetURL, _ := args["url"].(string)
		if !strings.HasPrefix(strings.ToLower(targetURL), "http://") && !strings.HasPrefix(strings.ToLower(targetURL), "https://") {
			return mcpText("url must start with http:// or https://"), true
		}
		nodeID := argInt64(args["node_id"])
		group, _ := args["group_name"].(string)
		strategy, _ := args["strategy"].(string)
		sid, _ := args["session_id"].(string)
		if sid == "" {
			sid = s.extractSessionID(r)
		}
		n, _, err := s.selectNodeWithRouter(ctx, group, strategy, sid, nodeID, nodeID == 0)
		if err != nil {
			return mcpText(err.Error()), true
		}
		waitMs := int(argInt64(args["wait_ms"]))
		if waitMs <= 0 {
			waitMs = 1500
		}
		if waitMs > 15000 {
			waitMs = 15000
		}
		withCookies, _ := args["with_cookies"].(bool)
		fullPage, _ := args["full_page"].(bool)
		content, isErr := s.runMCPIsolatedCDP(ctx, n, name == "capture_screenshot", targetURL, withCookies, fullPage, waitMs)
		if isErr {
			s.router.RecordFailure(n.ID, name+" failed")
		} else {
			s.router.RecordSuccess(n.ID, 0)
		}
		return content, isErr

	default:
		return mcpText("Unknown MCP tool: " + name), true
	}
}

// runMCPIsolatedCDP opens a temporary isolated BrowserContext via CDP, navigates, extracts text or PNG screenshot, and disposes cleanly.
func (s *Server) runMCPIsolatedCDP(ctx context.Context, node *store.Node, screenshot bool, targetURL string, withCookies, fullPage bool, waitMs int) ([]map[string]any, bool) {
	cdpSend, closeFn, err := s.openInternalCDPClient(ctx, node)
	if err != nil {
		return mcpText("Failed to open CDP session: " + err.Error()), true
	}
	defer closeFn()

	// Create isolated incognito browser context unless user wants shared cookies
	var browserCtxID string
	if !withCookies {
		if res, err := cdpSend("Target.createBrowserContext", map[string]any{"disposeOnDetach": true}, ""); err == nil {
			browserCtxID, _ = res["browserContextId"].(string)
		}
	}
	if browserCtxID != "" {
		defer func() {
			_, _ = cdpSend("Target.disposeBrowserContext", map[string]any{"browserContextId": browserCtxID}, "")
		}()
	}

	createParams := map[string]any{"url": "about:blank"}
	if browserCtxID != "" {
		createParams["browserContextId"] = browserCtxID
	}
	targetRes, err := cdpSend("Target.createTarget", createParams, "")
	if err != nil {
		return mcpText("Target.createTarget failed: " + err.Error()), true
	}
	targetID, _ := targetRes["targetId"].(string)
	defer func() {
		if targetID != "" {
			_, _ = cdpSend("Target.closeTarget", map[string]any{"targetId": targetID}, "")
		}
	}()

	attachRes, err := cdpSend("Target.attachToTarget", map[string]any{"targetId": targetID, "flatten": true}, "")
	if err != nil {
		return mcpText("Target.attachToTarget failed: " + err.Error()), true
	}
	sessionID, _ := attachRes["sessionId"].(string)

	_, _ = cdpSend("Page.enable", nil, sessionID)
	if _, err := cdpSend("Page.navigate", map[string]any{"url": targetURL}, sessionID); err != nil {
		return mcpText("Page.navigate failed: " + err.Error()), true
	}

	select {
	case <-time.After(time.Duration(waitMs) * time.Millisecond):
	case <-ctx.Done():
		return mcpText("Navigation timed out"), true
	}

	if screenshot {
		params := map[string]any{"format": "png"}
		if fullPage {
			params["captureBeyondViewport"] = true
		}
		shotRes, err := cdpSend("Page.captureScreenshot", params, sessionID)
		if err != nil {
			return mcpText("Page.captureScreenshot failed: " + err.Error()), true
		}
		b64, _ := shotRes["data"].(string)
		s.traffic.RecordBytes(node.ID, "mcp", 0, int64(len(b64)), 1, 0)
		return []map[string]any{
			{"type": "image", "data": b64, "mimeType": "image/png"},
			{"type": "text", "text": fmt.Sprintf("Captured screenshot of %s on node #%d (%s)", targetURL, node.ID, node.Name)},
		}, false
	}

	evalRes, err := cdpSend("Runtime.evaluate", map[string]any{
		"expression":    `JSON.stringify({title: document.title, url: location.href, text: (document.body && document.body.innerText || "").slice(0, 12000)})`,
		"returnByValue": true,
	}, sessionID)
	if err != nil {
		return mcpText("Runtime.evaluate failed: " + err.Error()), true
	}
	textOut := ""
	if rObj, ok := evalRes["result"].(map[string]any); ok {
		textOut, _ = rObj["value"].(string)
	}
	s.traffic.RecordBytes(node.ID, "mcp", 0, int64(len(textOut)), 1, 0)
	return mcpText(textOut), false
}

type cdpSendFunc func(method string, params map[string]any, sessionID string) (map[string]any, error)

func (s *Server) openInternalCDPClient(ctx context.Context, node *store.Node) (cdpSendFunc, func(), error) {
	var seq atomic.Int64

	if isEdgeTunnelNode(node) {
		sess := s.tunnel.GetSession(node.ID)
		if sess == nil {
			return nil, nil, fmt.Errorf("edge node %d offline", node.ID)
		}
		streamID := edgeagent.GeneratePrefixedToken("mcpcdp_", 8)
		rxCh := sess.RegisterCDPStream(streamID)
		if _, err := sess.SendCommand(ctx, "cdp_ws_open", map[string]any{"stream_id": streamID, "target_path": ""}, 15*time.Second); err != nil {
			sess.UnregisterCDPStream(streamID)
			return nil, nil, err
		}
		closeFn := func() {
			_ = sess.WriteJSON(map[string]any{"action": "cdp_ws_close", "stream_id": streamID})
			sess.UnregisterCDPStream(streamID)
		}
		sendFn := func(method string, params map[string]any, sessionID string) (map[string]any, error) {
			id := seq.Add(1)
			cmd := map[string]any{"id": id, "method": method}
			if params != nil {
				cmd["params"] = params
			}
			if sessionID != "" {
				cmd["sessionId"] = sessionID
			}
			raw, _ := json.Marshal(cmd)
			if err := sess.WriteJSON(map[string]any{"action": "cdp_ws_frame", "stream_id": streamID, "payload": string(raw)}); err != nil {
				return nil, err
			}
			deadline := time.NewTimer(20 * time.Second)
			defer deadline.Stop()
			for {
				select {
				case frame, ok := <-rxCh:
					if !ok {
						return nil, errors.New("cdp stream closed")
					}
					if res, done, err := matchCDPReply([]byte(frame), id); done {
						return res, err
					}
				case <-deadline.C:
					return nil, fmt.Errorf("CDP %s timed out", method)
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
		}
		return sendFn, closeFn, nil
	}

	host, port := chromiumsync.ResolveCDPEndpoint(node.ToDescriptor())
	resp, err := (&http.Client{Timeout: 8 * time.Second}).Get(fmt.Sprintf("http://%s/json/version", edgeagent.FormatEndpoint(host, port)))
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	var ver struct {
		WS string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&ver); err != nil || ver.WS == "" {
		return nil, nil, errors.New("missing webSocketDebuggerUrl")
	}
	conn, _, err := (&websocket.Dialer{HandshakeTimeout: 8 * time.Second}).DialContext(ctx, ver.WS, nil)
	if err != nil {
		return nil, nil, err
	}
	closeFn := func() { _ = conn.Close() }
	sendFn := func(method string, params map[string]any, sessionID string) (map[string]any, error) {
		id := seq.Add(1)
		cmd := map[string]any{"id": id, "method": method}
		if params != nil {
			cmd["params"] = params
		}
		if sessionID != "" {
			cmd["sessionId"] = sessionID
		}
		deadline := time.Now().Add(20 * time.Second)
		_ = conn.SetReadDeadline(deadline)
		_ = conn.SetWriteDeadline(deadline)
		if err := conn.WriteJSON(cmd); err != nil {
			return nil, err
		}
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return nil, err
			}
			if res, done, err := matchCDPReply(data, id); done {
				return res, err
			}
		}
	}
	return sendFn, closeFn, nil
}

func matchCDPReply(raw []byte, expectedID int64) (map[string]any, bool, error) {
	var msg struct {
		ID     int64          `json:"id"`
		Result map[string]any `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil || msg.ID != expectedID {
		return nil, false, nil
	}
	if msg.Error != nil {
		return nil, true, fmt.Errorf("CDP error %d: %s", msg.Error.Code, msg.Error.Message)
	}
	return msg.Result, true, nil
}

func argInt64(v any) int64 {
	switch t := v.(type) {
	case float64:
		return int64(t)
	case int64:
		return t
	case int:
		return int64(t)
	default:
		return 0
	}
}
