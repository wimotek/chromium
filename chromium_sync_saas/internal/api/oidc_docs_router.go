package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/wimotek/chromium-sync-saas/internal/store"
	"github.com/wimotek/hubcore/pkg/aidocs"
	"github.com/wimotek/hubcore/pkg/cache"
	"github.com/wimotek/hubcore/pkg/cdprouter"
	"github.com/wimotek/hubcore/pkg/hubnet"
	"github.com/wimotek/hubcore/pkg/oidcauth"
)

const saasOIDCNonceCookie = "wmtk_saas_oidc_nonce"

func (s *Server) buildOIDCConfigFromStore() oidcauth.Config {
	issuer := strings.TrimSpace(s.store.GetSettingDefault("oauth_issuer", ""))
	if issuer == "" {
		issuer = s.cfg.OAuthIssuer
	}
	clientID := strings.TrimSpace(s.store.GetSettingDefault("oauth_client_id", ""))
	if clientID == "" {
		clientID = s.cfg.OAuthClientID
	}
	clientSecret := strings.TrimSpace(s.store.GetSettingDefault("oauth_client_secret", ""))
	if clientSecret == "" {
		clientSecret = s.cfg.OAuthClientSecret
	}
	redirectURI := strings.TrimSpace(s.store.GetSettingDefault("oauth_redirect_uri", ""))
	if redirectURI == "" {
		redirectURI = s.cfg.OAuthRedirectURI
	}
	allowRegStr := s.store.GetSettingDefault("allow_new_user_registration", "")
	allowReg := s.cfg.OAuthAllowRegister
	if allowRegStr != "" {
		allowReg = allowRegStr == "1" || strings.EqualFold(allowRegStr, "true")
	}
	return oidcauth.Config{
		Issuer:                   issuer,
		ClientID:                 clientID,
		ClientSecret:             clientSecret,
		RedirectURI:              redirectURI,
		AllowNewUserRegistration: allowReg,
	}
}

func (s *Server) oauthParamsComplete(cfg oidcauth.Config) bool {
	return strings.TrimSpace(cfg.Issuer) != "" &&
		strings.TrimSpace(cfg.ClientID) != "" &&
		strings.TrimSpace(cfg.ClientSecret) != "" &&
		strings.TrimSpace(cfg.RedirectURI) != ""
}

func (s *Server) isOAuthActive() bool {
	if !s.oauthParamsComplete(s.oidc.Config()) {
		return false
	}
	if s.store.GetSettingDefault("oauth_test_ok", "0") != "1" {
		return false
	}
	return s.store.GetSettingDefault("oauth_enabled", "0") == "1"
}

func (s *Server) isNewUserRegistrationAllowed() bool {
	v := s.store.GetSettingDefault("allow_new_user_registration", "")
	if v == "" {
		return s.cfg.OAuthAllowRegister
	}
	return v == "1" || strings.EqualFold(v, "true")
}

func (s *Server) buildRouterConfigFromStore() cdprouter.Config {
	def := cdprouter.DefaultConfig()
	stratRaw := s.store.GetSettingDefault("router_default_strategy", s.cfg.RouterStrategy)
	def.DefaultStrategy = cdprouter.ParseStrategy(stratRaw, cdprouter.StrategyHealthFirst)
	if n, err := strconv.Atoi(s.store.GetSettingDefault("router_failure_threshold", strconv.Itoa(s.cfg.RouterFailThresh))); err == nil && n > 0 {
		def.FailureThreshold = n
	}
	if n, err := strconv.Atoi(s.store.GetSettingDefault("router_open_cooldown_sec", strconv.Itoa(s.cfg.RouterCooldownSec))); err == nil && n > 0 {
		def.OpenCooldown = time.Duration(n) * time.Second
	}
	if n, err := strconv.Atoi(s.store.GetSettingDefault("router_probe_timeout_sec", strconv.Itoa(s.cfg.RouterProbeTimeout))); err == nil && n > 0 {
		def.ProbeTimeout = time.Duration(n) * time.Second
	}
	if n, err := strconv.Atoi(s.store.GetSettingDefault("router_sticky_ttl_min", strconv.Itoa(s.cfg.RouterStickyTTLMin))); err == nil && n > 0 {
		def.StickyTTL = time.Duration(n) * time.Minute
	}
	def.EnablePreProbe = s.store.GetSettingDefault("router_enable_pre_probe", "1") == "1"
	def.EnableCircuit = s.store.GetSettingDefault("router_enable_circuit", "1") == "1"
	def.EnableStickiness = s.store.GetSettingDefault("router_enable_stickiness", "1") == "1"
	return def
}

func (s *Server) isHTTPSRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// --- wimotek/Oauth Unified SSO (OIDC 1.0 + PKCE S256) ---

