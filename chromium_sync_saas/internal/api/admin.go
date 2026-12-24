package api

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wimotek/chromium-sync-saas/internal/store"
	"github.com/wimotek/hubcore/pkg/hubnet"
)

// --- Admin Settings & Overview ---

func (s *Server) handleAdminGetSettings(w http.ResponseWriter, r *http.Request) {
	all := s.store.GetAllSettings()
	if all["oauth_client_secret"] != "" {
		all["has_oauth_client_secret"] = "1"
	}
	delete(all, "oauth_client_secret")
	writeJSON(w, http.StatusOK, map[string]any{
		"settings":   all,
		"public_url": s.cfg.PublicURL,
		"db_type":    s.store.DBType(),
	})
}

func (s *Server) handleAdminSaveSettings(w http.ResponseWriter, r *http.Request) {
	admin := currentUser(r)
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "参数解析失败")
		return
	}
	for k, v := range body {
		trimmed := strings.TrimSpace(k)
		if trimmed == "" || trimmed == "oauth_client_secret" || trimmed == "has_oauth_client_secret" {
			continue
		}
		_ = s.store.SetSetting(trimmed, fmt.Sprintf("%v", v))
	}
	if pub, ok := body["hub_public_url"].(string); ok {
		s.cfg.PublicURL = strings.TrimRight(strings.TrimSpace(pub), "/")
		s.cfg.Bootstrap.HubPublicURL = s.cfg.PublicURL
		_ = s.cfg.SaveBootstrap()
	}
	s.store.RecordAudit(admin.ID, admin.Username, "admin.update_settings", "system", "settings", hubnet.GetClientIP(r), "ok", map[string]any{"keys": len(body)})
	writeJSON(w, http.StatusOK, map[string]any{"status": "saved"})
}

func (s *Server) handleAdminOverview(w http.ResponseWriter, r *http.Request) {
	users, _ := s.store.ListUsers()
	nodes, _ := s.store.ListNodes(0)
	leases, _ := s.store.ListLeases(0, true)
	recharges, _ := s.store.ListRechargeOrders(0, 50)

	onlineNodes := 0
	sharedNodes := 0
	for _, n := range nodes {
		if s.tunnel.IsConnected(n.ID) {
			onlineNodes++
		}
		if n.ShareEnabled == 1 {
			sharedNodes++
		}
	}
	var totalWallet, totalRecharged int64
	for _, u := range users {
		totalWallet += u.BalanceUnits
		totalRecharged += u.TotalRechargedUnits
	}
	var pendingRecharges int
	for _, o := range recharges {
		if o.Status == "pending" {
			pendingRecharges++
		}
	}

	plans, _ := s.store.ListPlans()
	levels, _ := s.store.ListUserLevels()
	settings := s.store.GetAllSettings()
	if settings["oauth_client_secret"] != "" {
		settings["has_oauth_client_secret"] = "1"
	}
	delete(settings, "oauth_client_secret")

	cacheStatus := s.cache.Status()
	geoipStatus := s.geoip.Status()
	dbRuntime := s.store.DBRuntimeInfo()
	metrics := map[string]any{
		"total_users":          len(users),
		"total_nodes":          len(nodes),
		"online_nodes":         onlineNodes,
		"shared_nodes":         sharedNodes,
		"active_leases":        len(leases),
		"pending_recharges":    pendingRecharges,
		"total_wallet_yuan":    store.UnitsToYuanStr(totalWallet),
		"total_recharged_yuan": store.UnitsToYuanStr(totalRecharged),
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"total_users":          len(users),
		"total_nodes":          len(nodes),
		"online_nodes":         onlineNodes,
		"shared_nodes":         sharedNodes,
		"active_leases":        len(leases),
		"pending_recharges":    pendingRecharges,
		"total_wallet_yuan":    store.UnitsToYuanStr(totalWallet),
		"total_recharged_yuan": store.UnitsToYuanStr(totalRecharged),
		"db_type":              s.store.DBType(),
		"cache_status":         cacheStatus,
		"geoip_status":         geoipStatus,
		"version":              s.cfg.Version,
		"metrics":              metrics,
		"plans":                plans,
		"levels":               levels,
		"settings":             settings,
		"recent_leases":        leases,
		"runtime": map[string]any{
			"db":    dbRuntime,
			"cache": cacheStatus,
			"geoip": geoipStatus,
		},
	})
}

// --- Admin Database Backups ---

func (s *Server) handleAdminListBackups(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"backup": s.store.BackupStatus()})
}

