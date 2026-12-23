package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/wimotek/chromium-sync-hub/internal/store"
	"github.com/wimotek/hubcore/pkg/chromiumsync"
	"github.com/wimotek/hubcore/pkg/edgeagent"
	"github.com/wimotek/hubcore/pkg/hubnet"
)

func (s *Server) resolveAccessibleAPINode(w http.ResponseWriter, r *http.Request) (*store.Node, bool) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid node ID")
		return nil, false
	}
	node, err := s.store.GetNode(id)
	if err != nil || node == nil {
		writeError(w, http.StatusNotFound, "Node not found")
		return nil, false
	}
	if node.Enabled != 1 || node.ApprovalStatus != "approved" || node.APIEnabled == 0 || strings.EqualFold(node.ClientType, "android") {
		writeError(w, http.StatusForbidden, "Node is disabled or not permitted for third-party CDP/API access")
		return nil, false
	}
	return node, true
}

func isEdgeTunnelNode(node *store.Node) bool {
	return node.ConnType == "reverse" || node.ConnType == "edge_agent" || node.ConnType == "public_wss"
}

func (s *Server) buildGatewayWSURL(r *http.Request, nodeID int64, target string) string {
	access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
	q := url.Values{}
	if k := s.extractAPIKey(r); k != "" {
		q.Set("api_key", k)
	}
	if target != "" {
		q.Set("target", target)
	}
	base := fmt.Sprintf("%s/cdp/%d/ws", access.WSBaseURL, nodeID)
	if encoded := q.Encode(); encoded != "" {
		return base + "?" + encoded
	}
	return base
}

func (s *Server) handleCDPVersion(w http.ResponseWriter, r *http.Request) {
	node, ok := s.resolveAccessibleAPINode(w, r)
	if !ok {
		return
	}

	ctx, cancel := s.withTimeout(r, 15*time.Second)
	defer cancel()

	var versionMap map[string]any
	if isEdgeTunnelNode(node) {
		res, err := s.tunnel.SendCommand(ctx, node.ID, "cdp_version", map[string]any{}, 15*time.Second)
		if err != nil {
			writeError(w, http.StatusBadGateway, "Edge node CDP version error: "+err.Error())
			return
		}
		if d, ok := res["data"].(map[string]any); ok {
			versionMap = d
		} else if v, ok := res["version"].(map[string]any); ok {
			versionMap = v
		} else {
			versionMap = res
		}
	} else {
		host, port := chromiumsync.ResolveCDPEndpoint(node.ToDescriptor())
		ep := fmt.Sprintf("http://%s/json/version", edgeagent.FormatEndpoint(host, port))
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ep, nil)
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		defer resp.Body.Close()
		if err := json.NewDecoder(resp.Body).Decode(&versionMap); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
	}

	if versionMap == nil {
		versionMap = map[string]any{}
	}
	versionMap["webSocketDebuggerUrl"] = s.buildGatewayWSURL(r, node.ID, "")
	s.traffic.RecordBytes(node.ID, "cdp_http", 0, 256, 1, 0)
	writeJSON(w, http.StatusOK, versionMap)
}

func (s *Server) handleCDPList(w http.ResponseWriter, r *http.Request) {
	node, ok := s.resolveAccessibleAPINode(w, r)
	if !ok {
		return
	}

	ctx, cancel := s.withTimeout(r, 15*time.Second)
	defer cancel()

	var pages []map[string]any
	if isEdgeTunnelNode(node) {
		res, err := s.tunnel.SendCommand(ctx, node.ID, "cdp_list", map[string]any{}, 15*time.Second)
		if err != nil {
			writeError(w, http.StatusBadGateway, "Edge node CDP list error: "+err.Error())
			return
		}
		if list, ok := res["data"].([]any); ok {
			for _, item := range list {
				if m, ok := item.(map[string]any); ok {
					pages = append(pages, m)
				}
			}
		} else if list, ok := res["targets"].([]any); ok {
			for _, item := range list {
				if m, ok := item.(map[string]any); ok {
					pages = append(pages, m)
				}
			}
		}
	} else {
		host, port := chromiumsync.ResolveCDPEndpoint(node.ToDescriptor())
		ep := fmt.Sprintf("http://%s/json/list", edgeagent.FormatEndpoint(host, port))
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ep, nil)
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		defer resp.Body.Close()
		_ = json.NewDecoder(resp.Body).Decode(&pages)
	}

	for i := range pages {
		origWS, _ := pages[i]["webSocketDebuggerUrl"].(string)
		targetPath := extractDevToolsTargetPath(origWS)
		pages[i]["webSocketDebuggerUrl"] = s.buildGatewayWSURL(r, node.ID, targetPath)
	}

	s.traffic.RecordBytes(node.ID, "cdp_http", 0, 512, 1, 0)
	writeJSON(w, http.StatusOK, pages)
}

func extractDevToolsTargetPath(wsURL string) string {
	if wsURL == "" {
		return ""
	}
	if u, err := url.Parse(wsURL); err == nil && u.Path != "" {
		return u.Path
	}
	return ""
}

func (s *Server) handleCDPWS(w http.ResponseWriter, r *http.Request) {
	node, ok := s.resolveAccessibleAPINode(w, r)
	if !ok {
		return
	}
	if allowed, state := s.router.IsCircuitAllowed(node.ID); !allowed {
		w.Header().Set("X-CDP-Circuit-State", string(state))
		writeError(w, http.StatusServiceUnavailable, fmt.Sprintf("Node #%d circuit breaker is %s", node.ID, state))
		return
	}
	w.Header().Set("X-CDP-Node-Id", fmt.Sprintf("%d", node.ID))
	w.Header().Set("X-CDP-Circuit-State", "closed")
	s.upgradeAndRelayCDP(w, r, node)
}

