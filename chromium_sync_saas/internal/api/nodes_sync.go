package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/wimotek/chromium-sync-saas/internal/notify"
	"github.com/wimotek/chromium-sync-saas/internal/store"
	"github.com/wimotek/hubcore/pkg/chromiumsync"
	"github.com/wimotek/hubcore/pkg/edgeagent"
	"github.com/wimotek/hubcore/pkg/hubnet"
)

// --- Tenant Nodes & Edge Agent Reverse Tunnel ---

func (s *Server) handleNodeGroups(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	writeJSON(w, http.StatusOK, map[string]any{"groups": s.store.ListNodeGroups(u.ID)})
}

func calcQualityGrade(latencyMs, speedKbps int) string {
	if latencyMs > 0 && latencyMs <= 120 && speedKbps >= 300 {
		return "S"
	}
	if (latencyMs > 0 && latencyMs <= 250 && speedKbps >= 100) || (latencyMs > 0 && latencyMs <= 120) {
		return "A"
	}
	if (latencyMs > 0 && latencyMs <= 500) || speedKbps >= 40 {
		return "B"
	}
	return "C"
}

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	nodes, err := s.store.ListNodes(u.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "获取节点列表失败："+err.Error())
		return
	}
	for i := range nodes {
		nodes[i].TunnelActive = s.tunnel.IsConnected(nodes[i].ID)
		if nodes[i].TunnelActive {
			nodes[i].Status = "online"
			if lat, spd := s.tunnel.GetMetrics(nodes[i].ID); lat > 0 || spd > 0 {
				if lat > 0 {
					nodes[i].AvgLatencyMs = lat
				}
				if spd > 0 {
					nodes[i].AvgSpeedKbps = spd
				}
			}
		} else if nodes[i].ConnType == "reverse" || nodes[i].ConnType == "edge_agent" || nodes[i].ConnType == "public_wss" {
			nodes[i].Status = "offline"
		}
		nodes[i].QualityGrade = calcQualityGrade(nodes[i].AvgLatencyMs, nodes[i].AvgSpeedKbps)
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": nodes})
}

func (s *Server) requireOwnedNode(w http.ResponseWriter, r *http.Request) (*store.User, *store.Node, bool) {
	u := currentUser(r)
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效节点 ID")
		return nil, nil, false
	}
	node, _ := s.store.GetNode(id)
	if node == nil || (node.OwnerID != u.ID && u.Role != "admin") {
		writeError(w, http.StatusNotFound, "节点不存在或无权限访问")
		return nil, nil, false
	}
	return u, node, true
}

func (s *Server) handleUpdateNode(w http.ResponseWriter, r *http.Request) {
	_, node, ok := s.requireOwnedNode(w, r)
	if !ok {
		return
	}
	var body struct {
		Name       string `json:"name"`
		GroupName  string `json:"group_name"`
		AutoTunnel *int   `json:"auto_tunnel"`
		Enabled    *int   `json:"enabled"`
		IsSource   *int   `json:"is_source"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "参数错误")
		return
	}
	if strings.TrimSpace(body.Name) != "" {
		node.Name = strings.TrimSpace(body.Name)
	}
	if strings.TrimSpace(body.GroupName) != "" {
		node.GroupName = strings.TrimSpace(body.GroupName)
	}
	if body.AutoTunnel != nil {
		node.AutoTunnel = *body.AutoTunnel
	}
	if body.Enabled != nil {
		node.Enabled = *body.Enabled
	}
	if body.IsSource != nil {
		node.IsSource = *body.IsSource
	}
	if err := s.store.UpdateNode(*node); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"node": node})
}

func (s *Server) handleUpdateNodeShare(w http.ResponseWriter, r *http.Request) {
	u, node, ok := s.requireOwnedNode(w, r)
	if !ok {
		return
	}
	if strings.EqualFold(node.ClientType, "android") {
		writeError(w, http.StatusBadRequest, "Android 移动端节点不支持对外出租共享")
		return
	}
	var body struct {
		ShareEnabled        bool   `json:"share_enabled"`
		ShareTitle          string `json:"share_title"`
		ShareRegion         string `json:"share_region"`
		ShareTags           string `json:"share_tags"`
		SellerPricePerHour  any    `json:"seller_price_per_hour_yuan"`
		SellerPricePerGB    any    `json:"seller_price_per_gb_yuan"`
		MaxConcurrentLeases int    `json:"max_concurrent_leases"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "参数错误")
		return
	}
	if body.ShareEnabled {
		node.ShareEnabled = 1
	} else {
		node.ShareEnabled = 0
	}
	node.ShareTitle = strings.TrimSpace(body.ShareTitle)
	if strings.TrimSpace(body.ShareRegion) != "" {
		node.ShareRegion = strings.TrimSpace(body.ShareRegion)
	}
	node.ShareTags = strings.TrimSpace(body.ShareTags)
	if hr := store.ParseYuanAny(body.SellerPricePerHour); hr > 0 {
		node.SellerPricePerHour = hr
	}
	if gb := store.ParseYuanAny(body.SellerPricePerGB); gb > 0 {
		node.SellerPricePerGB = gb
	}
	if body.MaxConcurrentLeases > 0 && body.MaxConcurrentLeases <= 10 {
		node.MaxConcurrentLeases = body.MaxConcurrentLeases
	}
	_ = s.store.UpdateNode(*node)
	s.store.RecordAudit(u.ID, u.Username, "node.share_config", "node", strconv.FormatInt(node.ID, 10), hubnet.GetClientIP(r), "ok", map[string]any{"share_enabled": body.ShareEnabled})
	writeJSON(w, http.StatusOK, map[string]any{"node": node})
}

