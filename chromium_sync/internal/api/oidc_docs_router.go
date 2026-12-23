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

	"github.com/wimotek/chromium-sync-hub/internal/store"
	"github.com/wimotek/hubcore/pkg/aidocs"
	"github.com/wimotek/hubcore/pkg/cache"
	"github.com/wimotek/hubcore/pkg/cdprouter"
	"github.com/wimotek/hubcore/pkg/chromiumsync"
	"github.com/wimotek/hubcore/pkg/edgeagent"
	"github.com/wimotek/hubcore/pkg/hubnet"
	"github.com/wimotek/hubcore/pkg/oidcauth"
)

const oidcNonceCookieName = "wmtk_oidc_nonce"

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
	return oidcauth.Config{
		Issuer:                   issuer,
		ClientID:                 clientID,
		ClientSecret:             clientSecret,
		RedirectURI:              redirectURI,
		AllowNewUserRegistration: false,
	}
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

// --- OIDC / wimotek/Oauth Unified SSO Handlers ---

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

func (s *Server) oauthAdminSnapshot() map[string]any {
	cfg := s.oidc.Config()
	pub := s.oidc.PublicConfig()
	configured := s.oauthParamsComplete(cfg)
	testOK := s.store.GetSettingDefault("oauth_test_ok", "0") == "1"
	active := s.isOAuthActive()
	pub.Enabled = active
	return map[string]any{
		"oauth_issuer":         pub.Issuer,
		"oauth_client_id":      pub.ClientID,
		"has_client_secret":    pub.HasClientSecret,
		"oauth_redirect_uri":   pub.RedirectURI,
		"configured":           configured,
		"test_ok":              testOK,
		"test_at":              s.store.GetSettingDefault("oauth_test_at", ""),
		"test_message":         s.store.GetSettingDefault("oauth_test_msg", ""),
		"oauth_enabled":        s.store.GetSettingDefault("oauth_enabled", "0") == "1",
		"enabled":              active,
		"discovery_url":        pub.DiscoveryURL,
		"discovery_cached":     pub.DiscoveryCached,
		"end_session_endpoint": pub.EndSessionEndpoint,
	}
}

func (s *Server) handleOAuthPublicStatus(w http.ResponseWriter, r *http.Request) {
	oidcauth.SetNoStoreHeaders(w)
	pub := s.oidc.PublicConfig()
	pub.Enabled = s.isOAuthActive()
	identities, _ := s.store.ListOAuthIdentities()
	writeJSON(w, http.StatusOK, map[string]any{
		"oauth":      pub,
		"identities": identities,
	})
}

