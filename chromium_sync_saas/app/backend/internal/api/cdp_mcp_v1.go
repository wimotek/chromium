package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/wimotek/chromium-sync-saas/internal/store"
	"github.com/wimotek/hubcore/pkg/chromiumsync"
	"github.com/wimotek/hubcore/pkg/edgeagent"
	"github.com/wimotek/hubcore/pkg/hubnet"
)

// resolveAuthorizedNode determines if the API user owns the node or holds an active lease on it.
// Returns (node, activeLeaseOrNil, isOwner, errMsg, httpStatus).
func (s *Server) resolveAuthorizedNode(u *store.User, nodeID int64) (*store.Node, *store.NodeLease, bool, string, int) {
	node, _ := s.store.GetNode(nodeID)
	if node == nil || node.Enabled != 1 {
		return nil, nil, false, "节点不存在或已禁用", http.StatusNotFound
	}
	if node.APIEnabled != 1 || strings.EqualFold(node.ClientType, "android") {
		return nil, nil, false, "该节点未开放 API/CDP 访问", http.StatusForbidden
	}
	if node.OwnerID == u.ID {
		return node, nil, true, "", http.StatusOK
	}
	lease, _ := s.store.GetActiveLeaseForBuyerAndNode(u.ID, node.ID)
	if lease != nil {
		return node, lease, false, "", http.StatusOK
	}
	return nil, nil, false, "无权限访问该节点（非自有节点且无有效租约）", http.StatusForbidden
}

// --- Open API v1 ---

