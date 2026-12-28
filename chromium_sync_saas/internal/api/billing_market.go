package api

import (
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/wimotek/chromium-sync-saas/internal/store"
	"github.com/wimotek/hubcore/pkg/hubnet"
)

// --- Plans & Billing & Promos ---

func (s *Server) handleListPlans(w http.ResponseWriter, r *http.Request) {
	plans, _ := s.store.ListPlans()
	writeJSON(w, http.StatusOK, map[string]any{"plans": plans})
}

func (s *Server) handleSubscribePlan(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var body struct {
		PlanID int64 `json:"plan_id"`
	}
	if err := decodeJSON(r, &body); err != nil || body.PlanID <= 0 {
		writeError(w, http.StatusBadRequest, "无效的套餐 ID")
		return
	}
	plan, err := s.store.GetPlan(body.PlanID)
	if err != nil || plan == nil {
		writeError(w, http.StatusNotFound, "套餐不存在")
		return
	}
	if plan.MonthlyPriceUnits > 0 {
		if _, err := s.store.AdjustUserBalance(u.ID, -plan.MonthlyPriceUnits, "plan_subscribe", 0, 0, plan.MonthlyPriceUnits,
			fmt.Sprintf("订阅套餐 %s", plan.Name), false); err != nil {
			writeError(w, http.StatusPaymentRequired, "账户余额不足，请先充值")
			return
		}
	}
	_ = s.store.UpdateUserPlan(u.ID, plan.ID)
	updated, _ := s.store.GetUserByID(u.ID)
	s.store.RecordAudit(u.ID, u.Username, "billing.subscribe_plan", "plan", strconv.FormatInt(plan.ID, 10), hubnet.GetClientIP(r), "ok", map[string]any{"plan": plan.Code})
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "plan": plan, "user": updated.FillComputed(true)})
}

func (s *Server) handleBillingOverview(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	plan, _ := s.store.GetPlan(u.PlanID)
	level, _ := s.store.GetUserLevel(u.LevelID)
	ledger, _ := s.store.ListLedger(u.ID, 50)
	orders, _ := s.store.ListRechargeOrders(u.ID, 20)
	today := time.Now().Format("2006-01-02")
	ym := time.Now().Format("2006-01")
	writeJSON(w, http.StatusOK, map[string]any{
		"user":                u.FillComputed(true),
		"plan":                plan,
		"level":               level,
		"ledger":              ledger,
		"orders":              orders,
		"allow_self_recharge": s.store.GetSettingDefault("allow_self_recharge", "1") == "1",
		"sandbox_enabled":     s.store.GetSettingDefault("payment_sandbox_enabled", "1") == "1",
		"channels": map[string]bool{
			"alipay": s.store.GetSettingDefault("alipay_enabled", "1") == "1",
			"wechat": s.store.GetSettingDefault("wechat_enabled", "1") == "1",
		},
		"promos": map[string]any{
			"daily_checkin_enabled": s.store.GetSettingDefault("promo_daily_checkin_enabled", "1") == "1",
			"daily_checkin_yuan":    store.UnitsToYuanStr(s.store.GetSettingInt64("promo_daily_checkin_units", 2000)),
			"checked_in_today":      u.LastCheckinDate == today,
			"checkin_streak":        u.CheckinStreak,
			"monthly_claim_enabled": s.store.GetSettingDefault("promo_monthly_claim_enabled", "1") == "1",
			"monthly_claim_yuan":    store.UnitsToYuanStr(s.store.GetSettingInt64("promo_monthly_claim_units", 30000)),
			"claimed_this_month":    u.LastMonthlyClaimYM == ym,
		},
	})
}

func (s *Server) handleMonthlyClaim(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if s.store.GetSettingDefault("promo_monthly_claim_enabled", "1") != "1" {
		writeError(w, http.StatusForbidden, "月度补贴活动未开启")
		return
	}
	ym := time.Now().Format("2006-01")
	if u.LastMonthlyClaimYM == ym {
		writeError(w, http.StatusConflict, "本月已领取过补贴")
		return
	}
	bonus := s.store.GetSettingInt64("promo_monthly_claim_units", 30000)
	nextBal, err := s.store.AdjustUserBalance(u.ID, bonus, "promo_monthly", 0, 0, 0, fmt.Sprintf("%s 月度免费额度领取", ym), true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.store.UpdateUserMonthlyClaim(u.ID, ym)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":       "ok",
		"bonus_yuan":   store.UnitsToYuanStr(bonus),
		"balance_yuan": store.UnitsToYuanStr(nextBal),
	})
}

