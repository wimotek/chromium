package api

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/wimotek/oauth/internal/risk"
)

type aiHandoffToken struct {
	ID             string `json:"id"`
	TokenHash      string `json:"tokenHash"`
	Prefix         string `json:"prefix"`
	ClientID       string `json:"clientId"`
	AppName        string `json:"appName"`
	LoginEntryMode string `json:"loginEntryMode"`
	Locale         string `json:"locale"`
	CreatedBy      string `json:"createdBy"`
	CreatedAt      string `json:"createdAt"`
	ExpiresAt      string `json:"expiresAt"`
	Burned         bool   `json:"burned"`
	BurnedAt       string `json:"burnedAt,omitempty"`
}

type aiHandoffTokenDTO struct {
	ID             string `json:"id"`
	Prefix         string `json:"prefix"`
	ClientID       string `json:"clientId"`
	AppName        string `json:"appName"`
	LoginEntryMode string `json:"loginEntryMode"`
	Locale         string `json:"locale"`
	Scope          string `json:"scope"`
	CreatedBy      string `json:"createdBy"`
	CreatedAt      string `json:"createdAt"`
	ExpiresAt      string `json:"expiresAt"`
	Burned         bool   `json:"burned"`
	BurnedAt       string `json:"burnedAt,omitempty"`
	Expired        bool   `json:"expired"`
	Active         bool   `json:"active"`
}

type aiRateBucket struct {
	Count   int
	ResetAt time.Time
}

func generateAIHandoffToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "wmk_tmp_" + base64.RawURLEncoding.EncodeToString(buf), nil
}

func extractClientIP(r *http.Request) string {
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		first := strings.TrimSpace(strings.Split(xff, ",")[0])
		if first != "" {
			return first
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	if strings.TrimSpace(r.RemoteAddr) != "" {
		return strings.TrimSpace(r.RemoteAddr)
	}
	return "127.0.0.1"
}

func (s *appServer) checkAIHandoffRateLimit(r *http.Request) bool {
	ip := extractClientIP(r)
	s.mu.RLock()
	limit := s.policy.IpRateLimitPerMin
	resilient := s.resilient
	s.mu.RUnlock()
	if limit < 5 {
		limit = 60
	}
	if resilient != nil {
		allowed, _ := risk.CheckIPRateLimit(r.Context(), resilient, "ai_handoff:"+ip, limit, time.Minute)
		return allowed
	}
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.aiHandoffRate == nil {
		s.aiHandoffRate = make(map[string]aiRateBucket)
	}
	b := s.aiHandoffRate[ip]
	if now.After(b.ResetAt) {
		b = aiRateBucket{Count: 0, ResetAt: now.Add(time.Minute)}
	}
	b.Count++
	s.aiHandoffRate[ip] = b
	return b.Count <= limit
}

// lookupAIHandoffTokenLocked returns (index, status) where status is "valid", "burned", "expired", or "invalid".
func (s *appServer) lookupAIHandoffTokenLocked(rawToken string) (int, string) {
	trimmed := strings.TrimSpace(rawToken)
	if !strings.HasPrefix(trimmed, "wmk_tmp_") || len(trimmed) < 24 || len(trimmed) > 160 {
		return -1, "invalid"
	}
	candidate := []byte(sha256Hex(trimmed))
	now := time.Now().UTC()
	for i := range s.aiHandoffTokens {
		stored := []byte(s.aiHandoffTokens[i].TokenHash)
		if len(stored) == len(candidate) && subtle.ConstantTimeCompare(stored, candidate) == 1 {
			if s.aiHandoffTokens[i].Burned {
				return i, "burned"
			}
			if exp, err := time.Parse(time.RFC3339, s.aiHandoffTokens[i].ExpiresAt); err == nil && now.After(exp) {
				return i, "expired"
			}
			return i, "valid"
		}
	}
	return -1, "invalid"
}

func (s *appServer) serializeAIHandoffTokensLocked(clientID string) []aiHandoffTokenDTO {
	now := time.Now().UTC()
	out := make([]aiHandoffTokenDTO, 0)
	for _, t := range s.aiHandoffTokens {
		if t.ClientID != clientID {
			continue
		}
		expired := false
		if exp, err := time.Parse(time.RFC3339, t.ExpiresAt); err == nil && now.After(exp) {
			expired = true
		}
		out = append(out, aiHandoffTokenDTO{
			ID:             t.ID,
			Prefix:         t.Prefix,
			ClientID:       t.ClientID,
			AppName:        t.AppName,
			LoginEntryMode: t.LoginEntryMode,
			Locale:         t.Locale,
			Scope:          "theme:write_once",
			CreatedBy:      t.CreatedBy,
			CreatedAt:      t.CreatedAt,
			ExpiresAt:      t.ExpiresAt,
			Burned:         t.Burned,
			BurnedAt:       t.BurnedAt,
			Expired:        expired,
			Active:         !t.Burned && !expired,
		})
		if len(out) >= 20 {
			break
		}
	}
	return out
}

func decodeThemePayload(r *http.Request) (loginThemeConfig, error) {
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		return loginThemeConfig{}, err
	}
	if len(raw) == 0 {
		return loginThemeConfig{}, fmt.Errorf("empty theme payload")
	}
	if wrapped, ok := raw["theme"]; ok && len(wrapped) > 0 && wrapped[0] == '{' {
		var nested loginThemeConfig
		if err := json.Unmarshal(wrapped, &nested); err != nil {
			return loginThemeConfig{}, err
		}
		return nested, nil
	}
	reencoded, err := json.Marshal(raw)
	if err != nil {
		return loginThemeConfig{}, err
	}
	var direct loginThemeConfig
	if err := json.Unmarshal(reencoded, &direct); err != nil {
		return loginThemeConfig{}, err
	}
	return direct, nil
}

