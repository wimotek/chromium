package tunnel

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/wimotek/chromium-sync-hub/internal/config"
	"github.com/wimotek/chromium-sync-hub/internal/notify"
	"github.com/wimotek/chromium-sync-hub/internal/store"
	"github.com/wimotek/chromium-sync-hub/internal/traffic"
	"github.com/wimotek/hubcore/pkg/chromiumsync"
	"github.com/wimotek/hubcore/pkg/edgeagent"
	"github.com/wimotek/hubcore/pkg/sshtunnel"
)

// ReverseTunnelSession manages a single bidirectional WSS JSON RPC + multiplexed CDP WebSocket channel.
type ReverseTunnelSession struct {
	NodeID      int64
	Conn        *websocket.Conn
	Mode        string // "reverse" or "public_wss"
	ConnectedAt time.Time
	LastSeen    atomic.Int64

	writeMu sync.Mutex
	pendMu  sync.Mutex
	pending map[string]chan map[string]any

	streamMu sync.RWMutex
	streams  map[string]chan string

	closed atomic.Bool
	doneCh chan struct{}
	reqSeq atomic.Uint64
}

// NewSession wraps an active WebSocket connection for a node.
func NewSession(nodeID int64, conn *websocket.Conn, mode string) *ReverseTunnelSession {
	s := &ReverseTunnelSession{
		NodeID:      nodeID,
		Conn:        conn,
		Mode:        mode,
		ConnectedAt: time.Now(),
		pending:     make(map[string]chan map[string]any),
		streams:     make(map[string]chan string),
		doneCh:      make(chan struct{}),
	}
	s.LastSeen.Store(time.Now().Unix())
	return s
}

