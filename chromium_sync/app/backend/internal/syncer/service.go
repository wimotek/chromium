package syncer

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/wimotek/chromium-sync-hub/internal/notify"
	"github.com/wimotek/chromium-sync-hub/internal/store"
	"github.com/wimotek/chromium-sync-hub/internal/tunnel"
	"github.com/wimotek/hubcore/pkg/chromiumsync"
)

// Service orchestrates scheduled and on-demand Cookie synchronization & cleanup policies.
type Service struct {
	store  *store.Store
	tunnel *tunnel.Manager
	notify *notify.Service

	mu      sync.Mutex
	cancels map[int64]context.CancelFunc
	stopCh  chan struct{}
}

// NewService constructs the sync scheduler service.
func NewService(st *store.Store, tm *tunnel.Manager, nf *notify.Service) *Service {
	return &Service{
		store:   st,
		tunnel:  tm,
		notify:  nf,
		cancels: make(map[int64]context.CancelFunc),
		stopCh:  make(chan struct{}),
	}
}

// RescheduleAllPolicies reloads enabled sync_policies from DB and starts lightweight goroutine tickers.
func (s *Service) RescheduleAllPolicies() {
	s.mu.Lock()
	for id, cancel := range s.cancels {
		cancel()
		delete(s.cancels, id)
	}
	policies, err := s.store.ListSyncPolicies()
	if err != nil {
		s.mu.Unlock()
		return
	}
	for _, p := range policies {
		if p.Enabled != 1 {
			continue
		}
		interval := time.Duration(p.IntervalMinutes) * time.Minute
		if interval < time.Minute {
			interval = time.Minute
		}
		ctx, cancel := context.WithCancel(context.Background())
		s.cancels[p.ID] = cancel
		policyID := p.ID
		go func() {
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-s.stopCh:
					return
				case <-ticker.C:
					_, _ = s.ExecutePolicy(context.Background(), policyID)
				}
			}
		}()
	}
	s.mu.Unlock()
}

// Stop halts all scheduled policy goroutines.
func (s *Service) Stop() {
	select {
	case <-s.stopCh:
	default:
		close(s.stopCh)
	}
	s.mu.Lock()
	for id, cancel := range s.cancels {
		cancel()
		delete(s.cancels, id)
	}
	s.mu.Unlock()
}