func (s *Server) handleAdminGetOAuthSettings(w http.ResponseWriter, r *http.Request) {
	oidcauth.SetNoStoreHeaders(w)
	snap := s.oauthAdminSnapshot()
	identities, _ := s.store.ListOAuthIdentities()
	snap["identities"] = identities
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleAdminTestOAuth(w http.ResponseWriter, r *http.Request) {
	oidcauth.SetNoStoreHeaders(w)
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
			"message": "请先完整填写 4 项 OAuth 参数后再测试",
		})
		return
	}
	testClient := oidcauth.NewClient(oidcauth.Config{
		Issuer:       issuer,
		ClientID:     clientID,
		ClientSecret: secret,
		RedirectURI:  redirectURI,
	})
	ctx, cancel := s.withTimeout(r, 12*time.Second)
	defer cancel()
	doc, latencyMs, err := testClient.TestDiscovery(ctx)
	nowStr := time.Now().Format(time.RFC3339)
	if err != nil {
		if issuer == cur.Issuer && clientID == cur.ClientID && secret == cur.ClientSecret && redirectURI == cur.RedirectURI {
			_ = s.store.SetSettingsBatch(map[string]string{
				"oauth_test_ok":  "0",
				"oauth_test_at":  nowStr,
				"oauth_test_msg": err.Error(),
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         false,
			"latency_ms": latencyMs,
			"message":    err.Error(),
		})
		return
	}
	msg := fmt.Sprintf("OIDC 发现端点连通正常（%dms）", latencyMs)
	_ = s.store.SetSettingsBatch(map[string]string{
		"oauth_issuer":        issuer,
		"oauth_client_id":     clientID,
		"oauth_client_secret": secret,
		"oauth_redirect_uri":  redirectURI,
		"oauth_test_ok":       "1",
		"oauth_test_at":       nowStr,
		"oauth_test_msg":      msg,
	})
	s.oidc.UpdateConfig(s.buildOIDCConfigFromStore())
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
	var req struct {
		Issuer       string `json:"oauth_issuer"`
		ClientID     string `json:"oauth_client_id"`
		ClientSecret string `json:"oauth_client_secret"`
		KeepSecret   bool   `json:"keep_client_secret"`
		RedirectURI  string `json:"oauth_redirect_uri"`
		OAuthEnabled *bool  `json:"oauth_enabled"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON payload")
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

	batch := map[string]string{
		"oauth_issuer":        newIssuer,
		"oauth_client_id":     newClientID,
		"oauth_client_secret": secret,
		"oauth_redirect_uri":  newRedirectURI,
	}
	if paramsChanged {
		batch["oauth_test_ok"] = "0"
		batch["oauth_enabled"] = "0"
		batch["oauth_test_msg"] = "配置已变更，请重新测试连通性后再正式启用"
	}
	_ = s.store.SetSettingsBatch(batch)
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
				writeError(w, http.StatusBadRequest, "请先测试连通性通过后再正式启用统一身份登录")
				return
			}
			_ = s.store.SetSetting("oauth_enabled", "1")
		} else {
			_ = s.store.SetSetting("oauth_enabled", "0")
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"oauth":   s.oauthAdminSnapshot(),
	})
}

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
		Name:     oidcNonceCookieName,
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

	// Consume state (single-use)
	var sp oidcauth.StatePayload
	ok, err := s.cache.GetAndDeleteJSON(r.Context(), "oidc_state:"+state, &sp)
	if err != nil || !ok {
		http.Redirect(w, r, "/?oauth_error=invalid_or_expired_state", http.StatusFound)
		return
	}

	// Verify browser-bound nonce cookie
	cookie, err := r.Cookie(oidcNonceCookieName)
	http.SetCookie(w, &http.Cookie{
		Name:     oidcNonceCookieName,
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

	ctx, cancel := s.withTimeout(r, 15*time.Second)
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

	// 1. Already linked -> issue session JWT directly
	if existing, _ := s.store.GetOAuthIdentity(profile.Provider, profile.Sub); existing != nil {
		adminUser := s.store.GetSettingDefault("admin_username", "admin")
		jwtTok, err := s.issueAdminJWT(adminUser)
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

	// 2. First-time login -> store verified profile in single-use cache (10m TTL) for local admin bind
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
		writeError(w, http.StatusBadRequest, "Missing pending token")
		return
	}
	var p oidcauth.PendingLinkPayload
	ok, err := s.cache.GetJSON(r.Context(), "oidc_pending:"+tok, &p)
	if err != nil || !ok {
		writeError(w, http.StatusNotFound, "Pending OIDC session expired or already used")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"provider":                    p.Profile.Provider,
		"email":                       p.Profile.Email,
		"name":                        p.Profile.Name,
		"username":                    p.Profile.Username,
		"allow_new_user_registration": false,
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
		writeError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	if !s.store.VerifyAdminPassword(req.Username, req.Password) {
		writeError(w, http.StatusUnauthorized, "本地管理员用户名或密码错误")
		return
	}
	var p oidcauth.PendingLinkPayload
	ok, err := s.cache.GetAndDeleteJSON(r.Context(), "oidc_pending:"+strings.TrimSpace(req.PendingToken), &p)
	if err != nil || !ok {
		writeError(w, http.StatusGone, "OIDC pending session expired or already consumed")
		return
	}
	if err := s.store.LinkOAuthIdentity(1, p.Profile.Provider, p.Profile.Sub, p.Profile.Email); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	adminUser := s.store.GetSettingDefault("admin_username", "admin")
	tok, _ := s.issueAdminJWT(adminUser)
	writeJSON(w, http.StatusOK, map[string]any{
		"success":      true,
		"access_token": tok,
		"token":        tok,
		"username":     adminUser,
		"return_to":    p.ReturnTo,
	})
}

func (s *Server) handleAdminUnlinkOAuth(w http.ResponseWriter, r *http.Request) {
	provider := strings.TrimSpace(r.PathValue("provider"))
	sub := strings.TrimSpace(r.PathValue("sub"))
	if provider == "" || sub == "" {
		writeError(w, http.StatusBadRequest, "Missing provider or sub")
		return
	}
	identities, _ := s.store.ListOAuthIdentities()
	if !s.store.HasLocalPassword() && len(identities) <= 1 {
		writeError(w, http.StatusConflict, "Cannot unlink the sole remaining login method")
		return
	}
	if err := s.store.UnlinkOAuthIdentity(provider, sub); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleOIDCLogout(w http.ResponseWriter, r *http.Request) {
	oidcauth.SetNoStoreHeaders(w)
	http.SetCookie(w, &http.Cookie{
		Name:     oidcNonceCookieName,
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
		ctx, cancel := s.withTimeout(r, 6*time.Second)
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

func (s *Server) isHTTPSRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// --- Upgraded Redis Cache Admin API ---

type redisConfigPayload struct {
	RedisURL     string `json:"redis_url"`
	Host         string `json:"redis_host"`
	Port         int    `json:"redis_port"`
	DB           int    `json:"redis_db"`
	Username     string `json:"redis_username"`
	Password     string `json:"redis_password"`
	KeepPassword bool   `json:"keep_password"`
	TLS          bool   `json:"redis_tls"`
	KeyPrefix    string `json:"key_prefix"`
}

func (s *Server) resolveRedisPayload(req redisConfigPayload) (string, string) {
	prefix := strings.TrimSpace(req.KeyPrefix)
	if prefix == "" {
		prefix = s.cache.CurrentKeyPrefix()
	}
	if raw := strings.TrimSpace(req.RedisURL); raw != "" {
		return raw, prefix
	}
	if strings.TrimSpace(req.Host) != "" {
		pw := req.Password
		if req.KeepPassword && pw == "" {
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
	return "", prefix
}

func (s *Server) handleCacheStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.cache.Status())
}

func (s *Server) handleCacheTest(w http.ResponseWriter, r *http.Request) {
	var req redisConfigPayload
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	targetURL, _ := s.resolveRedisPayload(req)
	ok, msg, ms, info := s.cache.TestTargetDetailed(targetURL)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         ok,
		"success":    ok,
		"message":    msg,
		"latency_ms": ms,
		"redis_info": info,
	})
}

func (s *Server) handleCacheReload(w http.ResponseWriter, r *http.Request) {
	var req redisConfigPayload
	_ = decodeJSON(r, &req)
	targetURL, prefix := s.resolveRedisPayload(req)
	s.cfg.Bootstrap.RedisURL = targetURL
	s.cfg.Bootstrap.RedisKeyPrefix = prefix
	_ = s.cfg.SaveBootstrap()
	st := s.cache.ReloadConfig(targetURL, prefix, "bootstrap")
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"status":  st,
	})
}

func (s *Server) handleCacheReconnect(w http.ResponseWriter, r *http.Request) {
	st := s.cache.Reconnect()
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"status":  st,
	})
}

func (s *Server) handleCacheFlush(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SubPrefix string `json:"sub_prefix"`
	}
	_ = decodeJSON(r, &req)
	ctx, cancel := s.withTimeout(r, 10*time.Second)
	defer cancel()
	removed, err := s.cache.FlushPrefix(ctx, strings.TrimSpace(req.SubPrefix))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":      true,
		"removed_keys": removed,
		"status":       s.cache.Status(),
	})
}

// --- Dual-Mode CDP Routing, Circuit Breaker & Sticky Sessions ---

func (s *Server) extractSessionID(r *http.Request) string {
	if sid := strings.TrimSpace(r.Header.Get("Mcp-Session-Id")); sid != "" {
		return sid
	}
	if sid := strings.TrimSpace(r.Header.Get("X-Session-Id")); sid != "" {
		return sid
	}
	return strings.TrimSpace(r.URL.Query().Get("session_id"))
}

func (s *Server) eligibleRouterCandidates(groupName string) ([]cdprouter.Candidate, map[int64]*store.Node, error) {
	nodes, err := s.store.ListNodes()
	if err != nil {
		return nil, nil, err
	}
	cands := make([]cdprouter.Candidate, 0, len(nodes))
	byID := make(map[int64]*store.Node, len(nodes))
	for i := range nodes {
		n := &nodes[i]
		if n.Enabled != 1 || n.ApprovalStatus != "approved" || n.APIEnabled == 0 || strings.EqualFold(n.ClientType, "android") {
			continue
		}
		if groupName != "" && n.GroupName != groupName {
			continue
		}
		online := s.tunnel.IsTunnelActive(n.ID) || n.Status == "online"
		cands = append(cands, cdprouter.Candidate{
			ID:          n.ID,
			Name:        n.Name,
			GroupName:   n.GroupName,
			Online:      online,
			Weight:      1,
			ActiveConns: n.ActiveCDPStreams,
		})
		byID[n.ID] = n
	}
	return cands, byID, nil
}

func (s *Server) probeNodeForRouter(byID map[int64]*store.Node) cdprouter.ProbeFunc {
	return func(ctx context.Context, cand cdprouter.Candidate) (int64, error) {
		node := byID[cand.ID]
		if node == nil {
			return 0, fmt.Errorf("node %d missing", cand.ID)
		}
		start := time.Now()
		if isEdgeTunnelNode(node) {
			if _, err := s.tunnel.SendCommand(ctx, node.ID, "cdp_version", map[string]any{}, 3*time.Second); err != nil {
				return 0, err
			}
			return time.Since(start).Milliseconds(), nil
		}
		host, port := chromiumsync.ResolveCDPEndpoint(node.ToDescriptor())
		ep := fmt.Sprintf("http://%s/json/version", edgeagent.FormatEndpoint(host, port))
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep, nil)
		if err != nil {
			return 0, err
		}
		resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
		if err != nil {
			return 0, err
		}
		_ = resp.Body.Close()
		if resp.StatusCode >= 400 {
			return 0, fmt.Errorf("HTTP %d", resp.StatusCode)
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

func (s *Server) selectNodeWithRouter(ctx context.Context, groupName, strategyRaw, sessionID string, preferredID int64, allowFailover bool) (*store.Node, *cdprouter.SelectResult, error) {
	cands, byID, err := s.eligibleRouterCandidates(groupName)
	if err != nil {
		return nil, nil, err
	}
	scope := "single:" + groupName
	res, err := s.router.Select(ctx, cdprouter.SelectRequest{
		Scope:         scope,
		SessionID:     sessionID,
		Strategy:      cdprouter.ParseStrategy(strategyRaw, s.router.Config().DefaultStrategy),
		Candidates:    cands,
		PreferredID:   preferredID,
		AllowFailover: allowFailover,
		ProbeFn:       s.probeNodeForRouter(byID),
	})
	if err != nil {
		return nil, nil, err
	}
	return byID[res.Node.ID], res, nil
}

func (s *Server) handleRouterStatus(w http.ResponseWriter, r *http.Request) {
	group := strings.TrimSpace(r.URL.Query().Get("group"))
	cands, _, err := s.eligibleRouterCandidates(group)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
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
	var req struct {
		Strategy      string `json:"strategy"`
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
	ctx, cancel := s.withTimeout(r, 15*time.Second)
	defer cancel()
	node, res, err := s.selectNodeWithRouter(ctx, req.GroupName, req.Strategy, sid, req.PreferredID, allowFailover)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
	s.setRoutingHeaders(w, res)
	writeJSON(w, http.StatusOK, map[string]any{
		"node_id":      node.ID,
		"name":         node.Name,
		"group_name":   node.GroupName,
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
		writeError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	kv := map[string]string{}
	if req.DefaultStrategy != "" {
		kv["router_default_strategy"] = string(cdprouter.ParseStrategy(req.DefaultStrategy, cdprouter.StrategyHealthFirst))
	}
	if req.FailureThreshold > 0 {
		kv["router_failure_threshold"] = strconv.Itoa(req.FailureThreshold)
	}
	if req.OpenCooldownSec > 0 {
		kv["router_open_cooldown_sec"] = strconv.Itoa(req.OpenCooldownSec)
	}
	if req.ProbeTimeoutSec > 0 {
		kv["router_probe_timeout_sec"] = strconv.Itoa(req.ProbeTimeoutSec)
	}
	if req.StickyTTLMin > 0 {
		kv["router_sticky_ttl_min"] = strconv.Itoa(req.StickyTTLMin)
	}
	if req.EnablePreProbe != nil {
		kv["router_enable_pre_probe"] = boolToBit(*req.EnablePreProbe)
	}
	if req.EnableCircuit != nil {
		kv["router_enable_circuit"] = boolToBit(*req.EnableCircuit)
	}
	if req.EnableStickiness != nil {
		kv["router_enable_stickiness"] = boolToBit(*req.EnableStickiness)
	}
	_ = s.store.SetSettingsBatch(kv)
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

// --- Unified CDP Gateway (Mode 1) ---

func (s *Server) handleCDPGatewayVersion(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.withTimeout(r, 15*time.Second)
	defer cancel()
	sid := s.extractSessionID(r)
	node, res, err := s.selectNodeWithRouter(ctx, r.URL.Query().Get("group"), r.URL.Query().Get("strategy"), sid, 0, true)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	versionMap, err := s.fetchNodeCDPVersion(ctx, node)
	if err != nil {
		s.router.RecordFailure(node.ID, err.Error())
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.setRoutingHeaders(w, res)
	versionMap["webSocketDebuggerUrl"] = s.buildGatewayUnifiedWSURL(r, sid, r.URL.Query().Get("strategy"), r.URL.Query().Get("group"))
	versionMap["wimotek_routing"] = res
	s.traffic.RecordBytes(node.ID, "cdp_gateway", 0, 256, 1, 0)
	writeJSON(w, http.StatusOK, versionMap)
}

func (s *Server) handleCDPGatewayList(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.withTimeout(r, 15*time.Second)
	defer cancel()
	sid := s.extractSessionID(r)
	node, res, err := s.selectNodeWithRouter(ctx, r.URL.Query().Get("group"), r.URL.Query().Get("strategy"), sid, 0, true)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	pages, err := s.fetchNodeCDPList(ctx, node)
	if err != nil {
		s.router.RecordFailure(node.ID, err.Error())
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	for i := range pages {
		origWS, _ := pages[i]["webSocketDebuggerUrl"].(string)
		targetPath := extractDevToolsTargetPath(origWS)
		pages[i]["webSocketDebuggerUrl"] = s.buildGatewayWSURL(r, node.ID, targetPath)
	}
	s.setRoutingHeaders(w, res)
	s.traffic.RecordBytes(node.ID, "cdp_gateway", 0, 512, 1, 0)
	writeJSON(w, http.StatusOK, pages)
}

func (s *Server) handleCDPGatewayWS(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.withTimeout(r, 15*time.Second)
	defer cancel()
	sid := s.extractSessionID(r)
	node, res, err := s.selectNodeWithRouter(ctx, r.URL.Query().Get("group"), r.URL.Query().Get("strategy"), sid, 0, true)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	s.setRoutingHeaders(w, res)
	s.upgradeAndRelayCDP(w, r, node)
}

func (s *Server) buildGatewayUnifiedWSURL(r *http.Request, sessionID, strategy, group string) string {
	access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
	q := url.Values{}
	if k := s.extractAPIKey(r); k != "" {
		q.Set("api_key", k)
	}
	if sessionID != "" {
		q.Set("session_id", sessionID)
	}
	if strategy != "" {
		q.Set("strategy", strategy)
	}
	if group != "" {
		q.Set("group", group)
	}
	base := access.WSBaseURL + "/cdp/gateway/ws"
	if enc := q.Encode(); enc != "" {
		return base + "?" + enc
	}
	return base
}

func (s *Server) fetchNodeCDPVersion(ctx context.Context, node *store.Node) (map[string]any, error) {
	var versionMap map[string]any
	if isEdgeTunnelNode(node) {
		res, err := s.tunnel.SendCommand(ctx, node.ID, "cdp_version", map[string]any{}, 15*time.Second)
		if err != nil {
			return nil, err
		}
		if d, ok := res["data"].(map[string]any); ok {
			versionMap = d
		} else {
			versionMap = res
		}
	} else {
		host, port := chromiumsync.ResolveCDPEndpoint(node.ToDescriptor())
		ep := fmt.Sprintf("http://%s/json/version", edgeagent.FormatEndpoint(host, port))
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ep, nil)
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if err := json.NewDecoder(resp.Body).Decode(&versionMap); err != nil {
			return nil, err
		}
	}
	if versionMap == nil {
		versionMap = map[string]any{}
	}
	return versionMap, nil
}

func (s *Server) fetchNodeCDPList(ctx context.Context, node *store.Node) ([]map[string]any, error) {
	var pages []map[string]any
	if isEdgeTunnelNode(node) {
		res, err := s.tunnel.SendCommand(ctx, node.ID, "cdp_list", map[string]any{}, 15*time.Second)
		if err != nil {
			return nil, err
		}
		if list, ok := res["data"].([]any); ok {
			for _, item := range list {
				if m, ok := item.(map[string]any); ok {
					pages = append(pages, m)
				}
			}
		} else if list, ok := res["targets"].([]any); ok {
			for _, item := range list {
				if m, ok := item.(map[string]any); ok {
					pages = append(pages, m)
				}
			}
		}
		return pages, nil
	}
	host, port := chromiumsync.ResolveCDPEndpoint(node.ToDescriptor())
	ep := fmt.Sprintf("http://%s/json/list", edgeagent.FormatEndpoint(host, port))
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ep, nil)
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	_ = json.NewDecoder(resp.Body).Decode(&pages)
	return pages, nil
}

// --- AI-Accessible Public Documentation Endpoints ---

func (s *Server) aiDocSpec(r *http.Request) aidocs.Spec {
	access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
	pub := s.oidc.PublicConfig()
	return aidocs.Spec{
		Edition:      "single",
		Title:        "Wimotek Chromium Sync Hub",
		Version:      s.cfg.Version,
		BaseURL:      access.BaseURL,
		WSBaseURL:    access.WSBaseURL,
		OAuthEnabled: s.isOAuthActive(),
		OAuthIssuer:  pub.Issuer,
		MCPTools:     mcpToolDefinitions(),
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
	writeJSON(w, http.StatusOK, map[string]any{
		"spec":         spec,
		"mcp_manifest": aidocs.BuildMCPManifest(spec),
		"openapi_url":  spec.BaseURL + "/openapi.json",
		"llms_txt_url": spec.BaseURL + "/llms.txt",
		"llms_full_url": spec.BaseURL + "/llms-full.txt",
		"docs_html":    spec.BaseURL + "/docs",
		"strategies":   cdprouter.AllStrategies,
	})
}

func (s *Server) handleDocsHTML(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(aidocs.RenderDocsHTML(s.aiDocSpec(r))))
}
