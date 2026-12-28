package tunnel

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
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
	ConnectedAt   time.Time
	LastSeen      atomic.Int64
	lastPingNs    atomic.Int64
	latencyMs     atomic.Int64
	lastMetricsNs  atomic.Int64
	lastLatWriteNs atomic.Int64
	speedKbps      atomic.Int64
	intervalBytes  atomic.Int64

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

	sentAt := time.Now()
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
		if rtt := time.Since(sentAt).Milliseconds(); rtt >= 0 {
			if rtt == 0 {
				rtt = 1
			}
			s.RecordLatency(rtt)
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

func (s *Session) RecordLatency(rttMs int64) int {
	if rttMs <= 0 {
		return int(s.latencyMs.Load())
	}
	prev := s.latencyMs.Load()
	next := rttMs
	if prev > 0 {
		next = (prev*6 + rttMs*4 + 5) / 10
		if next <= 0 {
			next = 1
		}
	}
	s.latencyMs.Store(next)
	return int(next)
}

func (s *Session) RecordSpeedKbps(instantKbps int64) int {
	if instantKbps < 0 {
		instantKbps = 0
	}
	prev := s.speedKbps.Load()
	next := instantKbps
	if prev > 0 && instantKbps > 0 {
		next = (prev*5 + instantKbps*5 + 5) / 10
	}
	s.speedKbps.Store(next)
	return int(next)
}

func (s *Session) LatencyMs() int {
	return int(s.latencyMs.Load())
}

func (s *Session) SpeedKbps() int {
	return int(s.speedKbps.Load())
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
	var prev *Session
	m.mu.Lock()
	if cur, ok := m.sessions[nodeID]; ok {
		prev = cur
	}
	m.sessions[nodeID] = sess
	m.mu.Unlock()
	if prev != nil {
		log.Printf("[SaaS Tunnel] Node #%d (%s) replacing previous %s session (alive=%s)", nodeID, mode, prev.Mode, time.Since(prev.ConnectedAt).Round(time.Second))
		prev.Close()
	} else {
		log.Printf("[SaaS Tunnel] Node #%d (%s) connected", nodeID, mode)
	}
	m.store.UpdateNodeStatus(nodeID, "online", nil, false)
	go m.pingLoop(sess)
	go m.readLoop(sess)
	return sess
}

func (m *Manager) pingLoop(sess *Session) {
	sendPing := func() bool {
		if sess.closed.Load() {
			return false
		}
		nowNs := time.Now().UnixNano()
		sess.lastPingNs.Store(nowNs)
		payload := []byte("hb:" + strconv.FormatInt(nowNs, 10))
		err := sess.Conn.WriteControl(websocket.PingMessage, payload, time.Now().Add(10*time.Second))
		if err != nil {
			log.Printf("[SaaS Tunnel] Node #%d ping failed: %v", sess.NodeID, err)
			sess.Close()
			return false
		}
		return true
	}

	// Send an initial ping shortly after connect so latency populates right away.
	initTimer := time.NewTimer(500 * time.Millisecond)
	select {
	case <-sess.Done():
		initTimer.Stop()
		return
	case <-m.stopCh:
		initTimer.Stop()
		return
	case <-initTimer.C:
		if !sendPing() {
			return
		}
	}

	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-sess.Done():
			return
		case <-m.stopCh:
			return
		case <-ticker.C:
			if !sendPing() {
				return
			}
		}
	}
}