func (s *Server) handleOIDCLogin(w http.ResponseWriter, r *http.Request) {
	oidcauth.SetNoStoreHeaders(w)
	if !s.isOAuthActive() {
		http.Redirect(w, r, "/?oauth_error=oauth_not_enabled", http.StatusFound)
		return
	}

	returnTo := oidcauth.SanitizeReturnTo(r.URL.Query().Get("returnTo"))
	prompt := strings.TrimSpace(r.URL.Query().Get("prompt"))
	if prompt == "" {
		prompt = "login"
	}

	state := oidcauth.GenerateRandomToken(24)
	browserNonce := oidcauth.GenerateRandomToken(24)
	oidcNonce := oidcauth.GenerateRandomToken(24)
	pkce := oidcauth.GeneratePKCE()

	sp := oidcauth.StatePayload{
		NonceHash:    oidcauth.HashSHA256Hex(browserNonce),
		OIDCNonce:    oidcNonce,
		CodeVerifier: pkce.Verifier,
		ReturnTo:     returnTo,
		CreatedAt:    time.Now().Unix(),
	}
	if err := s.cache.SetJSON(r.Context(), "oidc_state:"+state, sp, oidcauth.StateTTL); err != nil {
		http.Redirect(w, r, "/?oauth_error=cache_unavailable", http.StatusFound)
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     saasOIDCNonceCookie,
		Value:    browserNonce,
		Path:     "/",
		MaxAge:   int(oidcauth.StateTTL.Seconds()),
		HttpOnly: true,
		Secure:   s.isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
	})

	authURL, err := s.oidc.BuildAuthorizationURL(r.Context(), state, oidcNonce, pkce.Challenge, prompt, true)
	if err != nil {
		http.Redirect(w, r, "/?oauth_error="+url.QueryEscape(err.Error()), http.StatusFound)
		return
	}
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	oidcauth.SetNoStoreHeaders(w)
	if errMsg := strings.TrimSpace(r.URL.Query().Get("error")); errMsg != "" {
		desc := strings.TrimSpace(r.URL.Query().Get("error_description"))
		if desc == "" {
			desc = errMsg
		}
		http.Redirect(w, r, "/?oauth_error="+url.QueryEscape(desc), http.StatusFound)
		return
	}

	code := strings.TrimSpace(r.URL.Query().Get("code"))
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	if code == "" || state == "" {
		http.Redirect(w, r, "/?oauth_error=missing_code_or_state", http.StatusFound)
		return
	}

	var sp oidcauth.StatePayload
	ok, err := s.cache.GetAndDeleteJSON(r.Context(), "oidc_state:"+state, &sp)
	if err != nil || !ok {
		http.Redirect(w, r, "/?oauth_error=invalid_or_expired_state", http.StatusFound)
		return
	}

	cookie, err := r.Cookie(saasOIDCNonceCookie)
	http.SetCookie(w, &http.Cookie{
		Name:     saasOIDCNonceCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
	if err != nil || !oidcauth.VerifyNonceHash(cookie.Value, sp.NonceHash) {
		http.Redirect(w, r, "/?oauth_error=nonce_mismatch", http.StatusFound)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	tokens, err := s.oidc.ExchangeCode(ctx, code, sp.CodeVerifier)
	if err != nil {
		http.Redirect(w, r, "/?oauth_error="+url.QueryEscape(err.Error()), http.StatusFound)
		return
	}
	profile, err := s.oidc.VerifyAndExtractProfile(ctx, tokens, sp.OIDCNonce)
	if err != nil {
		http.Redirect(w, r, "/?oauth_error="+url.QueryEscape(err.Error()), http.StatusFound)
		return
	}

	// 1. Existing bound OIDC identity -> issue JWT directly
	if identity, _ := s.store.GetOAuthIdentity(profile.Provider, profile.Sub); identity != nil {
		u, _ := s.store.GetUserByID(identity.UserID)
		if u == nil {
			http.Redirect(w, r, "/?oauth_error=linked_user_missing", http.StatusFound)
			return
		}
		if u.Status != "active" {
			http.Redirect(w, r, "/?oauth_error=account_suspended", http.StatusFound)
			return
		}
		s.store.TouchUserLogin(u.ID)
		s.store.RecordAudit(u.ID, u.Username, "auth.oidc_login", "user", strconv.FormatInt(u.ID, 10), hubnet.GetClientIP(r), "ok", map[string]any{"provider": profile.Provider})
		jwtTok, err := s.issueJWT(u)
		if err != nil {
			http.Redirect(w, r, "/?oauth_error=jwt_sign_failed", http.StatusFound)
			return
		}
		target := oidcauth.SanitizeReturnTo(sp.ReturnTo)
		sep := "?"
		if strings.Contains(target, "?") {
			sep = "&"
		}
		http.Redirect(w, r, target+sep+"oauth_token="+url.QueryEscape(jwtTok), http.StatusFound)
		return
	}

	// 2. First-time OIDC login -> store verified profile in single-use cache (10m TTL) for bind/register screen
	pendingToken := oidcauth.GenerateRandomToken(24)
	pending := oidcauth.PendingLinkPayload{
		Profile:   *profile,
		ReturnTo:  sp.ReturnTo,
		CreatedAt: time.Now().Unix(),
	}
	if err := s.cache.SetJSON(r.Context(), "oidc_pending:"+pendingToken, pending, oidcauth.PendingProfileTTL); err != nil {
		http.Redirect(w, r, "/?oauth_error=pending_cache_failed", http.StatusFound)
		return
	}
	http.Redirect(w, r, "/?oauth_pending="+url.QueryEscape(pendingToken), http.StatusFound)
}

func (s *Server) handleOIDCPending(w http.ResponseWriter, r *http.Request) {
	oidcauth.SetNoStoreHeaders(w)
	tok := strings.TrimSpace(r.URL.Query().Get("token"))
	if tok == "" {
		writeError(w, http.StatusBadRequest, "缺少 pending token")
		return
	}
	var p oidcauth.PendingLinkPayload
	ok, err := s.cache.GetJSON(r.Context(), "oidc_pending:"+tok, &p)
	if err != nil || !ok {
		writeError(w, http.StatusNotFound, "OIDC 登录状态已过期或已使用，请重新登录")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"provider":                    p.Profile.Provider,
		"email":                       p.Profile.Email,
		"name":                        p.Profile.Name,
		"username":                    p.Profile.Username,
		"allow_new_user_registration": s.isNewUserRegistrationAllowed(),
		"return_to":                   p.ReturnTo,
	})
}

func (s *Server) handleOIDCBind(w http.ResponseWriter, r *http.Request) {
	oidcauth.SetNoStoreHeaders(w)
	var req struct {
		PendingToken string `json:"pending_token"`
		Username     string `json:"username"`
		Password     string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求参数无效")
		return
	}
	u, err := s.store.GetUserByUsernameOrEmail(strings.TrimSpace(req.Username))
	if err != nil || u == nil || !s.store.VerifyPassword(u, req.Password) {
		writeError(w, http.StatusUnauthorized, "本地用户名或密码错误")
		return
	}
	if u.Status != "active" {
		writeError(w, http.StatusForbidden, "账号已被禁用")
		return
	}
	var p oidcauth.PendingLinkPayload
	ok, err := s.cache.GetAndDeleteJSON(r.Context(), "oidc_pending:"+strings.TrimSpace(req.PendingToken), &p)
	if err != nil || !ok {
		writeError(w, http.StatusGone, "OIDC 登录凭证已过期或已使用")
		return
	}
	if err := s.store.LinkOAuthIdentity(u.ID, p.Profile.Provider, p.Profile.Sub, p.Profile.Email); err != nil {
		writeError(w, http.StatusConflict, "该统一登录身份已被其他账号绑定")
		return
	}
	s.store.TouchUserLogin(u.ID)
	s.store.RecordAudit(u.ID, u.Username, "auth.oidc_bind", "user", strconv.FormatInt(u.ID, 10), hubnet.GetClientIP(r), "ok", map[string]any{"provider": p.Profile.Provider})
	tok, _ := s.issueJWT(u)
	writeJSON(w, http.StatusOK, map[string]any{
		"token":     tok,
		"user":      u.FillComputed(true),
		"return_to": p.ReturnTo,
	})
}

func (s *Server) handleOIDCRegister(w http.ResponseWriter, r *http.Request) {
	oidcauth.SetNoStoreHeaders(w)
	// Hard backend enforcement when admin disables new user registration
	if !s.isNewUserRegistrationAllowed() {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"error":  "registration_disabled",
			"detail": "管理员已关闭新用户注册，请绑定已有本地账号或联系管理员。",
		})
		return
	}
	var req struct {
		PendingToken string `json:"pending_token"`
		Username     string `json:"username"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求参数无效")
		return
	}
	var p oidcauth.PendingLinkPayload
	ok, err := s.cache.GetJSON(r.Context(), "oidc_pending:"+strings.TrimSpace(req.PendingToken), &p)
	if err != nil || !ok {
		writeError(w, http.StatusGone, "OIDC 登录凭证已过期或已使用")
		return
	}
	if p.Profile.Email != "" {
		if dup, _ := s.store.GetUserByEmail(p.Profile.Email); dup != nil {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":  "email_already_exists",
				"detail": "该邮箱已被本地账号占用，请切换为「绑定已有账号」。",
			})
			return
		}
	}
	username := strings.TrimSpace(req.Username)
	if username == "" {
		username = p.Profile.Username
	}
	// Consume pending token strictly after duplicate-email preflight
	if ok, err := s.cache.GetAndDeleteJSON(r.Context(), "oidc_pending:"+strings.TrimSpace(req.PendingToken), &p); err != nil || !ok {
		writeError(w, http.StatusGone, "OIDC 登录凭证已过期或已使用")
		return
	}
	welcome := s.store.GetSettingInt64("welcome_bonus_units", 50000)
	u, err := s.store.CreateOAuthUser(username, p.Profile.Email, 1, welcome)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":  "account_conflict",
			"detail": "用户名或邮箱已被占用，请更换用户名或绑定已有账号。",
		})
		return
	}
	if err := s.store.LinkOAuthIdentity(u.ID, p.Profile.Provider, p.Profile.Sub, p.Profile.Email); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.store.TouchUserLogin(u.ID)
	s.store.RecordAudit(u.ID, u.Username, "auth.oidc_register", "user", strconv.FormatInt(u.ID, 10), hubnet.GetClientIP(r), "ok", map[string]any{"provider": p.Profile.Provider})
	tok, _ := s.issueJWT(u)
	writeJSON(w, http.StatusOK, map[string]any{
		"token":     tok,
		"user":      u.FillComputed(true),
		"return_to": p.ReturnTo,
	})
}

func (s *Server) handleOIDCLogout(w http.ResponseWriter, r *http.Request) {
	oidcauth.SetNoStoreHeaders(w)
	http.SetCookie(w, &http.Cookie{
		Name:     saasOIDCNonceCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
	access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
	postLogout := access.BaseURL + "/"
	if s.isOAuthActive() {
		ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
		defer cancel()
		if sloURL := s.oidc.BuildEndSessionURL(ctx, postLogout, ""); sloURL != "" {
			if r.Method == http.MethodPost {
				writeJSON(w, http.StatusOK, map[string]any{"success": true, "logout_url": sloURL})
				return
			}
			http.Redirect(w, r, sloURL, http.StatusFound)
			return
		}
	}
	if r.Method == http.MethodPost {
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "logout_url": "/"})
		return
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

// --- Admin OAuth Settings & Unlink ---

func (s *Server) oauthAdminSnapshot() map[string]any {
	cfg := s.oidc.Config()
	pub := s.oidc.PublicConfig()
	configured := s.oauthParamsComplete(cfg)
	testOK := s.store.GetSettingDefault("oauth_test_ok", "0") == "1"
	active := s.isOAuthActive()
	pub.Enabled = active
	return map[string]any{
		"oauth_issuer":                pub.Issuer,
		"oauth_client_id":             pub.ClientID,
		"has_client_secret":           pub.HasClientSecret,
		"oauth_redirect_uri":          pub.RedirectURI,
		"allow_new_user_registration": s.isNewUserRegistrationAllowed(),
		"configured":                  configured,
		"test_ok":                     testOK,
		"test_at":                     s.store.GetSettingDefault("oauth_test_at", ""),
		"test_message":                s.store.GetSettingDefault("oauth_test_msg", ""),
		"oauth_enabled":               s.store.GetSettingDefault("oauth_enabled", "0") == "1",
		"enabled":                     active,
		"discovery_url":               pub.DiscoveryURL,
		"discovery_cached":            pub.DiscoveryCached,
		"end_session_endpoint":        pub.EndSessionEndpoint,
	}
}

func (s *Server) handleAdminGetOAuthSettings(w http.ResponseWriter, r *http.Request) {
	oidcauth.SetNoStoreHeaders(w)
	writeJSON(w, http.StatusOK, s.oauthAdminSnapshot())
}

func (s *Server) handleAdminTestOAuth(w http.ResponseWriter, r *http.Request) {
	oidcauth.SetNoStoreHeaders(w)
	admin := currentUser(r)
	var req struct {
		Issuer       string `json:"oauth_issuer"`
		ClientID     string `json:"oauth_client_id"`
		ClientSecret string `json:"oauth_client_secret"`
		KeepSecret   bool   `json:"keep_client_secret"`
		RedirectURI  string `json:"oauth_redirect_uri"`
	}
	_ = decodeJSON(r, &req)

	cur := s.oidc.Config()
	issuer := strings.TrimRight(strings.TrimSpace(req.Issuer), "/")
	if issuer == "" {
		issuer = cur.Issuer
	}
	clientID := strings.TrimSpace(req.ClientID)
	if clientID == "" {
		clientID = cur.ClientID
	}
	secret := strings.TrimSpace(req.ClientSecret)
	if (req.KeepSecret || secret == "") && cur.ClientSecret != "" {
		secret = cur.ClientSecret
	}
	redirectURI := strings.TrimSpace(req.RedirectURI)
	if redirectURI == "" {
		redirectURI = cur.RedirectURI
	}

	if issuer == "" || clientID == "" || secret == "" || redirectURI == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"message": "请先完整填写 OAUTH_ISSUER、OAUTH_CLIENT_ID、OAUTH_CLIENT_SECRET、OAUTH_REDIRECT_URI 四项参数后再测试",
		})
		return
	}
	if ru, err := url.Parse(redirectURI); err != nil || (ru.Scheme != "https" && ru.Scheme != "http") || ru.Host == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"message": "OAUTH_REDIRECT_URI 格式无效，请填写完整的 http(s):// 回调地址",
		})
		return
	}

	testClient := oidcauth.NewClient(oidcauth.Config{
		Issuer:       issuer,
		ClientID:     clientID,
		ClientSecret: secret,
		RedirectURI:  redirectURI,
	})
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	doc, latencyMs, err := testClient.TestDiscovery(ctx)
	nowStr := time.Now().Format(time.RFC3339)
	if err != nil {
		if issuer == cur.Issuer && clientID == cur.ClientID && secret == cur.ClientSecret && redirectURI == cur.RedirectURI {
			_ = s.store.SetSetting("oauth_test_ok", "0")
			_ = s.store.SetSetting("oauth_test_at", nowStr)
			_ = s.store.SetSetting("oauth_test_msg", err.Error())
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         false,
			"latency_ms": latencyMs,
			"message":    err.Error(),
		})
		return
	}

	// Persist verified parameters so enabling right after test works smoothly
	msg := fmt.Sprintf("OIDC 发现端点连通正常（%dms）", latencyMs)
	_ = s.store.SetSetting("oauth_issuer", issuer)
	_ = s.store.SetSetting("oauth_client_id", clientID)
	_ = s.store.SetSetting("oauth_client_secret", secret)
	_ = s.store.SetSetting("oauth_redirect_uri", redirectURI)
	_ = s.store.SetSetting("oauth_test_ok", "1")
	_ = s.store.SetSetting("oauth_test_at", nowStr)
	_ = s.store.SetSetting("oauth_test_msg", msg)
	s.oidc.UpdateConfig(s.buildOIDCConfigFromStore())
	s.store.RecordAudit(admin.ID, admin.Username, "admin.test_oauth", "system", "oauth", hubnet.GetClientIP(r), "ok", map[string]any{"issuer": issuer, "latency_ms": latencyMs})

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                     true,
		"latency_ms":             latencyMs,
		"message":                msg,
		"discovery_url":          issuer + "/.well-known/openid-configuration",
		"authorization_endpoint": doc.AuthorizationEndpoint,
		"token_endpoint":         doc.TokenEndpoint,
		"jwks_uri":               doc.JWKSURI,
		"end_session_endpoint":   doc.EndSessionEndpoint,
		"oauth":                  s.oauthAdminSnapshot(),
	})
}

func (s *Server) handleAdminUpdateOAuthSettings(w http.ResponseWriter, r *http.Request) {
	oidcauth.SetNoStoreHeaders(w)
	admin := currentUser(r)
	var req struct {
		Issuer                   string `json:"oauth_issuer"`
		ClientID                 string `json:"oauth_client_id"`
		ClientSecret             string `json:"oauth_client_secret"`
		KeepSecret               bool   `json:"keep_client_secret"`
		RedirectURI              string `json:"oauth_redirect_uri"`
		OAuthEnabled             *bool  `json:"oauth_enabled"`
		AllowNewUserRegistration *bool  `json:"allow_new_user_registration"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "参数解析失败")
		return
	}
	cur := s.oidc.Config()
	newIssuer := strings.TrimRight(strings.TrimSpace(req.Issuer), "/")
	newClientID := strings.TrimSpace(req.ClientID)
	secret := strings.TrimSpace(req.ClientSecret)
	if req.KeepSecret && secret == "" {
		secret = cur.ClientSecret
	}
	newRedirectURI := strings.TrimSpace(req.RedirectURI)

	paramsChanged := newIssuer != cur.Issuer ||
		newClientID != cur.ClientID ||
		secret != cur.ClientSecret ||
		newRedirectURI != cur.RedirectURI

	_ = s.store.SetSetting("oauth_issuer", newIssuer)
	_ = s.store.SetSetting("oauth_client_id", newClientID)
	_ = s.store.SetSetting("oauth_client_secret", secret)
	_ = s.store.SetSetting("oauth_redirect_uri", newRedirectURI)

	if paramsChanged {
		_ = s.store.SetSetting("oauth_test_ok", "0")
		_ = s.store.SetSetting("oauth_enabled", "0")
		_ = s.store.SetSetting("oauth_test_msg", "配置已变更，请重新测试连通性后再正式启用")
	}

	if req.AllowNewUserRegistration != nil {
		if *req.AllowNewUserRegistration {
			_ = s.store.SetSetting("allow_new_user_registration", "1")
		} else {
			_ = s.store.SetSetting("allow_new_user_registration", "0")
		}
	}

	s.oidc.UpdateConfig(s.buildOIDCConfigFromStore())

	if req.OAuthEnabled != nil {
		if *req.OAuthEnabled {
			if !s.oauthParamsComplete(s.oidc.Config()) {
				_ = s.store.SetSetting("oauth_enabled", "0")
				writeError(w, http.StatusBadRequest, "请先完整填写 4 项 OAuth 参数并测试连通性通过后再启用")
				return
			}
			if s.store.GetSettingDefault("oauth_test_ok", "0") != "1" {
				_ = s.store.SetSetting("oauth_enabled", "0")
				writeError(w, http.StatusBadRequest, "请先点击「测试连通性」且测试通过后，才能正式启用统一身份登录")
				return
			}
			_ = s.store.SetSetting("oauth_enabled", "1")
		} else {
			_ = s.store.SetSetting("oauth_enabled", "0")
		}
	}

	snap := s.oauthAdminSnapshot()
	s.store.RecordAudit(admin.ID, admin.Username, "admin.update_oauth", "system", "oauth", hubnet.GetClientIP(r), "ok", map[string]any{
		"issuer":                      newIssuer,
		"oauth_enabled":               snap["enabled"],
		"allow_new_user_registration": s.isNewUserRegistrationAllowed(),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"oauth":   snap,
	})
}

