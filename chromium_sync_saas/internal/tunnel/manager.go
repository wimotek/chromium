package tunnel

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/wimotek/chromium-sync-saas/internal/store"
	"github.com/wimotek/hubcore/pkg/edgeagent"
)

// Session manages a single multi-tenant WSS channel (inbound reverse or outbound public_wss).
type Session struct {
	NodeID      int64
	OwnerID     int64
	Conn        *websocket.Conn
	Mode        string
	ConnectedAt time.Time
	LastSeen    atomic.Int64

	writeMu  sync.Mutex
	pendMu   sync.Mutex
	pending  map[string]chan map[string]any
	streamMu sync.RWMutex
	streams  map[string]chan string
	closed   atomic.Bool
	doneCh   chan struct{}
	reqSeq   atomic.Uint64
}

func NewSession(nodeID, ownerID int64, conn *websocket.Conn, mode string) *Session {
	s := &Session{
		NodeID:      nodeID,
		OwnerID:     ownerID,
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

func (s *Session) WriteJSON(v any) error {
	if s.closed.Load() {
		return errors.New("session closed")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = s.Conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	return s.Conn.WriteJSON(v)
}

func (s *Session) SendCommand(ctx context.Context, action string, payload map[string]any, timeout time.Duration) (map[string]any, error) {
	if s.closed.Load() {
		return nil, errors.New("session closed")
	}
	if timeout <= 0 {
		timeout = 25 * time.Second
	}
	reqID := fmt.Sprintf("sr-%d-%d", time.Now().UnixNano(), s.reqSeq.Add(1))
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
			return nil, errors.New("tunnel closed")
		}
		if e, ok := resp["error"].(string); ok && e != "" {
			return resp, errors.New(e)
		}
		if okFlag, hasOk := resp["ok"].(bool); hasOk && !okFlag {
			if m, _ := resp["message"].(string); m != "" {
				return resp, errors.New(m)
			}
			return resp, errors.New("edge command failed")
		}
		return resp, nil
	case <-timer.C:
		return nil, fmt.Errorf("command %s timed out", action)
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.doneCh:
		return nil, errors.New("tunnel closed")
	}
}

func (s *Session) RegisterCDPStream(streamID string) chan string {
	ch := make(chan string, 1024)
	s.streamMu.Lock()
	s.streams[streamID] = ch
	s.streamMu.Unlock()
	return ch
}

func (s *Session) UnregisterCDPStream(streamID string) {
	s.streamMu.Lock()
	if ch, ok := s.streams[streamID]; ok {
		delete(s.streams, streamID)
		close(ch)
	}
	s.streamMu.Unlock()
}

func (s *Session) Close() {
	if !s.closed.Swap(true) {
		close(s.doneCh)
		_ = s.Conn.Close()
		s.pendMu.Lock()
		for k, ch := range s.pending {
			close(ch)
			delete(s.pending, k)
		}
		s.pendMu.Unlock()
		s.streamMu.Lock()
		for k, ch := range s.streams {
			close(ch)
			delete(s.streams, k)
		}
		s.streamMu.Unlock()
	}
}

func (s *Session) Done() <-chan struct{} {
	return s.doneCh
}

// Manager coordinates all tenant pure-WSS sessions (reverse + public_wss).
type Manager struct {
	store         *store.Store
	mu            sync.RWMutex
	sessions      map[int64]*Session
	publicCancels map[int64]context.CancelFunc
	publicTargets map[int64]string
	stopCh        chan struct{}
}

func NewManager(st *store.Store) *Manager {
	m := &Manager{
		store:         st,
		sessions:      make(map[int64]*Session),
		publicCancels: make(map[int64]context.CancelFunc),
		publicTargets: make(map[int64]string),
		stopCh:        make(chan struct{}),
	}
	go m.watchdogLoop()
	return m
}

func (m *Manager) StartAutoPublicTunnels() {
	nodes, err := m.store.ListNodes(0)
	if err != nil {
		return
	}
	for _, n := range nodes {
		if n.Enabled == 1 && n.AutoTunnel == 1 && (n.ConnType == "public_wss" || n.NetworkMode == "public_wss") && (n.WSSEndpoint != "" || n.RecommendedEndpoint != "") {
			m.StartPublicDialer(n.ID)
		}
	}
}

func (m *Manager) RegisterSession(nodeID, ownerID int64, conn *websocket.Conn, mode string) *Session {
	sess := NewSession(nodeID, ownerID, conn, mode)
	m.mu.Lock()
	if prev, ok := m.sessions[nodeID]; ok {
		prev.Close()
	}
	m.sessions[nodeID] = sess
	m.mu.Unlock()
	m.store.UpdateNodeStatus(nodeID, "online", nil, false)
	go m.pingLoop(sess)
	go m.readLoop(sess)
	return sess
}

func (m *Manager) pingLoop(sess *Session) {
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
				log.Printf("[SaaS Tunnel] Node #%d ping failed: %v", sess.NodeID, err)
				sess.Close()
				return
			}
		}
	}
}

