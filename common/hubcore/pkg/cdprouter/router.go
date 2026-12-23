package cdprouter

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/wimotek/hubcore/pkg/cache"
)

// Strategy defines an observable node selection algorithm for CDP/MCP routing.
type Strategy string

const (
	StrategyRandom             Strategy = "random"
	StrategyRoundRobin         Strategy = "round_robin"
	StrategyWeightedRoundRobin Strategy = "weighted_round_robin"
	StrategyLeastConnections   Strategy = "least_connections"
	StrategyHealthFirst        Strategy = "health_first"
)

// AllStrategies enumerates all supported routing strategies with metadata for API docs & UI.
var AllStrategies = []map[string]string{
	{"id": string(StrategyRandom), "label": "随机 (random)", "summary": "从健康候选节点中均匀随机挑选，最简单。"},
	{"id": string(StrategyRoundRobin), "label": "轮询 (round_robin)", "summary": "严格按序轮流分配，流量最均匀。"},
	{"id": string(StrategyWeightedRoundRobin), "label": "加权轮询 (weighted_round_robin)", "summary": "平滑加权轮询 (SWRR)，按机器性能权重分配。"},
	{"id": string(StrategyLeastConnections), "label": "最少连接数 (least_connections)", "summary": "优先路由至当前活跃 CDP 会话最少的节点，最实用。"},
	{"id": string(StrategyHealthFirst), "label": "健康度优先 (health_first)", "summary": "综合成功率、EWMA 延迟、连接负载与权重打分 (0-100) 后择优。"},
}

// CircuitState represents the 3-state circuit breaker status of a node.
type CircuitState string

const (
	CircuitClosed   CircuitState = "closed"
	CircuitOpen     CircuitState = "open"
	CircuitHalfOpen CircuitState = "half_open"
)

// ErrNoHealthyNode is returned when all candidate nodes are offline, tripped, or failed probing.
var ErrNoHealthyNode = errors.New("no healthy CDP node available")

// ErrStickyNodeUnavailable is returned when a session's pinned node is down and failover is disabled.
var ErrStickyNodeUnavailable = errors.New("sticky session node is unavailable or circuit-open")

// Config controls routing strategy, circuit breaker thresholds, probe timeouts, and session stickiness.
type Config struct {
	DefaultStrategy   Strategy      `json:"default_strategy"`
	FailureThreshold  int           `json:"failure_threshold"`   // consecutive failures to open circuit (default 3)
	OpenCooldown      time.Duration `json:"open_cooldown"`       // duration before open -> half_open (default 30s)
	ProbeTimeout      time.Duration `json:"probe_timeout"`       // pre-connect active probe timeout (default 3s)
	StickyTTL         time.Duration `json:"sticky_ttl"`          // session->node pin TTL (default 30m)
	EnablePreProbe    bool          `json:"enable_pre_probe"`    // mandatory safeguard #1
	EnableCircuit     bool          `json:"enable_circuit"`      // mandatory safeguard #2
	EnableStickiness  bool          `json:"enable_stickiness"`   // mandatory safeguard #3
	MaxFailoverTries  int           `json:"max_failover_tries"`  // gateway retries across candidates (default 3)
}

// DefaultConfig returns production-safe routing defaults with all 3 mandatory safeguards enabled.
func DefaultConfig() Config {
	return Config{
		DefaultStrategy:  StrategyHealthFirst,
		FailureThreshold: 3,
		OpenCooldown:     30 * time.Second,
		ProbeTimeout:     3 * time.Second,
		StickyTTL:        30 * time.Minute,
		EnablePreProbe:   true,
		EnableCircuit:    true,
		EnableStickiness: true,
		MaxFailoverTries: 3,
	}
}

// Candidate represents an eligible browser node passed into the router.
type Candidate struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	GroupName   string `json:"group_name"`
	Online      bool   `json:"online"`
	Weight      int    `json:"weight"`       // >= 1; higher receives more weighted RR traffic
	ActiveConns int    `json:"active_conns"` // active CDP/WS connections
}

