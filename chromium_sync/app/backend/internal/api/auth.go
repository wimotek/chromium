package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/wimotek/hubcore/pkg/edgeagent"
	"github.com/wimotek/hubcore/pkg/hubnet"
)

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	setupRequired := s.store.IsSetupRequired(s.cfg)
	_, authed := s.verifyAdminJWT(r.Header.Get("Authorization"))
	cs := s.cache.Status()
	writeJSON(w, http.StatusOK, map[string]any{
		"setup_required": setupRequired,
		"authenticated":  authed,
		"username":       s.store.GetSettingDefault("admin_username", "admin"),
		"db_type":        s.store.DBType(),
		"cache_backend":  cs.Backend,
		"cache_state":    cs.Backend,
	})
}

func (s *Server) handleCaptcha(w http.ResponseWriter, r *http.Request) {
	code, dataURI := hubnet.GenerateStrongCaptcha()
	captchaID := edgeagent.GeneratePrefixedToken("cap_", 12)
	_ = s.cache.SetJSON(r.Context(), "captcha:"+captchaID, map[string]string{"code": code}, 5*time.Minute)

	writeJSON(w, http.StatusOK, map[string]any{
		"captcha_id": captchaID,
		"token":      captchaID,
		"image":      dataURI,
		"image_data": dataURI,
		"svg":        dataURI,
		"length":     len(code),
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := hubnet.GetClientIP(r)
	if blocked, rem := s.cache.CheckAuthBlock(r.Context(), ip); blocked {
		writeError(w, http.StatusTooManyRequests, "Too many failed login attempts, retry later ("+time.Duration(rem*int64(time.Second)).String()+")")
		return
	}

	var req struct {
		Username      string `json:"username"`
		Password      string `json:"password"`
		CaptchaID     string `json:"captcha_id"`
		CaptchaCode   string `json:"captcha_code"`
		CaptchaToken  string `json:"captcha_token"`
		CaptchaAnswer string `json:"captcha_answer"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}

	capID := strings.TrimSpace(req.CaptchaID)
	if capID == "" {
		capID = strings.TrimSpace(req.CaptchaToken)
	}
	capCode := strings.TrimSpace(req.CaptchaCode)
	if capCode == "" {
		capCode = strings.TrimSpace(req.CaptchaAnswer)
	}

	// Verify CAPTCHA if captcha_id / captcha_token was supplied
	if capID != "" {
		var saved struct {
			Code string `json:"code"`
		}
		ok, err := s.cache.GetJSON(r.Context(), "captcha:"+capID, &saved)
		_ = s.cache.Delete(r.Context(), "captcha:"+capID)
		if err != nil || !ok || !strings.EqualFold(capCode, saved.Code) {
			s.cache.RecordAuthFailure(r.Context(), ip, 8, 10*time.Minute)
			writeError(w, http.StatusBadRequest, "验证码错误或已过期")
			return
		}
	}

	if !s.store.VerifyAdminPassword(req.Username, req.Password) {
		s.cache.RecordAuthFailure(r.Context(), ip, 8, 10*time.Minute)
		writeError(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}

	s.cache.ClearAuthFailures(r.Context(), ip)
	token, err := s.issueAdminJWT(strings.TrimSpace(req.Username))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to sign JWT")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": token,
		"token":        token,
		"token_type":   "bearer",
		"username":     strings.TrimSpace(req.Username),
	})
}

func (s *Server) handleGetProfile(w http.ResponseWriter, r *http.Request) {
	access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
	writeJSON(w, http.StatusOK, map[string]any{
		"username":           s.store.GetSettingDefault("admin_username", "admin"),
		"api_key":            s.store.GetSettingDefault("api_key", ""),
		"node_join_token":    s.store.GetSettingDefault("node_join_token", ""),
		"remote_api_enabled": s.store.GetSettingDefault("remote_api_enabled", "1") == "1",
		"hub_url":            access.BaseURL,
		"ws_url":             access.WSBaseURL,
	})
}

func (s *Server) handleUpdateProfile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username        string `json:"username"`
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
		RegenerateKey   bool   `json:"regenerate_api_key"`
		APIKey          string `json:"api_key"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}

	curUser := s.store.GetSettingDefault("admin_username", "admin")
	if req.NewPassword != "" {
		if req.CurrentPassword != "" && !s.store.VerifyAdminPassword(curUser, req.CurrentPassword) {
			writeError(w, http.StatusBadRequest, "当前密码不正确")
			return
		}
		targetUser := strings.TrimSpace(req.Username)
		if targetUser == "" {
			targetUser = curUser
		}
		if err := s.store.SetAdminCredentials(targetUser, req.NewPassword); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	} else if strings.TrimSpace(req.Username) != "" {
		_ = s.store.SetSetting("admin_username", strings.TrimSpace(req.Username))
	}

	if req.RegenerateKey {
		_ = s.store.SetSetting("api_key", edgeagent.GeneratePrefixedToken("wmtk_api_", 20))
	} else if strings.TrimSpace(req.APIKey) != "" {
		_ = s.store.SetSetting("api_key", strings.TrimSpace(req.APIKey))
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"success":  true,
		"username": s.store.GetSettingDefault("admin_username", "admin"),
		"api_key":  s.store.GetSettingDefault("api_key", ""),
	})
}