func (m *Manager) readLoop(sess *Session) {
	defer func() {
		sess.Close()
		m.mu.Lock()
		if cur, ok := m.sessions[sess.NodeID]; ok && cur == sess {
			delete(m.sessions, sess.NodeID)
			m.store.UpdateNodeStatus(sess.NodeID, "offline", nil, false)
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

		var msg map[string]any
		if json.Unmarshal(raw, &msg) != nil {
			continue
		}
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
		case "metrics_report":
			cdpRx := numInt64(msg["cdp_rx_delta"])
			cdpTx := numInt64(msg["cdp_tx_delta"])
			netRx := numInt64(msg["net_rx_delta"])
			netTx := numInt64(msg["net_tx_delta"])
			streams := int(numInt64(msg["active_cdp_streams"]))
			m.store.AddNodeTraffic(sess.NodeID, cdpRx, cdpTx, netRx, netTx, &streams)
			hour := time.Now().Format("2006-01-02 15:00")
			if cdpRx+cdpTx > 0 {
				m.store.UpsertTrafficStat(sess.OwnerID, sess.NodeID, 0, hour, sess.Mode, cdpRx, cdpTx, 0, 10)
			}
		case "cdp_ws_frame":
			sid, _ := msg["stream_id"].(string)
			payload, _ := msg["payload"].(string)
			if payload == "" {
				payload, _ = msg["data"].(string)
			}
			if sid != "" {
				overflow := false
				sess.streamMu.RLock()
				if ch, ok := sess.streams[sid]; ok {
					select {
					case ch <- payload:
					default:
						overflow = true
					}
				}
				sess.streamMu.RUnlock()
				if overflow {
					log.Printf("[SaaS Tunnel] Node #%d stream %s buffer full (1024 frames), closing stream to avoid silent corruption", sess.NodeID, sid)
					sess.UnregisterCDPStream(sid)
					go func(streamID string) {
						_ = sess.WriteJSON(map[string]any{"type": "cdp_ws_close", "action": "cdp_ws_close", "stream_id": streamID})
					}(sid)
				}
			}
		case "cdp_ws_error":
			if sid, _ := msg["stream_id"].(string); sid != "" {
				errText, _ := msg["error"].(string)
				log.Printf("[SaaS Tunnel] Node #%d stream %s edge error: %s", sess.NodeID, sid, errText)
				sess.UnregisterCDPStream(sid)
			}
		case "cdp_ws_close":
			if sid, _ := msg["stream_id"].(string); sid != "" {
				sess.UnregisterCDPStream(sid)
			}
		}
	}
}

func (m *Manager) GetSession(nodeID int64) *Session {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[nodeID]
	if !ok || s.closed.Load() {
		return nil
	}
	return s
}

func (m *Manager) IsConnected(nodeID int64) bool {
	return m.GetSession(nodeID) != nil
}

func (m *Manager) SendCommand(ctx context.Context, nodeID int64, action string, payload map[string]any, timeout time.Duration) (map[string]any, error) {
	sess := m.GetSession(nodeID)
	if sess == nil {
		return nil, fmt.Errorf("node %d offline", nodeID)
	}
	return sess.SendCommand(ctx, action, payload, timeout)
}