func (s *Server) handleV1Nodes(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	scope := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("scope")))
	if scope == "" {
		scope = "all"
	}
	access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
	out := make([]map[string]any, 0)

	if scope == "all" || scope == "own" {
		ownNodes, _ := s.store.ListNodes(u.ID)
		for _, n := range ownNodes {
			if n.APIEnabled != 1 || strings.EqualFold(n.ClientType, "android") {
				continue
			}
			out = append(out, map[string]any{
				"id":                 n.ID,
				"name":               n.Name,
				"group_name":         n.GroupName,
				"access_role":        "owner",
				"online":             s.tunnel.IsConnected(n.ID),
				"active_lease_count": n.ActiveLeaseCount,
				"cookie_locked":      n.ActiveLeaseCount > 0,
				"region":             n.ShareRegion,
				"cdp_http":           fmt.Sprintf("%s/cdp/%d", access.BaseURL, n.ID),
				"cdp_ws":             fmt.Sprintf("%s/cdp/%d/ws", access.WSBaseURL, n.ID),
			})
		}
	}

	if scope == "all" || scope == "leased" {
		leases, _ := s.store.ListLeases(u.ID, true)
		for _, l := range leases {
			if l.BuyerID != u.ID {
				continue
			}
			n, _ := s.store.GetNode(l.NodeID)
			if n == nil || n.Enabled != 1 {
				continue
			}
			out = append(out, map[string]any{
				"id":                   n.ID,
				"name":                 n.ShareTitle,
				"access_role":          "leased",
				"lease_id":             l.ID,
				"isolation_profile_id": l.IsolationProfileID,
				"online":               s.tunnel.IsConnected(n.ID),
				"cookie_locked":        true,
				"region":               n.ShareRegion,
				"cdp_http":             fmt.Sprintf("%s/cdp/%d", access.BaseURL, n.ID),
				"cdp_ws":               fmt.Sprintf("%s/cdp/%d/ws", access.WSBaseURL, n.ID),
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": out, "count": len(out)})
}

func (s *Server) handleV1GetCookies(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效节点 ID")
		return
	}
	node, _, isOwner, msg, code := s.resolveAuthorizedNode(u, id)
	if node == nil {
		writeError(w, code, msg)
		return
	}
	if !isOwner || node.ActiveLeaseCount > 0 {
		writeError(w, http.StatusForbidden, "租用节点或出租中节点严禁通过 API 读取 Cookie（租客隐私隔离保护）")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	cookies, err := chromiumsync.FetchCookiesNative(ctx, node.ToDescriptor(), s.tunnel)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"node_id": node.ID, "count": len(cookies), "cookies": cookies})
}

func (s *Server) handleV1SetCookies(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效节点 ID")
		return
	}
	node, _, isOwner, msg, code := s.resolveAuthorizedNode(u, id)
	if node == nil {
		writeError(w, code, msg)
		return
	}
	if !isOwner || node.ActiveLeaseCount > 0 {
		writeError(w, http.StatusForbidden, "租用节点或出租中节点严禁通过 API 注入宿主 Cookie")
		return
	}
	var body struct {
		Cookies []chromiumsync.Cookie `json:"cookies"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "Cookie 载荷无效")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	n, err := chromiumsync.InjectCookiesNative(ctx, node.ToDescriptor(), body.Cookies, s.tunnel)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"node_id": node.ID, "injected": n})
}

func (s *Server) handleV1Sync(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var body struct {
		PolicyID int64 `json:"policy_id"`
	}
	_ = decodeJSON(r, &body)
	if body.PolicyID <= 0 {
		policies, _ := s.store.ListSyncPolicies(u.ID)
		if len(policies) == 0 {
			writeError(w, http.StatusBadRequest, "您尚未配置任何同步策略")
			return
		}
		body.PolicyID = policies[0].ID
	}
	res, err := s.syncer.ExecutePolicy(r.Context(), u.ID, body.PolicyID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// --- CDP Gateway (with strict multi-tenant & lease traffic metering) ---

func (s *Server) handleCDPVersion(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效节点 ID")
		return
	}
	node, _, _, msg, code := s.resolveAuthorizedNode(u, id)
	if node == nil {
		writeError(w, code, msg)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	resp, err := s.tunnel.SendCommand(ctx, node.ID, "cdp_http", map[string]any{"path": "/json/version"}, 10*time.Second)
	if err != nil {
		writeError(w, http.StatusBadGateway, "节点隧道离线或 CDP 无响应: "+err.Error())
		return
	}
	access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
	out := map[string]any{
		"Browser":              "Chromium (Wimotek SaaS Hub Go)",
		"Protocol-Version":     "1.3",
		"webSocketDebuggerUrl": fmt.Sprintf("%s/cdp/%d/ws", access.WSBaseURL, node.ID),
	}
	if data, ok := resp["data"].(map[string]any); ok {
		for k, v := range data {
			if k != "webSocketDebuggerUrl" {
				out[k] = v
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCDPList(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效节点 ID")
		return
	}
	node, _, _, msg, code := s.resolveAuthorizedNode(u, id)
	if node == nil {
		writeError(w, code, msg)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	resp, err := s.tunnel.SendCommand(ctx, node.ID, "cdp_http", map[string]any{"path": "/json/list"}, 10*time.Second)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if list, ok := resp["data"]; ok {
		writeJSON(w, http.StatusOK, list)
		return
	}
	writeJSON(w, http.StatusOK, []any{})
}

func (s *Server) handleCDPWebSocket(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效节点 ID")
		return
	}
	node, lease, _, msg, code := s.resolveAuthorizedNode(u, id)
	if node == nil {
		writeError(w, code, msg)
		return
	}
	sess := s.tunnel.GetSession(node.ID)
	if sess == nil {
		writeError(w, http.StatusBadGateway, "目标节点当前离线")
		return
	}
	clientConn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer clientConn.Close()

	streamID := edgeagent.GeneratePrefixedToken("cdp_", 8)
	ch := sess.RegisterCDPStream(streamID)
	defer func() {
		sess.UnregisterCDPStream(streamID)
		_ = sess.WriteJSON(map[string]any{"action": "cdp_ws_close", "stream_id": streamID})
	}()

	targetPath := strings.TrimSpace(r.URL.Query().Get("target"))
	if _, err := sess.SendCommand(r.Context(), "cdp_ws_open", map[string]any{
		"stream_id": streamID,
		"target":    targetPath,
	}, 10*time.Second); err != nil {
		return
	}

	var leaseID int64
	if lease != nil {
		leaseID = lease.ID
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for frame := range ch {
			n := int64(len(frame))
			if leaseID > 0 {
				s.store.AddLeaseConsumedBytes(leaseID, n)
			}
			if err := clientConn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
				return
			}
		}
	}()

	for {
		mt, data, err := clientConn.ReadMessage()
		if err != nil {
			break
		}
		if mt == websocket.TextMessage || mt == websocket.BinaryMessage {
			if leaseID > 0 {
				s.store.AddLeaseConsumedBytes(leaseID, int64(len(data)))
			}
			if err := sess.WriteJSON(map[string]any{
				"action":    "cdp_ws_frame",
				"stream_id": streamID,
				"payload":   string(data),
			}); err != nil {
				break
			}
		}
	}
	<-done
}

// --- Native MCP Streamable HTTP (/mcp) ---

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{
			"name":     "wimotek-chromium-sync-saas-mcp",
			"version":  s.cfg.Version,
			"protocol": "2025-03-26",
			"status":   "ready",
		})
		return
	}

	u := currentUser(r)
	var req struct {
		JSONRPC string         `json:"jsonrpc"`
		ID      any            `json:"id"`
		Method  string         `json:"method"`
		Params  map[string]any `json:"params"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"jsonrpc": "2.0",
			"id":      nil,
			"error":   map[string]any{"code": -32700, "message": "Parse error"},
		})
		return
	}

	sessionID := r.Header.Get("Mcp-Session-Id")
	if sessionID == "" {
		sessionID = edgeagent.GeneratePrefixedToken("mcp_", 12)
	}
	w.Header().Set("Mcp-Session-Id", sessionID)

	reply := func(result any) {
		writeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  result,
		})
	}
	replyErr := func(code int, msg string) {
		writeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"error":   map[string]any{"code": code, "message": msg},
		})
	}

	switch req.Method {
	case "initialize":
		reply(map[string]any{
			"protocolVersion": "2025-03-26",
			"serverInfo":      map[string]any{"name": "wimotek-chromium-sync-saas-go", "version": s.cfg.Version},
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		})
	case "notifications/initialized", "ping":
		reply(map[string]any{})
	case "tools/list":
		reply(map[string]any{"tools": mcpSaaSToolDefs()})
	case "tools/call":
		name, _ := req.Params["name"].(string)
		args, _ := req.Params["arguments"].(map[string]any)
		if args == nil {
			args = map[string]any{}
		}
		res, err := s.execMCPTool(r.Context(), u, name, args)
		if err != nil {
			reply(map[string]any{
				"isError": true,
				"content": []map[string]any{{"type": "text", "text": err.Error()}},
			})
			return
		}
		raw, _ := json.MarshalIndent(res, "", "  ")
		reply(map[string]any{
			"content": []map[string]any{{"type": "text", "text": string(raw)}},
		})
	default:
		replyErr(-32601, "Method not found: "+req.Method)
	}
}