// handleUpdateAppThemeAuth accepts either normal Admin auth (session / PAT) OR a scoped burn-after-use
// Bearer wmk_tmp_... token bound strictly to the requested clientId.
func (s *appServer) handleUpdateAppThemeAuth(w http.ResponseWriter, r *http.Request) {
	tok, fromCookie := extractSessionToken(r)
	if !fromCookie && strings.HasPrefix(tok, "wmk_tmp_") {
		if !s.checkAIHandoffRateLimit(r) {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "rate_limited", "message": "Too many requests. Please try again later."})
			return
		}
		key := strings.TrimSpace(r.PathValue("clientId"))
		payload, err := decodeThemePayload(r)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": "Invalid theme JSON payload"})
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		appIdx := -1
		for i := range s.apps {
			if s.apps[i].ClientID == key || s.apps[i].ID == key {
				appIdx = i
				break
			}
		}
		if appIdx == -1 {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "application_not_found"})
			return
		}
		tokIdx, status := s.lookupAIHandoffTokenLocked(tok)
		if status == "burned" {
			writeJSON(w, http.StatusGone, map[string]any{"error": "token_burned", "message": "This one-time style token has already been used and burned."})
			return
		}
		if status == "expired" {
			writeJSON(w, http.StatusGone, map[string]any{"error": "token_expired", "message": "This one-time style token has expired."})
			return
		}
		if status != "valid" || tokIdx < 0 {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_token", "message": "Invalid one-time style token."})
			return
		}
		if s.aiHandoffTokens[tokIdx].ClientID != s.apps[appIdx].ClientID {
			writeJSON(w, http.StatusForbidden, map[string]any{
				"error":   "scope_mismatch",
				"message": fmt.Sprintf("This temporary token is restricted strictly to editing theme for %s.", s.aiHandoffTokens[tokIdx].ClientID),
			})
			return
		}
		// Admin-minted burn-after-use temporary tokens explicitly authorize one-time theme updates even if the site is locked.
		normalized := normalizeLoginTheme(payload, s.apps[appIdx].Name)
		if !s.isAppCleanCardEligibleLocked(s.apps[appIdx]) {
			normalized.CleanCardMode = false
			normalized.OAuthIdpOnly = false
		}
		s.apps[appIdx].LoginTheme = &normalized
		s.persistAppLocked(s.apps[appIdx])
		s.aiHandoffTokens[tokIdx].Burned = true
		s.aiHandoffTokens[tokIdx].BurnedAt = time.Now().UTC().Format(time.RFC3339)

		w.Header().Set("Cache-Control", "no-store, private")
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"burned":   true,
			"clientId": s.apps[appIdx].ClientID,
			"appName":  s.apps[appIdx].Name,
			"theme":    normalized,
		})
		return
	}

	s.requireConsoleAuth(s.handleUpdateAppTheme)(w, r)
}