// EnsurePublicDialer starts a public_wss dialer only if none is running or if endpoint/secret changed.
func (m *Manager) EnsurePublicDialer(nodeID int64) {
	node, err := m.store.GetNode(nodeID)
	if err != nil || node == nil {
		return
	}
	ep := strings.TrimSpace(node.WSSEndpoint)
	if ep == "" {
		ep = strings.TrimSpace(node.RecommendedEndpoint)
	}
	if ep == "" {
		return
	}
	target := ep + "\x00" + node.EdgeWSSSecret
	m.mu.RLock()
	_, running := m.publicCancels[nodeID]
	sameTarget := m.publicTargets[nodeID] == target
	m.mu.RUnlock()
	if running && sameTarget {
		return
	}
	m.StartPublicDialer(nodeID)
}

func (m *Manager) StartPublicDialer(nodeID int64) {
	node, err := m.store.GetNode(nodeID)
	if err != nil || node == nil {
		return
	}
	ep := strings.TrimSpace(node.WSSEndpoint)
	if ep == "" {
		ep = strings.TrimSpace(node.RecommendedEndpoint)
	}
	if ep == "" {
		return
	}
	target := ep + "\x00" + node.EdgeWSSSecret
	m.StopPublicDialer(nodeID)
	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	m.publicCancels[nodeID] = cancel
	m.publicTargets[nodeID] = target
	m.mu.Unlock()

	go func() {
		host, port := edgeagent.SplitEndpoint(ep, 9443)
		wsURL := fmt.Sprintf("wss://%s/ws", edgeagent.FormatEndpoint(host, port))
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
			if node.EdgeWSSSecret != "" {
				headers.Set("X-Edge-Auth", node.EdgeWSSSecret)
				headers.Set("Authorization", "Bearer "+node.EdgeWSSSecret)
			}
			dialer := websocket.Dialer{
				HandshakeTimeout: 8 * time.Second,
				TLSClientConfig:  &tls.Config{InsecureSkipVerify: true},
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
			log.Printf("[SaaS Tunnel] Outbound public_wss connected node #%d (%s)", node.ID, wsURL)
			sess := m.RegisterSession(node.ID, node.OwnerID, conn, "public_wss")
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
	}()
}

func (m *Manager) StopPublicDialer(nodeID int64) {
	m.mu.Lock()
	if c, ok := m.publicCancels[nodeID]; ok {
		c()
		delete(m.publicCancels, nodeID)
	}
	delete(m.publicTargets, nodeID)
	m.mu.Unlock()
}

func (m *Manager) StopTunnel(nodeID int64) {
	m.StopPublicDialer(nodeID)
	m.mu.Lock()
	if s, ok := m.sessions[nodeID]; ok {
		s.Close()
		delete(m.sessions, nodeID)
	}
	m.mu.Unlock()
	m.store.UpdateNodeStatus(nodeID, "offline", nil, false)
}

func (m *Manager) watchdogLoop() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			now := time.Now().Unix()
			m.mu.RLock()
			list := make([]*Session, 0, len(m.sessions))
			for _, s := range m.sessions {
				list = append(list, s)
			}
			m.mu.RUnlock()
			for _, s := range list {
				if now-s.LastSeen.Load() > 90 {
					s.Close()
				} else {
					m.store.AddNodeOnlineSeconds(s.NodeID, 30)
				}
			}
		}
	}
}

func (m *Manager) Stop() {
	select {
	case <-m.stopCh:
	default:
		close(m.stopCh)
	}
	m.mu.Lock()
	for id, c := range m.publicCancels {
		c()
		delete(m.publicCancels, id)
	}
	for id := range m.publicTargets {
		delete(m.publicTargets, id)
	}
	for id, s := range m.sessions {
		s.Close()
		delete(m.sessions, id)
	}
	m.mu.Unlock()
}

func numInt64(v any) int64 {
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