func (s *Server) upgradeAndRelayCDP(w http.ResponseWriter, r *http.Request, node *store.Node) {
	ip := hubnet.GetClientIP(r)
	if !s.cache.AcquireWSConn(ip, s.cfg.MaxWSPerIP) {
		writeError(w, http.StatusTooManyRequests, "Too many concurrent WebSocket connections")
		return
	}
	defer s.cache.ReleaseWSConn(ip)

	clientConn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer clientConn.Close()
	clientConn.SetReadLimit(16 * 1024 * 1024)

	targetPath := strings.TrimSpace(r.URL.Query().Get("target"))
	start := time.Now()
	defer func() {
		dur := int64(time.Since(start).Seconds())
		if dur > 0 {
			s.traffic.RecordBytes(node.ID, "cdp_ws", 0, 0, 1, dur)
		}
	}()

	if isEdgeTunnelNode(node) {
		s.relayCDPThroughEdgeTunnel(node.ID, clientConn, targetPath)
		return
	}
	s.relayCDPDirect(node, clientConn, targetPath)
}

func (s *Server) relayCDPThroughEdgeTunnel(nodeID int64, clientConn *websocket.Conn, targetPath string) {
	sess := s.tunnel.GetSession(nodeID)
	if sess == nil {
		s.router.RecordFailure(nodeID, "edge tunnel offline")
		_ = clientConn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "edge node offline"))
		return
	}

	streamID := edgeagent.GeneratePrefixedToken("cdp_", 10)
	rxCh := sess.RegisterCDPStream(streamID)
	defer func() {
		_ = sess.WriteJSON(map[string]any{
			"type":      "cdp_ws_close",
			"action":    "cdp_ws_close",
			"stream_id": streamID,
		})
		sess.UnregisterCDPStream(streamID)
	}()

	openStart := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	_, err := sess.SendCommand(ctx, "cdp_ws_open", map[string]any{
		"stream_id":   streamID,
		"target":      targetPath,
		"target_path": targetPath,
	}, 15*time.Second)
	cancel()
	if err != nil {
		s.router.RecordFailure(nodeID, "cdp_ws_open: "+err.Error())
		_ = clientConn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseInternalServerErr, err.Error()))
		return
	}
	s.router.RecordSuccess(nodeID, time.Since(openStart).Milliseconds())

	var wg sync.WaitGroup
	wg.Add(2)

	// Edge -> External Client
	go func() {
		defer wg.Done()
		defer clientConn.Close()
		for payload := range rxCh {
			s.traffic.RecordBytes(nodeID, "cdp_ws", 0, int64(len(payload)), 0, 0)
			if err := clientConn.WriteMessage(websocket.TextMessage, []byte(payload)); err != nil {
				return
			}
		}
	}()

	// External Client -> Edge
	go func() {
		defer wg.Done()
		for {
			_, msg, err := clientConn.ReadMessage()
			if err != nil {
				return
			}
			s.traffic.RecordBytes(nodeID, "cdp_ws", int64(len(msg)), 0, 0, 0)
			if err := sess.WriteJSON(map[string]any{
				"type":      "cdp_ws_frame",
				"action":    "cdp_ws_frame",
				"stream_id": streamID,
				"data":      string(msg),
			}); err != nil {
				return
			}
		}
	}()

	wg.Wait()
}

func (s *Server) relayCDPDirect(node *store.Node, clientConn *websocket.Conn, targetPath string) {
	host, port := chromiumsync.ResolveCDPEndpoint(node.ToDescriptor())
	var wsURL string
	if targetPath != "" && strings.HasPrefix(targetPath, "/") {
		wsURL = fmt.Sprintf("ws://%s%s", edgeagent.FormatEndpoint(host, port), targetPath)
	} else {
		ep := fmt.Sprintf("http://%s/json/version", edgeagent.FormatEndpoint(host, port))
		resp, err := (&http.Client{Timeout: 8 * time.Second}).Get(ep)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		var v struct {
			WS string `json:"webSocketDebuggerUrl"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&v); err != nil || v.WS == "" {
			return
		}
		wsURL = v.WS
	}

	dialStart := time.Now()
	dialer := websocket.Dialer{HandshakeTimeout: 8 * time.Second}
	upstream, _, err := dialer.Dial(wsURL, nil)
	if err != nil {
		s.router.RecordFailure(node.ID, "direct cdp dial: "+err.Error())
		return
	}
	s.router.RecordSuccess(node.ID, time.Since(dialStart).Milliseconds())
	defer upstream.Close()
	upstream.SetReadLimit(16 * 1024 * 1024)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer upstream.Close()
		for {
			mt, msg, err := clientConn.ReadMessage()
			if err != nil {
				return
			}
			s.traffic.RecordBytes(node.ID, "cdp_ws", int64(len(msg)), 0, 0, 0)
			if err := upstream.WriteMessage(mt, msg); err != nil {
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		defer clientConn.Close()
		for {
			mt, msg, err := upstream.ReadMessage()
			if err != nil {
				if err != io.EOF {
					return
				}
				return
			}
			s.traffic.RecordBytes(node.ID, "cdp_ws", 0, int64(len(msg)), 0, 0)
			if err := clientConn.WriteMessage(mt, msg); err != nil {
				return
			}
		}
	}()
	wg.Wait()
}
