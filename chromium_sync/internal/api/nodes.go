package api

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/wimotek/chromium-sync-hub/internal/store"
	"github.com/wimotek/hubcore/pkg/chromiumsync"
	"github.com/wimotek/hubcore/pkg/edgeagent"
	"github.com/wimotek/hubcore/pkg/hubnet"
)

func (s *Server) handleGetTOFUSettings(w http.ResponseWriter, r *http.Request) {
	mins, _ := strconv.Atoi(s.store.GetSettingDefault("tofu_auto_reject_mins", "60"))
	writeJSON(w, http.StatusOK, map[string]any{
		"tofu_mode":             s.store.GetSettingDefault("tofu_mode", "manual"),
		"tofu_auto_reject_mins": mins,
		"tofu_notify_pending":   s.store.GetSettingDefault("tofu_notify_pending", "1") == "1",
		"node_join_token":       s.store.GetSettingDefault("node_join_token", ""),
	})
}

func (s *Server) handleUpdateTOFUSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TOFUMode          string `json:"tofu_mode"`
		AutoRejectMins    int    `json:"tofu_auto_reject_mins"`
		NotifyPending     *bool  `json:"tofu_notify_pending"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	if req.TOFUMode == "auto" || req.TOFUMode == "manual" {
		_ = s.store.SetSetting("tofu_mode", req.TOFUMode)
	}
	if req.AutoRejectMins >= 0 {
		_ = s.store.SetSetting("tofu_auto_reject_mins", strconv.Itoa(req.AutoRejectMins))
	}
	if req.NotifyPending != nil {
		v := "0"
		if *req.NotifyPending {
			v = "1"
		}
		_ = s.store.SetSetting("tofu_notify_pending", v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleListNodeGroups(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"groups": s.store.ListNodeGroups(),
	})
}

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	nodes, err := s.store.ListNodes()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for i := range nodes {
		nodes[i].TunnelActive = s.tunnel.IsTunnelActive(nodes[i].ID)
		if nodes[i].TunnelActive {
			nodes[i].Status = "online"
		} else if nodes[i].ConnType == "reverse" || nodes[i].ConnType == "edge_agent" || nodes[i].ConnType == "public_wss" {
			nodes[i].Status = "offline"
		}
		s.traffic.OverlayNode(&nodes[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"nodes":           nodes,
		"node_join_token": s.store.GetSettingDefault("node_join_token", ""),
	})
}

func (s *Server) handleCreateNode(w http.ResponseWriter, r *http.Request) {
	var n store.Node
	if err := decodeJSON(r, &n); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid node payload")
		return
	}
	if strings.TrimSpace(n.Name) == "" {
		writeError(w, http.StatusBadRequest, "Node name is required")
		return
	}
	n.Enabled = 1
	if n.ApprovalStatus == "" {
		n.ApprovalStatus = "approved"
	}
	if n.ConnType == "" {
		n.ConnType = "reverse"
	}
	if n.APIEnabled == 0 && !strings.EqualFold(n.ClientType, "android") {
		n.APIEnabled = 1
	}
	id, err := s.store.CreateNode(n)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n.AutoTunnel == 1 && (n.ConnType == "ssh" || n.ConnType == "public_wss") {
		_ = s.tunnel.StartTunnel(id)
	}
	created, _ := s.store.GetNode(id)
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"id":      id,
		"node":    created,
	})
}

func (s *Server) handleUpdateNode(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid node ID")
		return
	}
	existing, err := s.store.GetNode(id)
	if err != nil || existing == nil {
		writeError(w, http.StatusNotFound, "Node not found")
		return
	}

	var patch store.Node
	if err := decodeJSON(r, &patch); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid node payload")
		return
	}
	patch.ID = id
	if patch.Name == "" {
		patch.Name = existing.Name
	}
	if patch.GroupName == "" {
		patch.GroupName = existing.GroupName
	}
	if patch.ApprovalStatus == "" {
		patch.ApprovalStatus = existing.ApprovalStatus
	}
	if patch.ConnType == "" {
		patch.ConnType = existing.ConnType
	}
	if patch.ClientType == "" {
		patch.ClientType = existing.ClientType
	}
	if patch.SSHPort <= 0 {
		patch.SSHPort = existing.SSHPort
	}
	if patch.RemoteCDPPort <= 0 {
		patch.RemoteCDPPort = existing.RemoteCDPPort
	}
	if err := s.store.UpdateNode(patch); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleDeleteNode(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid node ID")
		return
	}
	s.tunnel.StopTunnel(id)
	if err := s.store.DeleteNode(id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleApproveNode(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid node ID")
		return
	}
	node, err := s.store.GetNode(id)
	if err != nil || node == nil {
		writeError(w, http.StatusNotFound, "Node not found")
		return
	}
	_ = s.store.UpdateNodeApproval(id, "approved")

	var ticket string
	if node.NodeUUID != "" {
		ticket, _ = s.tickets.Issue(node.NodeUUID, edgeagent.DefaultTicketTTLSeconds)
		s.tunnel.NotifyApproved(id, ticket)
	}
	if node.NetworkMode == "public_wss" && (node.WSSEndpoint != "" || node.RecommendedEndpoint != "") {
		_ = s.tunnel.StartTunnel(id)
	}

	s.audit.Log(chromiumsync.AuditEntry{
		Event:    "node_approved",
		NodeID:   id,
		NodeUUID: node.NodeUUID,
		IP:       hubnet.GetClientIP(r),
		Status:   "approved",
		Message:  fmt.Sprintf("Node %s approved", node.Name),
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"success":        true,
		"session_ticket": ticket,
	})
}

func (s *Server) handleRejectNode(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid node ID")
		return
	}
	node, _ := s.store.GetNode(id)
	_ = s.store.UpdateNodeApproval(id, "rejected")
	s.tunnel.StopTunnel(id)
	uuid := ""
	if node != nil {
		uuid = node.NodeUUID
	}
	s.audit.Log(chromiumsync.AuditEntry{
		Event:    "node_rejected",
		NodeID:   id,
		NodeUUID: uuid,
		IP:       hubnet.GetClientIP(r),
		Status:   "rejected",
		Message:  "Node rejected by administrator",
	})
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleResetJoinToken(w http.ResponseWriter, r *http.Request) {
	newToken := edgeagent.GeneratePrefixedToken("wmtk_join_", 20)
	_ = s.store.SetSetting("node_join_token", newToken)
	writeJSON(w, http.StatusOK, map[string]any{
		"success":         true,
		"node_join_token": newToken,
	})
}

func (s *Server) authorizeEdgeRequest(r *http.Request, nodeUUID string) (bool, string) {
	joinToken := s.store.GetSettingDefault("node_join_token", "")
	providedJoin := r.Header.Get("X-Join-Token")
	if providedJoin == "" {
		providedJoin = r.URL.Query().Get("join_token")
	}
	if providedJoin == "" {
		providedJoin = r.URL.Query().Get("token")
	}
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		bearer := strings.TrimSpace(auth[7:])
		if strings.HasPrefix(bearer, edgeagent.TicketPrefix) {
			if claims, err := s.tickets.VerifyForNode(bearer, nodeUUID); err == nil {
				return true, claims.NodeUUID
			}
		}
		if providedJoin == "" {
			providedJoin = bearer
		}
	}

	if ticket := r.Header.Get("X-Session-Ticket"); ticket != "" {
		if claims, err := s.tickets.VerifyForNode(ticket, nodeUUID); err == nil {
			return true, claims.NodeUUID
		}
	}
	if ticket := r.URL.Query().Get("session_ticket"); ticket != "" {
		if claims, err := s.tickets.VerifyForNode(ticket, nodeUUID); err == nil {
			return true, claims.NodeUUID
		}
	}

	if edgeagent.VerifyJoinToken(providedJoin, joinToken) {
		return true, nodeUUID
	}
	return false, ""
}

func (s *Server) handleDetectMode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PublicIPv4 string `json:"public_ipv4"`
		PublicIPv6 string `json:"public_ipv6"`
		WSSPort    int    `json:"wss_port"`
		CDPPort    int    `json:"cdp_port"`
		NodeUUID   string `json:"node_uuid"`
	}
	if r.Method == http.MethodPost {
		_ = decodeJSON(r, &req)
	} else {
		req.PublicIPv4 = r.URL.Query().Get("public_ipv4")
		req.PublicIPv6 = r.URL.Query().Get("public_ipv6")
		req.WSSPort = queryInt(r, "wss_port", 0)
		if req.WSSPort <= 0 {
			req.WSSPort = queryInt(r, "cdp_port", 9443)
		}
		req.NodeUUID = r.URL.Query().Get("node_uuid")
	}
	if req.WSSPort <= 0 && req.CDPPort > 0 {
		req.WSSPort = req.CDPPort
	}
	if req.WSSPort <= 0 {
		req.WSSPort = 9443
	}

	if ok, _ := s.authorizeEdgeRequest(r, req.NodeUUID); !ok {
		writeError(w, http.StatusUnauthorized, "Invalid join token or session ticket")
		return
	}

	if req.PublicIPv4 == "" && req.PublicIPv6 == "" {
		clientIP := hubnet.GetClientIP(r)
		if strings.Contains(clientIP, ":") {
			req.PublicIPv6 = clientIP
		} else {
			req.PublicIPv4 = clientIP
		}
	}

	ctx, cancel := s.withTimeout(r, 6*time.Second)
	defer cancel()
	res := edgeagent.DetectNetworkMode(ctx, edgeagent.ProbeRequest{
		PublicIPv4: req.PublicIPv4,
		PublicIPv6: req.PublicIPv6,
		WSSPort:    req.WSSPort,
		Timeout:    3 * time.Second,
	})
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDetectNodeNetwork(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid node ID")
		return
	}
	node, err := s.store.GetNode(id)
	if err != nil || node == nil {
		writeError(w, http.StatusNotFound, "Node not found")
		return
	}
	host, port := edgeagent.SplitEndpoint(node.WSSEndpoint, 9443)
	if host == "" {
		host, port = edgeagent.SplitEndpoint(node.RecommendedEndpoint, 9443)
	}
	req := edgeagent.ProbeRequest{WSSPort: port, Timeout: 3 * time.Second}
	if strings.Contains(host, ":") {
		req.PublicIPv6 = host
	} else {
		req.PublicIPv4 = host
	}
	ctx, cancel := s.withTimeout(r, 6*time.Second)
	defer cancel()
	res := edgeagent.DetectNetworkMode(ctx, req)
	v4, v6 := 0, 0
	if res.IPv4Reachable {
		v4 = 1
	}
	if res.IPv6Reachable {
		v6 = 1
	}
	_ = s.store.UpdateNodeNetwork(id, res.NetworkMode, res.RecommendedEndpoint, res.RecommendedEndpoint, v4, v6)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleAutoRegister(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NodeUUID             string `json:"node_uuid"`
		NodeName             string `json:"node_name"`
		Name                 string `json:"name"`
		GroupName            string `json:"group_name"`
		Group                string `json:"group"`
		Fingerprint          string `json:"fingerprint"`
		PublicKeyFingerprint string `json:"public_key_fingerprint"`
		ClientType           string `json:"client_type"`
		NetworkMode          string `json:"network_mode"`
		RecommendedEndpoint  string `json:"recommended_endpoint"`
		WSSEndpoint          string `json:"wss_endpoint"`
		EdgeWSSSecret        string `json:"edge_wss_secret"`
		IPv4Reachable        bool   `json:"ipv4_reachable"`
		IPv6Reachable        bool   `json:"ipv6_reachable"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	if req.GroupName == "" {
		req.GroupName = req.Group
	}
	if req.Fingerprint == "" {
		req.Fingerprint = req.PublicKeyFingerprint
	}
	if ok, _ := s.authorizeEdgeRequest(r, req.NodeUUID); !ok {
		writeError(w, http.StatusUnauthorized, "Invalid join token or session ticket")
		return
	}

	name := strings.TrimSpace(req.NodeName)
	if name == "" {
		name = strings.TrimSpace(req.Name)
	}
	if name == "" {
		name = "Edge-" + strings.TrimSpace(req.NodeUUID)
	}
	if req.GroupName == "" {
		req.GroupName = "默认分组"
	}
	if req.ClientType == "" {
		req.ClientType = "docker"
	}
	v4, v6 := 0, 0
	if req.IPv4Reachable {
		v4 = 1
	}
	if req.IPv6Reachable {
		v6 = 1
	}

	existing, _ := s.store.GetNodeByUUID(req.NodeUUID)
	if existing != nil {
		prevEP := strings.TrimSpace(existing.WSSEndpoint)
		if prevEP == "" {
			prevEP = strings.TrimSpace(existing.RecommendedEndpoint)
		}
		prevSecret := existing.EdgeWSSSecret
		ep := strings.TrimSpace(req.WSSEndpoint)
		if ep == "" {
			ep = strings.TrimSpace(req.RecommendedEndpoint)
		}
		if req.NetworkMode != "" {
			_ = s.store.UpdateNodeNetwork(existing.ID, req.NetworkMode, req.RecommendedEndpoint, ep, v4, v6)
		}
		secretChanged := false
		if req.EdgeWSSSecret != "" && req.EdgeWSSSecret != existing.EdgeWSSSecret {
			existing.EdgeWSSSecret = req.EdgeWSSSecret
			_ = s.store.UpdateNode(*existing)
			secretChanged = prevSecret != req.EdgeWSSSecret
		}
		epChanged := ep != "" && ep != prevEP
		var ticket string
		if existing.ApprovalStatus == "approved" {
			ticket, _ = s.tickets.Issue(existing.NodeUUID, edgeagent.DefaultTicketTTLSeconds)
			if req.NetworkMode == "public_wss" && ep != "" && (!s.tunnel.IsConnected(existing.ID) || epChanged || secretChanged) {
				_ = s.tunnel.StartTunnel(existing.ID)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"node_id":         existing.ID,
			"approval_status": existing.ApprovalStatus,
			"session_ticket":  ticket,
		})
		return
	}

	approval := "pending"
	if s.store.GetSettingDefault("tofu_mode", "manual") == "auto" {
		approval = "approved"
	}
	connType := "reverse"
	if req.NetworkMode == "public_wss" {
		connType = "public_wss"
	}
	apiEnabled := 1
	if strings.EqualFold(req.ClientType, "android") {
		apiEnabled = 0
	}
	ep := req.WSSEndpoint
	if ep == "" {
		ep = req.RecommendedEndpoint
	}

	newID, err := s.store.CreateNode(store.Node{
		Name:                name,
		GroupName:           req.GroupName,
		Enabled:             1,
		ApprovalStatus:      approval,
		ConnType:            connType,
		NodeUUID:            req.NodeUUID,
		Fingerprint:         req.Fingerprint,
		AutoTunnel:          1,
		Status:              "offline",
		NetworkMode:         req.NetworkMode,
		RecommendedEndpoint: req.RecommendedEndpoint,
		WSSEndpoint:         ep,
		EdgeWSSSecret:       req.EdgeWSSSecret,
		IPv4Reachable:       v4,
		IPv6Reachable:       v6,
		ClientType:          req.ClientType,
		APIEnabled:          apiEnabled,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.audit.Log(chromiumsync.AuditEntry{
		Event:    "node_auto_registered",
		NodeID:   newID,
		NodeUUID: req.NodeUUID,
		IP:       hubnet.GetClientIP(r),
		Status:   approval,
		Message:  fmt.Sprintf("Node %s (%s) registered via %s", name, req.ClientType, connType),
	})

	var ticket string
	if approval == "approved" {
		ticket, _ = s.tickets.Issue(req.NodeUUID, edgeagent.DefaultTicketTTLSeconds)
		if connType == "public_wss" && ep != "" {
			_ = s.tunnel.StartTunnel(newID)
		}
	} else if s.store.GetSettingDefault("tofu_notify_pending", "1") == "1" {
		s.notify.SendAlert("新节点等待审批 (TOFU)", fmt.Sprintf("节点 %s (UUID: %s, IP: %s) 已发起注册，请在 Hub 面板审批。", name, req.NodeUUID, hubnet.GetClientIP(r)))
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"node_id":         newID,
		"approval_status": approval,
		"session_ticket":  ticket,
	})
}