func (s *Server) handleDeleteNode(w http.ResponseWriter, r *http.Request) {
	u, node, ok := s.requireOwnedNode(w, r)
	if !ok {
		return
	}
	if node.ActiveLeaseCount > 0 {
		writeError(w, http.StatusConflict, "该节点当前有活跃租约，无法删除")
		return
	}
	s.tunnel.StopTunnel(node.ID)
	_ = s.store.DeleteNode(node.ID)
	s.store.RecordAudit(u.ID, u.Username, "node.delete", "node", strconv.FormatInt(node.ID, 10), hubnet.GetClientIP(r), "ok", nil)
	writeJSON(w, http.StatusOK, map[string]any{"status": "deleted"})
}

func (s *Server) handleDetectMode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PublicIPv4 string `json:"public_ipv4"`
		PublicIPv6 string `json:"public_ipv6"`
		WSSPort    int    `json:"wss_port"`
		CDPPort    int    `json:"cdp_port"`
	}
	if r.Method == http.MethodPost {
		_ = decodeJSON(r, &body)
	} else {
		body.PublicIPv4 = r.URL.Query().Get("public_ipv4")
		if body.PublicIPv4 == "" {
			body.PublicIPv4 = r.URL.Query().Get("ipv4")
		}
		body.PublicIPv6 = r.URL.Query().Get("public_ipv6")
		if body.PublicIPv6 == "" {
			body.PublicIPv6 = r.URL.Query().Get("ipv6")
		}
		body.WSSPort, _ = strconv.Atoi(r.URL.Query().Get("wss_port"))
		if body.WSSPort <= 0 {
			body.WSSPort, _ = strconv.Atoi(r.URL.Query().Get("cdp_port"))
		}
	}
	if body.WSSPort <= 0 && body.CDPPort > 0 {
		body.WSSPort = body.CDPPort
	}
	if body.WSSPort <= 0 {
		body.WSSPort = 9443
	}
	if body.PublicIPv4 == "" && body.PublicIPv6 == "" {
		ip := hubnet.GetClientIP(r)
		if strings.Contains(ip, ":") {
			body.PublicIPv6 = ip
		} else {
			body.PublicIPv4 = ip
		}
	}
	res := edgeagent.DetectNetworkMode(r.Context(), edgeagent.ProbeRequest{
		PublicIPv4: body.PublicIPv4,
		PublicIPv6: body.PublicIPv6,
		WSSPort:    body.WSSPort,
		Timeout:    3 * time.Second,
	})
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleAutoRegister(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ClusterJoinToken     string `json:"cluster_join_token"`
		JoinToken            string `json:"join_token"`
		SessionTicket        string `json:"session_ticket"`
		NodeUUID             string `json:"node_uuid"`
		Name                 string `json:"name"`
		NodeName             string `json:"node_name"`
		GroupName            string `json:"group_name"`
		Group                string `json:"group"`
		Fingerprint          string `json:"fingerprint"`
		PublicKeyFingerprint string `json:"public_key_fingerprint"`
		ClientType           string `json:"client_type"`
		PublicIPv4           string `json:"public_ipv4"`
		PublicIPv6           string `json:"public_ipv6"`
		WSSPort              int    `json:"wss_port"`
		EdgeWSSSecret        string `json:"edge_wss_secret"`
		RemoteCDPPort        int    `json:"remote_cdp_port"`
		CDPPort              int    `json:"cdp_port"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "注册载荷无效")
		return
	}
	if body.Name == "" {
		body.Name = body.NodeName
	}
	if body.GroupName == "" {
		body.GroupName = body.Group
	}
	if body.Fingerprint == "" {
		body.Fingerprint = body.PublicKeyFingerprint
	}
	if body.RemoteCDPPort <= 0 {
		body.RemoteCDPPort = body.CDPPort
	}
	if body.SessionTicket == "" {
		body.SessionTicket = strings.TrimSpace(r.Header.Get("X-Session-Ticket"))
	}
	tok := strings.TrimSpace(body.ClusterJoinToken)
	if tok == "" {
		tok = strings.TrimSpace(body.JoinToken)
	}
	if tok == "" {
		tok = strings.TrimSpace(r.Header.Get("X-Join-Token"))
	}
	if tok == "" {
		tok = extractBearer(r)
	}

	var owner *store.User
	if body.SessionTicket != "" {
		if claims, err := s.tickets.Verify(body.SessionTicket); err == nil && claims.OwnerID > 0 {
			owner, _ = s.store.GetUserByID(claims.OwnerID)
			if body.NodeUUID == "" {
				body.NodeUUID = claims.NodeUUID
			}
		}
	}
	if owner == nil && tok != "" {
		owner, _ = s.store.GetUserByJoinToken(tok)
	}
	if owner == nil || owner.Status != "active" {
		writeError(w, http.StatusUnauthorized, "无效的租户集群加入令牌或会话票据")
		return
	}

	if strings.TrimSpace(body.NodeUUID) == "" {
		body.NodeUUID = edgeagent.GeneratePrefixedToken("edge_", 10)
	}
	if strings.TrimSpace(body.Name) == "" {
		body.Name = "Edge-" + body.NodeUUID[:8]
	}
	if body.ClientType == "" {
		body.ClientType = "desktop"
	}

	if body.WSSPort <= 0 {
		body.WSSPort = 9443
	}
	clientIP := hubnet.GetClientIP(r)
	probe := edgeagent.DetectNetworkMode(r.Context(), edgeagent.ProbeRequest{
		PublicIPv4: body.PublicIPv4,
		PublicIPv6: body.PublicIPv6,
		WSSPort:    body.WSSPort,
		Timeout:    3 * time.Second,
	})

	existing, _ := s.store.GetNodeByOwnerAndUUID(owner.ID, body.NodeUUID)
	var nodeID int64
	if existing != nil {
		existing.Name = body.Name
		existing.Fingerprint = body.Fingerprint
		existing.ClientType = body.ClientType
		existing.NetworkMode = probe.NetworkMode
		existing.ConnType = probe.NetworkMode
		existing.RecommendedEndpoint = probe.RecommendedEndpoint
		existing.WSSEndpoint = probe.RecommendedEndpoint
		if strings.TrimSpace(body.EdgeWSSSecret) != "" {
			existing.EdgeWSSSecret = body.EdgeWSSSecret
		}
		existing.LastIP = clientIP
		if probe.IPv4Reachable {
			existing.IPv4Reachable = 1
		}
		if probe.IPv6Reachable {
			existing.IPv6Reachable = 1
		}
		if isPlaceholderRegion(existing.ShareRegion) {
			existing.ShareRegion = s.geoip.LookupRegion(clientIP)
		}
		_ = s.store.UpdateNode(*existing)
		nodeID = existing.ID
	} else {
		plan, _ := s.store.GetPlan(owner.PlanID)
		if plan != nil && s.store.CountUserNodes(owner.ID) >= plan.MaxNodes {
			writeError(w, http.StatusForbidden, fmt.Sprintf("已达到套餐节点上限 (%d)", plan.MaxNodes))
			return
		}
		v4, v6 := 0, 0
		if probe.IPv4Reachable {
			v4 = 1
		}
		if probe.IPv6Reachable {
			v6 = 1
		}
		var err error
		nodeID, err = s.store.CreateNode(store.Node{
			OwnerID:             owner.ID,
			Name:                body.Name,
			GroupName:           body.GroupName,
			Enabled:             1,
			ConnType:            probe.NetworkMode,
			NodeUUID:            body.NodeUUID,
			Fingerprint:         body.Fingerprint,
			RemoteCDPPort:       body.RemoteCDPPort,
			AutoTunnel:          1,
			Status:              "registered",
			NetworkMode:         probe.NetworkMode,
			RecommendedEndpoint: probe.RecommendedEndpoint,
			WSSEndpoint:         probe.RecommendedEndpoint,
			EdgeWSSSecret:       body.EdgeWSSSecret,
			LastIP:              clientIP,
			IPv4Reachable:       v4,
			IPv6Reachable:       v6,
			ClientType:          body.ClientType,
			APIEnabled:          1,
			ShareRegion:         s.geoip.LookupRegion(clientIP),
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	if probe.NetworkMode == "public_wss" && probe.RecommendedEndpoint != "" {
		s.tunnel.EnsurePublicDialer(nodeID)
	}

	ticket, _ := s.tickets.Issue(body.NodeUUID, edgeagent.DefaultTicketTTLSeconds, owner.ID)
	access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":               "registered",
		"node_id":              nodeID,
		"node_uuid":            body.NodeUUID,
		"conn_type":            probe.NetworkMode,
		"approval_status":      1,
		"session_ticket":       ticket,
		"network_mode":         probe.NetworkMode,
		"recommended_endpoint": probe.RecommendedEndpoint,
		"reverse_ws_url":       access.WSBaseURL + "/api/nodes/reverse-tunnel",
	})
}

func (s *Server) handleReverseTunnelWS(w http.ResponseWriter, r *http.Request) {
	ip := hubnet.GetClientIP(r)
	if !s.cache.AcquireWSConn(ip, s.cfg.MaxWSPerIP) {
		writeError(w, http.StatusTooManyRequests, "WebSocket 并发连接超限")
		return
	}
	defer s.cache.ReleaseWSConn(ip)

	firstNonEmpty := func(vals ...string) string {
		for _, v := range vals {
			if t := strings.TrimSpace(v); t != "" {
				return t
			}
		}
		return ""
	}
	decodeHeaderVal := func(h string) string {
		raw := strings.TrimSpace(h)
		if raw == "" {
			return ""
		}
		if u, err := url.QueryUnescape(raw); err == nil {
			return strings.TrimSpace(u)
		}
		return raw
	}

	sessionTicket := firstNonEmpty(
		r.URL.Query().Get("session_ticket"),
		r.Header.Get("X-Session-Ticket"),
	)
	joinToken := firstNonEmpty(
		r.Header.Get("X-Join-Token"),
		r.URL.Query().Get("join_token"),
		r.URL.Query().Get("token"),
		extractBearer(r),
	)
	if sessionTicket == "" && strings.HasPrefix(joinToken, edgeagent.TicketPrefix) {
		sessionTicket = joinToken
	}

	nodeUUID := firstNonEmpty(
		r.Header.Get("X-Node-UUID"),
		r.URL.Query().Get("node_uuid"),
	)
	nodeName := firstNonEmpty(
		decodeHeaderVal(r.Header.Get("X-Node-Name")),
		r.URL.Query().Get("node_name"),
	)
	groupName := firstNonEmpty(
		decodeHeaderVal(r.Header.Get("X-Node-Group")),
		r.URL.Query().Get("group_name"),
	)
	fingerprint := firstNonEmpty(
		r.Header.Get("X-Node-Fingerprint"),
		r.URL.Query().Get("fingerprint"),
	)
	clientType := firstNonEmpty(
		r.Header.Get("X-Client-Type"),
		r.URL.Query().Get("client_type"),
		"desktop",
	)
	cdpPort, _ := strconv.Atoi(firstNonEmpty(
		r.Header.Get("X-CDP-Port"),
		r.URL.Query().Get("cdp_port"),
		"9222",
	))
	if cdpPort <= 0 {
		cdpPort = 9222
	}

	var owner *store.User
	if sessionTicket != "" {
		if claims, err := s.tickets.VerifyForNode(sessionTicket, nodeUUID); err == nil && claims.OwnerID > 0 {
			owner, _ = s.store.GetUserByID(claims.OwnerID)
			if nodeUUID == "" {
				nodeUUID = claims.NodeUUID
			}
		}
	}
	if owner == nil && joinToken != "" {
		owner, _ = s.store.GetUserByJoinToken(joinToken)
	}
	if owner == nil || owner.Status != "active" {
		writeError(w, http.StatusUnauthorized, "节点票据或 JOIN_TOKEN 无效")
		return
	}
	if nodeUUID == "" {
		writeError(w, http.StatusBadRequest, "缺少 node_uuid")
		return
	}

	node, _ := s.store.GetNodeByOwnerAndUUID(owner.ID, nodeUUID)
	if node == nil {
		plan, _ := s.store.GetPlan(owner.PlanID)
		if plan != nil && s.store.CountUserNodes(owner.ID) >= plan.MaxNodes {
			writeError(w, http.StatusForbidden, fmt.Sprintf("已达到套餐节点上限 (%d)", plan.MaxNodes))
			return
		}
		if nodeName == "" {
			nodeName = nodeUUID
		}
		if groupName == "" {
			groupName = "默认分组"
		}
		apiEnabled := 1
		if strings.EqualFold(clientType, "android") {
			apiEnabled = 0
		}
		newID, err := s.store.CreateNode(store.Node{
			OwnerID:       owner.ID,
			Name:          nodeName,
			GroupName:     groupName,
			Enabled:       1,
			ConnType:      "reverse",
			NodeUUID:      nodeUUID,
			Fingerprint:   fingerprint,
			RemoteCDPPort: cdpPort,
			AutoTunnel:    1,
			Status:        "online",
			NetworkMode:   "reverse",
			LastIP:        ip,
			ClientType:    clientType,
			APIEnabled:    apiEnabled,
			ShareRegion:   s.geoip.LookupRegion(ip),
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		node, _ = s.store.GetNode(newID)
		s.store.RecordAudit(owner.ID, owner.Username, "node.auto_register_ws", "node", strconv.FormatInt(newID, 10), ip, "ok", map[string]any{"node_uuid": nodeUUID, "client_type": clientType})
	} else {
		if node.Enabled != 1 {
			writeError(w, http.StatusForbidden, "节点已被禁用")
			return
		}
		node.LastIP = ip
		node.NetworkMode = "reverse"
		node.ConnType = "reverse"
		if fingerprint != "" {
			node.Fingerprint = fingerprint
		}
		if isPlaceholderRegion(node.ShareRegion) {
			node.ShareRegion = s.geoip.LookupRegion(ip)
		}
		_ = s.store.UpdateNode(*node)
	}

	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	sess := s.tunnel.RegisterSession(node.ID, node.OwnerID, conn, "reverse")
	welcome := map[string]any{
		"type":            "welcome",
		"status":          "ok",
		"node_id":         node.ID,
		"node_uuid":       node.NodeUUID,
		"network_mode":    "reverse",
		"network_profile": "nat4_reverse",
	}
	if ticket, err := s.tickets.Issue(node.NodeUUID, edgeagent.DefaultTicketTTLSeconds, owner.ID); err == nil {
		welcome["session_ticket"] = ticket
	}
	_ = sess.WriteJSON(welcome)
	<-sess.Done()
}

func cookieStr(c chromiumsync.Cookie, key string) string {
	v, ok := c[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}

func cookieBool(c chromiumsync.Cookie, key string) bool {
	v, ok := c[key]
	if !ok || v == nil {
		return false
	}
	b, _ := v.(bool)
	return b
}

func cookieFloat(c chromiumsync.Cookie, key string) (float64, bool) {
	v, ok := c[key]
	if !ok || v == nil {
		return 0, false
	}
	switch t := v.(type) {
	case float64:
		return t, true
	case float32:
		return float64(t), true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case json.Number:
		f, err := t.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func maskCookieValue(val string) string {
	if val == "" {
		return "(空)"
	}
	r := []rune(val)
	n := len(r)
	if n <= 4 {
		return "****"
	}
	if n <= 10 {
		return string(r[:2]) + "***" + string(r[n-1:])
	}
	return string(r[:4]) + "****" + string(r[n-4:])
}

type cookieDetailItem struct {
	Name        string  `json:"name"`
	Domain      string  `json:"domain"`
	Path        string  `json:"path"`
	ValueMasked string  `json:"value_masked"`
	ValueFull   string  `json:"value_full"`
	Secure      bool    `json:"secure"`
	HTTPOnly    bool    `json:"httpOnly"`
	SameSite    string  `json:"sameSite"`
	Session     bool    `json:"session"`
	Expires     float64 `json:"expires"`
	ExpiresDesc string  `json:"expires_desc"`
	Status      string  `json:"status"`
}

func buildCookieDetails(cookies []chromiumsync.Cookie) ([]cookieDetailItem, int, int, int) {
	now := time.Now()
	nowSec := float64(now.Unix())
	details := make([]cookieDetailItem, 0, len(cookies))
	var validCount, sessionCount, expiredCount int

	for _, c := range cookies {
		path := cookieStr(c, "path")
		if path == "" {
			path = "/"
		}
		val := cookieStr(c, "value")
		exp, hasExp := cookieFloat(c, "expires")
		isSession := cookieBool(c, "session") || !hasExp || exp <= 0

		status := "valid"
		expiresDesc := ""
		if isSession {
			status = "session"
			expiresDesc = "会话级（关闭浏览器失效）"
			sessionCount++
		} else {
			expTime := time.Unix(int64(exp), 0)
			if exp < nowSec {
				status = "expired"
				expiresDesc = expTime.Format("2006-01-02 15:04") + " (已过期)"
				expiredCount++
			} else {
				daysLeft := int((exp - nowSec) / 86400)
				if daysLeft > 0 {
					expiresDesc = fmt.Sprintf("%s (剩余 %d 天)", expTime.Format("2006-01-02 15:04"), daysLeft)
				} else {
					hoursLeft := int((exp - nowSec) / 3600)
					if hoursLeft < 1 {
						hoursLeft = 1
					}
					expiresDesc = fmt.Sprintf("%s (剩余 %d 小时)", expTime.Format("2006-01-02 15:04"), hoursLeft)
				}
				validCount++
			}
		}

		details = append(details, cookieDetailItem{
			Name:        cookieStr(c, "name"),
			Domain:      cookieStr(c, "domain"),
			Path:        path,
			ValueMasked: maskCookieValue(val),
			ValueFull:   val,
			Secure:      cookieBool(c, "secure"),
			HTTPOnly:    cookieBool(c, "httpOnly"),
			SameSite:    cookieStr(c, "sameSite"),
			Session:     isSession,
			Expires:     exp,
			ExpiresDesc: expiresDesc,
			Status:      status,
		})
	}
	return details, validCount, sessionCount, expiredCount
}

func (s *Server) handleNodeCookieDetails(w http.ResponseWriter, r *http.Request) {
	_, node, ok := s.requireOwnedNode(w, r)
	if !ok {
		return
	}
	if node.ActiveLeaseCount > 0 {
		writeError(w, http.StatusForbidden, "节点正在出租中，为保障租客隐私已锁定 Cookie 读取")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	cookies, err := chromiumsync.FetchCookiesNative(ctx, node.ToDescriptor(), s.tunnel)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	summary := chromiumsync.SummarizeCookiesByDomain(cookies)
	details, validCount, sessionCount, expiredCount := buildCookieDetails(cookies)
	cnt := len(cookies)
	s.store.UpdateNodeStatus(node.ID, "online", &cnt, false)
	writeJSON(w, http.StatusOK, map[string]any{
		"node_id":       node.ID,
		"node_name":     node.Name,
		"total":         cnt,
		"cookie_count":  cnt,
		"valid_count":   validCount,
		"session_count": sessionCount,
		"expired_count": expiredCount,
		"domains":       summary,
		"cookies":       details,
	})
}

func (s *Server) handleDeleteCookiesGlobal(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var body struct {
		Targets []struct {
			Name   string `json:"name"`
			Domain string `json:"domain"`
			Path   string `json:"path"`
		} `json:"targets"`
		NodeIDs []int64 `json:"node_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "请求参数无效")
		return
	}
	targets := make([]map[string]any, 0, len(body.Targets))
	for _, t := range body.Targets {
		name := strings.TrimSpace(t.Name)
		dom := strings.TrimSpace(t.Domain)
		path := strings.TrimSpace(t.Path)
		if path == "" {
			path = "/"
		}
		if name == "" || dom == "" {
			continue
		}
		targets = append(targets, map[string]any{
			"name":   name,
			"domain": dom,
			"path":   path,
		})
	}
	if len(targets) == 0 {
		writeError(w, http.StatusBadRequest, "请至少选择一条有效的 Cookie")
		return
	}

	nodes, err := s.store.ListNodes(u.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取节点列表失败："+err.Error())
		return
	}

	filterSet := make(map[int64]struct{}, len(body.NodeIDs))
	for _, id := range body.NodeIDs {
		if id > 0 {
			filterSet[id] = struct{}{}
		}
	}

	var (
		matchedNodes int
		okNodes      int
		skippedNodes int
		purgedTotal  int
		failedNodes  = make([]map[string]any, 0)
	)
	for _, n := range nodes {
		if len(filterSet) > 0 {
			if _, ok := filterSet[n.ID]; !ok {
				continue
			}
		}
		matchedNodes++
		if n.Enabled != 1 || n.ActiveLeaseCount > 0 || !s.tunnel.IsConnected(n.ID) {
			skippedNodes++
			continue
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		res, sendErr := s.tunnel.SendCommand(ctx, n.ID, "purge_cookies", map[string]any{
			"payload": map[string]any{
				"exclude_domains": []string{},
				"cleanup_rules": map[string]any{
					"enabled":      false,
					"expired":      false,
					"session_only": false,
				},
				"targets": targets,
			},
			"rules": map[string]any{
				"enabled":      false,
				"expired":      false,
				"session_only": false,
			},
		}, 20*time.Second)
		cancel()
		if sendErr != nil {
			failedNodes = append(failedNodes, map[string]any{
				"node_id":   n.ID,
				"node_name": n.Name,
				"error":     sendErr.Error(),
			})
			continue
		}
		if st, _ := res["status"].(string); st == "error" {
			msg, _ := res["message"].(string)
			if msg == "" {
				msg = "节点返回错误"
			}
			failedNodes = append(failedNodes, map[string]any{
				"node_id":   n.ID,
				"node_name": n.Name,
				"error":     msg,
			})
			continue
		}
		deleted := 0
		if cnt, ok := res["purged_count"].(float64); ok {
			deleted = int(cnt)
		} else if cnt, ok := res["deleted"].(float64); ok {
			deleted = int(cnt)
		}
		purgedTotal += deleted
		okNodes++
	}

	s.store.RecordAudit(u.ID, u.Username, "cookie.delete_global", "cookie", strconv.Itoa(len(targets)), hubnet.GetClientIP(r), "ok", map[string]any{
		"target_count":  len(targets),
		"scoped_nodes":  len(filterSet),
		"matched_nodes": matchedNodes,
		"ok_nodes":      okNodes,
		"skipped_nodes": skippedNodes,
		"failed_count":  len(failedNodes),
		"purged_total":  purgedTotal,
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"target_count":  len(targets),
		"matched_nodes": matchedNodes,
		"ok_nodes":      okNodes,
		"skipped_nodes": skippedNodes,
		"purged_total":  purgedTotal,
		"failed_nodes":  failedNodes,
	})
}