func (s *Server) handleAdminUnlinkUserOAuth(w http.ResponseWriter, r *http.Request) {
	admin := currentUser(r)
	uid, ok := pathID(r, "uid")
	if !ok {
		writeError(w, http.StatusBadRequest, "无效用户 ID")
		return
	}
	provider := strings.TrimSpace(r.PathValue("provider"))
	sub := strings.TrimSpace(r.PathValue("sub"))
	if provider == "" || sub == "" {
		writeError(w, http.StatusBadRequest, "缺少 provider 或 sub")
		return
	}
	u, _ := s.store.GetUserByID(uid)
	if u == nil {
		writeError(w, http.StatusNotFound, "用户不存在")
		return
	}
	// Lockout safeguard: refuse to remove the user's sole remaining login method.
	idCount := s.store.CountOAuthIdentitiesByUser(uid)
	if u.PasswordHash == "" && idCount <= 1 {
		writeError(w, http.StatusConflict, "无法解绑：该用户尚未设置本地密码，这是其唯一的登录方式")
		return
	}
	if err := s.store.UnlinkOAuthIdentity(uid, provider, sub); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.store.RecordAudit(admin.ID, admin.Username, "admin.unlink_oauth", "user", strconv.FormatInt(uid, 10), hubnet.GetClientIP(r), "ok", map[string]any{"provider": provider, "sub": sub})
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

// --- Upgraded Redis Cache Admin API ---

type saasRedisPayload struct {
	Mode          string `json:"mode"`
	ReconnectOnly bool   `json:"reconnect_only"`
	UseCurrent    bool   `json:"use_current"`
	RedisURL      string `json:"redis_url"`
	Host          string `json:"redis_host"`
	Port          int    `json:"redis_port"`
	DB            int    `json:"redis_db"`
	Username      string `json:"redis_username"`
	Password      string `json:"redis_password"`
	KeepPassword  bool   `json:"keep_password"`
	ClearPassword bool   `json:"clear_password"`
	TLS           bool   `json:"redis_tls"`
	KeyPrefix     string `json:"key_prefix"`
}

func (s *Server) resolveSaaSRedisPayload(req saasRedisPayload) (string, string) {
	prefix := strings.TrimSpace(req.KeyPrefix)
	if prefix == "" {
		prefix = s.cache.CurrentKeyPrefix()
	}
	if strings.EqualFold(req.Mode, "sqlite_cache") || strings.EqualFold(req.Mode, "sqlite") {
		return "", prefix
	}
	if raw := strings.TrimSpace(req.RedisURL); raw != "" {
		return raw, prefix
	}
	if strings.TrimSpace(req.Host) != "" {
		pw := req.Password
		if req.ClearPassword {
			pw = ""
		} else if req.KeepPassword && pw == "" {
			pw = s.cache.CurrentPassword()
		}
		return cache.BuildRedisURL(cache.RedisParams{
			Host:      req.Host,
			Port:      req.Port,
			DB:        req.DB,
			Username:  req.Username,
			Password:  pw,
			TLS:       req.TLS,
			KeyPrefix: prefix,
		}), prefix
	}
	if req.UseCurrent {
		return s.cache.CurrentRedisURL(), prefix
	}
	return "", prefix
}

func (s *Server) handleCacheStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.cache.Status())
}