// NodeHealthSnapshot exposes observable health & circuit-breaker telemetry for a node.
type NodeHealthSnapshot struct {
	NodeID              int64        `json:"node_id"`
	Name                string       `json:"name"`
	GroupName           string       `json:"group_name"`
	Online              bool         `json:"online"`
	Weight              int          `json:"weight"`
	ActiveConns         int          `json:"active_conns"`
	CircuitState        CircuitState `json:"circuit_state"`
	ConsecutiveFailures int          `json:"consecutive_failures"`
	OpenUntil           int64        `json:"open_until,omitempty"`
	CooldownRemainingS  int64        `json:"cooldown_remaining_s"`
	SuccessCount        int64        `json:"success_count"`
	FailureCount        int64        `json:"failure_count"`
	AvgLatencyMs        float64      `json:"avg_latency_ms"`
	HealthScore         float64      `json:"health_score"` // 0 - 100
	LastError           string       `json:"last_error,omitempty"`
	LastProbeAt         int64        `json:"last_probe_at,omitempty"`
}

// SelectRequest specifies how the router should choose a node.
type SelectRequest struct {
	Scope         string    // bucket key for RR/SWRR counters (e.g. group name or tenant id)
	SessionID     string    // enables session stickiness when non-empty
	Strategy      Strategy  // falls back to Config.DefaultStrategy
	Candidates    []Candidate
	PreferredID   int64     // optional explicit client node selection
	AllowFailover bool      // true for gateway unified mode; false if strict sticky pin is required
	ProbeFn       ProbeFunc // optional pre-connect active probe function
}

// SelectResult describes the chosen node plus full observability metadata.
type SelectResult struct {
	Node           Candidate `json:"node"`
	StrategyUsed   Strategy  `json:"strategy_used"`
	Reason         string    `json:"reason"`
	StickyHit      bool      `json:"sticky_hit"`
	SessionID      string    `json:"session_id,omitempty"`
	FailoverFrom   int64     `json:"failover_from,omitempty"`
	SessionReset   bool      `json:"session_reset"`
	SkippedNodes   []string  `json:"skipped_nodes,omitempty"`
	Probed         bool      `json:"probed"`
	ProbeLatencyMs int64     `json:"probe_latency_ms"`
	HealthScore    float64   `json:"health_score"`
	CircuitState   string    `json:"circuit_state"`
}

// ProbeFunc actively probes a candidate node before routing traffic to it.
type ProbeFunc func(ctx context.Context, node Candidate) (latencyMs int64, err error)

type nodeStats struct {
	state               CircuitState
	consecutiveFailures int
	openUntil           time.Time
	successCount        int64
	failureCount        int64
	avgLatencyMs        float64
	lastError           string
	lastProbeAt         time.Time
}

type stickyBinding struct {
	NodeID    int64  `json:"node_id"`
	UpdatedAt int64  `json:"updated_at"`
	Scope     string `json:"scope"`
}

// Router manages observable node selection, pre-connect probing, 3-state circuit breakers, and sticky sessions.
type Router struct {
	mu      sync.Mutex
	cfg     Config
	cache   *cache.Manager
	stats   map[int64]*nodeStats
	rrIdx   map[string]int
	swrr    map[string]map[int64]int
	rng     *rand.Rand
	sticky  map[string]stickyBinding // in-process mirror when cache is nil
}

// NewRouter creates a Router optionally backed by cache.Manager (Redis -> SQLite WAL) for shared sticky & breaker state.
func NewRouter(cfg Config, cm *cache.Manager) *Router {
	if cfg.FailureThreshold <= 0 {
		cfg.FailureThreshold = 3
	}
	if cfg.OpenCooldown <= 0 {
		cfg.OpenCooldown = 30 * time.Second
	}
	if cfg.ProbeTimeout <= 0 {
		cfg.ProbeTimeout = 3 * time.Second
	}
	if cfg.StickyTTL <= 0 {
		cfg.StickyTTL = 30 * time.Minute
	}
	if cfg.DefaultStrategy == "" {
		cfg.DefaultStrategy = StrategyHealthFirst
	}
	if cfg.MaxFailoverTries <= 0 {
		cfg.MaxFailoverTries = 3
	}
	return &Router{
		cfg:    cfg,
		cache:  cm,
		stats:  make(map[int64]*nodeStats),
		rrIdx:  make(map[string]int),
		swrr:   make(map[string]map[int64]int),
		rng:    rand.New(rand.NewSource(time.Now().UnixNano())),
		sticky: make(map[string]stickyBinding),
	}
}