func (s *Server) handleNodeProbe(w http.ResponseWriter, r *http.Request) {
	_, node, ok := s.requireOwnedNode(w, r)
	if !ok {
		return
	}
	if !s.tunnel.IsConnected(node.ID) {
		writeJSON(w, http.StatusOK, map[string]any{
			"online":  false,
			"status":  "offline",
			"message": "节点当前未连接隧道",
		})
		return
	}
	if node.ActiveLeaseCount > 0 {
		lat, spd := s.tunnel.GetMetrics(node.ID)
		if lat <= 0 {
			lat = node.AvgLatencyMs
		}
		if spd <= 0 {
			spd = node.AvgSpeedKbps
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"online":         true,
			"status":         "leased",
			"cookie_count":   node.CookieCount,
			"avg_latency_ms": lat,
			"avg_speed_kbps": spd,
			"message":        "节点出租中（已跳过 Cookie 读取）",
		})
		return
	}
	// Keep backend probe timeout under frontend's 15s default so clients always get a real status.
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	start := time.Now()
	cnt, err := chromiumsync.ProbeNodeCookies(ctx, node.ToDescriptor(), s.tunnel)
	latencyMs := int(time.Since(start).Milliseconds())
	if latencyMs <= 0 {
		latencyMs = 1
	}
	if err != nil {
		// Fallback to lightweight CDP version check to distinguish busy/empty browser vs dead tunnel.
		vCtx, vCancel := context.WithTimeout(r.Context(), 4*time.Second)
		defer vCancel()
		vStart := time.Now()
		_, vErr := s.tunnel.SendCommand(vCtx, node.ID, "get_version", map[string]any{}, 4*time.Second)
		if vErr == nil {
			vLat := int(time.Since(vStart).Milliseconds())
			if vLat <= 0 {
				vLat = 1
			}
			s.store.UpdateNodeLatency(node.ID, vLat)
			_, spd := s.tunnel.GetMetrics(node.ID)
			if spd <= 0 {
				spd = node.AvgSpeedKbps
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"online":         true,
				"status":         "online",
				"avg_latency_ms": vLat,
				"avg_speed_kbps": spd,
				"warning":        err.Error(),
				"message":        fmt.Sprintf("节点隧道在线，延迟 %dms（Cookie 探活暂不可用：%s）", vLat, err.Error()),
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"online":  true,
			"status":  "degraded",
			"error":   err.Error(),
			"message": fmt.Sprintf("探活失败：%s", err.Error()),
		})
		return
	}
	s.store.UpdateNodeStatus(node.ID, "online", &cnt, false)
	s.store.UpdateNodeLatency(node.ID, latencyMs)
	_, spd := s.tunnel.GetMetrics(node.ID)
	if spd <= 0 {
		spd = node.AvgSpeedKbps
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"online":         true,
		"status":         "online",
		"cookie_count":   cnt,
		"avg_latency_ms": latencyMs,
		"avg_speed_kbps": spd,
		"message":        fmt.Sprintf("探活成功：延迟 %dms · Cookie %d 条", latencyMs, cnt),
	})
}