func (s *Server) handleReverseTunnelWS(w http.ResponseWriter, r *http.Request) {
	ip := hubnet.GetClientIP(r)
	if !s.cache.AcquireWSConn(ip, s.cfg.MaxWSPerIP) {
		writeError(w, http.StatusTooManyRequests, "Too many concurrent WebSocket connections from IP")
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

	nodeUUID := firstNonEmpty(r.Header.Get("X-Node-UUID"), r.URL.Query().Get("node_uuid"))
	nodeName := firstNonEmpty(decodeHeaderVal(r.Header.Get("X-Node-Name")), r.URL.Query().Get("node_name"))
	groupName := firstNonEmpty(decodeHeaderVal(r.Header.Get("X-Node-Group")), r.URL.Query().Get("group_name"))
	clientType := firstNonEmpty(r.Header.Get("X-Client-Type"), r.URL.Query().Get("client_type"))
	fingerprint := firstNonEmpty(r.Header.Get("X-Node-Fingerprint"), r.URL.Query().Get("fingerprint"))

	if ok, resolvedUUID := s.authorizeEdgeRequest(r, nodeUUID); !ok {
		writeError(w, http.StatusUnauthorized, "Edge authentication failed")
		return
	} else if nodeUUID == "" {
		nodeUUID = resolvedUUID
	}

	if nodeUUID == "" {
		writeError(w, http.StatusBadRequest, "node_uuid is required")
		return
	}

	node, _ := s.store.GetNodeByUUID(nodeUUID)
	if node == nil {
		if nodeName == "" {
			nodeName = "Edge-" + nodeUUID
		}
		if groupName == "" {
			groupName = "默认分组"
		}
		if clientType == "" {
			clientType = "docker"
		}
		approval := "pending"
		if s.store.GetSettingDefault("tofu_mode", "manual") == "auto" {
			approval = "approved"
		}
		apiEnabled := 1
		if strings.EqualFold(clientType, "android") {
			apiEnabled = 0
		}
		id, err := s.store.CreateNode(store.Node{
			Name:           nodeName,
			GroupName:      groupName,
			Enabled:        1,
			ApprovalStatus: approval,
			ConnType:       "reverse",
			NodeUUID:       nodeUUID,
			Fingerprint:    fingerprint,
			AutoTunnel:     1,
			Status:         "offline",
			NetworkMode:    "reverse",
			ClientType:     clientType,
			APIEnabled:     apiEnabled,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		node, _ = s.store.GetNode(id)
		s.audit.Log(chromiumsync.AuditEntry{
			Event:    "node_ws_registered",
			NodeID:   id,
			NodeUUID: nodeUUID,
			IP:       ip,
			Status:   approval,
			Message:  fmt.Sprintf("Node %s connected via reverse WSS", nodeName),
		})
	}

	if node.ApprovalStatus == "rejected" {
		writeError(w, http.StatusForbidden, "Node has been rejected")
		return
	}

	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	sess := s.tunnel.RegisterReverseSession(node.ID, conn, "reverse")
	welcome := map[string]any{
		"type":            "welcome",
		"status":          "ok",
		"node_id":         node.ID,
		"approval_status": node.ApprovalStatus,
		"network_mode":    "reverse",
		"network_profile": "nat4_reverse",
	}
	if node.ApprovalStatus == "approved" {
		if ticket, err := s.tickets.Issue(node.NodeUUID, edgeagent.DefaultTicketTTLSeconds); err == nil {
			welcome["session_ticket"] = ticket
		}
	} else if node.ApprovalStatus == "pending" {
		welcome["status"] = "pending_tofu"
	}
	_ = sess.WriteJSON(welcome)

	<-sess.Done()
}

func (s *Server) handleGetAuditLogs(w http.ResponseWriter, r *http.Request) {
	limit := queryInt(r, "limit", 200)
	writeJSON(w, http.StatusOK, map[string]any{
		"logs": s.audit.ReadRecent(limit),
	})
}

func (s *Server) handleClearAuditLogs(w http.ResponseWriter, r *http.Request) {
	_ = s.audit.Clear()
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleNodeCookieDetails(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid node ID")
		return
	}
	node, err := s.store.GetNode(id)
	if err != nil || node == nil {
		writeError(w, http.StatusNotFound, "Node not found")
		return
	}
	ctx, cancel := s.withTimeout(r, 25*time.Second)
	defer cancel()
	cookies, err := chromiumsync.FetchCookiesNative(ctx, node.ToDescriptor(), s.tunnel)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	domainCounts := make(map[string]int)
	for _, c := range cookies {
		d, _ := c["domain"].(string)
		domainCounts[d]++
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"node_id":       node.ID,
		"node_name":     node.Name,
		"total":         len(cookies),
		"domain_counts": domainCounts,
		"cookies":       cookies,
	})
}

func (s *Server) handleProbeNode(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid node ID")
		return
	}
	node, err := s.store.GetNode(id)
	if err != nil || node == nil {
		writeError(w, http.StatusNotFound, "Node not found")
		return
	}
	ctx, cancel := s.withTimeout(r, 20*time.Second)
	defer cancel()
	cnt, err := chromiumsync.ProbeNodeCookies(ctx, node.ToDescriptor(), s.tunnel)
	if err != nil {
		_ = s.store.UpdateNodeStatus(id, "offline", nil, false)
		writeJSON(w, http.StatusOK, map[string]any{
			"online":  false,
			"status":  "offline",
			"message": err.Error(),
		})
		return
	}
	_ = s.store.UpdateNodeStatus(id, "online", &cnt, false)
	writeJSON(w, http.StatusOK, map[string]any{
		"online":       true,
		"status":       "online",
		"cookie_count": cnt,
	})
}

func (s *Server) handleToggleTunnel(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid node ID")
		return
	}
	if s.tunnel.IsTunnelActive(id) {
		s.tunnel.StopTunnel(id)
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "tunnel_active": false})
		return
	}
	if err := s.tunnel.StartTunnel(id); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "tunnel_active": true})
}