// WriteJSON serializes and writes a JSON message with write-lock protection.
func (s *ReverseTunnelSession) WriteJSON(msg any) error {
	if s.closed.Load() {
		return errors.New("tunnel session closed")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = s.Conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	return s.Conn.WriteJSON(msg)
}

// SendCommand dispatches an RPC request with a unique req_id and waits for the matching reply.
func (s *ReverseTunnelSession) SendCommand(ctx context.Context, action string, payload map[string]any, timeout time.Duration) (map[string]any, error) {
	if s.closed.Load() {
		return nil, errors.New("tunnel session closed")
	}
	if timeout <= 0 {
		timeout = 25 * time.Second
	}

	reqID := fmt.Sprintf("r-%d-%d", time.Now().UnixNano(), s.reqSeq.Add(1))
	ch := make(chan map[string]any, 1)

	s.pendMu.Lock()
	s.pending[reqID] = ch
	s.pendMu.Unlock()

	defer func() {
		s.pendMu.Lock()
		delete(s.pending, reqID)
		s.pendMu.Unlock()
	}()

	msg := make(map[string]any, len(payload)+3)
	for k, v := range payload {
		msg[k] = v
	}
	msg["action"] = action
	msg["type"] = action
	msg["req_id"] = reqID

	if err := s.WriteJSON(msg); err != nil {
		return nil, err
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case resp, ok := <-ch:
		if !ok {
			return nil, errors.New("tunnel session disconnected while awaiting response")
		}
		if errStr, hasErr := resp["error"].(string); hasErr && errStr != "" {
			return resp, errors.New(errStr)
		}
		if okFlag, hasOk := resp["ok"].(bool); hasOk && !okFlag {
			if errMsg, _ := resp["message"].(string); errMsg != "" {
				return resp, errors.New(errMsg)
			}
			return resp, errors.New("edge command returned ok=false")
		}
		return resp, nil
	case <-timer.C:
		return nil, fmt.Errorf("edge command %q timed out after %s", action, timeout)
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.doneCh:
		return nil, errors.New("tunnel closed")
	}
}

// RegisterCDPStream attaches a receive channel for multiplexed `cdp_ws_frame` traffic.
func (s *ReverseTunnelSession) RegisterCDPStream(streamID string) chan string {
	ch := make(chan string, 1024)
	s.streamMu.Lock()
	s.streams[streamID] = ch
	s.streamMu.Unlock()
	return ch
}

// UnregisterCDPStream detaches and closes a multiplexed CDP stream channel.
func (s *ReverseTunnelSession) UnregisterCDPStream(streamID string) {
	s.streamMu.Lock()
	if ch, ok := s.streams[streamID]; ok {
		delete(s.streams, streamID)
		close(ch)
	}
	s.streamMu.Unlock()
}

// Close closes the underlying WebSocket and wakes up all pending RPCs and CDP streams.
func (s *ReverseTunnelSession) Close() {
	if !s.closed.Swap(true) {
		close(s.doneCh)
		_ = s.Conn.Close()

		s.pendMu.Lock()
		for id, ch := range s.pending {
			close(ch)
			delete(s.pending, id)
		}
		s.pendMu.Unlock()

		s.streamMu.Lock()
		for id, ch := range s.streams {
			close(ch)
			delete(s.streams, id)
		}
		s.streamMu.Unlock()
	}
}

// Done returns a channel closed when the session exits.
func (s *ReverseTunnelSession) Done() <-chan struct{} {
	return s.doneCh
}

// Manager coordinates reverse WSS sessions, outbound public_wss clients, native SSH tunnels, and watchdog checks.
type Manager struct {
	cfg      *config.Config
	store    *store.Store
	traffic  *traffic.Service
	notify   *notify.Service
	audit    *chromiumsync.AuditLogger

	mu            sync.RWMutex
	wssSessions   map[int64]*ReverseTunnelSession
	sshSessions   map[int64]*sshtunnel.SshTunnelSession
	publicCancels map[int64]context.CancelFunc
	stopCh        chan struct{}
}

// NewManager initializes the unified tunnel manager.
func NewManager(cfg *config.Config, st *store.Store, tr *traffic.Service, nf *notify.Service, audit *chromiumsync.AuditLogger) *Manager {
	m := &Manager{
		cfg:           cfg,
		store:         st,
		traffic:       tr,
		notify:        nf,
		audit:         audit,
		wssSessions:   make(map[int64]*ReverseTunnelSession),
		sshSessions:   make(map[int64]*sshtunnel.SshTunnelSession),
		publicCancels: make(map[int64]context.CancelFunc),
		stopCh:        make(chan struct{}),
	}
	return m
}

// StartAllAutoTunnels launches auto-enabled SSH and public_wss tunnels on startup plus the 30s watchdog.
func (m *Manager) StartAllAutoTunnels() {
	nodes, err := m.store.ListNodes()
	if err == nil {
		for _, n := range nodes {
			if n.Enabled == 1 && n.ApprovalStatus == "approved" && n.AutoTunnel == 1 {
				if n.ConnType == "ssh" || n.ConnType == "public_wss" || (n.NetworkMode == "public_wss" && n.RecommendedEndpoint != "") {
					_ = m.StartTunnel(n.ID)
				}
			}
		}
	}
	go m.watchdogLoop()
}

// RegisterReverseSession attaches an inbound Edge Node WebSocket and runs its read loop synchronously.
func (m *Manager) RegisterReverseSession(nodeID int64, conn *websocket.Conn, mode string) *ReverseTunnelSession {
	sess := NewSession(nodeID, conn, mode)
	m.mu.Lock()
	if prev, ok := m.wssSessions[nodeID]; ok {
		prev.Close()
	}
	m.wssSessions[nodeID] = sess
	m.mu.Unlock()

	_ = m.store.UpdateNodeStatus(nodeID, "online", nil, false)
	go m.pingLoop(sess)
	go m.readLoop(sess)
	return sess
}

func (m *Manager) pingLoop(sess *ReverseTunnelSession) {
	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-sess.Done():
			return
		case <-m.stopCh:
			return
		case <-ticker.C:
			if sess.closed.Load() {
				return
			}
			err := sess.Conn.WriteControl(websocket.PingMessage, []byte("hb"), time.Now().Add(10*time.Second))
			if err != nil {
				log.Printf("[Tunnel] Node #%d ping failed: %v", sess.NodeID, err)
				sess.Close()
				return
			}
		}
	}
}