func (s *Server) handleNodeToggleTunnel(w http.ResponseWriter, r *http.Request) {
	_, node, ok := s.requireOwnedNode(w, r)
	if !ok {
		return
	}
	if s.tunnel.IsConnected(node.ID) {
		s.tunnel.StopTunnel(node.ID)
		writeJSON(w, http.StatusOK, map[string]any{"tunnel_active": false})
		return
	}
	if node.ConnType == "public_wss" || node.NetworkMode == "public_wss" {
		s.tunnel.StartPublicDialer(node.ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"tunnel_active": s.tunnel.IsConnected(node.ID)})
}

func (s *Server) handleNodeToggleSource(w http.ResponseWriter, r *http.Request) {
	_, node, ok := s.requireOwnedNode(w, r)
	if !ok {
		return
	}
	if node.IsSource == 1 {
		node.IsSource = 0
	} else {
		node.IsSource = 1
	}
	_ = s.store.UpdateNode(*node)
	writeJSON(w, http.StatusOK, map[string]any{"is_source": node.IsSource})
}

func (s *Server) handleNodeToggleEnabled(w http.ResponseWriter, r *http.Request) {
	_, node, ok := s.requireOwnedNode(w, r)
	if !ok {
		return
	}
	if node.Enabled == 1 {
		node.Enabled = 0
		s.tunnel.StopTunnel(node.ID)
	} else {
		node.Enabled = 1
	}
	_ = s.store.UpdateNode(*node)
	writeJSON(w, http.StatusOK, map[string]any{"enabled": node.Enabled})
}