func (s *Server) handleCacheTest(w http.ResponseWriter, r *http.Request) {
	var body saasRedisPayload
	_ = decodeJSON(r, &body)
	targetURL, _ := s.resolveSaaSRedisPayload(body)
	if targetURL == "" && body.UseCurrent {
		targetURL = s.cache.CurrentRedisURL()
	}
	ok, msg, latency, info := s.cache.TestTargetDetailed(targetURL)
	if ok && targetURL != "" {
		msg = fmt.Sprintf("PONG · Redis 连通正常（%dms）", latency)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         ok,
		"message":    msg,
		"latency_ms": latency,
		"redis_info": info,
	})
}

func (s *Server) handleCacheReload(w http.ResponseWriter, r *http.Request) {
	var body saasRedisPayload
	_ = decodeJSON(r, &body)
	if body.ReconnectOnly {
		st := s.cache.Reconnect()
		msg := "已完成 Redis 重连探测"
		if st.RedisHealthy {
			msg = "Redis 已恢复连接"
		} else if st.LastError != "" {
			msg = "Redis 重连失败（仍使用 SQLite WAL 兜底）：" + st.LastError
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       st.RedisHealthy,
			"success":  true,
			"degraded": st.Degraded,
			"message":  msg,
			"cache":    st,
			"status":   st,
		})
		return
	}
	targetURL, prefix := s.resolveSaaSRedisPayload(body)
	s.cfg.Bootstrap.RedisURL = targetURL
	s.cfg.Bootstrap.RedisKeyPrefix = prefix
	_ = s.cfg.SaveBootstrap()
	st := s.cache.ReloadConfig(targetURL, prefix, "bootstrap")
	ok := true
	msg := "缓存后端已热切换并保存"
	if targetURL == "" {
		msg = "已切换为内置 SQLite WAL Cache 并保存"
	} else if st.RedisHealthy {
		msg = "已切换至 Redis 高速缓存并保存"
	} else {
		ok = false
		msg = "Redis 连接异常，已自动回退 SQLite WAL Cache：" + st.LastError
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       ok,
		"success":  true,
		"degraded": st.Degraded,
		"message":  msg,
		"cache":    st,
		"status":   st,
	})
}