func (s *Server) execMCPTool(ctx context.Context, u *store.User, name string, args map[string]any) (any, error) {
	switch name {
	case "list_nodes":
		own, _ := s.store.ListNodes(u.ID)
		leases, _ := s.store.ListLeases(u.ID, true)
		items := make([]map[string]any, 0)
		for _, n := range own {
			if n.APIEnabled == 1 && !strings.EqualFold(n.ClientType, "android") {
				items = append(items, map[string]any{"id": n.ID, "name": n.Name, "role": "owner", "online": s.tunnel.IsConnected(n.ID), "region": n.ShareRegion})
			}
		}
		for _, l := range leases {
			if l.BuyerID == u.ID {
				items = append(items, map[string]any{"id": l.NodeID, "role": "leased", "lease_id": l.ID, "online": s.tunnel.IsConnected(l.NodeID)})
			}
		}
		return map[string]any{"nodes": items}, nil

	case "browse_page", "capture_screenshot", "execute_javascript":
		nodeID := argInt64(args, "node_id")
		node, lease, isOwner, msg, _ := s.resolveAuthorizedNode(u, nodeID)
		if node == nil {
			return nil, fmt.Errorf("%s", msg)
		}
		// Tenant privacy enforcement: rented nodes ALWAYS force isolated incognito BrowserContext (with_cookies=false)
		isolated := !isOwner || node.ActiveLeaseCount > 0
		if lease != nil {
			isolated = true
		}
		payload := map[string]any{
			"url":            args["url"],
			"script":         args["script"],
			"isolated":       isolated,
			"with_cookies":   !isolated,
			"wait_ms":        args["wait_ms"],
			"selector":       args["selector"],
			"full_page":      args["full_page"],
		}
		cctx, cancel := context.WithTimeout(ctx, 35*time.Second)
		defer cancel()
		action := "mcp_" + name
		resp, err := s.tunnel.SendCommand(cctx, node.ID, action, payload, 35*time.Second)
		if err != nil {
			return nil, err
		}
		if lease != nil {
			raw, _ := json.Marshal(resp)
			s.store.AddLeaseConsumedBytes(lease.ID, int64(len(raw)))
		}
		return resp, nil

	case "get_node_cookies":
		nodeID := argInt64(args, "node_id")
		node, _, isOwner, msg, _ := s.resolveAuthorizedNode(u, nodeID)
		if node == nil {
			return nil, fmt.Errorf("%s", msg)
		}
		if !isOwner || node.ActiveLeaseCount > 0 {
			return nil, fmt.Errorf("租用节点或正在出租的节点禁止读取宿主 Cookie")
		}
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		cookies, err := chromiumsync.FetchCookiesNative(cctx, node.ToDescriptor(), s.tunnel)
		if err != nil {
			return nil, err
		}
		return map[string]any{"node_id": node.ID, "count": len(cookies), "cookies": cookies}, nil

	case "sync_cookies":
		policyID := argInt64(args, "policy_id")
		if policyID <= 0 {
			policies, _ := s.store.ListSyncPolicies(u.ID)
			if len(policies) == 0 {
				return nil, fmt.Errorf("no sync policy configured")
			}
			policyID = policies[0].ID
		}
		return s.syncer.ExecutePolicy(ctx, u.ID, policyID)

	case "get_wallet_status":
		fresh, _ := s.store.GetUserByID(u.ID)
		return map[string]any{
			"username":      fresh.Username,
			"balance_yuan":  fresh.BalanceYuan,
			"active_leases": s.store.CountUserActiveLeases(u.ID),
			"own_nodes":     s.store.CountUserNodes(u.ID),
		}, nil

	default:
		return nil, fmt.Errorf("unknown MCP tool: %s", name)
	}
}