func (s *appServer) handleCreateAIHandoffToken(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.PathValue("clientId"))
	var body struct {
		LoginEntryMode string `json:"loginEntryMode"`
		Locale         string `json:"locale"`
		TTLMinutes     int    `json:"ttlMinutes"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	requestedEntryMode := strings.TrimSpace(body.LoginEntryMode)
	locale := "zh-CN"
	switch body.Locale {
	case "zh-CN", "zh-TW", "en", "ja", "de":
		locale = body.Locale
	}
	ttlMin := body.TTLMinutes
	if ttlMin <= 0 {
		ttlMin = 30
	}
	if ttlMin < 5 {
		ttlMin = 5
	}
	if ttlMin > 120 {
		ttlMin = 120
	}

	plainToken, err := generateAIHandoffToken()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "token_generation_failed"})
		return
	}
	me, _ := s.currentSessionUser(r)
	createdBy := me.Email
	if createdBy == "" {
		createdBy = defaultStr(s.cfgMgr.Get().AdminEmail, "admin@wimotek.dev")
	}

	s.mu.Lock()
	actor, _, _ := s.resolveConsoleActorLocked(r)
	var matched *oauthApplication
	for i := range s.apps {
		if s.apps[i].ClientID == key || s.apps[i].ID == key {
			cp := s.apps[i]
			matched = &cp
			break
		}
	}
	if matched == nil {
		s.mu.Unlock()
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "application_not_found"})
		return
	}
	if !s.canManageAppLocked(actor, *matched) {
		s.mu.Unlock()
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden", "message": "You do not have permission to generate AI handoff tokens for this application."})
		return
	}

	canUseAdvancedLogin := s.isAppCleanCardEligibleLocked(*matched) || actor.Role == "super_admin"
	if requestedEntryMode == "oauth_idp_only" && !canUseAdvancedLogin {
		s.mu.Unlock()
		writeJSON(w, http.StatusForbidden, map[string]any{
			"error":   "oauth_idp_only_requires_upgrade",
			"message": "仅 OAuth IdP 登录模式仅限专业版/高级用户或由管理员特批的应用开启，请升级商业等级或联系管理员授权。",
		})
		return
	}

	entryMode := "button_trigger"
	if requestedEntryMode == "oauth_idp_only" || requestedEntryMode == "button_trigger" {
		entryMode = requestedEntryMode
	} else if matched.LoginTheme != nil && matched.LoginTheme.OAuthIdpOnly && canUseAdvancedLogin {
		entryMode = "oauth_idp_only"
	}

	now := time.Now().UTC()
	createdAt := now.Format(time.RFC3339)
	expiresAt := now.Add(time.Duration(ttlMin) * time.Minute).Format(time.RFC3339)
	prefix := plainToken
	if len(prefix) > 14 {
		prefix = prefix[:14] + "..."
	}

	rec := aiHandoffToken{
		ID:             "aht_" + randomHex(6),
		TokenHash:      sha256Hex(plainToken),
		Prefix:         prefix,
		ClientID:       matched.ClientID,
		AppName:        matched.Name,
		LoginEntryMode: entryMode,
		Locale:         locale,
		CreatedBy:      createdBy,
		CreatedAt:      createdAt,
		ExpiresAt:      expiresAt,
		Burned:         false,
	}
	s.aiHandoffTokens = append([]aiHandoffToken{rec}, s.aiHandoffTokens...)
	if len(s.aiHandoffTokens) > 200 {
		s.aiHandoffTokens = s.aiHandoffTokens[:200]
	}
	s.mu.Unlock()

	issuer := strings.TrimRight(s.getIssuer(r), "/")
	handoffURL := issuer + "/api/ai/handoff/" + plainToken
	submitURL := issuer + "/api/ai/handoff/" + plainToken + "/theme"
	isZh := locale == "zh-CN" || locale == "zh-TW"
	var aiInstruction string
	if entryMode == "oauth_idp_only" {
		if isZh {
			aiInstruction = fmt.Sprintf(
				"请先访问并完整阅读此一次性链接里的全部提示词：%s ，然后严格按照其中的任务 2（仅 OAuth IdP 登录模式实现类似本地登录效果，提供后台「允许新用户注册」开关且默认开启、关闭时仅引导绑定本地账号禁止注册新账号，并强制落实 90 秒一次性交接票据与地址栏清除、跨窗口 origin 校验与禁止本地持久存储、认证与回调全链路禁用缓存）和任务 1（提取本站样式并设置 oauthIdpOnly: true 后直接 POST 到文档内的一次性样式提交地址，提交成功后该密钥将自动用后即焚）执行。",
				handoffURL,
			)
		} else {
			aiInstruction = fmt.Sprintf(
				"Please fetch and read all prompts at this one-time handoff link: %s , then execute Task 2 (OAuth IdP-Only mode for a native local-login experience with an admin Allow New User Registration switch defaulting to ON—routing first-time users directly to bind an existing local account with no new registration when OFF—enforcing single-use 90s handoff tickets cleared from the URL bar, strict cross-window origin checks with memory/HttpOnly-cookie-only tokens, and Cache-Control: no-store across all auth/callback routes) and Task 1 (extract this site's styling with oauthIdpOnly: true and POST it directly to the one-time burn-after-use submit endpoint inside the document).",
				handoffURL,
			)
		}
	} else {
		aiInstruction = fmt.Sprintf(
			"Please fetch and read all prompts at this one-time handoff link: %s , then execute Task 2 (full OIDC integration, 4 admin settings, adding an SSO login button/link on the existing local login page, an admin Allow New User Registration toggle defaulting to ON—when OFF, routing first-time users directly to bind an existing local account and forbidding new account registration—and admin unlink) and Task 1 (extract this site's styling and POST it directly to the one-time burn-after-use submit endpoint inside the document).",
			handoffURL,
		)
		if isZh {
			aiInstruction = fmt.Sprintf(
				"请先访问并完整阅读此一次性链接里的全部提示词：%s ，然后严格按照其中的任务 2（完成 OIDC 集成、4项后台配置、在原本地登录页增加统一登录入口、后台「允许新用户注册」开关默认开启且关闭时新用户仅引导绑定本地账号不可注册新账号，以及解绑）和任务 1（提取本站样式并直接 POST 到文档内的一次性样式提交地址，提交成功后该密钥将自动用后即焚）执行。",
				handoffURL,
			)
		}
	}

	w.Header().Set("Cache-Control", "no-store, private")
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":               rec.ID,
		"token":            plainToken,
		"prefix":           rec.Prefix,
		"clientId":         matched.ClientID,
		"appName":          matched.Name,
		"scope":            "theme:write_once",
		"loginEntryMode":   entryMode,
		"locale":           locale,
		"createdAt":        createdAt,
		"expiresAt":        expiresAt,
		"expiresInMinutes": ttlMin,
		"burned":           false,
		"handoffUrl":       handoffURL,
		"submitUrl":        submitURL,
		"aiInstruction":    aiInstruction,
	})
}

func (s *appServer) handleListAIHandoffTokens(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.PathValue("clientId"))
	s.mu.Lock()
	defer s.mu.Unlock()
	actor, _, _ := s.resolveConsoleActorLocked(r)
	for _, a := range s.apps {
		if a.ClientID == key || a.ID == key {
			if !s.canManageAppLocked(actor, a) {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden", "message": "You do not have permission to view tokens for this application."})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"clientId": a.ClientID,
				"tokens":   s.serializeAIHandoffTokensLocked(a.ClientID),
			})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"error": "application_not_found"})
}

func (s *appServer) handleRevokeAIHandoffToken(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.PathValue("clientId"))
	tokenID := strings.TrimSpace(r.PathValue("id"))
	s.mu.Lock()
	defer s.mu.Unlock()
	actor, _, _ := s.resolveConsoleActorLocked(r)
	clientID := ""
	for _, a := range s.apps {
		if a.ClientID == key || a.ID == key {
			if !s.canManageAppLocked(actor, a) {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden", "message": "You do not have permission to revoke tokens for this application."})
				return
			}
			clientID = a.ClientID
			break
		}
	}
	if clientID == "" {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "application_not_found"})
		return
	}
	for i := range s.aiHandoffTokens {
		if s.aiHandoffTokens[i].ID == tokenID && s.aiHandoffTokens[i].ClientID == clientID {
			s.aiHandoffTokens[i].Burned = true
			s.aiHandoffTokens[i].BurnedAt = time.Now().UTC().Format(time.RFC3339)
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": tokenID, "burned": true})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"error": "token_not_found"})
}

func (s *appServer) handleGetAIHandoffDoc(w http.ResponseWriter, r *http.Request) {
	if !s.checkAIHandoffRateLimit(r) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "rate_limited", "message": "Too many requests. Please try again later."})
		return
	}
	w.Header().Set("Cache-Control", "no-store, private")
	w.Header().Set("Referrer-Policy", "no-referrer")

	rawToken := strings.TrimSpace(r.PathValue("token"))
	s.mu.RLock()
	tokIdx, status := s.lookupAIHandoffTokenLocked(rawToken)
	if status == "burned" {
		s.mu.RUnlock()
		writeJSON(w, http.StatusGone, map[string]any{
			"error":   "token_burned",
			"message": "This one-time AI handoff link has already been used (burned after style submission) or revoked.",
		})
		return
	}
	if status == "expired" {
		s.mu.RUnlock()
		writeJSON(w, http.StatusGone, map[string]any{
			"error":   "token_expired",
			"message": "This one-time AI handoff link has expired. Generate a fresh link in the admin console.",
		})
		return
	}
	if status != "valid" || tokIdx < 0 {
		s.mu.RUnlock()
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "invalid_token", "message": "Invalid AI handoff link."})
		return
	}
	rec := s.aiHandoffTokens[tokIdx]
	var matched *oauthApplication
	for i := range s.apps {
		if s.apps[i].ClientID == rec.ClientID {
			cp := s.apps[i]
			matched = &cp
			break
		}
	}
	s.mu.RUnlock()

	if matched == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "application_not_found", "message": "Target application no longer exists."})
		return
	}

	issuer := strings.TrimRight(s.getIssuer(r), "/")
	submitURL := issuer + "/api/ai/handoff/" + rawToken + "/theme"
	theme := defaultLoginTheme(matched.Name)
	if matched.LoginTheme != nil {
		theme = normalizeLoginTheme(*matched.LoginTheme, matched.Name)
	}
	redirectURI := "https://app.example.com/auth/callback"
	if len(matched.RedirectUris) > 0 && strings.TrimSpace(matched.RedirectUris[0]) != "" {
		redirectURI = matched.RedirectUris[0]
	}
	remainMin := 30
	if exp, err := time.Parse(time.RFC3339, rec.ExpiresAt); err == nil {
		diff := int(math.Ceil(time.Until(exp).Minutes()))
		if diff > 0 {
			remainMin = diff
		} else {
			remainMin = 1
		}
	}

	markdown := buildGoAICombinedHandoffMarkdown(issuer, matched.ClientID, matched.Name, redirectURI, theme, rec.Locale, rec.LoginEntryMode, submitURL, rec.ExpiresAt, remainMin)

	accept := r.Header.Get("Accept")
	wantsJSON := r.URL.Query().Get("format") == "json" ||
		(strings.Contains(accept, "application/json") && !strings.Contains(accept, "text/markdown") && !strings.Contains(accept, "*/*"))
	if wantsJSON {
		writeJSON(w, http.StatusOK, map[string]any{
			"clientId":     matched.ClientID,
			"appName":      matched.Name,
			"issuerUrl":    issuer,
			"redirectUri":  redirectURI,
			"scope":        "theme:write_once",
			"burnAfterUse": true,
			"burned":       false,
			"expiresAt":    rec.ExpiresAt,
			"submitUrl":    submitURL,
			"currentTheme": theme,
			"markdown":     markdown,
		})
		return
	}

	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(markdown))
}

func (s *appServer) handleSubmitAIHandoffTheme(w http.ResponseWriter, r *http.Request) {
	if !s.checkAIHandoffRateLimit(r) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "rate_limited", "message": "Too many requests. Please try again later."})
		return
	}
	w.Header().Set("Cache-Control", "no-store, private")
	w.Header().Set("Referrer-Policy", "no-referrer")

	rawToken := strings.TrimSpace(r.PathValue("token"))
	payload, err := decodeThemePayload(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_theme_payload", "message": "Expected a valid JSON object describing the login theme."})
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	tokIdx, status := s.lookupAIHandoffTokenLocked(rawToken)
	if status == "burned" {
		writeJSON(w, http.StatusGone, map[string]any{"error": "token_burned", "message": "This one-time style token has already been used and burned."})
		return
	}
	if status == "expired" {
		writeJSON(w, http.StatusGone, map[string]any{"error": "token_expired", "message": "This one-time style token has expired."})
		return
	}
	if status != "valid" || tokIdx < 0 {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "invalid_token", "message": "Invalid one-time style token."})
		return
	}

	clientID := s.aiHandoffTokens[tokIdx].ClientID
	appIdx := -1
	for i := range s.apps {
		if s.apps[i].ClientID == clientID {
			appIdx = i
			break
		}
	}
	if appIdx == -1 {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "application_not_found", "message": "Target application no longer exists."})
		return
	}

	// Admin-minted burn-after-use temporary tokens explicitly authorize one-time theme updates even if the site is locked.
	normalized := normalizeLoginTheme(payload, s.apps[appIdx].Name)
	if !s.isAppCleanCardEligibleLocked(s.apps[appIdx]) {
		normalized.CleanCardMode = false
		normalized.OAuthIdpOnly = false
	}
	s.apps[appIdx].LoginTheme = &normalized
	s.persistAppLocked(s.apps[appIdx])
	s.aiHandoffTokens[tokIdx].Burned = true
	s.aiHandoffTokens[tokIdx].BurnedAt = time.Now().UTC().Format(time.RFC3339)

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"burned":   true,
		"clientId": s.apps[appIdx].ClientID,
		"appName":  s.apps[appIdx].Name,
		"theme":    normalized,
		"message":  fmt.Sprintf("Login theme for %s updated and one-time token has been permanently burned.", s.apps[appIdx].ClientID),
	})
}

func buildGoAICombinedHandoffMarkdown(
	issuer, clientID, appName, redirectURI string,
	currentTheme loginThemeConfig,
	locale, loginEntryMode, submitURL, expiresAtISO string,
	ttlMin int,
) string {
	themeJSONBytes, _ := json.MarshalIndent(currentTheme, "", "  ")
	themeJSON := string(themeJSONBytes)
	isZh := locale == "zh-CN" || locale == "zh-TW"
	isIdpOnly := loginEntryMode == "oauth_idp_only" || (loginEntryMode == "" && currentTheme.OAuthIdpOnly)

	if isZh {
		loginSection := fmt.Sprintf(`## 2. 登录入口集成方式（在原本地登录页增加统一登录入口）
1. **保留业务系统原有的本地登录页与账号密码登录表单**，不在首页强制自动跳转至 OAuth。
2. 在**原本地登录页**（以及按需在导航栏登录入口）增加一个清晰的「使用统一认证登录 / SSO 登录」按钮或链接，用户点击后跳转 «BT»/login«BT» → «BT»${authorization_endpoint}?client_id=%s&...«BT»；原本地账号仍可照常使用本地表单登录。
3. 未登录访问受保护页面时跳转至原本地登录页（严格校验并携带站内相对路径 «BT»returnTo«BT»，必须以 «BT»/«BT» 开头且非 «BT»//«BT»），由用户自主选择本地登录或点击统一认证登录，回调成功后自动回跳。`, clientID)

		extraSecuritySection := ""
		if isIdpOnly {
			loginSection = fmt.Sprintf(`## 2. 仅 OAuth IdP 登录模式说明（用于实现类似本地登录的效果）
1. **定位与适用场景**：在认证中心托管登录页开启 «BT»oauthIdpOnly: true«BT» 后，登录页将隐藏所有第三方社交登录按钮，仅保留 **wimotek/Oauth 一方认证能力**（邮箱/密码、Passkey、邮箱验证码、设备码等）。业务系统将登录入口直接委托给托管登录页（或通过弹窗/同源风格页无缝承接），配合主题样式同步即可获得**类似业务系统原生本地登录的效果**，同时彻底免去本地维护密码库与多因子逻辑的负担。
2. **无缝入口设计**：用户访问受保护路由或点击登录时，直接发起 OIDC Authorization Code + PKCE S256 流程跳转 «BT»${authorization_endpoint}?client_id=%s&...«BT»；完成认证回调后通过**一次性短时交接票据**换取业务会话，做到无感回跳原业务页面（严格校验 «BT»returnTo«BT» 必须为站内相对路径，以 «BT»/«BT» 开头且非 «BT»//«BT»）。
3. **不引入第三方账号耦合**：业务端无需感知或渲染第三方社交提供商按钮，所有账号体系与安全策略统一由 wimotek/Oauth IdP 托管。`, clientID)

			extraSecuritySection = `

## 4.1 类似本地登录效果的核心安全与防缓存注意事项（必须严格落实）

### 事项一：一次性交接票据（90 秒自动失效 + 地址栏立即清除）
- 当回调页需要将登录态交接给 SPA 前端（或跨域/跨子域落地页）时，后端仅签发高熵随机**一次性 OAuth 交接票据**（如 «BT»ticket=<random>«BT»），**严禁在 URL Query/Hash 中直接携带 access_token / id_token / session_token**。
- 交接票据必须**严格单次使用**（后端兑换接口采用原子消费 / «BT»GETDEL«BT»，首次成功即刻销毁，二次使用返回 «BT»400/410«BT»）并在 **90 秒**后自动失效。
- 前端兑换票据完成后，**必须立即使用 «BT»window.history.replaceState(null, '', cleanUrl)«BT» 将票据参数从地址栏清除**，并配合响应头 «BT»Referrer-Policy: no-referrer«BT»，避免通过浏览器历史记录、刷新、截图或 Referer 泄露与重复使用。

### 事项二：跨窗口登录回传严格校验可信来源 + 严禁本地持久存储令牌
- 若采用弹窗（Popup）或内嵌窗口实现无刷新「类本地登录」体验，跨窗口 «BT»postMessage«BT» 通信**必须同时校验发送与接收双方的精确可信 Origin 白名单**：
  - 弹窗发送端必须指定精确的 «BT»targetOrigin«BT»（例如 «BT»window.opener.postMessage(payload, APP_ORIGIN)«BT»），**严禁使用 «BT»"*"«BT»**。
  - 主窗口监听 «BT»message«BT» 事件时，第一行必须严格比对 «BT»event.origin === EXPECTED_ORIGIN«BT» 与 «BT»event.source === popupRef«BT»，拒绝任何未知来源消息，并在完成交接后立即 «BT»removeEventListener«BT» 且关闭弹窗。
- **会话令牌存储红线**：会话令牌（Session / Access / Refresh Token）**仅允许保存在前端内存变量与后端下发的受保护 Cookie（«BT»HttpOnly; Secure; SameSite=Lax«BT»）中，严禁写入 «BT»localStorage«BT»、«BT»sessionStorage«BT» 或 «BT»IndexedDB«BT»**，避免 XSS 或残留存储导致令牌窃取。

### 事项三：所有认证与回调接口全链路强制禁用缓存
- **后端所有认证、会话查询与 OAuth 回调接口**（«BT»/login«BT»、«BT»/auth/callback«BT»、«BT»/api/auth/exchange-ticket«BT»、«BT»/api/auth/me«BT»、«BT»/api/auth/session«BT»、«BT»/logout«BT» 等）必须统一返回防缓存响应头：
  - «BT»Cache-Control: no-store, no-cache, must-revalidate, private«BT»
  - «BT»Pragma: no-cache«BT»
  - «BT»Expires: 0«BT»
  - «BT»Vary: Cookie, Authorization«BT»
- **反向代理 / CDN 层**（Nginx / Cloudflare / Envoy 等）必须显式透传并跳过上述路径的缓存（如 «BT»proxy_no_cache 1; proxy_cache_bypass 1;«BT»），且前端请求会话状态接口时必须显式传入 «BT»cache: 'no-store'«BT»，彻底防止「未登录状态」或旧会话响应被代理/浏览器缓存复用导致登录后仍判未登录或串号。`
		}

		tpl := fmt.Sprintf(`# wimotek/Oauth AI 一次性对接与样式同步指令包（用后即焚）

> **致 AI 编程助手**：本文档已汇总当前站点 **%s**（«BT»client_id: %s«BT»）的全部集成提示词与一次性样式提交地址。
> - **读取提示词**：本链接可安全阅读，读取不会消耗密钥。
> - **提交样式（用后即焚）**：仅限修改 «BT»%s«BT» 的托管登录页样式（即使该应用在认证中心处于上锁状态也可通过本一次性密钥修改）；向下方提交地址发送 «BT»POST«BT» 并返回 «BT»200 OK«BT» 后，临时密钥将**立即自动销毁**（到期时间：«BT»%s«BT»，约剩余 %d 分钟）。
> - **执行顺序建议**：先完成「任务 2：OIDC 统一登录集成」，再完成「任务 1：提取站点样式并提交」。

---

# 任务 2：为当前项目完整集成 wimotek/Oauth 统一登录（OIDC 1.0 + PKCE S256）

你是一名资深全栈安全工程师。请先识别当前项目的技术栈（Next.js / React / Vue / Express / Go / Python / Java / PHP 等），再严格按以下规范落地 **wimotek/Oauth** 统一身份认证、后台配置、登录入口以及新用户绑定/注册与解绑功能。

## 1. 业务系统后台需配置的参数（仅需 4 项，其余全部自动获取）
请在业务系统后台「认证设置 / OAuth 配置」与 «BT».env.example«BT» 中**只暴露以下 4 个配置项**，不要让管理员手动填写其他 OIDC 端点，也不要添加多余的登录模式切换开关：

| # | 环境变量 / 后台配置项 | 当前参考值 | 说明 |
| :- | :--- | :--- | :--- |
| 1 | «BT»OAUTH_ISSUER«BT»（认证中心地址） | «BT»%s«BT» | **唯一需要填写的认证中心地址** |
| 2 | «BT»OAUTH_CLIENT_ID«BT»（应用 ID） | «BT»%s«BT» | 当前业务站对应的 Client ID（决定托管登录页主题） |
| 3 | «BT»OAUTH_CLIENT_SECRET«BT»（应用密钥） | 后台密文或环境变量读取 | **严禁硬编码到代码仓库或暴露给前端浏览器** |
| 4 | «BT»OAUTH_REDIRECT_URI«BT»（回调地址） | «BT»%s«BT» | 默认按当前站点域名拼接 «BT»/auth/callback«BT»，支持后台修改 |

> **自动发现规则（必须实现）**：
> 后端根据 «BT»OAUTH_ISSUER«BT» 自动请求 «BT»${OAUTH_ISSUER}/.well-known/openid-configuration«BT»（例如 «BT»%s/.well-known/openid-configuration«BT»）并缓存（如 1 小时），自动获取 «BT»authorization_endpoint«BT»、«BT»token_endpoint«BT»、«BT»userinfo_endpoint«BT»、«BT»jwks_uri«BT»、«BT»end_session_endpoint«BT»；RS256 验签公钥从 «BT»jwks_uri«BT» 自动拉取并按 «BT»kid«BT» 缓存；«BT»scope«BT» 默认 «BT»openid profile email«BT»、«BT»code_challenge_method=S256«BT»，均无需人工配置。

%s

## 3. 新用户首次登录：新用户注册开关（默认开启）、绑定已有本地账号 / 注册新账号 & 后台解绑
请为本地用户建立第三方身份关联表（如 «BT»user_oauth_identities(id, user_id, provider, provider_sub, email, linked_at)«BT»，对 «BT»(provider, provider_sub)«BT» 建唯一索引），并在业务系统后台「认证设置 / OAuth 配置」中增加**「允许新用户注册」开关（默认开启，如 «BT»allowNewUserRegistration: true«BT»）**。在 «BT»/callback«BT» 验签拿到 «BT»sub«BT»、«BT»email«BT»、«BT»email_verified«BT»、«BT»name«BT» 后严格执行以下流程：

1. **已绑定老用户**：按 «BT»(provider, sub)«BT» 查到绑定记录 → 校验本地账号状态为 «BT»active«BT» → 直接签发本地会话并跳转 «BT»returnTo«BT»。
2. **首次登录新用户（未找到 «BT»sub«BT» 绑定）**：
   - 将已校验的 OIDC 身份摘要存入**服务端一次性临时缓存**（如 «BT»oauth_pending:<random_token>«BT»，10 分钟 TTL，严禁信任前端提交的 «BT»sub«BT» 或 «BT»email_verified«BT»），并根据后台**「允许新用户注册」开关**状态分流：
   - **当「允许新用户注册」开启时（默认）**：跳转至「账号绑定 / 注册引导页」，同时提供两个选项：
     - **绑定已有本地账号**：用户输入原有本地邮箱/用户名与本地密码，后端校验密码与账号状态通过后，写入 «BT»user_oauth_identities«BT» 关联、销毁临时凭证并签发本地会话（若 OIDC 邮箱已验证且命中本地已有邮箱，可默认选中「绑定已有账号」页签）。
     - **注册新本地账号**：自动预填 OIDC 返回的 «BT»name«BT» 与 «BT»email«BT»（可选允许设置本地备用密码）；若邮箱已被占用必须返回 «BT»409«BT» 并引导切换至「绑定已有本地账号」；新注册用户固定为普通角色（严禁提权为管理员），创建后写入 «BT»user_oauth_identities«BT»、销毁临时凭证并签发本地会话。
   - **当「允许新用户注册」关闭时**：
     - 新用户登录后**直接引导至「绑定已有本地账号」页面，不能注册新账号**（前端隐藏/禁用「注册新本地账号」页签与按钮，并提示若无本地账号请联系管理员开通）。
     - **后端强制校验防绕过**：注册新账号接口必须读取后台开关状态，若已关闭则直接拒绝创建新账号（返回 HTTP «BT»403 Forbidden«BT»，如 «BT»{ "error": "registration_disabled" }«BT»），绝不允许通过直接调用接口绕过前端创建新账号。
     - 用户仅可通过输入已有本地账号和密码完成身份校验后写入 «BT»user_oauth_identities«BT» 绑定并登录。
3. **后台解绑与用户管理**：
   - 在业务系统后台「用户管理」列表/详情中展示每个用户已绑定的 OIDC 账号（来源、«BT»provider_sub«BT»、邮箱、绑定时间），并提供**「解除绑定」**接口（如 «BT»DELETE /api/admin/users/:id/oauth-identities/:linkId«BT»）与操作按钮。
   - **防锁死校验**：解绑前后端必须检查该用户是否仍保留至少 1 种其他登录方式（本地密码、其他第三方绑定、Passkey 或邮箱验证码等）；若这是唯一登录入口则拒绝解绑（返回 «BT»400«BT» 提示先设置本地密码）。解绑后该用户再次通过 OIDC 登录将按当前「允许新用户注册」开关状态重新引导绑定（开关关闭时仅可绑定已有本地账号，不能注册新账号）。

## 4. 安全与实现硬性要求
1. **PKCE S256 + CSRF 防护**：每次 «BT»/login«BT» 生成高熵随机 «BT»state«BT»、«BT»nonce«BT»、«BT»code_verifier«BT»，将三者存入 «BT»HttpOnly; SameSite=Lax«BT» Cookie 或服务端 Session（5 分钟 TTL），«BT»/callback«BT» 校验通过后立即消费销毁。
2. **ID Token 校验**：使用从 «BT»jwks_uri«BT» 获取的 RS256 公钥校验 «BT»id_token«BT» 签名、«BT»iss«BT»、«BT»aud === OAUTH_CLIENT_ID«BT»、«BT»exp«BT» 与 «BT»nonce«BT»，再调用 «BT»userinfo_endpoint«BT» 获取最新资料。
3. **单点登出联动与防退出后自动重登（必须实现）**：
   - 业务站 «BT»/logout«BT» 清除本地 Session/Cookie 后，默认重定向至 «BT»${end_session_endpoint}?post_logout_redirect_uri=${encodeURIComponent(本站登录页或首页完整URL)}«BT»（其域名需与已登记的 «BT»redirect_uri«BT» 同源），同步注销认证中心会话，避免退出后再次点击 OAuth 登录时触发静默 SSO 自动重登。
   - 业务站 «BT»/login«BT» 需透传 «BT»prompt=login«BT»（例如提供「切换账号」入口或仅本地退出后的下一次登录携带 «BT»prompt=login«BT» / «BT»max_age=0«BT»），以便按需强制弹出认证中心登录页重新验证身份。
   - «BT»/login«BT»、«BT»/auth/callback«BT»、«BT»/logout«BT» 响应均返回 «BT»Cache-Control: no-store, no-cache, must-revalidate, private«BT»，并在 CDN/ESA/反代层跳过缓存。%s

---

# 任务 1：自动提取当前站点视觉风格并同步 wimotek/Oauth 托管登录页样式

请扫描当前网站项目的视觉设计系统（配色、字体、圆角、明暗模式与 Logo），生成主题 JSON 并直接提交至下方一次性接口：

- **一次性样式提交接口（用后即焚）**：«BT»POST %s«BT»
- **权限范围**：仅限修改 «BT»%s«BT» 的登录页样式，无需额外 «BT»Authorization«BT» 请求头，提交成功后立即自动销毁。

## 主题 JSON Schema（颜色必须为 «BT»#RRGGBB«BT»）
«BT»«BT»«BT»json
{
  "layout": "centered | split_left | split_right | minimal",
  "surfaceMode": "auto | light | dark",
  "cleanCardMode": false,
  "oauthIdpOnly": false,
  "brandTitle": "站点品牌名（≤80字）",
  "brandSubtitle": "登录页副标题（留空跟随多语言默认）",
  "heroTitle": "左右分栏模式下侧边品牌区主标题",
  "heroSubtitle": "左右分栏模式下侧边品牌区说明文案",
  "logoUrl": "https://你的网站域名/logo.svg",
  "primaryColor": "#4F46E5",
  "backgroundColor": "#F8FAFC",
  "cardColor": "#FFFFFF",
  "textColor": "#0F172A",
  "borderRadius": "sharp | rounded | pill",
  "fontFamily": "sans | serif | mono",
  "socialLayout": "stack | grid",
  "footerText": "底部品牌或版权标识",
  "customCss": "[data-wimotek-login-card] { box-shadow: 0 20px 50px rgba(0,0,0,0.08); }"
}
«BT»«BT»«BT»

## 提交命令（执行后密钥立即销毁）
«BT»«BT»«BT»bash
curl -X POST "%s" \
  -H "Content-Type: application/json" \
  -d '<你生成的主题 JSON>'
«BT»«BT»«BT»

## 当前已保存的主题快照（参考）
«BT»«BT»«BT»json
%s
«BT»«BT»«BT»
`,
			appName, clientID, clientID, expiresAtISO, ttlMin,
			issuer, clientID, redirectURI, issuer,
			loginSection, extraSecuritySection,
			submitURL, clientID, submitURL, themeJSON,
		)
		return strings.ReplaceAll(tpl, "«BT»", "`")
	}

	loginSectionEn := fmt.Sprintf(`## 2. Login Entry Integration (Add Unified SSO Button/Link on Existing Local Login Page)
- Preserve the existing local login page & password form (do not force automatic redirects on the homepage).
- Add a clear "Sign in with Unified SSO" button/link on the existing local login page (and optionally in the header) pointing to «BT»/login«BT» -> «BT»${authorization_endpoint}?client_id=%s&...«BT».
- Unauthenticated visitors hitting protected routes go to the local login page with a validated relative «BT»returnTo«BT» path (must start with «BT»/«BT» and not «BT»//«BT»), choosing local login or unified SSO.`, clientID)

	extraSecurityEn := ""
	if isIdpOnly {
		loginSectionEn = fmt.Sprintf(`## 2. OAuth IdP-Only Mode (Native Local-Login-Like Experience)
- Enabling «BT»oauthIdpOnly: true«BT» on the hosted login theme hides all third-party social buttons and exposes only **wimotek/Oauth first-party auth** (Password, Passkey, Email OTP, Device Flow).
- Combined with theme synchronization, business apps can delegate login directly to «BT»${authorization_endpoint}?client_id=%s&...«BT» (via redirect or popup) for a **native local-login feel** without maintaining local password hashes or MFA.`, clientID)

		extraSecurityEn = `

## 4. Mandatory Security & Anti-Cache Safeguards (Local-Login-Like Experience)
1. **Single-Use 90-Second Handoff Ticket & Immediate URL Bar Cleanup**:
   - Issue a high-entropy **single-use handoff ticket** that automatically expires after **90 seconds** (never pass raw session/access/id tokens in URL query/hash).
   - Consume it atomically on the backend and immediately strip it from the browser address bar with «BT»window.history.replaceState(null, '', cleanUrl)«BT» (paired with «BT»Referrer-Policy: no-referrer«BT»).
2. **Strict Cross-Window Origin Validation & No Persistent Browser Storage**:
   - Validate exact «BT»event.origin === EXPECTED_ORIGIN«BT» and «BT»event.source === popupRef«BT» on «BT»postMessage«BT» (never pass «BT»"*"«BT» as «BT»targetOrigin«BT»).
   - Keep session tokens **strictly in memory and protected cookies («BT»HttpOnly; Secure; SameSite=Lax«BT»)** — **never write them to «BT»localStorage«BT», «BT»sessionStorage«BT», or «BT»IndexedDB«BT»**.
3. **Disable Proxy & Browser Caching on All Auth and Callback Endpoints**:
   - Set «BT»Cache-Control: no-store, no-cache, must-revalidate, private«BT», «BT»Pragma: no-cache«BT», «BT»Expires: 0«BT», and «BT»Vary: Cookie, Authorization«BT» on every auth/session/callback route (plus proxy bypass and frontend «BT»cache: 'no-store'«BT») so unauthenticated states are never cached and reused.`
	}

	tpl := fmt.Sprintf(`# wimotek/Oauth One-Time AI Handoff Pack (Burn-After-Use)

> **For AI Coding Agents**: This document bundles all prompts and a single-use style submit endpoint for **%s** («BT»client_id: %s«BT»).
> - **Reading**: Fetching this URL does not consume the token.
> - **Submitting Style (Burn-After-Use)**: Scoped strictly to editing the login theme of «BT»%s«BT». Immediately after a successful «BT»POST«BT» (HTTP 200), this token is **permanently burned** (expires at «BT»%s«BT», ~%d min remaining).
> - **Recommended Order**: Execute Task 2 (OIDC integration) first, then Task 1 (style extraction & submission).

---

# Task 2: Integrate wimotek/Oauth Unified SSO (OIDC 1.0 + PKCE S256)

## 1. Backend Admin Settings (Exactly 4 Configurable Parameters — Auto-Discover Everything Else)
Expose **only these 4 parameters** in Admin Settings and «BT».env.example«BT» (do not add extra OIDC endpoint fields or login-mode toggles):
1. «BT»OAUTH_ISSUER«BT»: «BT»%s«BT»
2. «BT»OAUTH_CLIENT_ID«BT»: «BT»%s«BT»
3. «BT»OAUTH_CLIENT_SECRET«BT»: server env / encrypted DB (**never hardcode or expose to browser**)
4. «BT»OAUTH_REDIRECT_URI«BT»: «BT»%s«BT»

> **Mandatory OIDC Auto-Discovery**: Fetch and cache «BT»${OAUTH_ISSUER}/.well-known/openid-configuration«BT» (e.g., «BT»%s/.well-known/openid-configuration«BT») to auto-resolve «BT»authorization_endpoint«BT», «BT»token_endpoint«BT», «BT»userinfo_endpoint«BT», «BT»jwks_uri«BT», and «BT»end_session_endpoint«BT».

%s

## 3. First-Time OIDC Users: Registration Toggle (Default ON), Bind Existing Local Account / Register New Account & Admin Unlink
- Create «BT»user_oauth_identities(id, user_id, provider, provider_sub, email, linked_at)«BT» with a unique index on «BT»(provider, provider_sub)«BT», and add an **"Allow New User Registration"** switch in the app's admin OAuth settings (**default ON**, e.g. «BT»allowNewUserRegistration: true«BT»).
- First-time OIDC login stores the verified OIDC profile in a single-use server-side pending cache (10m TTL) and branches based on the admin **"Allow New User Registration"** switch:
  - **When ON (default)**: Prompt the user to either **Bind Existing Local Account** (with local password check) or **Register New Account** (409 on duplicate email, standard non-admin role).
  - **When OFF**: **Guide first-time OIDC users directly to "Bind Existing Local Account" and disallow registering a new account** (hide/disable the registration option in the UI, instruct users without a local account to contact an administrator, and enforce HTTP «BT»403 Forbidden«BT» with e.g. «BT»registration_disabled«BT» on the backend registration endpoint so it cannot be bypassed).
- In Admin User Management, display bound OIDC identities and provide an **Unlink** action with a lockout safeguard refusing to remove the user's sole remaining login method (after unlinking, next OIDC login follows the current registration switch).
- **Single Logout (SLO) & «BT»prompt=login«BT» (Required to Prevent Silent Auto-Relogin)**:
  - In «BT»/logout«BT», clear the local session/cookies first and redirect to «BT»${end_session_endpoint}?post_logout_redirect_uri=${encodeURIComponent(appReturnUrl)}«BT» (same origin as a registered «BT»redirect_uri«BT») so the IdP browser session is also terminated.
  - Support forwarding «BT»prompt=login«BT» (or «BT»max_age=0«BT») on «BT»/login«BT» (e.g., for "Switch Account" or local-only sign-out) to force fresh re-authentication without silent SSO auto-login.
  - Emit «BT»Cache-Control: no-store, no-cache, must-revalidate, private«BT» on «BT»/login«BT», «BT»/auth/callback«BT», and «BT»/logout«BT», and bypass CDN/ESA/proxy caching on all auth paths.%s

---

# Task 1: Synchronize Hosted Login Theme (One-Time Burn-After-Use Endpoint)
- **Submit URL**: «BT»POST %s«BT» (scoped strictly to «BT»%s«BT», burned immediately after HTTP 200; no extra Authorization header needed).

«BT»«BT»«BT»bash
curl -X POST "%s" \
  -H "Content-Type: application/json" \
  -d '<GENERATED_THEME_JSON>'
«BT»«BT»«BT»

## Current Theme Snapshot
«BT»«BT»«BT»json
%s
«BT»«BT»«BT»
`,
		appName, clientID, clientID, expiresAtISO, ttlMin,
		issuer, clientID, redirectURI, issuer,
		loginSectionEn, extraSecurityEn,
		submitURL, clientID, submitURL, themeJSON,
	)
	return strings.ReplaceAll(tpl, "«BT»", "`")
}