func (s *Server) handleCacheReconnect(w http.ResponseWriter, r *http.Request) {
	st := s.cache.Reconnect()
	msg := "已完成 Redis 重连探测"
	if st.RedisHealthy {
		msg = "Redis 已恢复连接"
	} else if st.LastError != "" {
		msg = "Redis 重连失败：" + st.LastError
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       st.RedisHealthy,
		"success":  true,
		"degraded": st.Degraded,
		"message":  msg,
		"cache":    st,
		"status":   st,
	})
}

func (s *Server) handleCacheFlush(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SubPrefix string `json:"sub_prefix"`
	}
	_ = decodeJSON(r, &body)
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	removed, err := s.cache.FlushPrefix(ctx, strings.TrimSpace(body.SubPrefix))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	st := s.cache.Status()
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "removed_keys": removed, "cache": st, "status": st})
}

// --- Dual-Mode CDP Routing & Unified Gateway (Tenant-Scoped) ---

func (s *Server) extractSessionID(r *http.Request) string {
	if sid := strings.TrimSpace(r.Header.Get("Mcp-Session-Id")); sid != "" {
		return sid
	}
	if sid := strings.TrimSpace(r.Header.Get("X-Session-Id")); sid != "" {
		return sid
	}
	return strings.TrimSpace(r.URL.Query().Get("session_id"))
}