func argInt64(args map[string]any, key string) int64 {
	if v, ok := args[key].(float64); ok {
		return int64(v)
	}
	return 0
}

func mcpSaaSToolDefs() []map[string]any {
	return []map[string]any{
		{"name": "list_nodes", "description": "列出当前租户自有及正在租用的在线浏览器节点", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
		{"name": "browse_page", "description": "在指定节点访问网页并提取正文（租用节点强制使用隔离隐身上下文）", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"node_id": map[string]any{"type": "integer"}, "url": map[string]any{"type": "string"}}, "required": []string{"node_id", "url"}}},
		{"name": "capture_screenshot", "description": "在指定节点截取网页截图（Base64 PNG）", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"node_id": map[string]any{"type": "integer"}, "url": map[string]any{"type": "string"}, "full_page": map[string]any{"type": "boolean"}}, "required": []string{"node_id", "url"}}},
		{"name": "execute_javascript", "description": "在指定节点执行页面 JavaScript 并返回结果", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"node_id": map[string]any{"type": "integer"}, "url": map[string]any{"type": "string"}, "script": map[string]any{"type": "string"}}, "required": []string{"node_id", "script"}}},
		{"name": "get_node_cookies", "description": "获取自有空闲节点的 Cookie（严禁访问租用节点或出租中节点）", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"node_id": map[string]any{"type": "integer"}}, "required": []string{"node_id"}}},
		{"name": "sync_cookies", "description": "执行当前租户的 Cookie 同步策略（自动跳过出租中节点）", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"policy_id": map[string]any{"type": "integer"}}}},
		{"name": "get_wallet_status", "description": "查询当前租户钱包余额、自有节点数和活跃租约数", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
	}
}