func (s *Server) handleAdminBackupNow(w http.ResponseWriter, r *http.Request) {
	admin := currentUser(r)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	bf, err := s.store.BackupNow(ctx)
	if err != nil {
		s.notify.DispatchAlert("backup_failed", "数据库备份失败", fmt.Sprintf("手动触发 %s 备份失败：%s", s.store.DBType(), err.Error()), "high")
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.store.RecordAudit(admin.ID, admin.Username, "admin.db_backup", "system", bf.Name, hubnet.GetClientIP(r), "ok", map[string]any{
		"db_type":    bf.DBType,
		"size_bytes": bf.SizeBytes,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"file":    bf,
		"message": fmt.Sprintf("备份完成：%s", bf.Name),
		"backup":  s.store.BackupStatus(),
	})
}

func (s *Server) handleAdminSaveBackupConfig(w http.ResponseWriter, r *http.Request) {
	admin := currentUser(r)
	var body struct {
		Enabled       *bool `json:"enabled"`
		IntervalHours int   `json:"interval_hours"`
		RetainDays    int   `json:"retain_days"`
		MaxFiles      int   `json:"max_files"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "参数错误")
		return
	}
	if body.Enabled != nil {
		val := "0"
		if *body.Enabled {
			val = "1"
		}
		_ = s.store.SetSetting("db_backup_enabled", val)
	}
	if body.IntervalHours >= 1 && body.IntervalHours <= 168 {
		_ = s.store.SetSetting("db_backup_interval_hours", strconv.Itoa(body.IntervalHours))
	}
	if body.RetainDays >= 1 && body.RetainDays <= 365 {
		_ = s.store.SetSetting("db_backup_retain_days", strconv.Itoa(body.RetainDays))
	}
	if body.MaxFiles >= 1 && body.MaxFiles <= 500 {
		_ = s.store.SetSetting("db_backup_max_files", strconv.Itoa(body.MaxFiles))
	}
	cfg := s.store.GetBackupConfig()
	removed := s.store.PruneBackups(cfg)
	s.store.RecordAudit(admin.ID, admin.Username, "admin.db_backup_config", "system", "backup", hubnet.GetClientIP(r), "ok", map[string]any{
		"enabled":        cfg.Enabled,
		"interval_hours": cfg.IntervalHours,
		"retain_days":    cfg.RetainDays,
		"max_files":      cfg.MaxFiles,
		"pruned":         removed,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"pruned":  removed,
		"message": "备份策略已保存并生效",
		"backup":  s.store.BackupStatus(),
	})
}

func (s *Server) handleAdminDownloadBackup(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("filename"))
	full, err := s.store.ResolveBackupPath(name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	safeName := filepath.Base(full)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, safeName))
	if strings.HasSuffix(safeName, ".gz") {
		w.Header().Set("Content-Type", "application/gzip")
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	http.ServeFile(w, r, full)
}

func (s *Server) handleAdminDeleteBackup(w http.ResponseWriter, r *http.Request) {
	admin := currentUser(r)
	name := strings.TrimSpace(r.PathValue("filename"))
	if err := s.store.DeleteBackup(name); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.store.RecordAudit(admin.ID, admin.Username, "admin.db_backup_delete", "system", name, hubnet.GetClientIP(r), "ok", nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": "备份文件已删除",
		"backup":  s.store.BackupStatus(),
	})
}

// --- Admin Users ---

func (s *Server) handleAdminListUsers(w http.ResponseWriter, r *http.Request) {
	users, _ := s.store.ListUsers()
	oauthMap, _ := s.store.ListAllOAuthIdentities()
	for i := range users {
		users[i].HasLocalPassword = users[i].PasswordHash != ""
		if ids, ok := oauthMap[users[i].ID]; ok {
			users[i].OAuthIdentities = ids
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

func (s *Server) handleAdminCreateUser(w http.ResponseWriter, r *http.Request) {
	admin := currentUser(r)
	var body struct {
		Username    string `json:"username"`
		Email       string `json:"email"`
		Password    string `json:"password"`
		Role        string `json:"role"`
		PlanID      int64  `json:"plan_id"`
		BalanceYuan any    `json:"balance_yuan"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "参数错误")
		return
	}
	u, err := s.store.CreateUser(body.Username, body.Email, body.Password, body.Role, body.PlanID, 0, store.ParseYuanAny(body.BalanceYuan))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.store.RecordAudit(admin.ID, admin.Username, "admin.create_user", "user", strconv.FormatInt(u.ID, 10), hubnet.GetClientIP(r), "ok", map[string]any{"username": u.Username})
	writeJSON(w, http.StatusOK, map[string]any{"user": u.FillComputed(true)})
}