func isPlaceholderRegion(r string) bool {
	switch strings.TrimSpace(r) {
	case "", "Global", "US/Global", "APAC", "EU", "Global-IPv6":
		return true
	default:
		return false
	}
}

func (s *Server) handleNodeDetectRegion(w http.ResponseWriter, r *http.Request) {
	_, node, ok := s.requireOwnedNode(w, r)
	if !ok {
		return
	}
	if strings.TrimSpace(node.LastIP) == "" {
		writeError(w, http.StatusBadRequest, "该节点暂未记录公网 IP，请先上线一次后再识别")
		return
	}
	region := s.geoip.LookupRegion(node.LastIP)
	_ = s.store.UpdateNodeRegion(node.ID, region)
	writeJSON(w, http.StatusOK, map[string]any{
		"region":       region,
		"share_region": region,
		"ip":           node.LastIP,
		"message":      fmt.Sprintf("已识别地区: %s (IP: %s)", region, node.LastIP),
	})
}

func (s *Server) handleNodeToggleAPI(w http.ResponseWriter, r *http.Request) {
	_, node, ok := s.requireOwnedNode(w, r)
	if !ok {
		return
	}
	if strings.EqualFold(node.ClientType, "android") {
		writeError(w, http.StatusBadRequest, "Android 节点禁止开启 API 网关")
		return
	}
	if node.APIEnabled == 1 {
		node.APIEnabled = 0
	} else {
		node.APIEnabled = 1
	}
	_ = s.store.UpdateNode(*node)
	writeJSON(w, http.StatusOK, map[string]any{"api_enabled": node.APIEnabled})
}

