package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/wimotek/chromium-sync-saas/internal/store"
	"github.com/wimotek/hubcore/pkg/cdprouter"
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

func normalizeNodeScope(scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "", "all":
		return "all"
	case "own", "owned":
		return "owned"
	case "leased", "rented":
		return "leased"
	default:
		return strings.ToLower(strings.TrimSpace(scope))
	}
}

func isTruthyQuery(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func (s *Server) handleV1Nodes(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	scope := normalizeNodeScope(r.URL.Query().Get("scope"))
	onlineOnly := isTruthyQuery(r.URL.Query().Get("online_only"))
	access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
	cands, _, _ := s.tenantCandidates(u, scope, strings.TrimSpace(r.URL.Query().Get("group")))
	snaps := s.router.Snapshot(cands)
	snapMap := make(map[int64]cdprouter.NodeHealthSnapshot, len(snaps))
	for _, sn := range snaps {
		snapMap[sn.NodeID] = sn
	}
	out := make([]map[string]any, 0)
	ownedCount, leasedCount, onlineCount := 0, 0, 0
	apiKeyQuery := ""
	if u.APIKey != "" {
		apiKeyQuery = "?api_key=" + u.APIKey
	}

	buildNodeEndpoints := func(nodeID int64) (cdpHTTP, cdpWS, preferredWS, httpWithKey string) {
		cdpHTTP = fmt.Sprintf("%s/cdp/%d", access.BaseURL, nodeID)
		cdpWS = fmt.Sprintf("%s/cdp/%d/ws", access.WSBaseURL, nodeID)
		preferredWS = cdpWS + apiKeyQuery
		httpWithKey = cdpHTTP + apiKeyQuery
		return
	}

	if scope == "all" || scope == "owned" {
		ownNodes, _ := s.store.ListNodes(u.ID)
		for _, n := range ownNodes {
			if n.Enabled != 1 || n.APIEnabled != 1 || strings.EqualFold(n.ClientType, "android") {
				continue
			}
			online := s.tunnel.IsConnected(n.ID)
			if onlineOnly && !online {
				continue
			}
			ownedCount++
			if online {
				onlineCount++
			}
			sn := snapMap[n.ID]
			cdpHTTP, cdpWS, preferredWS, httpWithKey := buildNodeEndpoints(n.ID)
			out = append(out, map[string]any{
				"id":                 n.ID,
				"name":               n.Name,
				"group_name":         n.GroupName,
				"access_role":        "owner",
				"lease_id":           nil,
				"online":             online,
				"active_lease_count": n.ActiveLeaseCount,
				"cookie_locked":      n.ActiveLeaseCount > 0,
				"region":             n.ShareRegion,
				"health_score":       sn.HealthScore,
				"circuit_state":      sn.CircuitState,
				"avg_latency_ms":     sn.AvgLatencyMs,
				"active_conns":       sn.ActiveConns,
				"weight":             sn.Weight,
				"cdp_http":           cdpHTTP,
				"cdp_ws":             cdpWS,
				"cdp_http_base":      httpWithKey,
				"preferred_cdp_url":  preferredWS,
				"connection_views": map[string]any{
					"same_host_automation": map[string]any{
						"gateway_url": preferredWS,
					},
				},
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
			if n == nil || n.Enabled != 1 || n.APIEnabled != 1 || strings.EqualFold(n.ClientType, "android") {
				continue
			}
			online := s.tunnel.IsConnected(n.ID)
			if onlineOnly && !online {
				continue
			}
			leasedCount++
			if online {
				onlineCount++
			}
			name := n.ShareTitle
			if strings.TrimSpace(name) == "" {
				name = n.Name
			}
			sn := snapMap[n.ID]
			cdpHTTP, cdpWS, preferredWS, httpWithKey := buildNodeEndpoints(n.ID)
			out = append(out, map[string]any{
				"id":                   n.ID,
				"name":                 name,
				"access_role":          "leased",
				"lease_id":             l.ID,
				"isolation_profile_id": l.IsolationProfileID,
				"online":               online,
				"cookie_locked":        true,
				"region":               n.ShareRegion,
				"health_score":         sn.HealthScore,
				"circuit_state":        sn.CircuitState,
				"avg_latency_ms":       sn.AvgLatencyMs,
				"active_conns":         sn.ActiveConns,
				"weight":               sn.Weight,
				"cdp_http":             cdpHTTP,
				"cdp_ws":               cdpWS,
				"cdp_http_base":        httpWithKey,
				"preferred_cdp_url":    preferredWS,
				"connection_views": map[string]any{
					"same_host_automation": map[string]any{
						"gateway_url": preferredWS,
					},
				},
			})
		}
	}

	resp := map[string]any{
		"nodes":        out,
		"count":        len(out),
		"total":        len(out),
		"owned_count":  ownedCount,
		"leased_count": leasedCount,
		"online_count": onlineCount,
		"scope":        scope,
		"strategies":   cdprouter.AllStrategies,
		"gateway": map[string]any{
			"cdp_http":  access.BaseURL + "/cdp/gateway",
			"cdp_ws":    access.WSBaseURL + "/cdp/gateway/ws",
			"mcp":       access.BaseURL + "/mcp",
			"llms_txt":  access.BaseURL + "/llms.txt",
			"openapi":   access.BaseURL + "/openapi.json",
			"docs_html": access.BaseURL + "/docs",
		},
	}
	if strat := strings.TrimSpace(r.URL.Query().Get("strategy")); strat != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		if _, _, sel, err := s.selectTenantNode(ctx, u, scope, strings.TrimSpace(r.URL.Query().Get("group")), strat, s.extractSessionID(r), 0, true); err == nil {
			resp["recommended"] = sel
		}
	}
	writeJSON(w, http.StatusOK, resp)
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
	resp, err := s.tunnel.SendCommand(ctx, node.ID, "get_version", map[string]any{"path": "/json/version"}, 10*time.Second)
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
	var versionData map[string]any
	if data, ok := resp["version"].(map[string]any); ok {
		versionData = data
	} else if data, ok := resp["data"].(map[string]any); ok {
		versionData = data
	}
	if versionData != nil {
		for k, v := range versionData {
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
	resp, err := s.tunnel.SendCommand(ctx, node.ID, "get_list", map[string]any{"path": "/json/list"}, 10*time.Second)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if list, ok := resp["targets"]; ok {
		writeJSON(w, http.StatusOK, list)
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
	if allowed, cState := s.router.IsCircuitAllowed(node.ID); !allowed {
		w.Header().Set("X-CDP-Circuit-State", string(cState))
		writeError(w, http.StatusServiceUnavailable, fmt.Sprintf("节点 #%d 当前处于熔断状态 (%s)，请切换节点或使用 /cdp/gateway 统一入口", node.ID, cState))
		return
	}
	w.Header().Set("X-CDP-Node-Id", fmt.Sprintf("%d", node.ID))
	w.Header().Set("X-CDP-Strategy", "manual")
	s.relaySaaSCDPWebSocket(w, r, node, lease)
}

func (s *Server) relaySaaSCDPWebSocket(w http.ResponseWriter, r *http.Request, node *store.Node, lease *store.NodeLease) {
	sess := s.tunnel.GetSession(node.ID)
	if sess == nil {
		s.router.RecordFailure(node.ID, "tunnel offline")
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
		_ = sess.WriteJSON(map[string]any{
			"type":      "cdp_ws_close",
			"action":    "cdp_ws_close",
			"stream_id": streamID,
		})
	}()

	targetPath := strings.TrimSpace(r.URL.Query().Get("target"))
	openStart := time.Now()
	if _, err := sess.SendCommand(r.Context(), "cdp_ws_open", map[string]any{
		"stream_id":   streamID,
		"target":      targetPath,
		"target_path": targetPath,
	}, 10*time.Second); err != nil {
		s.router.RecordFailure(node.ID, "cdp_ws_open: "+err.Error())
		_ = clientConn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseInternalServerErr, err.Error()))
		return
	}
	s.router.RecordSuccess(node.ID, time.Since(openStart).Milliseconds())

	var leaseID int64
	if lease != nil {
		leaseID = lease.ID
	}
	var pendingLeaseBytes atomic.Int64
	flushLeaseBytes := func() {
		if leaseID <= 0 {
			return
		}
		if delta := pendingLeaseBytes.Swap(0); delta > 0 {
			s.store.AddLeaseConsumedBytes(leaseID, delta)
		}
	}
	stopFlush := make(chan struct{})
	if leaseID > 0 {
		go func() {
			ticker := time.NewTicker(3 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-stopFlush:
					return
				case <-ticker.C:
					flushLeaseBytes()
				}
			}
		}()
		defer func() {
			close(stopFlush)
			flushLeaseBytes()
		}()
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for frame := range ch {
			if leaseID > 0 {
				pendingLeaseBytes.Add(int64(len(frame)))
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
				pendingLeaseBytes.Add(int64(len(data)))
			}
			if err := sess.WriteJSON(map[string]any{
				"type":      "cdp_ws_frame",
				"action":    "cdp_ws_frame",
				"stream_id": streamID,
				"data":      string(data),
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
		res, err := s.execMCPTool(r.Context(), u, sessionID, name, args)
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

func (s *Server) execMCPTool(ctx context.Context, u *store.User, sessionID, name string, args map[string]any) (any, error) {
	switch name {
	case "list_nodes":
		cands, _, _ := s.tenantCandidates(u, argString(args, "scope"), argString(args, "group"))
		snaps := s.router.Snapshot(cands)
		snapMap := make(map[int64]cdprouter.NodeHealthSnapshot, len(snaps))
		for _, sn := range snaps {
			snapMap[sn.NodeID] = sn
		}
		own, _ := s.store.ListNodes(u.ID)
		leases, _ := s.store.ListLeases(u.ID, true)
		items := make([]map[string]any, 0)
		for _, n := range own {
			if n.APIEnabled == 1 && !strings.EqualFold(n.ClientType, "android") {
				sn := snapMap[n.ID]
				items = append(items, map[string]any{
					"id":             n.ID,
					"name":           n.Name,
					"role":           "owner",
					"online":         s.tunnel.IsConnected(n.ID),
					"region":         n.ShareRegion,
					"health_score":   sn.HealthScore,
					"circuit_state":  sn.CircuitState,
					"avg_latency_ms": sn.AvgLatencyMs,
					"active_conns":   sn.ActiveConns,
				})
			}
		}
		for _, l := range leases {
			if l.BuyerID == u.ID {
				sn := snapMap[l.NodeID]
				items = append(items, map[string]any{
					"id":             l.NodeID,
					"role":           "leased",
					"lease_id":       l.ID,
					"online":         s.tunnel.IsConnected(l.NodeID),
					"health_score":   sn.HealthScore,
					"circuit_state":  sn.CircuitState,
					"avg_latency_ms": sn.AvgLatencyMs,
					"active_conns":   sn.ActiveConns,
				})
			}
		}
		return map[string]any{"nodes": items, "strategies": cdprouter.AllStrategies}, nil

	case "pick_node":
		sid := argString(args, "session_id")
		if sid == "" {
			sid = sessionID
		}
		node, lease, sel, err := s.selectTenantNode(ctx, u, argString(args, "scope"), argString(args, "group"), argString(args, "strategy"), sid, argInt64(args, "preferred_node_id"), true)
		if err != nil {
			return nil, err
		}
		role := "owner"
		if lease != nil {
			role = "leased"
		}
		return map[string]any{
			"node_id":    node.ID,
			"name":       node.Name,
			"role":       role,
			"session_id": sid,
			"routing":    sel,
		}, nil

	case "browse_page", "capture_screenshot", "execute_javascript":
		sid := argString(args, "session_id")
		if sid == "" {
			sid = sessionID
		}
		nodeID := argInt64(args, "node_id")
		var (
			node    *store.Node
			lease   *store.NodeLease
			isOwner bool
			routing *cdprouter.SelectResult
		)
		if nodeID > 0 {
			var msg string
			node, lease, isOwner, msg, _ = s.resolveAuthorizedNode(u, nodeID)
			if node == nil {
				return nil, fmt.Errorf("%s", msg)
			}
			if allowed, cState := s.router.IsCircuitAllowed(node.ID); !allowed {
				return nil, fmt.Errorf("节点 #%d 当前熔断 (%s)，请省略 node_id 让网关自动故障转移", node.ID, cState)
			}
		} else {
			var err error
			node, lease, routing, err = s.selectTenantNode(ctx, u, argString(args, "scope"), argString(args, "group"), argString(args, "strategy"), sid, 0, true)
			if err != nil {
				return nil, err
			}
			isOwner = node.OwnerID == u.ID && lease == nil
		}
		// Tenant privacy enforcement: rented nodes ALWAYS force isolated incognito BrowserContext (with_cookies=false)
		isolated := !isOwner || node.ActiveLeaseCount > 0 || lease != nil
		payload := map[string]any{
			"url":          args["url"],
			"script":       args["script"],
			"isolated":     isolated,
			"with_cookies": !isolated,
			"wait_ms":      args["wait_ms"],
			"selector":     args["selector"],
			"full_page":    args["full_page"],
		}
		cctx, cancel := context.WithTimeout(ctx, 35*time.Second)
		defer cancel()
		action := "mcp_" + name
		start := time.Now()
		resp, err := s.tunnel.SendCommand(cctx, node.ID, action, payload, 35*time.Second)
		if err != nil {
			s.router.RecordFailure(node.ID, err.Error())
			return nil, err
		}
		s.router.RecordSuccess(node.ID, time.Since(start).Milliseconds())
		if lease != nil {
			raw, _ := json.Marshal(resp)
			s.store.AddLeaseConsumedBytes(lease.ID, int64(len(raw)))
		}
		if routing != nil {
			resp["wimotek_routing"] = routing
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

func argString(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func mcpSaaSToolDefs() []map[string]any {
	strategyProp := map[string]any{"type": "string", "enum": []string{"random", "round_robin", "weighted_round_robin", "least_connections", "health_first"}, "description": "选路策略"}
	return []map[string]any{
		{"name": "list_nodes", "description": "列出当前租户自有及正在租用的在线浏览器节点（含健康度评分、熔断状态与平均延迟）", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"scope": map[string]any{"type": "string"}, "group": map[string]any{"type": "string"}}}},
		{"name": "pick_node", "description": "基于可观测策略、连接前探活、熔断器与会话粘滞选择最佳租户节点", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"strategy": strategyProp, "session_id": map[string]any{"type": "string"}, "scope": map[string]any{"type": "string"}, "group": map[string]any{"type": "string"}}}},
		{"name": "browse_page", "description": "访问网页并提取正文（省略 node_id 则走统一网关自动选路与故障转移；租用节点强制隔离隐身）", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"node_id": map[string]any{"type": "integer"}, "url": map[string]any{"type": "string"}, "strategy": strategyProp, "session_id": map[string]any{"type": "string"}, "group": map[string]any{"type": "string"}}, "required": []string{"url"}}},
		{"name": "capture_screenshot", "description": "截取网页截图（Base64 PNG，支持统一网关粘滞与自动故障转移）", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"node_id": map[string]any{"type": "integer"}, "url": map[string]any{"type": "string"}, "full_page": map[string]any{"type": "boolean"}, "strategy": strategyProp, "session_id": map[string]any{"type": "string"}}, "required": []string{"url"}}},
		{"name": "execute_javascript", "description": "执行页面 JavaScript 并返回结果（省略 node_id 可走统一网关选路）", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"node_id": map[string]any{"type": "integer"}, "url": map[string]any{"type": "string"}, "script": map[string]any{"type": "string"}, "strategy": strategyProp, "session_id": map[string]any{"type": "string"}}, "required": []string{"script"}}},
		{"name": "get_node_cookies", "description": "获取自有空闲节点的 Cookie（严禁访问租用节点或出租中节点）", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"node_id": map[string]any{"type": "integer"}}, "required": []string{"node_id"}}},
		{"name": "sync_cookies", "description": "执行当前租户的 Cookie 同步策略（自动跳过出租中节点）", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"policy_id": map[string]any{"type": "integer"}}}},
		{"name": "get_wallet_status", "description": "查询当前租户钱包余额、自有节点数和活跃租约数", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
	}
}