func (s *Server) tenantCandidates(u *store.User, scopeFilter, groupFilter string) ([]cdprouter.Candidate, map[int64]*store.Node, map[int64]*store.NodeLease) {
	cands := make([]cdprouter.Candidate, 0)
	nodeMap := make(map[int64]*store.Node)
	leaseMap := make(map[int64]*store.NodeLease)

	scopeFilter = normalizeNodeScope(scopeFilter)

	if scopeFilter == "all" || scopeFilter == "owned" {
		own, _ := s.store.ListNodes(u.ID)
		for i := range own {
			n := own[i]
			if n.Enabled != 1 || n.APIEnabled != 1 || strings.EqualFold(n.ClientType, "android") {
				continue
			}
			if groupFilter != "" && n.GroupName != groupFilter {
				continue
			}
			nc := n
			nodeMap[n.ID] = &nc
			cands = append(cands, cdprouter.Candidate{
				ID:          n.ID,
				Name:        n.Name,
				GroupName:   n.GroupName,
				Online:      s.tunnel.IsConnected(n.ID),
				Weight:      1,
				ActiveConns: n.ActiveCDPStreams,
			})
		}
	}

	if scopeFilter == "all" || scopeFilter == "leased" {
		leases, _ := s.store.ListLeases(u.ID, true)
		allNodes, _ := s.store.ListNodes(0)
		byID := make(map[int64]*store.Node, len(allNodes))
		for i := range allNodes {
			nc := allNodes[i]
			byID[nc.ID] = &nc
		}
		for i := range leases {
			l := leases[i]
			if l.BuyerID != u.ID {
				continue
			}
			if _, exists := nodeMap[l.NodeID]; exists {
				continue
			}
			n := byID[l.NodeID]
			if n == nil || n.Enabled != 1 || n.APIEnabled != 1 || strings.EqualFold(n.ClientType, "android") {
				continue
			}
			lc := l
			nodeMap[n.ID] = n
			leaseMap[n.ID] = &lc
			cands = append(cands, cdprouter.Candidate{
				ID:          n.ID,
				Name:        n.ShareTitle,
				GroupName:   "leased",
				Online:      s.tunnel.IsConnected(n.ID),
				Weight:      1,
				ActiveConns: n.ActiveCDPStreams,
			})
		}
	}

	return cands, nodeMap, leaseMap
}

