package traffic

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wimotek/chromium-sync-hub/internal/store"
	"github.com/wimotek/hubcore/pkg/cache"
)

const trafficHashKey = "traffic:pending"

// LiveOverlay exposes real-time unflushed traffic counters for a node.
type LiveOverlay struct {
	CDPRxDelta    int64 `json:"cdp_rx_delta"`
	CDPTxDelta    int64 `json:"cdp_tx_delta"`
	NetRxDelta    int64 `json:"net_rx_delta"`
	NetTxDelta    int64 `json:"net_tx_delta"`
	ActiveStreams int   `json:"active_streams"`
}

// Service implements O(1) micro-batched traffic metering:
// Memory (atomic mutex map) -> Cache (1s) -> SQL Store (15s).
type Service struct {
	store  *store.Store
	cache  *cache.Manager
	mu     sync.Mutex
	buf    map[string]int64
	active map[int64]int
	stopCh chan struct{}
}

// NewService constructs and starts background cache/DB flushers.
func NewService(st *store.Store, cm *cache.Manager) *Service {
	svc := &Service{
		store:  st,
		cache:  cm,
		buf:    make(map[string]int64),
		active: make(map[int64]int),
		stopCh: make(chan struct{}),
	}
	go svc.runFlushLoop()
	return svc
}

func fieldKey(nodeID int64, channel, metric string) string {
	return fmt.Sprintf("%d|%s|%s", nodeID, channel, metric)
}

// RecordBytes accumulates traffic deltas in O(1) memory.
// channel is typically "cdp_ws", "tunnel_rpc", "edge_net", "api_v1", "mcp".
func (s *Service) RecordBytes(nodeID int64, channel string, rxBytes, txBytes, reqCount, durationSec int64) {
	if nodeID <= 0 {
		return
	}
	s.mu.Lock()
	if rxBytes > 0 {
		s.buf[fieldKey(nodeID, channel, "rx")] += rxBytes
	}
	if txBytes > 0 {
		s.buf[fieldKey(nodeID, channel, "tx")] += txBytes
	}
	if reqCount > 0 {
		s.buf[fieldKey(nodeID, channel, "req")] += reqCount
	}
	if durationSec > 0 {
		s.buf[fieldKey(nodeID, channel, "dur")] += durationSec
	}
	s.mu.Unlock()
}

// RecordEdgeReport ingests a 10s metrics_report frame emitted by a Rust/Android/Windows edge node.
func (s *Service) RecordEdgeReport(nodeID int64, cdpRxDelta, cdpTxDelta, netRxDelta, netTxDelta int64, activeStreams int) {
	if nodeID <= 0 {
		return
	}
	s.mu.Lock()
	if cdpRxDelta > 0 {
		s.buf[fieldKey(nodeID, "cdp_edge", "rx")] += cdpRxDelta
	}
	if cdpTxDelta > 0 {
		s.buf[fieldKey(nodeID, "cdp_edge", "tx")] += cdpTxDelta
	}
	if netRxDelta > 0 {
		s.buf[fieldKey(nodeID, "edge_net", "rx")] += netRxDelta
	}
	if netTxDelta > 0 {
		s.buf[fieldKey(nodeID, "edge_net", "tx")] += netTxDelta
	}
	s.active[nodeID] = activeStreams
	s.mu.Unlock()
}

// SetActiveStreams updates active multiplexed CDP stream count for a node.
func (s *Service) SetActiveStreams(nodeID int64, count int) {
	s.mu.Lock()
	s.active[nodeID] = count
	s.mu.Unlock()
}

func (s *Service) runFlushLoop() {
	cacheTicker := time.NewTicker(1 * time.Second)
	dbTicker := time.NewTicker(15 * time.Second)
	defer cacheTicker.Stop()
	defer dbTicker.Stop()

	for {
		select {
		case <-s.stopCh:
			s.flushMemoryToCache()
			s.flushCacheToDB()
			return
		case <-cacheTicker.C:
			s.flushMemoryToCache()
		case <-dbTicker.C:
			s.flushMemoryToCache()
			s.flushCacheToDB()
		}
	}
}

func (s *Service) flushMemoryToCache() {
	s.mu.Lock()
	if len(s.buf) == 0 {
		s.mu.Unlock()
		return
	}
	snapshot := s.buf
	s.buf = make(map[string]int64)
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.cache.HIncrByBatch(ctx, trafficHashKey, snapshot)
}

func (s *Service) flushCacheToDB() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	deltas := s.cache.HPopAllInt(ctx, trafficHashKey)
	if len(deltas) == 0 {
		return
	}

	type bucketAgg struct {
		rx, tx, req, dur int64
	}
	type nodeAgg struct {
		cdpRx, cdpTx, netRx, netTx int64
	}

	hour := time.Now().Format("2006-01-02 15:00")
	byBucket := make(map[string]*bucketAgg)
	byNode := make(map[int64]*nodeAgg)

	for k, v := range deltas {
		parts := strings.Split(k, "|")
		if len(parts) != 3 {
			continue
		}
		nodeID, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || nodeID <= 0 {
			continue
		}
		ch, metric := parts[1], parts[2]
		bk := fmt.Sprintf("%d|%s", nodeID, ch)
		ba, ok := byBucket[bk]
		if !ok {
			ba = &bucketAgg{}
			byBucket[bk] = ba
		}
		na, ok := byNode[nodeID]
		if !ok {
			na = &nodeAgg{}
			byNode[nodeID] = na
		}

		switch metric {
		case "rx":
			ba.rx += v
			if ch == "edge_net" {
				na.netRx += v
			} else {
				na.cdpRx += v
			}
		case "tx":
			ba.tx += v
			if ch == "edge_net" {
				na.netTx += v
			} else {
				na.cdpTx += v
			}
		case "req":
			ba.req += v
		case "dur":
			ba.dur += v
		}
	}

	for bk, ba := range byBucket {
		parts := strings.SplitN(bk, "|", 2)
		nodeID, _ := strconv.ParseInt(parts[0], 10, 64)
		_ = s.store.UpsertTrafficStat(nodeID, hour, parts[1], ba.rx, ba.tx, ba.req, ba.dur)
	}

	s.mu.Lock()
	activeCopy := make(map[int64]int, len(s.active))
	for id, cnt := range s.active {
		activeCopy[id] = cnt
	}
	s.mu.Unlock()

	for nodeID, na := range byNode {
		var ptr *int
		if cnt, ok := activeCopy[nodeID]; ok {
			c := cnt
			ptr = &c
		}
		_ = s.store.UpdateNodeTrafficTotals(nodeID, na.cdpRx, na.cdpTx, na.netRx, na.netTx, ptr)
	}
}

