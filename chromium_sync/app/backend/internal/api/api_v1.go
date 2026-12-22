package api

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/wimotek/hubcore/pkg/chromiumsync"
	"github.com/wimotek/hubcore/pkg/hubnet"
)

func (s *Server) handleGetRemoteAccess(w http.ResponseWriter, r *http.Request) {
	access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
	writeJSON(w, http.StatusOK, map[string]any{
		"remote_api_enabled": s.store.GetSettingDefault("remote_api_enabled", "1") == "1",
		"api_key":            s.store.GetSettingDefault("api_key", ""),
		"hub_url":            access.BaseURL,
		"ws_url":             access.WSBaseURL,
		"mcp_endpoint":       access.BaseURL + "/mcp",
	})
}

func (s *Server) handleUpdateRemoteAccess(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled *bool  `json:"remote_api_enabled"`
		APIKey  string `json:"api_key"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	if req.Enabled != nil {
		v := "0"
		if *req.Enabled {
			v = "1"
		}
		_ = s.store.SetSetting("remote_api_enabled", v)
	}
	if strings.TrimSpace(req.APIKey) != "" {
		_ = s.store.SetSetting("api_key", strings.TrimSpace(req.APIKey))
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleV1ListNodes(w http.ResponseWriter, r *http.Request) {
	nodes, err := s.store.ListNodes()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
	apiKey := s.extractAPIKey(r)

	out := make([]map[string]any, 0, len(nodes))
	for _, n := range nodes {
		if n.Enabled != 1 || n.ApprovalStatus != "approved" || n.APIEnabled == 0 || strings.EqualFold(n.ClientType, "android") {
			continue
		}
		online := s.tunnel.IsTunnelActive(n.ID) || n.Status == "online"
		cdpHTTP := fmt.Sprintf("%s/cdp/%d", access.BaseURL, n.ID)
		cdpWS := fmt.Sprintf("%s/cdp/%d/ws", access.WSBaseURL, n.ID)
		if apiKey != "" {
			cdpHTTP += "?api_key=" + apiKey
			cdpWS += "?api_key=" + apiKey
		}
		out = append(out, map[string]any{
			"id":           n.ID,
			"name":         n.Name,
			"group_name":   n.GroupName,
			"status":       map[bool]string{true: "online", false: "offline"}[online],
			"online":       online,
			"conn_type":    n.ConnType,
			"network_mode": n.NetworkMode,
			"client_type":  n.ClientType,
			"cookie_count": n.CookieCount,
			"cdp_http_url": cdpHTTP,
			"cdp_ws_url":   cdpWS,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": out})
}

func (s *Server) handleV1GetCookies(w http.ResponseWriter, r *http.Request) {
	node, ok := s.resolveAccessibleAPINode(w, r)
	if !ok {
		return
	}
	ctx, cancel := s.withTimeout(r, 25*time.Second)
	defer cancel()
	cookies, err := chromiumsync.FetchCookiesNative(ctx, node.ToDescriptor(), s.tunnel)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	domainFilter := strings.TrimSpace(r.URL.Query().Get("domain"))
	if domainFilter != "" {
		cookies = chromiumsync.FilterCookiesByDomains(cookies, "whitelist", []string{domainFilter})
	}
	s.traffic.RecordBytes(node.ID, "api_v1", 0, int64(len(cookies)*128), 1, 0)
	writeJSON(w, http.StatusOK, map[string]any{
		"node_id":   node.ID,
		"node_name": node.Name,
		"count":     len(cookies),
		"cookies":   cookies,
	})
}

func (s *Server) handleV1InjectCookies(w http.ResponseWriter, r *http.Request) {
	node, ok := s.resolveAccessibleAPINode(w, r)
	if !ok {
		return
	}
	var req struct {
		Cookies []chromiumsync.Cookie `json:"cookies"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid cookies payload")
		return
	}
	ctx, cancel := s.withTimeout(r, 30*time.Second)
	defer cancel()
	cnt, err := chromiumsync.InjectCookiesNative(ctx, node.ToDescriptor(), req.Cookies, s.tunnel)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.traffic.RecordBytes(node.ID, "api_v1", int64(len(req.Cookies)*128), 0, 1, 0)
	writeJSON(w, http.StatusOK, map[string]any{
		"success":  true,
		"node_id":  node.ID,
		"injected": cnt,
	})
}

func (s *Server) handleV1Sync(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PolicyID      int64   `json:"policy_id"`
		SourceNodeID  int64   `json:"source_node_id"`
		TargetNodeIDs []int64 `json:"target_node_ids"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid sync payload")
		return
	}
	ctx, cancel := s.withTimeout(r, 60*time.Second)
	defer cancel()

	if req.PolicyID > 0 {
		res, err := s.syncer.ExecutePolicy(ctx, req.PolicyID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}

	if req.SourceNodeID > 0 {
		res, err := s.syncer.ExecuteSyncNodes(ctx, req.SourceNodeID, req.TargetNodeIDs)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}

	// Fallback: run first enabled policy
	policies, _ := s.store.ListSyncPolicies()
	for _, p := range policies {
		if p.Enabled == 1 {
			res, err := s.syncer.ExecutePolicy(ctx, p.ID)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, res)
			return
		}
	}
	writeError(w, http.StatusBadRequest, "No source_node_id, policy_id, or enabled sync policy found")
}