func (s *Server) handleAdminUpdateUser(w http.ResponseWriter, r *http.Request) {
	admin := currentUser(r)
	uid, ok := pathID(r, "uid")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效用户 ID")
		return
	}
	existing, _ := s.store.GetUserByID(uid)
	if existing == nil {
		writeError(w, http.StatusNotFound, "用户不存在")
		return
	}
	var body struct {
		Role             string `json:"role"`
		Status           string `json:"status"`
		PlanID           int64  `json:"plan_id"`
		LevelID          int64  `json:"level_id"`
		LevelLocked      *bool  `json:"level_locked"`
		EmailVerified    *bool  `json:"email_verified"`
		NewPassword      string `json:"new_password"`
		AdjustBalance    any    `json:"adjust_balance_yuan"`
		AdjustRemark     string `json:"adjust_remark"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "参数错误")
		return
	}
	role := existing.Role
	if body.Role != "" {
		role = body.Role
	}
	status := existing.Status
	if body.Status != "" {
		status = body.Status
	}
	planID := existing.PlanID
	if body.PlanID > 0 {
		planID = body.PlanID
	}
	levelID := existing.LevelID
	if body.LevelID > 0 {
		levelID = body.LevelID
	}
	locked := existing.LevelLocked
	if body.LevelLocked != nil {
		locked = *body.LevelLocked
	}
	ev := existing.EmailVerified
	if body.EmailVerified != nil {
		ev = *body.EmailVerified
	}
	_ = s.store.UpdateUserAdmin(uid, role, status, planID, levelID, locked, ev)
	if len(body.NewPassword) >= 6 {
		_ = s.store.UpdateUserPassword(uid, body.NewPassword)
	}
	if delta := store.ParseYuanAny(body.AdjustBalance); delta != 0 {
		rmk := strings.TrimSpace(body.AdjustRemark)
		if rmk == "" {
			rmk = "管理员手工调账"
		}
		_, _ = s.store.AdjustUserBalance(uid, delta, "admin_credit", 0, 0, 0, rmk, true)
	}
	updated, _ := s.store.GetUserByID(uid)
	s.store.RecordAudit(admin.ID, admin.Username, "admin.update_user", "user", strconv.FormatInt(uid, 10), hubnet.GetClientIP(r), "ok", nil)
	writeJSON(w, http.StatusOK, map[string]any{"user": updated.FillComputed(true)})
}

func (s *Server) handleAdminDeleteUser(w http.ResponseWriter, r *http.Request) {
	admin := currentUser(r)
	uid, ok := pathID(r, "uid")
	if !ok || uid == admin.ID {
		writeError(w, http.StatusBadRequest, "不能删除当前管理员账号")
		return
	}
	_ = s.store.DeleteUser(uid)
	s.store.RecordAudit(admin.ID, admin.Username, "admin.delete_user", "user", strconv.FormatInt(uid, 10), hubnet.GetClientIP(r), "ok", nil)
	writeJSON(w, http.StatusOK, map[string]any{"status": "deleted"})
}

// --- Admin Referrals, Levels, Plans, Leases & Announcements ---

func (s *Server) handleAdminListReferrals(w http.ResponseWriter, r *http.Request) {
	list, _ := s.store.ListReferralRewards(0, 200)
	writeJSON(w, http.StatusOK, map[string]any{"rewards": list})
}

func (s *Server) handleAdminListLevels(w http.ResponseWriter, r *http.Request) {
	levels, _ := s.store.ListUserLevels()
	writeJSON(w, http.StatusOK, map[string]any{"levels": levels})
}

func (s *Server) handleAdminUpdateLevel(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效等级 ID")
		return
	}
	var lv store.UserLevel
	if err := decodeJSON(r, &lv); err != nil {
		writeError(w, http.StatusBadRequest, "参数错误")
		return
	}
	lv.ID = id
	if err := s.store.UpdateUserLevel(lv); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"level": lv})
}

func (s *Server) handleAdminEvaluateLevels(w http.ResponseWriter, r *http.Request) {
	updated := s.billing.EvaluateAllUserLevels()
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "updated_users": updated})
}

func (s *Server) handleAdminUpdatePlan(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathID(r, "pid")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效套餐 ID")
		return
	}
	var p store.Plan
	if err := decodeJSON(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "参数错误")
		return
	}
	p.ID = pid
	if p.MonthlyPriceUnits == 0 && p.MonthlyPriceYuan > 0 {
		p.MonthlyPriceUnits = store.YuanToUnits(p.MonthlyPriceYuan)
	}
	if err := s.store.UpdatePlan(p); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"plan": p})
}

func (s *Server) handleAdminRevokeLease(w http.ResponseWriter, r *http.Request) {
	admin := currentUser(r)
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效租约 ID")
		return
	}
	s.billing.SettleActiveLeases()
	if err := s.store.StopLease(id, "revoked", "管理员强制终止"); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.store.RecordAudit(admin.ID, admin.Username, "admin.revoke_lease", "lease", strconv.FormatInt(id, 10), hubnet.GetClientIP(r), "ok", nil)
	writeJSON(w, http.StatusOK, map[string]any{"status": "revoked"})
}

func (s *Server) handleAdminListAnnouncements(w http.ResponseWriter, r *http.Request) {
	list, _ := s.store.ListAnnouncements(false, false)
	writeJSON(w, http.StatusOK, map[string]any{"announcements": list})
}

func (s *Server) handleAdminCreateAnnouncement(w http.ResponseWriter, r *http.Request) {
	admin := currentUser(r)
	var a store.Announcement
	if err := decodeJSON(r, &a); err != nil {
		writeError(w, http.StatusBadRequest, "参数错误")
		return
	}
	a.AuthorUsername = admin.Username
	id, err := s.store.CreateAnnouncement(a)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.ID = id
	writeJSON(w, http.StatusOK, map[string]any{"announcement": a})
}

func (s *Server) handleAdminUpdateAnnouncement(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效公告 ID")
		return
	}
	var a store.Announcement
	if err := decodeJSON(r, &a); err != nil {
		writeError(w, http.StatusBadRequest, "参数错误")
		return
	}
	a.ID = id
	if err := s.store.UpdateAnnouncement(a); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"announcement": a})
}

func (s *Server) handleAdminDeleteAnnouncement(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效公告 ID")
		return
	}
	_ = s.store.DeleteAnnouncement(id)
	writeJSON(w, http.StatusOK, map[string]any{"status": "deleted"})
}

// --- Admin Recharge Orders ---

func (s *Server) handleAdminListRecharges(w http.ResponseWriter, r *http.Request) {
	orders, _ := s.store.ListRechargeOrders(0, 200)
	for i := range orders {
		if u, _ := s.store.GetUserByID(orders[i].UserID); u != nil {
			orders[i].Username = u.Username
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"orders": orders})
}

func (s *Server) handleAdminConfirmRecharge(w http.ResponseWriter, r *http.Request) {
	admin := currentUser(r)
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效订单 ID")
		return
	}
	o, err := s.billing.ConfirmRechargeOrder(id, "ADMIN-MANUAL", "管理员人工确认到账")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.store.RecordAudit(admin.ID, admin.Username, "admin.confirm_recharge", "recharge_order", o.OrderNo, hubnet.GetClientIP(r), "ok", map[string]any{"amount_yuan": o.AmountYuan})
	writeJSON(w, http.StatusOK, map[string]any{"order": o})
}

func (s *Server) handleAdminQueryRecharge(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效订单 ID")
		return
	}
	o, _ := s.store.GetRechargeOrderByID(id)
	if o == nil {
		writeError(w, http.StatusNotFound, "订单不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"order": o, "message": "已同步最新订单状态"})
}

func (s *Server) handleAdminCancelRecharge(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效订单 ID")
		return
	}
	_ = s.store.UpdateRechargeOrderStatus(id, "cancelled", "", "管理员取消订单", false)
	o, _ := s.store.GetRechargeOrderByID(id)
	writeJSON(w, http.StatusOK, map[string]any{"order": o})
}

func (s *Server) handleAdminRefundRecharge(w http.ResponseWriter, r *http.Request) {
	admin := currentUser(r)
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效订单 ID")
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	_ = decodeJSON(r, &body)
	if body.Reason == "" {
		body.Reason = "管理员退款冲正"
	}
	o, err := s.billing.RefundRechargeOrder(id, body.Reason)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.store.RecordAudit(admin.ID, admin.Username, "admin.refund_recharge", "recharge_order", o.OrderNo, hubnet.GetClientIP(r), "ok", map[string]any{"reason": body.Reason})
	writeJSON(w, http.StatusOK, map[string]any{"order": o})
}

func (s *Server) handleAdminDeleteRecharge(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效订单 ID")
		return
	}
	_ = s.store.DeleteRechargeOrder(id)
	writeJSON(w, http.StatusOK, map[string]any{"status": "deleted"})
}

// --- System GeoIP (Cache endpoints moved to oidc_docs_router.go) ---

func (s *Server) handleGeoIPStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.geoip.Status())
}

func (s *Server) handleGeoIPUpdate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL string `json:"url"`
	}
	if r.Body != nil {
		_ = decodeJSON(r, &body)
	}
	st, err := s.geoip.Update(body.URL)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error(), "status": st})
		return
	}
	msg := fmt.Sprintf("geoip.dat 已更新加载（国家/地区 %v，IPv4 %v，IPv6 %v）", st["country_count"], st["ipv4_cidr_count"], st["ipv6_cidr_count"])
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": st, "message": msg})
}