func (s *Server) handleToggleSource(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid node ID")
		return
	}
	node, err := s.store.GetNode(id)
	if err != nil || node == nil {
		writeError(w, http.StatusNotFound, "Node not found")
		return
	}
	if node.IsSource == 1 {
		node.IsSource = 0
	} else {
		node.IsSource = 1
	}
	_ = s.store.UpdateNode(*node)
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "is_source": node.IsSource})
}

func (s *Server) handleSetSource(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid node ID")
		return
	}
	if err := s.store.SetExclusiveSource(id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleToggleEnabled(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid node ID")
		return
	}
	node, err := s.store.GetNode(id)
	if err != nil || node == nil {
		writeError(w, http.StatusNotFound, "Node not found")
		return
	}
	if node.Enabled == 1 {
		node.Enabled = 0
		s.tunnel.StopTunnel(id)
	} else {
		node.Enabled = 1
	}
	_ = s.store.UpdateNode(*node)
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "enabled": node.Enabled})
}

func (s *Server) handleToggleAPI(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid node ID")
		return
	}
	node, err := s.store.GetNode(id)
	if err != nil || node == nil {
		writeError(w, http.StatusNotFound, "Node not found")
		return
	}
	if strings.EqualFold(node.ClientType, "android") {
		writeError(w, http.StatusForbidden, "Android nodes lock api_enabled=0 and cannot be exposed to third-party APIs")
		return
	}
	if node.APIEnabled == 1 {
		node.APIEnabled = 0
	} else {
		node.APIEnabled = 1
	}
	_ = s.store.UpdateNode(*node)
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "api_enabled": node.APIEnabled})
}
