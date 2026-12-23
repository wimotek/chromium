package api

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/wimotek/chromium-sync-saas/internal/config"
	"github.com/wimotek/chromium-sync-saas/internal/store"
	"github.com/wimotek/hubcore/pkg/edgeagent"
	"github.com/wimotek/hubcore/pkg/hubnet"
)

// --- Setup Wizard ---

func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"setup_required": s.store.IsSetupRequired(s.cfg),
		"db_type":        s.store.DBType(),
		"cache_backend":  s.cache.Status().Backend,
		"public_url":     s.cfg.PublicURL,
		"version":        s.cfg.Version,
		"defaults": map[string]any{
			"db_type":                    s.cfg.Bootstrap.DBType,
			"mysql_host":                 s.cfg.Bootstrap.MySQLHost,
			"mysql_port":                 s.cfg.Bootstrap.MySQLPort,
			"mysql_user":                 s.cfg.Bootstrap.MySQLUser,
			"mysql_database":             s.cfg.Bootstrap.MySQLDatabase,
			"redis_url":                  s.cfg.Bootstrap.RedisURL,
			"hub_public_url":             s.cfg.PublicURL,
			"saas_platform_fee_bps":      s.store.GetSettingInt64("platform_fee_bps", int64(s.cfg.DefaultFeeBps)),
			"saas_allow_public_register": s.store.GetSettingDefault("allow_public_register", "1") == "1",
			"saas_require_email_verify":  s.store.GetSettingDefault("require_email_verify", "0") == "1",
		},
	})
}

func (s *Server) handleSetupTestDB(w http.ResponseWriter, r *http.Request) {
	if !s.store.IsSetupRequired(s.cfg) {
		writeError(w, http.StatusForbidden, "系统已完成初始化")
		return
	}
	var body config.BootstrapConfig
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "无效的数据库配置参数")
		return
	}
	ok, msg := store.TestDBConnection(body)
	writeJSON(w, http.StatusOK, map[string]any{"ok": ok, "message": msg})
}

func (s *Server) handleSetupTestRedis(w http.ResponseWriter, r *http.Request) {
	if !s.store.IsSetupRequired(s.cfg) {
		writeError(w, http.StatusForbidden, "系统已完成初始化")
		return
	}
	var body struct {
		RedisURL string `json:"redis_url"`
	}
	_ = decodeJSON(r, &body)
	ok, msg, latency, info := s.cache.TestTargetDetailed(body.RedisURL)
	writeJSON(w, http.StatusOK, map[string]any{"ok": ok, "message": msg, "latency_ms": latency, "redis_info": info})
}