// ParseStrategy safely normalizes a string into a supported Strategy.
func ParseStrategy(raw string, fallback Strategy) Strategy {
	switch Strategy(raw) {
	case StrategyRandom, StrategyRoundRobin, StrategyWeightedRoundRobin, StrategyLeastConnections, StrategyHealthFirst:
		return Strategy(raw)
	default:
		if fallback != "" {
			return fallback
		}
		return StrategyHealthFirst
	}
}

// Config returns a copy of the active router configuration.
func (r *Router) Config() Config {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg
}

// UpdateConfig hot-reloads router settings without dropping existing circuit or sticky state.
func (r *Router) UpdateConfig(cfg Config) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cfg.FailureThreshold <= 0 {
		cfg.FailureThreshold = r.cfg.FailureThreshold
	}
	if cfg.OpenCooldown <= 0 {
		cfg.OpenCooldown = r.cfg.OpenCooldown
	}
	if cfg.ProbeTimeout <= 0 {
		cfg.ProbeTimeout = r.cfg.ProbeTimeout
	}
	if cfg.StickyTTL <= 0 {
		cfg.StickyTTL = r.cfg.StickyTTL
	}
	if cfg.MaxFailoverTries <= 0 {
		cfg.MaxFailoverTries = r.cfg.MaxFailoverTries
	}
	cfg.DefaultStrategy = ParseStrategy(string(cfg.DefaultStrategy), r.cfg.DefaultStrategy)
	r.cfg = cfg
}

func (r *Router) ensureStatsLocked(nodeID int64) *nodeStats {
	st, ok := r.stats[nodeID]
	if !ok {
		st = &nodeStats{state: CircuitClosed}
		r.stats[nodeID] = st
	}
	return st
}

// IsCircuitAllowed checks whether a node is allowed to accept requests (handles open -> half_open transition).
func (r *Router) IsCircuitAllowed(nodeID int64) (bool, CircuitState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.cfg.EnableCircuit {
		return true, CircuitClosed
	}
	st := r.ensureStatsLocked(nodeID)
	if st.state == CircuitOpen {
		if time.Now().After(st.openUntil) {
			st.state = CircuitHalfOpen
			return true, CircuitHalfOpen
		}
		return false, CircuitOpen
	}
	return true, st.state
}

// RecordSuccess updates latency EWMA, increments success counter, and closes half-open/open circuit breakers.
func (r *Router) RecordSuccess(nodeID int64, latencyMs int64) {
	r.mu.Lock()
	st := r.ensureStatsLocked(nodeID)
	st.successCount++
	st.consecutiveFailures = 0
	st.state = CircuitClosed
	st.openUntil = time.Time{}
	st.lastError = ""
	st.lastProbeAt = time.Now()
	if latencyMs >= 0 {
		l := float64(latencyMs)
		if st.avgLatencyMs == 0 {
			st.avgLatencyMs = l
		} else {
			st.avgLatencyMs = st.avgLatencyMs*0.7 + l*0.3
		}
	}
	snap := *st
	r.mu.Unlock()
	r.persistBreaker(nodeID, snap)
}

// RecordFailure increments failure counter and trips the circuit breaker after FailureThreshold consecutive errors.
func (r *Router) RecordFailure(nodeID int64, errMsg string) CircuitState {
	r.mu.Lock()
	st := r.ensureStatsLocked(nodeID)
	st.failureCount++
	st.consecutiveFailures++
	st.lastError = errMsg
	st.lastProbeAt = time.Now()
	if r.cfg.EnableCircuit && (st.state == CircuitHalfOpen || st.consecutiveFailures >= r.cfg.FailureThreshold) {
		st.state = CircuitOpen
		st.openUntil = time.Now().Add(r.cfg.OpenCooldown)
	}
	snap := *st
	r.mu.Unlock()
	r.persistBreaker(nodeID, snap)
	return snap.state
}