func (m *Manager) readLoop(sess *ReverseTunnelSession) {
	defer func() {
		sess.Close()
		m.mu.Lock()
		if cur, ok := m.wssSessions[sess.NodeID]; ok && cur == sess {
			delete(m.wssSessions, sess.NodeID)
			_ = m.store.UpdateNodeStatus(sess.NodeID, "offline", nil, false)
		}
		m.mu.Unlock()
	}()

	const readWait = 75 * time.Second
	sess.Conn.SetReadLimit(16 * 1024 * 1024)
	_ = sess.Conn.SetReadDeadline(time.Now().Add(readWait))
	sess.Conn.SetPongHandler(func(string) error {
		sess.LastSeen.Store(time.Now().Unix())
		return sess.Conn.SetReadDeadline(time.Now().Add(readWait))
	})
	sess.Conn.SetPingHandler(func(appData string) error {
		sess.LastSeen.Store(time.Now().Unix())
		_ = sess.Conn.SetReadDeadline(time.Now().Add(readWait))
		return sess.Conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(10*time.Second))
	})
	for {
		_, raw, err := sess.Conn.ReadMessage()
		if err != nil {
			return
		}
		sess.LastSeen.Store(time.Now().Unix())
		_ = sess.Conn.SetReadDeadline(time.Now().Add(readWait))
		m.traffic.RecordBytes(sess.NodeID, "tunnel_rpc", int64(len(raw)), 0, 0, 0)

		var msg map[string]any
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}

		// 1. Handle RPC response by req_id
		if reqID, ok := msg["req_id"].(string); ok && reqID != "" {
			sess.pendMu.Lock()
			ch, found := sess.pending[reqID]
			sess.pendMu.Unlock()
			if found {
				select {
				case ch <- msg:
				default:
				}
				continue
			}
		}

		msgType, _ := msg["type"].(string)
		if msgType == "" {
			msgType, _ = msg["action"].(string)
		}

		switch msgType {
		case "ping", "heartbeat":
			_ = sess.WriteJSON(map[string]any{"type": "pong", "ts": time.Now().Unix()})
		case "pong":
			// keepalive ack
		case "metrics_report":
			cdpRx := toInt64(msg["cdp_rx_delta"])
			cdpTx := toInt64(msg["cdp_tx_delta"])
			netRx := toInt64(msg["net_rx_delta"])
			netTx := toInt64(msg["net_tx_delta"])
			streams := int(toInt64(msg["active_cdp_streams"]))
			m.traffic.RecordEdgeReport(sess.NodeID, cdpRx, cdpTx, netRx, netTx, streams)
		case "cdp_ws_frame":
			streamID, _ := msg["stream_id"].(string)
			payload, _ := msg["payload"].(string)
			if payload == "" {
				payload, _ = msg["data"].(string)
			}
			if streamID != "" {
				m.traffic.RecordBytes(sess.NodeID, "cdp_ws", int64(len(payload)), 0, 0, 0)
				overflow := false
				sess.streamMu.RLock()
				ch, exists := sess.streams[streamID]
				if exists {
					select {
					case ch <- payload:
					default:
						overflow = true
					}
				}
				sess.streamMu.RUnlock()
				if overflow {
					log.Printf("[Tunnel] Node #%d stream %s buffer full (1024 frames), closing stream to avoid silent corruption", sess.NodeID, streamID)
					sess.UnregisterCDPStream(streamID)
					go func(sid string) {
						_ = sess.WriteJSON(map[string]any{"type": "cdp_ws_close", "action": "cdp_ws_close", "stream_id": sid})
					}(streamID)
				}
			}
		case "cdp_ws_error":
			if streamID, _ := msg["stream_id"].(string); streamID != "" {
				errText, _ := msg["error"].(string)
				log.Printf("[Tunnel] Node #%d stream %s edge error: %s", sess.NodeID, streamID, errText)
				sess.UnregisterCDPStream(streamID)
			}
		case "cdp_ws_close":
			if streamID, _ := msg["stream_id"].(string); streamID != "" {
				sess.UnregisterCDPStream(streamID)
			}
		}
	}
}

// NotifyApproved pushes an `approved` event with a fresh session_ticket over an active waiting tunnel.
func (m *Manager) NotifyApproved(nodeID int64, ticket string) {
	sess := m.GetSession(nodeID)
	if sess == nil {
		return
	}
	_ = sess.WriteJSON(map[string]any{
		"type":           "approved",
		"status":         "approved",
		"session_ticket": ticket,
		"node_id":        nodeID,
	})
}

