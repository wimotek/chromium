package syncer

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/wimotek/chromium-sync-saas/internal/store"
	"github.com/wimotek/chromium-sync-saas/internal/tunnel"
	"github.com/wimotek/hubcore/pkg/chromiumsync"
)

// Service schedules multi-tenant Cookie synchronization while strictly skipping actively leased nodes.
type Service struct {
	store   *store.Store
	tunnel  *tunnel.Manager
	mu      sync.Mutex
	cancels map[int64]context.CancelFunc
	stopCh  chan struct{}
}

func NewService(st *store.Store, tm *tunnel.Manager) *Service {
	return &Service{
		store:   st,
		tunnel:  tm,
		cancels: make(map[int64]context.CancelFunc),
		stopCh:  make(chan struct{}),
	}
}

func (s *Service) RescheduleAll() {
	policies, err := s.store.ListSyncPolicies(0)
	s.mu.Lock()
	for id, c := range s.cancels {
		c()
		delete(s.cancels, id)
	}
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
		pid := p.ID
		oid := p.OwnerID
		go func() {
			t := time.NewTicker(interval)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-s.stopCh:
					return
				case <-t.C:
					_, _ = s.ExecutePolicy(context.Background(), oid, pid)
				}
			}
		}()
	}
	s.mu.Unlock()
}

func (s *Service) Stop() {
	select {
	case <-s.stopCh:
	default:
		close(s.stopCh)
	}
	s.mu.Lock()
	for id, c := range s.cancels {
		c()
		delete(s.cancels, id)
	}
	s.mu.Unlock()
}

// ExecutePolicy synchronizes cookies strictly among the tenant's own IDLE (non-leased) nodes.
func (s *Service) ExecutePolicy(ctx context.Context, ownerID, policyID int64) (map[string]any, error) {
	policy, err := s.store.GetSyncPolicy(policyID)
	if err != nil || policy == nil || policy.OwnerID != ownerID {
		return nil, fmt.Errorf("sync policy %d not found", policyID)
	}
	start := time.Now()
	allNodes, err := s.store.ListNodes(ownerID)
	if err != nil {
		return nil, err
	}

	// Hard privacy boundary: skip any node currently rented out (active_lease_count > 0)
	idleNodes := make([]store.Node, 0, len(allNodes))
	for _, n := range allNodes {
		if n.Enabled == 1 && n.ActiveLeaseCount == 0 && s.tunnel.IsConnected(n.ID) {
			idleNodes = append(idleNodes, n)
		}
	}
	if len(idleNodes) == 0 {
		return map[string]any{"status": "skipped", "message": "暂无在线且空闲（未出租）的自有节点可同步"}, nil
	}

	sources := selectNodes(idleNodes, policy.SourceType, policy.SourceID, policy.SourceGroup, "")
	targets := selectNodes(idleNodes, policy.TargetType, 0, policy.TargetGroup, policy.TargetIDs)
	if len(sources) == 0 {
		sources = idleNodes
	}
	if len(targets) == 0 {
		targets = idleNodes
	}

	cookiePolicy := s.store.GetCookiePolicy(ownerID)
	sets := make([][]chromiumsync.Cookie, 0, len(sources))
	cacheByNode := make(map[int64][]chromiumsync.Cookie)
	srcNames := make([]string, 0, len(sources))

	for _, src := range sources {
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		cookies, err := chromiumsync.FetchCookiesNative(cctx, src.ToDescriptor(), s.tunnel)
		cancel()
		if err == nil && len(cookies) > 0 {
			filtered := chromiumsync.FilterCookiesByDomains(cookies, cookiePolicy.DomainMode, cookiePolicy.DomainList)
			sets = append(sets, filtered)
			cacheByNode[src.ID] = filtered
			srcNames = append(srcNames, src.Name)
			cnt := len(cookies)
			s.store.UpdateNodeStatus(src.ID, "online", &cnt, false)
		}
	}

	if len(sets) == 0 {
		return map[string]any{"status": "skipped", "message": "源节点未采集到可同步 Cookie"}, nil
	}

	merged := chromiumsync.SmartMergeCookies(sets...)
	totalInjected := 0
	tgtNames := make([]string, 0, len(targets))
	for _, tgt := range targets {
		if policy.SyncType != "smart_merge" && len(sources) == 1 && tgt.ID == sources[0].ID {
			continue
		}
		existing := cacheByNode[tgt.ID]
		diff := chromiumsync.ComputeCookieDiff(merged, existing)
		if len(diff) == 0 {
			tgtNames = append(tgtNames, tgt.Name)
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		n, err := chromiumsync.InjectCookiesNative(cctx, tgt.ToDescriptor(), diff, s.tunnel)
		cancel()
		if err == nil {
			totalInjected += n
			tgtNames = append(tgtNames, tgt.Name)
			cnt := len(merged)
			s.store.UpdateNodeStatus(tgt.ID, "online", &cnt, true)
		}
	}

	s.store.UpdateSyncPolicyLastRun(policyID)
	dur := fmt.Sprintf("%.2fs", time.Since(start).Seconds())
	s.store.AddSyncLog(store.SyncLog{
		OwnerID:     ownerID,
		SourceNode:  strings.Join(srcNames, ", "),
		TargetNodes: strings.Join(tgtNames, ", "),
		CookieCount: totalInjected,
		Duration:    dur,
		Status:      "success",
		Details:     fmt.Sprintf("策略 '%s' 完成（自动跳过出租中节点）：合并 %d 条，增量注入 %d 条", policy.Name, len(merged), totalInjected),
	})

	return map[string]any{
		"status":         "success",
		"merged_cookies": len(merged),
		"injected":       totalInjected,
		"duration":       dur,
	}, nil
}

// CleanupOwnerNodes purges stale cookies strictly across the tenant's idle nodes.
func (s *Service) CleanupOwnerNodes(ctx context.Context, ownerID int64) (map[string]any, error) {
	policy := s.store.GetCookiePolicy(ownerID)
	policy.CleanupEnabled = true
	nodes, err := s.store.ListNodes(ownerID)
	if err != nil {
		return nil, err
	}
	purgedTotal := 0
	matchedTotal := 0
	nodeCount := 0
	for _, n := range nodes {
		if n.Enabled != 1 || n.ActiveLeaseCount > 0 || !s.tunnel.IsConnected(n.ID) {
			continue
		}
		nodeCount++
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		deleted, err := chromiumsync.PurgeStaleCookies(cctx, n.ToDescriptor(), policy, s.tunnel)
		cancel()
		if err == nil {
			purgedTotal += deleted
			matchedTotal += deleted
		}
	}
	return map[string]any{
		"node_count":    nodeCount,
		"matched_total": matchedTotal,
		"purged_total":  purgedTotal,
		"message":       fmt.Sprintf("已清理 %d 个空闲节点，共清除 %d 条过期/规则 Cookie", nodeCount, purgedTotal),
	}, nil
}

func selectNodes(all []store.Node, mode string, singleID int64, groupName, targetIDsJSON string) []store.Node {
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
		m := make(map[int64]bool, len(ids))
		for _, id := range ids {
			m[id] = true
		}
		out := make([]store.Node, 0)
		for _, n := range all {
			if m[n.ID] {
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
	default:
		return all
	}
}