func (s *Server) handleDailyCheckin(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if s.store.GetSettingDefault("promo_daily_checkin_enabled", "1") != "1" {
		writeError(w, http.StatusForbidden, "每日签到活动未开启")
		return
	}
	today := time.Now().Format("2006-01-02")
	if u.LastCheckinDate == today {
		writeError(w, http.StatusConflict, "今日已签到")
		return
	}
	yesterday := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	streak := 1
	if u.LastCheckinDate == yesterday {
		streak = u.CheckinStreak + 1
	}
	bonus := s.store.GetSettingInt64("promo_daily_checkin_units", 2000)
	nextBal, err := s.store.AdjustUserBalance(u.ID, bonus, "promo_checkin", 0, 0, 0, fmt.Sprintf("每日签到奖励（连续 %d 天）", streak), true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.store.UpdateUserPromoCheckin(u.ID, today, streak)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "ok",
		"streak":         streak,
		"bonus_yuan":     store.UnitsToYuanStr(bonus),
		"balance_yuan":   store.UnitsToYuanStr(nextBal),
	})
}

// --- Recharge Orders & Payment Callbacks ---

func (s *Server) handleCreateRechargeOrder(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var body struct {
		AmountYuan any    `json:"amount_yuan"`
		Channel    string `json:"channel"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "参数错误")
		return
	}
	units := store.ParseYuanAny(body.AmountYuan)
	if units < store.UnitsPerYuan {
		writeError(w, http.StatusBadRequest, "最低充值金额为 1.00 元")
		return
	}
	ch := strings.ToLower(strings.TrimSpace(body.Channel))
	if ch == "" {
		ch = "alipay"
	}
	access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
	payURL := fmt.Sprintf("%s/billing/pay?channel=%s&amount=%s", access.BaseURL, ch, store.UnitsToYuanStr(units))
	order, err := s.store.CreateRechargeOrder(u.ID, ch, units, payURL, payURL, "在线自助充值")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.store.RecordAudit(u.ID, u.Username, "billing.recharge_create", "recharge_order", order.OrderNo, hubnet.GetClientIP(r), "ok", map[string]any{"amount_yuan": order.AmountYuan, "channel": ch})
	writeJSON(w, http.StatusOK, map[string]any{"order": order})
}

func (s *Server) handleListMyRechargeOrders(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	orders, _ := s.store.ListRechargeOrders(u.ID, 50)
	writeJSON(w, http.StatusOK, map[string]any{"orders": orders})
}

func (s *Server) handleGetMyRechargeOrder(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	orderNo := strings.TrimSpace(r.PathValue("order_no"))
	o, err := s.store.GetRechargeOrderByNo(orderNo)
	if err != nil || o == nil || (o.UserID != u.ID && u.Role != "admin") {
		writeError(w, http.StatusNotFound, "订单不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"order": o})
}

func (s *Server) handleCancelMyRechargeOrder(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	orderNo := strings.TrimSpace(r.PathValue("order_no"))
	o, err := s.store.GetRechargeOrderByNo(orderNo)
	if err != nil || o == nil || (o.UserID != u.ID && u.Role != "admin") {
		writeError(w, http.StatusNotFound, "订单不存在")
		return
	}
	if o.Status != "pending" {
		writeError(w, http.StatusBadRequest, "仅待支付订单可取消")
		return
	}
	_ = s.store.UpdateRechargeOrderStatus(o.ID, "cancelled", o.ExternalTradeNo, "用户主动取消", false)
	updated, _ := s.store.GetRechargeOrderByID(o.ID)
	writeJSON(w, http.StatusOK, map[string]any{"order": updated})
}

func (s *Server) handleSandboxPay(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if s.store.GetSettingDefault("payment_sandbox_enabled", "1") != "1" && u.Role != "admin" {
		writeError(w, http.StatusForbidden, "当前未开启沙盒支付模式")
		return
	}
	orderNo := strings.TrimSpace(r.PathValue("order_no"))
	o, err := s.store.GetRechargeOrderByNo(orderNo)
	if err != nil || o == nil || (o.UserID != u.ID && u.Role != "admin") {
		writeError(w, http.StatusNotFound, "订单不存在")
		return
	}
	confirmed, err := s.billing.ConfirmRechargeOrder(o.ID, "SANDBOX-"+orderNo, "沙盒模拟支付到账")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"order": confirmed})
}

func (s *Server) handlePaymentWebhook(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 1024*1024))
	sig := r.Header.Get("X-Wimotek-Signature")
	if !s.billing.VerifyPaymentWebhookSignature(raw, sig) {
		writeError(w, http.StatusUnauthorized, "支付回调签名验证失败")
		return
	}
	orderNo := strings.TrimSpace(r.URL.Query().Get("order_no"))
	tradeNo := strings.TrimSpace(r.URL.Query().Get("trade_no"))
	if orderNo == "" {
		writeError(w, http.StatusBadRequest, "missing order_no")
		return
	}
	o, err := s.store.GetRechargeOrderByNo(orderNo)
	if err != nil || o == nil {
		writeError(w, http.StatusNotFound, "order not found")
		return
	}
	confirmed, err := s.billing.ConfirmRechargeOrder(o.ID, tradeNo, "外部支付网关回调确认")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "success", "order": confirmed})
}

func (s *Server) handleQuickRecharge(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if s.store.GetSettingDefault("allow_self_recharge", "1") != "1" && u.Role != "admin" {
		writeError(w, http.StatusForbidden, "自助快速充值已关闭，请创建支付订单")
		return
	}
	var body struct {
		AmountYuan any `json:"amount_yuan"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "参数错误")
		return
	}
	units := store.ParseYuanAny(body.AmountYuan)
	if units <= 0 || units > 10000*store.UnitsPerYuan {
		writeError(w, http.StatusBadRequest, "充值金额超出允许范围")
		return
	}
	nextBal, err := s.store.AdjustUserBalance(u.ID, units, "recharge", 0, 0, 0, "快捷充值到账", true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":       "ok",
		"balance_yuan": store.UnitsToYuanStr(nextBal),
	})
}