// --- Sync Policies, Cookie Policy & Logs ---

func (s *Server) handleListSyncPolicies(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	policies, _ := s.store.ListSyncPolicies(u.ID)
	writeJSON(w, http.StatusOK, map[string]any{"policies": policies})
}

func (s *Server) handleCreateSyncPolicy(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var p store.SyncPolicy
	if err := decodeJSON(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "参数错误")
		return
	}
	p.OwnerID = u.ID
	if p.Name == "" {
		p.Name = "默认同步策略"
	}
	id, err := s.store.CreateSyncPolicy(p)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.syncer.RescheduleAll()
	p.ID = id
	writeJSON(w, http.StatusOK, map[string]any{"policy": p})
}

func (s *Server) handleUpdateSyncPolicy(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效策略 ID")
		return
	}
	var p store.SyncPolicy
	if err := decodeJSON(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "参数错误")
		return
	}
	p.ID = id
	p.OwnerID = u.ID
	if err := s.store.UpdateSyncPolicy(p); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.syncer.RescheduleAll()
	writeJSON(w, http.StatusOK, map[string]any{"policy": p})
}

func (s *Server) handleDeleteSyncPolicy(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效策略 ID")
		return
	}
	_ = s.store.DeleteSyncPolicy(id, u.ID)
	s.syncer.RescheduleAll()
	writeJSON(w, http.StatusOK, map[string]any{"status": "deleted"})
}