func (s *Server) probeTenantNode() cdprouter.ProbeFunc {
	return func(ctx context.Context, cand cdprouter.Candidate) (int64, error) {
		start := time.Now()
		if _, err := s.tunnel.SendCommand(ctx, cand.ID, "get_version", nil, 3*time.Second); err != nil {
			return 0, err
		}
		return time.Since(start).Milliseconds(), nil
	}
}

func (s *Server) setRoutingHeaders(w http.ResponseWriter, res *cdprouter.SelectResult) {
	if res == nil {
		return
	}
	w.Header().Set("X-CDP-Node-Id", strconv.FormatInt(res.Node.ID, 10))
	w.Header().Set("X-CDP-Strategy", string(res.StrategyUsed))
	w.Header().Set("X-CDP-Sticky-Hit", strconv.FormatBool(res.StickyHit))
	w.Header().Set("X-CDP-Circuit-State", res.CircuitState)
	if res.FailoverFrom > 0 {
		w.Header().Set("X-CDP-Failover-From", strconv.FormatInt(res.FailoverFrom, 10))
		w.Header().Set("X-CDP-Session-Reset", strconv.FormatBool(res.SessionReset))
	}
}

func (s *Server) selectTenantNode(ctx context.Context, u *store.User, scopeFilter, groupFilter, strategyRaw, sessionID string, preferredID int64, allowFailover bool) (*store.Node, *store.NodeLease, *cdprouter.SelectResult, error) {
	cands, nodeMap, leaseMap := s.tenantCandidates(u, scopeFilter, groupFilter)
	scope := fmt.Sprintf("tenant:%d:%s", u.ID, groupFilter)
	res, err := s.router.Select(ctx, cdprouter.SelectRequest{
		Scope:         scope,
		SessionID:     sessionID,
		Strategy:      cdprouter.ParseStrategy(strategyRaw, s.router.Config().DefaultStrategy),
		Candidates:    cands,
		PreferredID:   preferredID,
		AllowFailover: allowFailover,
		ProbeFn:       s.probeTenantNode(),
	})
	if err != nil {
		return nil, nil, nil, err
	}
	return nodeMap[res.Node.ID], leaseMap[res.Node.ID], res, nil
}

func (s *Server) handleRouterStatus(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	cands, _, _ := s.tenantCandidates(u, r.URL.Query().Get("scope"), r.URL.Query().Get("group"))
	cfg := s.router.Config()
	writeJSON(w, http.StatusOK, map[string]any{
		"config": map[string]any{
			"default_strategy":  cfg.DefaultStrategy,
			"failure_threshold": cfg.FailureThreshold,
			"open_cooldown_sec": int(cfg.OpenCooldown.Seconds()),
			"probe_timeout_sec": int(cfg.ProbeTimeout.Seconds()),
			"sticky_ttl_min":    int(cfg.StickyTTL.Minutes()),
			"enable_pre_probe":  cfg.EnablePreProbe,
			"enable_circuit":    cfg.EnableCircuit,
			"enable_stickiness": cfg.EnableStickiness,
		},
		"strategies": cdprouter.AllStrategies,
		"nodes":      s.router.Snapshot(cands),
	})
}

func (s *Server) handleRouterPick(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var req struct {
		Strategy      string `json:"strategy"`
		Scope         string `json:"scope"`
		GroupName     string `json:"group_name"`
		SessionID     string `json:"session_id"`
		PreferredID   int64  `json:"preferred_node_id"`
		AllowFailover *bool  `json:"allow_failover"`
	}
	_ = decodeJSON(r, &req)
	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		sid = s.extractSessionID(r)
	}
	allowFailover := true
	if req.AllowFailover != nil {
		allowFailover = *req.AllowFailover
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	node, _, res, err := s.selectTenantNode(ctx, u, req.Scope, req.GroupName, req.Strategy, sid, req.PreferredID, allowFailover)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
	s.setRoutingHeaders(w, res)
	writeJSON(w, http.StatusOK, map[string]any{
		"node_id":      node.ID,
		"name":         node.Name,
		"cdp_http_url": fmt.Sprintf("%s/cdp/%d", access.BaseURL, node.ID),
		"cdp_ws_url":   fmt.Sprintf("%s/cdp/%d/ws", access.WSBaseURL, node.ID),
		"routing":      res,
	})
}

func (s *Server) handleAdminUpdateRouterSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DefaultStrategy  string `json:"default_strategy"`
		FailureThreshold int    `json:"failure_threshold"`
		OpenCooldownSec  int    `json:"open_cooldown_sec"`
		ProbeTimeoutSec  int    `json:"probe_timeout_sec"`
		StickyTTLMin     int    `json:"sticky_ttl_min"`
		EnablePreProbe   *bool  `json:"enable_pre_probe"`
		EnableCircuit    *bool  `json:"enable_circuit"`
		EnableStickiness *bool  `json:"enable_stickiness"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "参数解析失败")
		return
	}
	if req.DefaultStrategy != "" {
		_ = s.store.SetSetting("router_default_strategy", string(cdprouter.ParseStrategy(req.DefaultStrategy, cdprouter.StrategyHealthFirst)))
	}
	if req.FailureThreshold > 0 {
		_ = s.store.SetSetting("router_failure_threshold", strconv.Itoa(req.FailureThreshold))
	}
	if req.OpenCooldownSec > 0 {
		_ = s.store.SetSetting("router_open_cooldown_sec", strconv.Itoa(req.OpenCooldownSec))
	}
	if req.ProbeTimeoutSec > 0 {
		_ = s.store.SetSetting("router_probe_timeout_sec", strconv.Itoa(req.ProbeTimeoutSec))
	}
	if req.StickyTTLMin > 0 {
		_ = s.store.SetSetting("router_sticky_ttl_min", strconv.Itoa(req.StickyTTLMin))
	}
	if req.EnablePreProbe != nil {
		_ = s.store.SetSetting("router_enable_pre_probe", boolToBit(*req.EnablePreProbe))
	}
	if req.EnableCircuit != nil {
		_ = s.store.SetSetting("router_enable_circuit", boolToBit(*req.EnableCircuit))
	}
	if req.EnableStickiness != nil {
		_ = s.store.SetSetting("router_enable_stickiness", boolToBit(*req.EnableStickiness))
	}
	s.router.UpdateConfig(s.buildRouterConfigFromStore())
	s.handleRouterStatus(w, r)
}

func (s *Server) handleAdminResetCircuit(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NodeID int64 `json:"node_id"`
	}
	_ = decodeJSON(r, &req)
	s.router.ResetCircuit(req.NodeID)
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func boolToBit(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// --- Unified CDP Gateway (Mode 1, Tenant-Scoped) ---

func (s *Server) handleCDPGatewayVersion(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	sid := s.extractSessionID(r)
	node, _, res, err := s.selectTenantNode(ctx, u, r.URL.Query().Get("scope"), r.URL.Query().Get("group"), r.URL.Query().Get("strategy"), sid, 0, true)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	resp, err := s.tunnel.SendCommand(ctx, node.ID, "get_version", nil, 10*time.Second)
	if err != nil {
		s.router.RecordFailure(node.ID, err.Error())
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
	q := url.Values{}
	if sid != "" {
		q.Set("session_id", sid)
	}
	if st := r.URL.Query().Get("strategy"); st != "" {
		q.Set("strategy", st)
	}
	if grp := r.URL.Query().Get("group"); grp != "" {
		q.Set("group", grp)
	}
	wsURL := access.WSBaseURL + "/cdp/gateway/ws"
	if enc := q.Encode(); enc != "" {
		wsURL += "?" + enc
	}
	out := map[string]any{
		"Browser":              "Chromium (Wimotek SaaS Hub Go)",
		"Protocol-Version":     "1.3",
		"webSocketDebuggerUrl": wsURL,
		"wimotek_routing":      res,
	}
	if data, ok := resp["version"].(map[string]any); ok {
		for k, v := range data {
			if k != "webSocketDebuggerUrl" {
				out[k] = v
			}
		}
	} else if data, ok := resp["data"].(map[string]any); ok {
		for k, v := range data {
			if k != "webSocketDebuggerUrl" {
				out[k] = v
			}
		}
	}
	s.setRoutingHeaders(w, res)
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCDPGatewayList(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	sid := s.extractSessionID(r)
	node, _, res, err := s.selectTenantNode(ctx, u, r.URL.Query().Get("scope"), r.URL.Query().Get("group"), r.URL.Query().Get("strategy"), sid, 0, true)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	resp, err := s.tunnel.SendCommand(ctx, node.ID, "get_list", nil, 10*time.Second)
	if err != nil {
		s.router.RecordFailure(node.ID, err.Error())
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.setRoutingHeaders(w, res)
	if list, ok := resp["targets"]; ok {
		writeJSON(w, http.StatusOK, list)
		return
	}
	if list, ok := resp["data"]; ok {
		writeJSON(w, http.StatusOK, list)
		return
	}
	writeJSON(w, http.StatusOK, []any{})
}

func (s *Server) handleCDPGatewayWS(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	sid := s.extractSessionID(r)
	node, lease, res, err := s.selectTenantNode(ctx, u, r.URL.Query().Get("scope"), r.URL.Query().Get("group"), r.URL.Query().Get("strategy"), sid, 0, true)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	s.setRoutingHeaders(w, res)
	s.relaySaaSCDPWebSocket(w, r, node, lease)
}

// --- Public AI-Accessible Documentation ---

func (s *Server) aiDocSpec(r *http.Request) aidocs.Spec {
	access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
	pub := s.oidc.PublicConfig()
	return aidocs.Spec{
		Edition:      "saas",
		Title:        "Wimotek Chromium Sync SaaS Hub",
		Version:      s.cfg.Version,
		BaseURL:      access.BaseURL,
		WSBaseURL:    access.WSBaseURL,
		OAuthEnabled: s.isOAuthActive(),
		OAuthIssuer:  pub.Issuer,
		MCPTools:     mcpSaaSToolDefs(),
	}
}

func (s *Server) handleLLMsTxt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(aidocs.RenderLLMsTxt(s.aiDocSpec(r))))
}

func (s *Server) handleLLMsFullTxt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(aidocs.RenderLLMsFullTxt(s.aiDocSpec(r))))
}

func (s *Server) handleOpenAPI(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, aidocs.BuildOpenAPI(s.aiDocSpec(r)))
}

func (s *Server) handleMCPManifest(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, aidocs.BuildMCPManifest(s.aiDocSpec(r)))
}

func (s *Server) handleAIDocsJSON(w http.ResponseWriter, r *http.Request) {
	spec := s.aiDocSpec(r)
	raw, _ := json.Marshal(cdprouter.AllStrategies)
	var strategies any
	_ = json.Unmarshal(raw, &strategies)
	writeJSON(w, http.StatusOK, map[string]any{
		"spec":          spec,
		"mcp_manifest":  aidocs.BuildMCPManifest(spec),
		"openapi_url":   spec.BaseURL + "/openapi.json",
		"llms_txt_url":  spec.BaseURL + "/llms.txt",
		"llms_full_url": spec.BaseURL + "/llms-full.txt",
		"docs_html":     spec.BaseURL + "/docs",
		"strategies":    strategies,
	})
}

func (s *Server) handleDocsHTML(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(aidocs.RenderDocsHTML(s.aiDocSpec(r))))
}