// GetSession returns the active WSS session for nodeID (reverse or public_wss), if connected.
func (m *Manager) GetSession(nodeID int64) *ReverseTunnelSession {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sess, ok := m.wssSessions[nodeID]
	if !ok || sess.closed.Load() {
		return nil
	}
	return sess
}

// IsConnected implements chromiumsync.TunnelCommander.
func (m *Manager) IsConnected(nodeID int64) bool {
	return m.GetSession(nodeID) != nil
}

// IsTunnelActive reports whether a node has an active WSS or SSH tunnel.
func (m *Manager) IsTunnelActive(nodeID int64) bool {
	if m.IsConnected(nodeID) {
		return true
	}
	m.mu.RLock()
	sshSess, ok := m.sshSessions[nodeID]
	m.mu.RUnlock()
	return ok && sshSess.IsActive()
}

// SendCommand implements chromiumsync.TunnelCommander.
func (m *Manager) SendCommand(ctx context.Context, nodeID int64, action string, payload map[string]any, timeout time.Duration) (map[string]any, error) {
	sess := m.GetSession(nodeID)
	if sess == nil {
		return nil, fmt.Errorf("node %d has no active edge tunnel", nodeID)
	}
	res, err := sess.SendCommand(ctx, action, payload, timeout)
	if err == nil {
		m.traffic.RecordBytes(nodeID, "tunnel_rpc", 0, 256, 1, 0)
	}
	return res, err
}

// StartTunnel starts an SSH tunnel or outbound public_wss dialer for a node.
func (m *Manager) StartTunnel(nodeID int64) error {
	node, err := m.store.GetNode(nodeID)
	if err != nil || node == nil {
		return fmt.Errorf("node %d not found", nodeID)
	}

	if node.ConnType == "ssh" {
		m.StopTunnel(nodeID)
		keyPath := ""
		if strings.TrimSpace(node.SSHKeyFilename) != "" {
			clean := filepath.Base(node.SSHKeyFilename)
			keyPath = filepath.Join(m.cfg.KeysDir, clean)
		}
		sess := sshtunnel.NewSession(sshtunnel.TunnelConfig{
			Host:           node.SSHHost,
			Port:           node.SSHPort,
			Username:       node.SSHUser,
			Password:       node.SSHPassword,
			PrivateKeyPath: keyPath,
			LocalBindPort:  node.LocalBindPort,
			RemoteCDPPort:  node.RemoteCDPPort,
		})
		if err := sess.Start(); err != nil {
			return err
		}
		m.mu.Lock()
		m.sshSessions[nodeID] = sess
		m.mu.Unlock()
		_ = m.store.UpdateNodeStatus(nodeID, "online", nil, false)
		return nil
	}

	// Outbound public_wss dialer (Hub dials Edge Node's TLS WSS port)
	endpoint := strings.TrimSpace(node.WSSEndpoint)
	if endpoint == "" {
		endpoint = strings.TrimSpace(node.RecommendedEndpoint)
	}
	if (node.ConnType == "public_wss" || node.NetworkMode == "public_wss") && endpoint != "" {
		m.StopPublicDialer(nodeID)
		ctx, cancel := context.WithCancel(context.Background())
		m.mu.Lock()
		m.publicCancels[nodeID] = cancel
		m.mu.Unlock()
		go m.publicWSSDialLoop(ctx, node.ID, endpoint, node.EdgeWSSSecret)
		return nil
	}

	return nil
}

func (m *Manager) publicWSSDialLoop(ctx context.Context, nodeID int64, endpoint, edgeSecret string) {
	host, port := edgeagent.SplitEndpoint(endpoint, 9443)
	wsURL := fmt.Sprintf("wss://%s/ws", edgeagent.FormatEndpoint(host, port))
	joinToken := m.store.GetSettingDefault("node_join_token", "")

	backoff := 2 * time.Second
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.stopCh:
			return
		default:
		}

		headers := http.Header{}
		if strings.TrimSpace(edgeSecret) != "" {
			headers.Set("X-Edge-Auth", edgeSecret)
			headers.Set("Authorization", "Bearer "+edgeSecret)
		} else if joinToken != "" {
			headers.Set("X-Join-Token", joinToken)
			headers.Set("Authorization", "Bearer "+joinToken)
		}

		dialer := websocket.Dialer{
			HandshakeTimeout: 8 * time.Second,
			TLSClientConfig:  &tls.Config{InsecureSkipVerify: true}, // Edge nodes may use self-signed rcgen certs
		}
		conn, _, err := dialer.DialContext(ctx, wsURL, headers)
		if err != nil {
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}

		backoff = 2 * time.Second
		log.Printf("[Tunnel] Outbound public_wss connected to node #%d (%s)", nodeID, wsURL)
		sess := m.RegisterReverseSession(nodeID, conn, "public_wss")

		select {
		case <-sess.Done():
		case <-ctx.Done():
			sess.Close()
			return
		case <-m.stopCh:
			sess.Close()
			return
		}
	}
}