// ResetCircuit manually resets a node's circuit breaker back to closed.
func (r *Router) ResetCircuit(nodeID int64) {
	r.mu.Lock()
	if nodeID > 0 {
		st := r.ensureStatsLocked(nodeID)
		st.state = CircuitClosed
		st.consecutiveFailures = 0
		st.openUntil = time.Time{}
		st.lastError = ""
		snap := *st
		r.mu.Unlock()
		r.persistBreaker(nodeID, snap)
		return
	}
	for id, st := range r.stats {
		st.state = CircuitClosed
		st.consecutiveFailures = 0
		st.openUntil = time.Time{}
		st.lastError = ""
		r.persistBreaker(id, *st)
	}
	r.mu.Unlock()
}

func (r *Router) persistBreaker(nodeID int64, st nodeStats) {
	if r.cache == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_ = r.cache.SetJSON(ctx, "cb:node:"+strconv.FormatInt(nodeID, 10), map[string]any{
		"state":                st.state,
		"consecutive_failures": st.consecutiveFailures,
		"open_until":           st.openUntil.Unix(),
		"last_error":           st.lastError,
	}, 2*time.Hour)
}

func (r *Router) getSticky(ctx context.Context, sessionID string) (int64, bool) {
	if sessionID == "" {
		return 0, false
	}
	if r.cache != nil {
		var b stickyBinding
		if ok, err := r.cache.GetJSON(ctx, "sticky:"+sessionID, &b); err == nil && ok && b.NodeID > 0 {
			return b.NodeID, true
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	b, ok := r.sticky[sessionID]
	if !ok {
		return 0, false
	}
	if time.Since(time.Unix(b.UpdatedAt, 0)) > r.cfg.StickyTTL {
		delete(r.sticky, sessionID)
		return 0, false
	}
	return b.NodeID, true
}

func (r *Router) setSticky(ctx context.Context, sessionID, scope string, nodeID int64) {
	if sessionID == "" || nodeID <= 0 {
		return
	}
	b := stickyBinding{
		NodeID:    nodeID,
		UpdatedAt: time.Now().Unix(),
		Scope:     scope,
	}
	r.mu.Lock()
	r.sticky[sessionID] = b
	ttl := r.cfg.StickyTTL
	r.mu.Unlock()
	if r.cache != nil {
		_ = r.cache.SetJSON(ctx, "sticky:"+sessionID, b, ttl)
	}
}

// ClearSticky removes a session pin (e.g. when a task explicitly ends).
func (r *Router) ClearSticky(ctx context.Context, sessionID string) {
	if sessionID == "" {
		return
	}
	r.mu.Lock()
	delete(r.sticky, sessionID)
	r.mu.Unlock()
	if r.cache != nil {
		_ = r.cache.Delete(ctx, "sticky:"+sessionID)
	}
}

func (r *Router) scoreLocked(c Candidate, st *nodeStats) float64 {
	if !c.Online {
		return 0
	}
	if st.state == CircuitOpen && time.Now().Before(st.openUntil) {
		return 0
	}
	total := st.successCount + st.failureCount
	successRate := 1.0
	if total > 0 {
		successRate = float64(st.successCount) / float64(total)
	}
	latencyScore := 1.0
	if st.avgLatencyMs > 0 {
		latencyScore = math.Max(0.05, 1.0-math.Min(st.avgLatencyMs, 2000.0)/2200.0)
	}
	connPenalty := 1.0 / (1.0 + float64(maxInt(0, c.ActiveConns))*0.25)
	weightBonus := math.Min(1.2, 0.85+float64(maxInt(1, c.Weight))*0.05)
	halfOpenPenalty := 1.0
	if st.state == CircuitHalfOpen {
		halfOpenPenalty = 0.6
	}
	score := (successRate*45.0 + latencyScore*30.0 + connPenalty*25.0) * weightBonus * halfOpenPenalty
	if score > 100 {
		score = 100
	}
	return math.Round(score*10) / 10
}

// Snapshot returns observable health metrics for all candidates, sorted by HealthScore descending.
func (r *Router) Snapshot(candidates []Candidate) []NodeHealthSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	out := make([]NodeHealthSnapshot, 0, len(candidates))
	for _, c := range candidates {
		st := r.ensureStatsLocked(c.ID)
		state := st.state
		rem := int64(0)
		var openUntil int64
		if state == CircuitOpen {
			if now.After(st.openUntil) {
				state = CircuitHalfOpen
			} else {
				openUntil = st.openUntil.Unix()
				rem = int64(time.Until(st.openUntil).Seconds())
				if rem < 1 {
					rem = 1
				}
			}
		}
		var lastProbe int64
		if !st.lastProbeAt.IsZero() {
			lastProbe = st.lastProbeAt.Unix()
		}
		w := c.Weight
		if w <= 0 {
			w = 1
		}
		out = append(out, NodeHealthSnapshot{
			NodeID:              c.ID,
			Name:                c.Name,
			GroupName:           c.GroupName,
			Online:              c.Online,
			Weight:              w,
			ActiveConns:         c.ActiveConns,
			CircuitState:        state,
			ConsecutiveFailures: st.consecutiveFailures,
			OpenUntil:           openUntil,
			CooldownRemainingS:  rem,
			SuccessCount:        st.successCount,
			FailureCount:        st.failureCount,
			AvgLatencyMs:        math.Round(st.avgLatencyMs*10) / 10,
			HealthScore:         r.scoreLocked(c, st),
			LastError:           st.lastError,
			LastProbeAt:         lastProbe,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].HealthScore > out[j].HealthScore
	})
	return out
}

// Select executes sticky lookup -> circuit check -> strategy selection -> pre-connect probe with automatic failover.
func (r *Router) Select(ctx context.Context, req SelectRequest) (*SelectResult, error) {
	if len(req.Candidates) == 0 {
		return nil, ErrNoHealthyNode
	}

	r.mu.Lock()
	cfg := r.cfg
	r.mu.Unlock()

	strategy := ParseStrategy(string(req.Strategy), cfg.DefaultStrategy)
	scope := req.Scope
	if scope == "" {
		scope = "default"
	}

	byID := make(map[int64]Candidate, len(req.Candidates))
	for _, c := range req.Candidates {
		if c.Weight <= 0 {
			c.Weight = 1
		}
		byID[c.ID] = c
	}

	var skipped []string
	var failoverFrom int64
	sessionReset := false

	// Helper to probe a single node before accepting it
	tryCandidate := func(c Candidate, stickyHit bool, reason string) (*SelectResult, bool) {
		allowed, cState := r.IsCircuitAllowed(c.ID)
		if !allowed {
			skipped = append(skipped, fmt.Sprintf("#%d(circuit_open)", c.ID))
			return nil, false
		}
		if !c.Online {
			skipped = append(skipped, fmt.Sprintf("#%d(offline)", c.ID))
			return nil, false
		}
		probed := false
		var latency int64
		if cfg.EnablePreProbe && req.ProbeFn != nil {
			probed = true
			pCtx, cancel := context.WithTimeout(ctx, cfg.ProbeTimeout)
			l, err := req.ProbeFn(pCtx, c)
			cancel()
			latency = l
			if err != nil {
				newState := r.RecordFailure(c.ID, "probe: "+err.Error())
				skipped = append(skipped, fmt.Sprintf("#%d(probe_failed:%s)", c.ID, newState))
				return nil, false
			}
			r.RecordSuccess(c.ID, l)
		}
		if cfg.EnableStickiness && req.SessionID != "" {
			r.setSticky(ctx, req.SessionID, scope, c.ID)
		}
		r.mu.Lock()
		st := r.ensureStatsLocked(c.ID)
		score := r.scoreLocked(c, st)
		r.mu.Unlock()
		return &SelectResult{
			Node:           c,
			StrategyUsed:   strategy,
			Reason:         reason,
			StickyHit:      stickyHit,
			SessionID:      req.SessionID,
			FailoverFrom:   failoverFrom,
			SessionReset:   sessionReset,
			SkippedNodes:   skipped,
			Probed:         probed,
			ProbeLatencyMs: latency,
			HealthScore:    score,
			CircuitState:   string(cState),
		}, true
	}

	// 1. Explicit preferred node (client self-pick mode)
	if req.PreferredID > 0 {
		if c, ok := byID[req.PreferredID]; ok {
			if res, ok := tryCandidate(c, false, "preferred_node"); ok {
				return res, nil
			}
			if !req.AllowFailover {
				return nil, fmt.Errorf("%w: preferred node #%d failed probe/circuit check", ErrStickyNodeUnavailable, req.PreferredID)
			}
			failoverFrom = req.PreferredID
			sessionReset = true
		}
	}

	// 2. Mandatory Safeguard #3: Session Stickiness (never switch node inside a live task)
	if cfg.EnableStickiness && req.SessionID != "" {
		if pinnedID, ok := r.getSticky(ctx, req.SessionID); ok {
			if c, exists := byID[pinnedID]; exists {
				if res, ok := tryCandidate(c, true, "sticky_session_hit"); ok {
					return res, nil
				}
			} else {
				skipped = append(skipped, fmt.Sprintf("#%d(not_in_pool)", pinnedID))
			}
			if !req.AllowFailover {
				return nil, fmt.Errorf("%w: node #%d", ErrStickyNodeUnavailable, pinnedID)
			}
			failoverFrom = pinnedID
			sessionReset = true
		}
	}

	// 3. Build eligible pool excluding offline & circuit-open nodes
	tried := make(map[int64]bool)
	maxTries := cfg.MaxFailoverTries
	if maxTries < len(req.Candidates) && req.ProbeFn == nil {
		maxTries = len(req.Candidates)
	}

	for attempt := 0; attempt < len(req.Candidates); attempt++ {
		eligible := make([]Candidate, 0, len(req.Candidates))
		for _, c := range req.Candidates {
			if tried[c.ID] {
				continue
			}
			if !c.Online {
				tried[c.ID] = true
				skipped = append(skipped, fmt.Sprintf("#%d(offline)", c.ID))
				continue
			}
			if allowed, _ := r.IsCircuitAllowed(c.ID); !allowed {
				tried[c.ID] = true
				skipped = append(skipped, fmt.Sprintf("#%d(circuit_open)", c.ID))
				continue
			}
			eligible = append(eligible, c)
		}
		if len(eligible) == 0 {
			break
		}

		chosen, reason := r.pickByStrategy(eligible, strategy, scope)
		tried[chosen.ID] = true
		if sessionReset {
			reason = reason + "_failover"
		}
		if res, ok := tryCandidate(chosen, false, reason); ok {
			return res, nil
		}
		if attempt+1 >= maxTries {
			break
		}
	}

	return nil, fmt.Errorf("%w (skipped=%v)", ErrNoHealthyNode, skipped)
}

func (r *Router) pickByStrategy(eligible []Candidate, strategy Strategy, scope string) (Candidate, string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	switch strategy {
	case StrategyRandom:
		idx := r.rng.Intn(len(eligible))
		return eligible[idx], "random"

	case StrategyRoundRobin:
		idx := r.rrIdx[scope] % len(eligible)
		r.rrIdx[scope] = idx + 1
		return eligible[idx], "round_robin"

	case StrategyWeightedRoundRobin:
		cur := r.swrr[scope]
		if cur == nil {
			cur = make(map[int64]int)
			r.swrr[scope] = cur
		}
		totalWeight := 0
		bestIdx := 0
		bestWeight := -1 << 30
		for i, c := range eligible {
			w := maxInt(1, c.Weight)
			totalWeight += w
			cur[c.ID] += w
			if cur[c.ID] > bestWeight {
				bestWeight = cur[c.ID]
				bestIdx = i
			}
		}
		cur[eligible[bestIdx].ID] -= totalWeight
		return eligible[bestIdx], fmt.Sprintf("weighted_round_robin(w=%d)", maxInt(1, eligible[bestIdx].Weight))

	case StrategyLeastConnections:
		best := eligible[0]
		for _, c := range eligible[1:] {
			if c.ActiveConns < best.ActiveConns {
				best = c
			} else if c.ActiveConns == best.ActiveConns {
				sb := r.scoreLocked(best, r.ensureStatsLocked(best.ID))
				sc := r.scoreLocked(c, r.ensureStatsLocked(c.ID))
				if sc > sb {
					best = c
				}
			}
		}
		return best, fmt.Sprintf("least_connections(conns=%d)", best.ActiveConns)

	default: // health_first
		best := eligible[0]
		bestScore := r.scoreLocked(best, r.ensureStatsLocked(best.ID))
		for _, c := range eligible[1:] {
			s := r.scoreLocked(c, r.ensureStatsLocked(c.ID))
			if s > bestScore {
				best = c
				bestScore = s
			}
		}
		return best, fmt.Sprintf("health_first(score=%.1f)", bestScore)
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