func (s *Server) handleSetupTestSMTP(w http.ResponseWriter, r *http.Request) {
	if !s.store.IsSetupRequired(s.cfg) {
		writeError(w, http.StatusForbidden, "系统已完成初始化")
		return
	}
	var body struct {
		SMTPHost string `json:"smtp_host"`
		SMTPPort int    `json:"smtp_port"`
		SMTPUser string `json:"smtp_user"`
		SMTPPass string `json:"smtp_pass"`
		ToEmail  string `json:"to_email"`
		TestTo   string `json:"test_to"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "无效的 SMTP 参数")
		return
	}
	recipient := strings.TrimSpace(body.ToEmail)
	if recipient == "" {
		recipient = strings.TrimSpace(body.TestTo)
	}
	if recipient == "" {
		recipient = strings.TrimSpace(body.SMTPUser)
	}
	err := s.notify.SendEmailDirect(body.SMTPHost, body.SMTPPort, body.SMTPUser, body.SMTPPass, recipient, "Wimotek SaaS 初始化邮件测试", "SMTP 连接测试成功。")
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "message": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "SMTP 邮件发送测试成功"})
}

func (s *Server) handleSetupComplete(w http.ResponseWriter, r *http.Request) {
	if !s.store.IsSetupRequired(s.cfg) {
		writeError(w, http.StatusForbidden, "系统已完成初始化")
		return
	}
	var body struct {
		AdminUsername           string `json:"admin_username"`
		AdminEmail              string `json:"admin_email"`
		AdminPassword           string `json:"admin_password"`
		DBType                  string `json:"db_type"`
		SQLitePath              string `json:"sqlite_path"`
		MySQLHost               string `json:"mysql_host"`
		MySQLPort               int    `json:"mysql_port"`
		MySQLUser               string `json:"mysql_user"`
		MySQLPassword           string `json:"mysql_password"`
		MySQLDatabase           string `json:"mysql_database"`
		RedisURL                string `json:"redis_url"`
		HubPublicURL            string `json:"hub_public_url"`
		SMTPHost                string `json:"smtp_host"`
		SMTPPort                int    `json:"smtp_port"`
		SMTPSSL                 *bool  `json:"smtp_ssl"`
		SMTPSenderName          string `json:"smtp_sender_name"`
		SMTPUser                string `json:"smtp_user"`
		SMTPPass                string `json:"smtp_pass"`
		SaasPlatformFeeBps      *int   `json:"saas_platform_fee_bps"`
		SaasAllowPublicRegister *bool  `json:"saas_allow_public_register"`
		SaasRequireEmailVerify  *bool  `json:"saas_require_email_verify"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "请求参数解析失败")
		return
	}
	body.AdminUsername = strings.TrimSpace(body.AdminUsername)
	if body.AdminUsername == "" {
		body.AdminUsername = "admin"
	}
	if len([]rune(body.AdminUsername)) < 2 {
		writeError(w, http.StatusBadRequest, "管理员用户名长度不得少于 2 个字符")
		return
	}
	if len(body.AdminPassword) < 6 {
		writeError(w, http.StatusBadRequest, "管理员密码长度不得少于 6 位")
		return
	}

	if body.DBType != "" {
		s.cfg.Bootstrap.DBType = body.DBType
		if body.SQLitePath != "" {
			s.cfg.Bootstrap.SQLitePath = body.SQLitePath
		}
		if body.MySQLHost != "" {
			s.cfg.Bootstrap.MySQLHost = body.MySQLHost
		}
		if body.MySQLPort > 0 {
			s.cfg.Bootstrap.MySQLPort = body.MySQLPort
		}
		if body.MySQLUser != "" {
			s.cfg.Bootstrap.MySQLUser = body.MySQLUser
		}
		if body.MySQLPassword != "" {
			s.cfg.Bootstrap.MySQLPassword = body.MySQLPassword
		}
		if body.MySQLDatabase != "" {
			s.cfg.Bootstrap.MySQLDatabase = body.MySQLDatabase
		}
		if err := s.store.Connect(s.cfg.Bootstrap, s.cfg); err != nil {
			writeError(w, http.StatusBadRequest, "数据库连接失败: "+err.Error())
			return
		}
	}

	if strings.TrimSpace(body.RedisURL) != "" {
		s.cfg.Bootstrap.RedisURL = strings.TrimSpace(body.RedisURL)
		s.cache.Reload(s.cfg.Bootstrap.RedisURL)
	}
	if strings.TrimSpace(body.HubPublicURL) != "" {
		s.cfg.PublicURL = strings.TrimRight(strings.TrimSpace(body.HubPublicURL), "/")
		s.cfg.Bootstrap.HubPublicURL = s.cfg.PublicURL
	}
	if body.SaasPlatformFeeBps != nil && *body.SaasPlatformFeeBps >= 0 && *body.SaasPlatformFeeBps <= 10000 {
		_ = s.store.SetSetting("platform_fee_bps", strconv.Itoa(*body.SaasPlatformFeeBps))
	}
	if body.SaasAllowPublicRegister != nil {
		if *body.SaasAllowPublicRegister {
			_ = s.store.SetSetting("allow_public_register", "1")
		} else {
			_ = s.store.SetSetting("allow_public_register", "0")
		}
	}
	if body.SaasRequireEmailVerify != nil {
		if *body.SaasRequireEmailVerify {
			_ = s.store.SetSetting("require_email_verify", "1")
		} else {
			_ = s.store.SetSetting("require_email_verify", "0")
		}
	}
	if strings.TrimSpace(body.SMTPHost) != "" && strings.TrimSpace(body.SMTPUser) != "" {
		smtpSSL := true
		if body.SMTPSSL != nil {
			smtpSSL = *body.SMTPSSL
		}
		_ = s.notify.SaveChannel("email", true, map[string]any{
			"smtp_host":        strings.TrimSpace(body.SMTPHost),
			"smtp_port":        body.SMTPPort,
			"smtp_ssl":         smtpSSL,
			"smtp_sender_name": strings.TrimSpace(body.SMTPSenderName),
			"smtp_user":        strings.TrimSpace(body.SMTPUser),
			"smtp_pass":        body.SMTPPass,
			"to_email":         strings.TrimSpace(body.AdminEmail),
		})
	}

	admin, err := s.store.CreateUser(body.AdminUsername, strings.TrimSpace(body.AdminEmail), body.AdminPassword, "admin", 3, 0, 1000000)
	if err != nil {
		writeError(w, http.StatusBadRequest, "创建管理员失败: "+err.Error())
		return
	}

	s.cfg.Bootstrap.SetupCompleted = true
	_ = s.cfg.SaveBootstrap()
	s.disableSetupRoutes()
	s.store.RecordAudit(admin.ID, admin.Username, "setup.complete", "system", "init", hubnet.GetClientIP(r), "ok", map[string]any{"db_type": s.store.DBType()})

	plan, _ := s.store.GetPlan(admin.PlanID)
	level, _ := s.store.GetUserLevel(admin.LevelID)
	tok, _ := s.issueJWT(admin)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "ok",
		"setup_required": false,
		"redirect_url":   "/",
		"db_type":        s.store.DBType(),
		"cache_backend":  s.cache.Status().Backend,
		"token":          tok,
		"user":           admin.FillComputed(true),
		"plan":           plan,
		"level":          level,
	})
}