// ExecutePolicy runs a single SyncPolicy by ID.
func (s *Service) ExecutePolicy(ctx context.Context, policyID int64) (map[string]any, error) {
	policy, err := s.store.GetSyncPolicy(policyID)
	if err != nil || policy == nil {
		return nil, fmt.Errorf("policy %d not found", policyID)
	}

	start := time.Now()
	allNodes, err := s.store.ListNodes()
	if err != nil {
		return nil, err
	}

	cookiePolicy := s.store.GetCookiePolicy()
	activeNodes := make([]store.Node, 0, len(allNodes))
	nodeByID := make(map[int64]store.Node, len(allNodes))
	for _, n := range allNodes {
		nodeByID[n.ID] = n
		if n.Enabled == 1 && n.ApprovalStatus == "approved" {
			activeNodes = append(activeNodes, n)
		}
	}

	var sources, targets []store.Node
	if policy.SyncType == "smart_merge" {
		sources = s.selectNodes(activeNodes, policy.SourceType, policy.SourceID, policy.SourceGroup, "")
		targets = s.selectNodes(activeNodes, policy.TargetType, 0, policy.TargetGroup, policy.TargetIDs)
		if len(sources) == 0 {
			sources = activeNodes
		}
		if len(targets) == 0 {
			targets = activeNodes
		}
	} else {
		sources = s.selectNodes(activeNodes, policy.SourceType, policy.SourceID, policy.SourceGroup, "")
		targets = s.selectNodes(activeNodes, policy.TargetType, 0, policy.TargetGroup, policy.TargetIDs)
	}

	if len(sources) == 0 || len(targets) == 0 {
		return map[string]any{"status": "skipped", "message": "no eligible source or target nodes"}, nil
	}

	// Fetch cookies from all source nodes concurrently
	type fetchRes struct {
		node    store.Node
		cookies []chromiumsync.Cookie
		err     error
	}
	resCh := make(chan fetchRes, len(sources))
	var wg sync.WaitGroup
	for _, src := range sources {
		wg.Add(1)
		go func(n store.Node) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
			defer cancel()
			cookies, err := chromiumsync.FetchCookiesNative(cctx, n.ToDescriptor(), s.tunnel)
			if err == nil {
				cnt := len(cookies)
				_ = s.store.UpdateNodeStatus(n.ID, "online", &cnt, false)
			}
			resCh <- fetchRes{node: n, cookies: cookies, err: err}
		}(src)
	}
	wg.Wait()
	close(resCh)

	cookieSets := make([][]chromiumsync.Cookie, 0, len(sources))
	sourceNames := make([]string, 0, len(sources))
	nodeCookieCache := make(map[int64][]chromiumsync.Cookie)
	for r := range resCh {
		if r.err == nil && len(r.cookies) > 0 {
			filtered := chromiumsync.FilterCookiesByDomains(r.cookies, cookiePolicy.DomainMode, cookiePolicy.DomainList)
			cookieSets = append(cookieSets, filtered)
			nodeCookieCache[r.node.ID] = filtered
			sourceNames = append(sourceNames, r.node.Name)
		}
	}

	if len(cookieSets) == 0 {
		dur := time.Since(start).Seconds()
		s.store.AddSyncLog(store.SyncLog{
			SourceNode:  policy.Name,
			TargetNodes: "none",
			CookieCount: 0,
			Duration:    dur,
			Status:      "failed",
			Details:     "No cookies fetched from online source nodes",
		})
		return map[string]any{"status": "failed", "message": "no cookies fetched from source nodes"}, nil
	}

	merged := chromiumsync.SmartMergeCookies(cookieSets...)
	totalInjected := 0
	targetNames := make([]string, 0, len(targets))
	failedTargets := make([]string, 0)

	var injectMu sync.Mutex
	var injectWg sync.WaitGroup
	for _, tgt := range targets {
		// In non-smart-merge single-source sync, skip injecting back into the sole source node
		if policy.SyncType != "smart_merge" && len(sources) == 1 && tgt.ID == sources[0].ID {
			continue
		}
		injectWg.Add(1)
		go func(n store.Node) {
			defer injectWg.Done()
			cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()

			existing, hasCached := nodeCookieCache[n.ID]
			if !hasCached {
				if fetched, err := chromiumsync.FetchCookiesNative(cctx, n.ToDescriptor(), s.tunnel); err == nil {
					existing = fetched
				}
			}
			diff := chromiumsync.ComputeCookieDiff(merged, existing)
			injected := 0
			var err error
			if len(diff) > 0 {
				injected, err = chromiumsync.InjectCookiesNative(cctx, n.ToDescriptor(), diff, s.tunnel)
			}

			injectMu.Lock()
			if err != nil {
				failedTargets = append(failedTargets, fmt.Sprintf("%s(%v)", n.Name, err))
			} else {
				totalInjected += injected
				targetNames = append(targetNames, n.Name)
				finalCount := len(existing) + injected
				if len(merged) > finalCount {
					finalCount = len(merged)
				}
				_ = s.store.UpdateNodeStatus(n.ID, "online", &finalCount, true)
			}
			injectMu.Unlock()
		}(tgt)
	}
	injectWg.Wait()

	// Optional post-sync stale cookie cleanup
	if cookiePolicy.CleanupEnabled {
		_, _ = s.ExecuteGlobalCleanup(ctx)
	}

	s.store.UpdatePolicyLastRun(policyID)
	dur := time.Since(start).Seconds()
	status := "success"
	details := fmt.Sprintf("Policy '%s': merged %d unique cookies, injected %d delta cookies", policy.Name, len(merged), totalInjected)
	if len(failedTargets) > 0 {
		status = "partial"
		details += "; failed: " + strings.Join(failedTargets, ", ")
		if s.store.GetSettingDefault("notify_on_sync_fail", "1") == "1" {
			s.notify.SendAlert("Chromium Sync 告警", details)
		}
	}

	s.store.AddSyncLog(store.SyncLog{
		SourceNode:  strings.Join(sourceNames, ", "),
		TargetNodes: strings.Join(targetNames, ", "),
		CookieCount: totalInjected,
		Duration:    dur,
		Status:      status,
		Details:     details,
	})

	log.Printf("[Syncer] %s (%.2fs)", details, dur)
	return map[string]any{
		"status":         status,
		"merged_cookies": len(merged),
		"injected":       totalInjected,
		"targets":        targetNames,
		"failed":         failedTargets,
		"duration":       dur,
	}, nil
}