func (s *Server) handleToggleSyncPolicy(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效策略 ID")
		return
	}
	p, _ := s.store.GetSyncPolicy(id)
	if p == nil || p.OwnerID != u.ID {
		writeError(w, http.StatusNotFound, "策略不存在")
		return
	}
	if p.Enabled == 1 {
		p.Enabled = 0
	} else {
		p.Enabled = 1
	}
	_ = s.store.UpdateSyncPolicy(*p)
	s.syncer.RescheduleAll()
	writeJSON(w, http.StatusOK, map[string]any{"enabled": p.Enabled})
}

func (s *Server) handleRunSyncPolicy(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效策略 ID")
		return
	}
	res, err := s.syncer.ExecutePolicy(r.Context(), u.ID, id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetCookiePolicy(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	writeJSON(w, http.StatusOK, s.store.GetCookiePolicy(u.ID))
}

func (s *Server) handleSaveCookiePolicy(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var p chromiumsync.CookiePolicyConfig
	if err := decodeJSON(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "参数错误")
		return
	}
	s.store.SaveCookiePolicy(u.ID, p)
	writeJSON(w, http.StatusOK, map[string]any{"status": "saved", "policy": p})
}

func (s *Server) handleCleanupNow(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	res, err := s.syncer.CleanupOwnerNodes(r.Context(), u.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleListSyncLogs(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	logs, _ := s.store.ListSyncLogs(u.ID, 100)
	writeJSON(w, http.StatusOK, map[string]any{"logs": logs})
}

func (s *Server) handleClearSyncLogs(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	_ = s.store.ClearSyncLogs(u.ID)
	writeJSON(w, http.StatusOK, map[string]any{"status": "cleared"})
}

// --- Notifications & Audit ---

func (s *Server) handleListNotifyChannels(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"channels": s.notify.ListChannels(),
		"routing":  s.notify.GetRoutingRules(),
		"logs":     s.notify.ListLogs(),
	})
}