// --- Auth, Captcha, Register & Login ---

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	pub := s.oidc.PublicConfig()
	pub.Enabled = s.isOAuthActive()
	writeJSON(w, http.StatusOK, map[string]any{
		"setup_required":              s.store.IsSetupRequired(s.cfg),
		"allow_public_register":       s.store.GetSettingDefault("allow_public_register", "1") == "1",
		"require_email_verify":        s.store.GetSettingDefault("require_email_verify", "0") == "1",
		"referral_enabled":            s.store.GetSettingDefault("referral_enabled", "1") == "1",
		"welcome_bonus_yuan":          store.UnitsToYuanStr(s.store.GetSettingInt64("welcome_bonus_units", 50000)),
		"oauth":                       pub,
		"allow_new_user_registration": s.isNewUserRegistrationAllowed(),
		"version":                     s.cfg.Version,
	})
}

func (s *Server) handleCaptcha(w http.ResponseWriter, r *http.Request) {
	code, img := hubnet.GenerateStrongCaptcha()
	id := edgeagent.GeneratePrefixedToken("cap_", 10)
	_ = s.cache.SetJSON(r.Context(), "captcha:"+id, map[string]string{"code": strings.ToUpper(code)}, 5*time.Minute)
	writeJSON(w, http.StatusOK, map[string]any{
		"captcha_id": id,
		"token":      id,
		"image":      img,
		"image_data": img,
		"svg":        img,
		"length":     len(code),
	})
}

func (s *Server) verifyCaptcha(r *http.Request, id, answer string) bool {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(answer) == "" {
		return false
	}
	var saved struct {
		Code string `json:"code"`
	}
	ok, err := s.cache.GetJSON(r.Context(), "captcha:"+strings.TrimSpace(id), &saved)
	if err != nil || !ok {
		return false
	}
	_ = s.cache.Delete(r.Context(), "captcha:"+strings.TrimSpace(id))
	return strings.EqualFold(saved.Code, strings.TrimSpace(answer))
}