// OverlayNode adds live unflushed memory+cache deltas onto a Node struct for real-time dashboard rendering.
func (s *Service) OverlayNode(n *store.Node) {
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()
	cached := s.cache.HGetAllInt(ctx, trafficHashKey)

	prefix := fmt.Sprintf("%d|", n.ID)
	apply := func(m map[string]int64) {
		for k, v := range m {
			if !strings.HasPrefix(k, prefix) {
				continue
			}
			parts := strings.Split(k, "|")
			if len(parts) != 3 {
				continue
			}
			ch, metric := parts[1], parts[2]
			if ch == "edge_net" {
				if metric == "rx" {
					n.NetRxBytes += v
				} else if metric == "tx" {
					n.NetTxBytes += v
				}
			} else {
				if metric == "rx" {
					n.CDPRxBytes += v
				} else if metric == "tx" {
					n.CDPTxBytes += v
				}
			}
		}
	}
	apply(cached)

	s.mu.Lock()
	apply(s.buf)
	if cnt, ok := s.active[n.ID]; ok {
		n.ActiveCDPStreams = cnt
	}
	s.mu.Unlock()
}

// Summary aggregates total cluster traffic and per-node breakdown.
func (s *Service) Summary(hours int) (map[string]any, error) {
	if hours <= 0 {
		hours = 24
	}
	since := time.Now().Add(-time.Duration(hours) * time.Hour).Format("2006-01-02 15:00")
	rows, err := s.store.QueryTrafficStats(0, since)
	if err != nil {
		return nil, err
	}
	nodes, err := s.store.ListNodes()
	if err != nil {
		return nil, err
	}

	var totalCDPRx, totalCDPTx, totalNetRx, totalNetTx int64
	nodeSummaries := make([]map[string]any, 0, len(nodes))
	for i := range nodes {
		s.OverlayNode(&nodes[i])
		totalCDPRx += nodes[i].CDPRxBytes
		totalCDPTx += nodes[i].CDPTxBytes
		totalNetRx += nodes[i].NetRxBytes
		totalNetTx += nodes[i].NetTxBytes
		nodeSummaries = append(nodeSummaries, map[string]any{
			"id":                 nodes[i].ID,
			"name":               nodes[i].Name,
			"cdp_rx_bytes":       nodes[i].CDPRxBytes,
			"cdp_tx_bytes":       nodes[i].CDPTxBytes,
			"net_rx_bytes":       nodes[i].NetRxBytes,
			"net_tx_bytes":       nodes[i].NetTxBytes,
			"active_cdp_streams": nodes[i].ActiveCDPStreams,
		})
	}

	return map[string]any{
		"hours":          hours,
		"total_cdp_rx":   totalCDPRx,
		"total_cdp_tx":   totalCDPTx,
		"total_net_rx":   totalNetRx,
		"total_net_tx":   totalNetTx,
		"nodes":          nodeSummaries,
		"hourly_buckets": rows,
	}, nil
}

// NodeDetail returns traffic history for a single node.
func (s *Service) NodeDetail(nodeID int64, hours int) (map[string]any, error) {
	if hours <= 0 {
		hours = 24
	}
	node, err := s.store.GetNode(nodeID)
	if err != nil || node == nil {
		return nil, fmt.Errorf("node %d not found", nodeID)
	}
	s.OverlayNode(node)
	since := time.Now().Add(-time.Duration(hours) * time.Hour).Format("2006-01-02 15:00")
	rows, err := s.store.QueryTrafficStats(nodeID, since)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"node_id":            node.ID,
		"node_name":          node.Name,
		"cdp_rx_bytes":       node.CDPRxBytes,
		"cdp_tx_bytes":       node.CDPTxBytes,
		"net_rx_bytes":       node.NetRxBytes,
		"net_tx_bytes":       node.NetTxBytes,
		"active_cdp_streams": node.ActiveCDPStreams,
		"hourly_buckets":     rows,
	}, nil
}

// ResetNode clears traffic counters in memory and DB for nodeID.
func (s *Service) ResetNode(nodeID int64) error {
	prefix := fmt.Sprintf("%d|", nodeID)
	s.mu.Lock()
	for k := range s.buf {
		if strings.HasPrefix(k, prefix) {
			delete(s.buf, k)
		}
	}
	delete(s.active, nodeID)
	s.mu.Unlock()
	return s.store.ResetNodeTraffic(nodeID)
}

// Stop flushes remaining counters and stops background goroutines.
func (s *Service) Stop() {
	select {
	case <-s.stopCh:
	default:
		close(s.stopCh)
	}
}