func (m *Manager) readLoop(sess *Session) {
	defer func() {
		sess.Close()
		markOffline := false
		m.mu.Lock()
		if cur, ok := m.sessions[sess.NodeID]; ok && cur == sess {
			delete(m.sessions, sess.NodeID)
			markOffline = true
		}
		m.mu.Unlock()
		if markOffline {
			m.store.UpdateNodeStatus(sess.NodeID, "offline", nil, false)
		}
	}()

	const readWait = 75 * time.Second
	sess.Conn.SetReadLimit(16 * 1024 * 1024)
	_ = sess.Conn.SetReadDeadline(time.Now().Add(readWait))
	sess.Conn.SetPongHandler(func(appData string) error {
		now := time.Now()
		sess.LastSeen.Store(now.Unix())
		var sentNs int64
		if strings.HasPrefix(appData, "hb:") {
			sentNs, _ = strconv.ParseInt(strings.TrimPrefix(appData, "hb:"), 10, 64)
		}
		if sentNs <= 0 {
			sentNs = sess.lastPingNs.Load()
		}
		if sentNs > 0 {
			rttMs := (now.UnixNano() - sentNs) / int64(time.Millisecond)
			if rttMs >= 0 && rttMs < 60000 {
				if rttMs == 0 {
					rttMs = 1
				}
				smoothed := sess.RecordLatency(rttMs)
				m.persistLatencyThrottled(sess, smoothed)
			}
		}
		return sess.Conn.SetReadDeadline(now.Add(readWait))
	})
	sess.Conn.SetPingHandler(func(appData string) error {
		sess.LastSeen.Store(time.Now().Unix())
		_ = sess.Conn.SetReadDeadline(time.Now().Add(readWait))
		return sess.Conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(10*time.Second))
	})
	for {
		_, raw, err := sess.Conn.ReadMessage()
		if err != nil {
			log.Printf("[SaaS Tunnel] Node #%d (%s) disconnected after %s: %v", sess.NodeID, sess.Mode, time.Since(sess.ConnectedAt).Round(time.Second), err)
			return
		}
		sess.LastSeen.Store(time.Now().Unix())
		sess.intervalBytes.Add(int64(len(raw)))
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
			pong := map[string]any{"type": "pong", "ts": time.Now().Unix()}
			if tsMs, ok := msg["client_ts_ms"]; ok && tsMs != nil {
				pong["client_ts_ms"] = tsMs
			}
			if latMs := numInt64(msg["latency_ms"]); latMs > 0 && latMs < 60000 {
				smoothed := sess.RecordLatency(latMs)
				m.persistLatencyThrottled(sess, smoothed)
			}
			_ = sess.WriteJSON(pong)
		case "metrics_report":
			if latMs := numInt64(msg["latency_ms"]); latMs > 0 && latMs < 60000 {
				smoothed := sess.RecordLatency(latMs)
				m.persistLatencyThrottled(sess, smoothed)
			}
			cdpRx := numInt64(msg["cdp_rx_delta"])
			cdpTx := numInt64(msg["cdp_tx_delta"])
			netRx := numInt64(msg["net_rx_delta"])
			netTx := numInt64(msg["net_tx_delta"])
			streamsVal := msg["active_streams"]
			if streamsVal == nil {
				streamsVal = msg["active_cdp_streams"]
			}
			streams := int(numInt64(streamsVal))

			nowNs := time.Now().UnixNano()
			prevNs := sess.lastMetricsNs.Swap(nowNs)
			elapsedSec := float64(nowNs-prevNs) / float64(time.Second)
			if prevNs <= 0 || elapsedSec < 1 {
				elapsedSec = 10
			} else if elapsedSec > 120 {
				elapsedSec = 120
			}
			wireBytes := sess.intervalBytes.Swap(0)
			sampleBytes := cdpRx + cdpTx
			if sampleBytes <= 0 {
				sampleBytes = netRx + netTx
			}
			if sampleBytes <= 0 {
				sampleBytes = wireBytes
			}
			instantKbps := int64((float64(sampleBytes) / 1024.0) / elapsedSec)
			if sampleBytes > 0 && instantKbps == 0 {
				instantKbps = 1
			}
			speedKbps := sess.RecordSpeedKbps(instantKbps)
			m.store.AddNodeTrafficWithSpeed(sess.NodeID, cdpRx, cdpTx, netRx, netTx, &streams, speedKbps)
			hour := time.Now().Format("2006-01-02 15:00")
			if cdpRx+cdpTx > 0 {
				m.store.UpsertTrafficStat(sess.OwnerID, sess.NodeID, 0, hour, sess.Mode, cdpRx, cdpTx, 0, int64(elapsedSec))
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

func (m *Manager) GetMetrics(nodeID int64) (int, int) {
	sess := m.GetSession(nodeID)
	if sess == nil {
		return 0, 0
	}
	return sess.LatencyMs(), sess.SpeedKbps()
}

func (m *Manager) persistLatencyThrottled(sess *Session, latMs int) {
	if sess == nil || latMs <= 0 {
		return
	}
	nowNs := time.Now().UnixNano()
	lastNs := sess.lastLatWriteNs.Load()
	if lastNs > 0 && nowNs-lastNs < int64(20*time.Second) {
		return
	}
	if sess.lastLatWriteNs.CompareAndSwap(lastNs, nowNs) {
		go m.store.UpdateNodeLatency(sess.NodeID, latMs)
	}
}

func (m *Manager) SendCommand(ctx context.Context, nodeID int64, action string, payload map[string]any, timeout time.Duration) (map[string]any, error) {
	sess := m.GetSession(nodeID)
	if sess == nil {
		return nil, fmt.Errorf("node %d offline", nodeID)
	}
	res, err := sess.SendCommand(ctx, action, payload, timeout)
	if err == nil {
		if lat := sess.LatencyMs(); lat > 0 {
			m.persistLatencyThrottled(sess, lat)
		}
	}
	return res, err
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
				log.Printf("[SaaS Tunnel] Outbound public_wss dial failed node #%d (%s): %v (retry in %s)", node.ID, wsURL, err, backoff)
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
	var closed *Session
	m.mu.Lock()
	if s, ok := m.sessions[nodeID]; ok {
		closed = s
		delete(m.sessions, nodeID)
	}
	m.mu.Unlock()
	if closed != nil {
		closed.Close()
	}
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
				if idle := now - s.LastSeen.Load(); idle > 90 {
					log.Printf("[SaaS Tunnel] Watchdog closing stale node #%d (%s) session (idle=%ds)", s.NodeID, s.Mode, idle)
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
	toClose := make([]*Session, 0, len(m.sessions))
	for id, s := range m.sessions {
		toClose = append(toClose, s)
		delete(m.sessions, id)
	}
	m.mu.Unlock()
	for _, s := range toClose {
		s.Close()
	}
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