func (s *Server) handleSendEmailCode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email         string `json:"email"`
		CaptchaID     string `json:"captcha_id"`
		CaptchaCode   string `json:"captcha_code"`
		CaptchaToken  string `json:"captcha_token"`
		CaptchaAnswer string `json:"captcha_answer"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "参数解析失败")
		return
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	if !strings.Contains(email, "@") {
		writeError(w, http.StatusBadRequest, "请输入有效的邮箱地址")
		return
	}
	capID := strings.TrimSpace(body.CaptchaID)
	if capID == "" {
		capID = strings.TrimSpace(body.CaptchaToken)
	}
	capCode := strings.TrimSpace(body.CaptchaCode)
	if capCode == "" {
		capCode = strings.TrimSpace(body.CaptchaAnswer)
	}
	if capID != "" && !s.verifyCaptcha(r, capID, capCode) {
		writeError(w, http.StatusBadRequest, "图形验证码错误或已过期")
		return
	}
	cnt, _ := s.cache.IncrWindow(r.Context(), "email_code_rl:"+email, time.Minute)
	if cnt > 2 {
		writeError(w, http.StatusTooManyRequests, "验证码发送过于频繁，请 1 分钟后再试")
		return
	}
	n, _ := rand.Int(rand.Reader, big.NewInt(900000))
	code := fmt.Sprintf("%06d", n.Int64()+100000)
	_ = s.cache.SetJSON(r.Context(), "email_code:"+email, map[string]string{"code": code}, 10*time.Minute)
	if err := s.notify.SendVerificationEmail(email, code); err != nil {
		writeError(w, http.StatusInternalServerError, "邮件发送失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "sent", "message": "验证码已发送至邮箱"})
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	if s.store.IsSetupRequired(s.cfg) {
		writeError(w, http.StatusBadRequest, "请先完成系统初始化向导")
		return
	}
	if s.store.GetSettingDefault("allow_public_register", "1") != "1" {
		writeError(w, http.StatusForbidden, "当前暂未开放公开注册")
		return
	}
	var body struct {
		Username      string `json:"username"`
		Email         string `json:"email"`
		Password      string `json:"password"`
		InviteCode    string `json:"invite_code"`
		EmailCode     string `json:"email_code"`
		CaptchaID     string `json:"captcha_id"`
		CaptchaCode   string `json:"captcha_code"`
		CaptchaToken  string `json:"captcha_token"`
		CaptchaAnswer string `json:"captcha_answer"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "请求参数无效")
		return
	}
	capID := strings.TrimSpace(body.CaptchaID)
	if capID == "" {
		capID = strings.TrimSpace(body.CaptchaToken)
	}
	capCode := strings.TrimSpace(body.CaptchaCode)
	if capCode == "" {
		capCode = strings.TrimSpace(body.CaptchaAnswer)
	}
	if capID != "" && !s.verifyCaptcha(r, capID, capCode) {
		writeError(w, http.StatusBadRequest, "图形验证码错误或已过期")
		return
	}
	body.Username = strings.TrimSpace(body.Username)
	body.Email = strings.ToLower(strings.TrimSpace(body.Email))
	if len(body.Username) < 3 || len(body.Password) < 6 {
		writeError(w, http.StatusBadRequest, "用户名至少 3 位，密码至少 6 位")
		return
	}
	if s.store.GetSettingDefault("require_email_verify", "0") == "1" {
		var saved struct {
			Code string `json:"code"`
		}
		ok, _ := s.cache.GetJSON(r.Context(), "email_code:"+body.Email, &saved)
		if !ok || !strings.EqualFold(saved.Code, strings.TrimSpace(body.EmailCode)) {
			writeError(w, http.StatusBadRequest, "邮箱验证码无效或已过期")
			return
		}
		_ = s.cache.Delete(r.Context(), "email_code:"+body.Email)
	}

	var inviter *store.User
	if strings.TrimSpace(body.InviteCode) != "" && s.store.GetSettingDefault("referral_enabled", "1") == "1" {
		inviter, _ = s.store.GetUserByInviteCode(body.InviteCode)
	}
	var inviterID int64
	if inviter != nil {
		inviterID = inviter.ID
	}

	welcome := s.store.GetSettingInt64("welcome_bonus_units", 50000)
	u, err := s.store.CreateUser(body.Username, body.Email, body.Password, "user", 1, inviterID, welcome)
	if err != nil {
		writeError(w, http.StatusConflict, "用户名或邮箱已被占用")
		return
	}

	if inviter != nil {
		invBonus := s.store.GetSettingInt64("referral_inviter_bonus_units", 20000)
		eeBonus := s.store.GetSettingInt64("referral_invitee_bonus_units", 10000)
		if invBonus > 0 {
			_, _ = s.store.AdjustUserBalance(inviter.ID, invBonus, "referral_bonus", 0, 0, 0, fmt.Sprintf("邀请好友 %s 注册奖励", u.Username), true)
		}
		if eeBonus > 0 {
			_, _ = s.store.AdjustUserBalance(u.ID, eeBonus, "referral_bonus", 0, 0, 0, fmt.Sprintf("受邀注册奖励 (邀请人 %s)", inviter.Username), true)
		}
		s.store.CreateReferralReward(inviter.ID, u.ID, u.Username, invBonus, eeBonus, "新用户注册双向激励")
		u, _ = s.store.GetUserByID(u.ID)
	}

	s.store.RecordAudit(u.ID, u.Username, "auth.register", "user", fmt.Sprintf("%d", u.ID), hubnet.GetClientIP(r), "ok", map[string]any{"invited_by": inviterID})
	tok, _ := s.issueJWT(u)
	writeJSON(w, http.StatusOK, map[string]any{
		"token": tok,
		"user":  u.FillComputed(true),
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := hubnet.GetClientIP(r)
	if blocked, rem := s.cache.CheckAuthBlock(r.Context(), ip); blocked {
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("登录失败次数过多，请在 %d 秒后重试", rem))
		return
	}
	var body struct {
		Username      string `json:"username"`
		Password      string `json:"password"`
		CaptchaID     string `json:"captcha_id"`
		CaptchaCode   string `json:"captcha_code"`
		CaptchaToken  string `json:"captcha_token"`
		CaptchaAnswer string `json:"captcha_answer"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "参数错误")
		return
	}
	capID := strings.TrimSpace(body.CaptchaID)
	if capID == "" {
		capID = strings.TrimSpace(body.CaptchaToken)
	}
	capCode := strings.TrimSpace(body.CaptchaCode)
	if capCode == "" {
		capCode = strings.TrimSpace(body.CaptchaAnswer)
	}
	if capID != "" && !s.verifyCaptcha(r, capID, capCode) {
		writeError(w, http.StatusBadRequest, "验证码错误或已过期")
		return
	}

	u, err := s.store.GetUserByUsernameOrEmail(strings.TrimSpace(body.Username))
	if err != nil || u == nil || !s.store.VerifyPassword(u, body.Password) {
		s.cache.RecordAuthFailure(r.Context(), ip, 8, 10*time.Minute)
		s.store.RecordAudit(0, body.Username, "auth.login", "user", body.Username, ip, "failed", nil)
		writeError(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	if u.Status != "active" {
		writeError(w, http.StatusForbidden, "账号已被禁用，请联系管理员")
		return
	}
	s.cache.ClearAuthFailures(r.Context(), ip)
	s.store.TouchUserLogin(u.ID)
	s.store.RecordAudit(u.ID, u.Username, "auth.login", "user", fmt.Sprintf("%d", u.ID), ip, "ok", nil)

	tok, _ := s.issueJWT(u)
	writeJSON(w, http.StatusOK, map[string]any{
		"token": tok,
		"user":  u.FillComputed(true),
	})
}

// --- Profile, Referrals & Announcements ---

func (s *Server) handleGetProfile(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	plan, _ := s.store.GetPlan(u.PlanID)
	level, _ := s.store.GetUserLevel(u.LevelID)
	access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
	writeJSON(w, http.StatusOK, map[string]any{
		"user":          u.FillComputed(true),
		"plan":          plan,
		"level":         level,
		"node_count":    s.store.CountUserNodes(u.ID),
		"active_leases": s.store.CountUserActiveLeases(u.ID),
		"hub_url":       access.BaseURL,
		"ws_hub_url":    access.WSBaseURL,
		"mcp_endpoint":  access.BaseURL + "/mcp",
		"cdp_base_url":  access.BaseURL + "/cdp",
	})
}

func (s *Server) handleReferralOverview(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	rewards, _ := s.store.ListReferralRewards(u.ID, 100)
	var totalUnits int64
	for _, rw := range rewards {
		totalUnits += rw.InviterBonusUnits
	}
	access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":             s.store.GetSettingDefault("referral_enabled", "1") == "1",
		"invite_code":         u.InviteCode,
		"invite_url":          fmt.Sprintf("%s/?invite=%s", access.BaseURL, u.InviteCode),
		"inviter_bonus_yuan":  store.UnitsToYuanStr(s.store.GetSettingInt64("referral_inviter_bonus_units", 20000)),
		"invitee_bonus_yuan":  store.UnitsToYuanStr(s.store.GetSettingInt64("referral_invitee_bonus_units", 10000)),
		"total_invited":       len(rewards),
		"total_earned_units":  totalUnits,
		"total_earned_yuan":   store.UnitsToYuanStr(totalUnits),
		"rewards":             rewards,
	})
}

func (s *Server) handleRotateCredentials(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var body struct {
		RotateAPIKey    bool `json:"rotate_api_key"`
		RotateJoinToken bool `json:"rotate_join_token"`
	}
	_ = decodeJSON(r, &body)
	if !body.RotateAPIKey && !body.RotateJoinToken {
		body.RotateAPIKey = true
		body.RotateJoinToken = true
	}
	updated, err := s.store.RotateUserCredentials(u.ID, body.RotateAPIKey, body.RotateJoinToken)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.store.RecordAudit(u.ID, u.Username, "user.rotate_credentials", "user", fmt.Sprintf("%d", u.ID), hubnet.GetClientIP(r), "ok", map[string]any{
		"api_key":    body.RotateAPIKey,
		"join_token": body.RotateJoinToken,
	})
	writeJSON(w, http.StatusOK, map[string]any{"user": updated.FillComputed(true)})
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var body struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "参数错误")
		return
	}
	if !s.store.VerifyPassword(u, body.OldPassword) {
		writeError(w, http.StatusBadRequest, "原密码不正确")
		return
	}
	if len(body.NewPassword) < 6 {
		writeError(w, http.StatusBadRequest, "新密码长度不得少于 6 位")
		return
	}
	if err := s.store.UpdateUserPassword(u.ID, body.NewPassword); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.store.RecordAudit(u.ID, u.Username, "user.change_password", "user", fmt.Sprintf("%d", u.ID), hubnet.GetClientIP(r), "ok", nil)
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "message": "密码修改成功"})
}

func (s *Server) handlePublicAnnouncements(w http.ResponseWriter, r *http.Request) {
	list, _ := s.store.ListAnnouncements(true, true)
	writeJSON(w, http.StatusOK, map[string]any{"announcements": list})
}

func (s *Server) handleUserAnnouncements(w http.ResponseWriter, r *http.Request) {
	list, _ := s.store.ListAnnouncements(true, false)
	writeJSON(w, http.StatusOK, map[string]any{"announcements": list})
}