func (s *Server) handleSaveNotifyChannel(w http.ResponseWriter, r *http.Request) {
	chID := strings.TrimSpace(r.PathValue("channel_id"))
	var raw map[string]any
	if err := decodeJSON(r, &raw); err != nil {
		writeError(w, http.StatusBadRequest, "参数错误")
		return
	}
	enabled, _ := raw["enabled"].(bool)
	var cfg map[string]any
	if nested, ok := raw["config"].(map[string]any); ok {
		cfg = nested
	} else {
		cfg = raw
	}
	if err := s.notify.SaveChannel(chID, enabled, cfg); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "saved",
		"message":  "通知渠道配置已保存",
		"channels": s.notify.ListChannels(),
	})
}

func (s *Server) handleTestNotifyChannel(w http.ResponseWriter, r *http.Request) {
	chID := strings.TrimSpace(r.PathValue("channel_id"))
	var body struct {
		Target string `json:"target"`
	}
	_ = decodeJSON(r, &body)
	if err := s.notify.TestChannel(chID, body.Target); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "ok",
		"message":  "测试通知发送成功",
		"channels": s.notify.ListChannels(),
		"logs":     s.notify.ListLogs(),
	})
}

func (s *Server) handleGetNotifyRouting(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"routing": s.notify.GetRoutingRules()})
}

func (s *Server) handleSaveNotifyRouting(w http.ResponseWriter, r *http.Request) {
	var rules notify.RoutingRules
	if err := decodeJSON(r, &rules); err != nil {
		writeError(w, http.StatusBadRequest, "参数错误")
		return
	}
	if err := s.notify.SaveRoutingRules(rules); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "saved",
		"message": "通知路由规则已保存",
		"routing": s.notify.GetRoutingRules(),
	})
}

func (s *Server) handleListNotifyLogs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"logs": s.notify.ListLogs()})
}

func (s *Server) handleGetNotifySettings(w http.ResponseWriter, r *http.Request) {
	channels := s.notify.ListChannels()
	if len(channels) > 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled":  channels[0].Enabled,
			"config":   channels[0].Config,
			"channels": channels,
			"routing":  s.notify.GetRoutingRules(),
			"logs":     s.notify.ListLogs(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": channels})
}

func (s *Server) handleSaveNotifySettings(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "参数错误")
		return
	}
	enabled, _ := body["enabled"].(bool)
	_ = s.notify.SaveChannel("email", enabled, body)
	writeJSON(w, http.StatusOK, map[string]any{"status": "saved"})
}

func (s *Server) handleTestNotifyEmail(w http.ResponseWriter, r *http.Request) {
	var body struct {
		To string `json:"to"`
	}
	_ = decodeJSON(r, &body)
	if err := s.notify.TestChannel("email", body.To); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) handleAuditLogs(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var actorFilter int64
	scope := "tenant"
	if u.Role == "admin" {
		scope = "global"
	} else {
		actorFilter = u.ID
	}
	action := strings.TrimSpace(r.URL.Query().Get("action"))
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	logs, err := s.store.QueryAuditLogs(actorFilter, action, status, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询审计流水失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"scope": scope,
		"logs":  logs,
	})
}

func (s *Server) handleAuditExport(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var actorFilter int64
	if u.Role != "admin" {
		actorFilter = u.ID
	}
	action := strings.TrimSpace(r.URL.Query().Get("action"))
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	logs, err := s.store.QueryAuditLogs(actorFilter, action, status, 1000)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "导出审计流水失败："+err.Error())
		return
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "jsonl" || format == "ndjson" {
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="saas-audit-logs.jsonl"`)
		enc := json.NewEncoder(w)
		for _, l := range logs {
			_ = enc.Encode(l)
		}
		return
	}
	if format == "json" {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", `attachment; filename="audit_logs.json"`)
		_ = json.NewEncoder(w).Encode(logs)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="audit_logs.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "created_at", "actor_username", "action", "target_type", "target_id", "ip", "status", "detail_json"})
	for _, l := range logs {
		_ = cw.Write([]string{
			strconv.FormatInt(l.ID, 10), l.CreatedAt, l.ActorUsername, l.Action, l.TargetType, l.TargetID, l.IP, l.Status, l.DetailJSON,
		})
	}
	cw.Flush()
}