// StopPublicDialer stops any outbound public_wss dial loop for a node.
func (m *Manager) StopPublicDialer(nodeID int64) {
	m.mu.Lock()
	if cancel, ok := m.publicCancels[nodeID]; ok {
		cancel()
		delete(m.publicCancels, nodeID)
	}
	m.mu.Unlock()
}

// StopTunnel closes any SSH session, outbound public_wss dialer, or inbound reverse WSS session.
func (m *Manager) StopTunnel(nodeID int64) {
	m.StopPublicDialer(nodeID)
	m.mu.Lock()
	if sshSess, ok := m.sshSessions[nodeID]; ok {
		sshSess.Stop()
		delete(m.sshSessions, nodeID)
	}
	if wssSess, ok := m.wssSessions[nodeID]; ok {
		wssSess.Close()
		delete(m.wssSessions, nodeID)
	}
	m.mu.Unlock()
	_ = m.store.UpdateNodeStatus(nodeID, "offline", nil, false)
}

func (m *Manager) watchdogLoop() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			m.runWatchdogTick()
		}
	}
}

func (m *Manager) runWatchdogTick() {
	now := time.Now().Unix()

	// 1. Prune dead WSS sessions (> 90s without ping/frame)
	m.mu.RLock()
	sessions := make([]*ReverseTunnelSession, 0, len(m.wssSessions))
	for _, s := range m.wssSessions {
		sessions = append(sessions, s)
	}
	m.mu.RUnlock()

	for _, s := range sessions {
		if now-s.LastSeen.Load() > 90 {
			log.Printf("[Watchdog] Node #%d WSS idle >90s, closing stale session", s.NodeID)
			s.Close()
		}
	}

	// 2. Auto-reject expired TOFU pending nodes
	rejectMins, _ := strconv.Atoi(m.store.GetSettingDefault("tofu_auto_reject_mins", "60"))
	if rejectMins > 0 {
		nodes, err := m.store.ListNodes()
		if err == nil {
			cutoff := time.Now().Add(-time.Duration(rejectMins) * time.Minute)
			for _, n := range nodes {
				if n.ApprovalStatus != "pending" || n.CreatedAt == "" {
					continue
				}
				if t, err := time.ParseInLocation("2006-01-02 15:04:05", n.CreatedAt, time.Local); err == nil && t.Before(cutoff) {
					_ = m.store.UpdateNodeApproval(n.ID, "rejected")
					m.StopTunnel(n.ID)
					m.audit.Log(chromiumsync.AuditEntry{
						Event:    "tofu_auto_rejected",
						NodeID:   n.ID,
						NodeUUID: n.NodeUUID,
						Status:   "rejected",
						Message:  fmt.Sprintf("Pending node auto-rejected after %d minutes", rejectMins),
					})
				}
			}
		}
	}
}

// Stop closes all active tunnels and halts the watchdog.
func (m *Manager) Stop() {
	select {
	case <-m.stopCh:
	default:
		close(m.stopCh)
	}
	m.mu.Lock()
	for id, cancel := range m.publicCancels {
		cancel()
		delete(m.publicCancels, id)
	}
	for id, s := range m.sshSessions {
		s.Stop()
		delete(m.sshSessions, id)
	}
	for id, w := range m.wssSessions {
		w.Close()
		delete(m.wssSessions, id)
	}
	m.mu.Unlock()
}

func toInt64(v any) int64 {
	switch t := v.(type) {
	case float64:
		return int64(t)
	case int64:
		return t
	case int:
		return int64(t)
	case json.Number:
		n, _ := t.Int64()
		return n
	default:
		return 0
	}
}