// ExecuteSyncNodes performs an ad-hoc Open API v1 sync from sourceNodeID to targetNodeIDs.
func (s *Service) ExecuteSyncNodes(ctx context.Context, sourceNodeID int64, targetNodeIDs []int64) (map[string]any, error) {
	src, err := s.store.GetNode(sourceNodeID)
	if err != nil || src == nil {
		return nil, fmt.Errorf("source node %d not found", sourceNodeID)
	}
	cookies, err := chromiumsync.FetchCookiesNative(ctx, src.ToDescriptor(), s.tunnel)
	if err != nil {
		return nil, fmt.Errorf("fetch source cookies: %w", err)
	}
	policy := s.store.GetCookiePolicy()
	filtered := chromiumsync.FilterCookiesByDomains(cookies, policy.DomainMode, policy.DomainList)

	if len(targetNodeIDs) == 0 {
		nodes, _ := s.store.ListNodes()
		for _, n := range nodes {
			if n.ID != src.ID && n.Enabled == 1 && n.ApprovalStatus == "approved" {
				targetNodeIDs = append(targetNodeIDs, n.ID)
			}
		}
	}

	results := make(map[string]any)
	total := 0
	for _, tid := range targetNodeIDs {
		tgt, err := s.store.GetNode(tid)
		if err != nil || tgt == nil {
			results[fmt.Sprintf("%d", tid)] = "not_found"
			continue
		}
		n, err := chromiumsync.InjectCookiesNative(ctx, tgt.ToDescriptor(), filtered, s.tunnel)
		if err != nil {
			results[tgt.Name] = "error: " + err.Error()
		} else {
			total += n
			results[tgt.Name] = fmt.Sprintf("injected %d", n)
		}
	}
	return map[string]any{
		"source":   src.Name,
		"cookies":  len(filtered),
		"injected": total,
		"results":  results,
	}, nil
}

// ExecuteGlobalCleanup runs stale cookie cleanup rules across all enabled approved nodes.
func (s *Service) ExecuteGlobalCleanup(ctx context.Context) (map[string]any, error) {
	policy := s.store.GetCookiePolicy()
	policy.CleanupEnabled = true
	nodes, err := s.store.ListNodes()
	if err != nil {
		return nil, err
	}

	totalDeleted := 0
	details := make(map[string]int)
	for _, n := range nodes {
		if n.Enabled != 1 || n.ApprovalStatus != "approved" {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		deleted, err := chromiumsync.PurgeStaleCookies(cctx, n.ToDescriptor(), policy, s.tunnel)
		cancel()
		if err == nil && deleted > 0 {
			totalDeleted += deleted
			details[n.Name] = deleted
		}
	}
	return map[string]any{
		"deleted_total": totalDeleted,
		"by_node":       details,
	}, nil
}

func (s *Service) selectNodes(all []store.Node, mode string, singleID int64, groupName, targetIDsJSON string) []store.Node {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "node":
		for _, n := range all {
			if n.ID == singleID {
				return []store.Node{n}
			}
		}
		return nil
	case "group":
		out := make([]store.Node, 0)
		for _, n := range all {
			if n.GroupName == groupName {
				out = append(out, n)
			}
		}
		return out
	case "nodes", "selected":
		var ids []int64
		_ = json.Unmarshal([]byte(targetIDsJSON), &ids)
		idSet := make(map[int64]bool, len(ids))
		for _, id := range ids {
			idSet[id] = true
		}
		out := make([]store.Node, 0)
		for _, n := range all {
			if idSet[n.ID] {
				out = append(out, n)
			}
		}
		return out
	case "source":
		out := make([]store.Node, 0)
		for _, n := range all {
			if n.IsSource == 1 {
				out = append(out, n)
			}
		}
		return out
	default: // "all"
		return all
	}
}