// --- Shared Node Market, Leases & Traffic ---

func (s *Server) handleListMarketNodes(w http.ResponseWriter, r *http.Request) {
	buyer := currentUser(r)
	regionFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("region")))
	nodes, _ := s.store.ListSharedMarketNodes()

	items := make([]map[string]any, 0, len(nodes))
	for _, n := range nodes {
		if n.OwnerID == buyer.ID {
			continue
		}
		if !s.tunnel.IsConnected(n.ID) {
			continue
		}
		if n.ActiveLeaseCount >= n.MaxConcurrentLeases {
			continue
		}
		if regionFilter != "" && regionFilter != "all" && !strings.Contains(strings.ToLower(n.ShareRegion), regionFilter) {
			continue
		}
		seller, _ := s.store.GetUserByID(n.OwnerID)
		quote := s.billing.ComputeQuote(&n, seller, buyer)
		title := n.ShareTitle
		if title == "" {
			title = n.Name
		}
		items = append(items, map[string]any{
			"id":                    n.ID,
			"title":                 title,
			"region":                n.ShareRegion,
			"tags":                  n.ShareTags,
			"channel_type":          quote.ChannelType,
			"seller_level_code":     quote.SellerLevelCode,
			"avg_latency_ms":        n.AvgLatencyMs,
			"online_seconds":        n.OnlineSeconds,
			"max_concurrent_leases": n.MaxConcurrentLeases,
			"active_lease_count":    n.ActiveLeaseCount,
			"isolation_mode":        n.IsolationMode,
			"quote":                 quote,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": items})
}

func (s *Server) startLeaseForNode(buyer *store.User, node *store.Node) (*store.NodeLease, error) {
	if node == nil || node.ShareEnabled != 1 || node.Enabled != 1 {
		return nil, fmt.Errorf("节点未开放共享或已下线")
	}
	if node.OwnerID == buyer.ID {
		return nil, fmt.Errorf("不能租用自己的节点")
	}
	if !s.tunnel.IsConnected(node.ID) {
		return nil, fmt.Errorf("节点当前离线")
	}
	if node.ActiveLeaseCount >= node.MaxConcurrentLeases {
		return nil, fmt.Errorf("节点并发租用槽位已满")
	}
	plan, _ := s.store.GetPlan(buyer.PlanID)
	if plan != nil && s.store.CountUserActiveLeases(buyer.ID) >= plan.MaxActiveLeases {
		return nil, fmt.Errorf("已达到当前套餐最大并发租用数 (%d)", plan.MaxActiveLeases)
	}
	if buyer.BalanceUnits <= 0 {
		return nil, fmt.Errorf("账户余额不足，请先充值后再租用节点")
	}
	seller, _ := s.store.GetUserByID(node.OwnerID)
	quote := s.billing.ComputeQuote(node, seller, buyer)
	return s.store.CreateLease(store.NodeLease{
		NodeID:          node.ID,
		SellerID:        node.OwnerID,
		BuyerID:         buyer.ID,
		ChannelType:     quote.ChannelType,
		SellerLevelCode: quote.SellerLevelCode,
		SellerHourUnits: quote.SellerHourUnits,
		BuyerHourUnits:  quote.BuyerHourUnits,
		SellerGBUnits:   quote.SellerGBUnits,
		BuyerGBUnits:    quote.BuyerGBUnits,
		PlatformFeeBps:  quote.PlatformFeeBps,
	})
}

func (s *Server) handleLeaseMarketNode(w http.ResponseWriter, r *http.Request) {
	buyer := currentUser(r)
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效节点 ID")
		return
	}
	node, _ := s.store.GetNode(id)
	lease, err := s.startLeaseForNode(buyer, node)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.store.RecordAudit(buyer.ID, buyer.Username, "market.lease_start", "lease", strconv.FormatInt(lease.ID, 10), hubnet.GetClientIP(r), "ok", map[string]any{"node_id": id})
	writeJSON(w, http.StatusOK, map[string]any{"lease": lease})
}

func (s *Server) handleBatchRandomLease(w http.ResponseWriter, r *http.Request) {
	buyer := currentUser(r)
	var body struct {
		Count  int    `json:"count"`
		Region string `json:"region"`
	}
	if err := decodeJSON(r, &body); err != nil || body.Count <= 0 {
		body.Count = 1
	}
	if body.Count > 20 {
		body.Count = 20
	}
	nodes, _ := s.store.ListSharedMarketNodes()
	cands := make([]store.Node, 0)
	for _, n := range nodes {
		if n.OwnerID != buyer.ID && n.ActiveLeaseCount < n.MaxConcurrentLeases && s.tunnel.IsConnected(n.ID) {
			if body.Region == "" || strings.EqualFold(body.Region, "all") || strings.Contains(strings.ToLower(n.ShareRegion), strings.ToLower(body.Region)) {
				cands = append(cands, n)
			}
		}
	}
	rand.Shuffle(len(cands), func(i, j int) { cands[i], cands[j] = cands[j], cands[i] })

	created := make([]store.NodeLease, 0, body.Count)
	for _, n := range cands {
		if len(created) >= body.Count {
			break
		}
		if l, err := s.startLeaseForNode(buyer, &n); err == nil && l != nil {
			created = append(created, *l)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"leases": created, "count": len(created)})
}

func (s *Server) handleListMyLeases(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	activeOnly := r.URL.Query().Get("active_only") == "1" || r.URL.Query().Get("active_only") == "true"
	leases, _ := s.store.ListLeases(u.ID, activeOnly)
	nodeMap := make(map[int64]store.Node)
	if len(leases) > 0 {
		seen := make(map[int64]struct{}, len(leases))
		nodeIDs := make([]int64, 0, len(leases))
		for _, l := range leases {
			if l.NodeID > 0 {
				if _, ok := seen[l.NodeID]; !ok {
					seen[l.NodeID] = struct{}{}
					nodeIDs = append(nodeIDs, l.NodeID)
				}
			}
		}
		if matched, err := s.store.GetNodesByIDs(nodeIDs); err == nil {
			for _, n := range matched {
				nodeMap[n.ID] = n
			}
		}
	}
	buyerLeases := make([]store.NodeLease, 0)
	sellerLeases := make([]store.NodeLease, 0)
	for i := range leases {
		if n, ok := nodeMap[leases[i].NodeID]; ok {
			leases[i].NodeName = n.Name
			leases[i].NodeRegion = n.ShareRegion
		}
		if leases[i].BuyerID == u.ID {
			buyerLeases = append(buyerLeases, leases[i])
		}
		if leases[i].SellerID == u.ID {
			sellerLeases = append(sellerLeases, leases[i])
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"leases":        leases,
		"buyer_leases":  buyerLeases,
		"seller_leases": sellerLeases,
	})
}

func (s *Server) handleStopLease(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效租约 ID")
		return
	}
	lease, _ := s.store.GetLease(id)
	if lease == nil || (lease.BuyerID != u.ID && lease.SellerID != u.ID && u.Role != "admin") {
		writeError(w, http.StatusNotFound, "租约不存在或无权操作")
		return
	}
	s.billing.SettleActiveLeases()
	if err := s.store.StopLease(id, "ended", "手动终止租约"); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.store.RecordAudit(u.ID, u.Username, "market.lease_stop", "lease", strconv.FormatInt(id, 10), hubnet.GetClientIP(r), "ok", nil)
	writeJSON(w, http.StatusOK, map[string]any{"status": "ended"})
}

func (s *Server) handleTrafficSummary(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	hours := 24
	if h, err := strconv.Atoi(r.URL.Query().Get("hours")); err == nil && h > 0 && h <= 720 {
		hours = h
	}
	since := time.Now().Add(-time.Duration(hours) * time.Hour).Format("2006-01-02 15:00")
	stats, _ := s.store.QueryTrafficStats(u.ID, since)
	var totalRx, totalTx, totalReq int64
	for _, st := range stats {
		totalRx += st.RxBytes
		totalTx += st.TxBytes
		totalReq += st.RequestCount
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"hours":          hours,
		"total_rx_bytes": totalRx,
		"total_tx_bytes": totalTx,
		"total_bytes":    totalRx + totalTx,
		"total_requests": totalReq,
		"series":         stats,
	})
}
