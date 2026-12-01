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

	entryMode := "direct_redirect"
	if body.LoginEntryMode == "button_trigger" || body.LoginEntryMode == "local_button" {
		entryMode = "button_trigger"
	}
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
	aiInstruction := fmt.Sprintf(
		"Please fetch and read all prompts at this one-time handoff link: %s , then execute Task 2 (full OIDC integration, 5 admin settings, Mode A/B toggle, first-time user bind/register & admin unlink) and Task 1 (extract this site's styling and POST it directly to the one-time burn-after-use submit endpoint inside the document).",
		handoffURL,
	)
	if isZh {
		aiInstruction = fmt.Sprintf(
			"请先访问并完整阅读此一次性链接里的全部提示词：%s ，然后严格按照其中的任务 2（完成 OIDC 集成、5项后台配置、方式A/B切换与新用户绑定/注册及解绑）和任务 1（提取本站样式并直接 POST 到文档内的一次性样式提交地址，提交成功后该密钥将自动用后即焚）执行。",
			handoffURL,
		)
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
	modeCode := "direct_redirect"
	if loginEntryMode == "button_trigger" || loginEntryMode == "local_button" {
		modeCode = "local_button"
	}

	if isZh {
		defaultModeLabel := "方式 A · 直接跳转统一登录页（«BT»direct_redirect«BT»）"
		if modeCode == "local_button" {
			defaultModeLabel = "方式 B · 在原本地登录页增加统一登录入口（«BT»local_button«BT»）"
		}
		tpl := fmt.Sprintf(`# wimotek/Oauth AI 一次性对接与样式同步指令包（用后即焚）

> **致 AI 编程助手**：本文档已汇总当前站点 **%s**（«BT»client_id: %s«BT»）的全部集成提示词与一次性样式提交地址。
> - **读取提示词**：本链接可安全阅读，读取不会消耗密钥。
> - **提交样式（用后即焚）**：仅限修改 «BT»%s«BT» 的托管登录页样式（即使该应用在认证中心处于上锁状态也可通过本一次性密钥修改）；向下方提交地址发送 «BT»POST«BT» 并返回 «BT»200 OK«BT» 后，临时密钥将**立即自动销毁**（到期时间：«BT»%s«BT»，约剩余 %d 分钟）。
> - **执行顺序建议**：先完成「任务 2：OIDC 统一登录集成」，再完成「任务 1：提取站点样式并提交」。

---

# 任务 2：为当前项目完整集成 wimotek/Oauth 统一登录（OIDC 1.0 + PKCE S256）

你是一名资深全栈安全工程师。请先识别当前项目的技术栈（Next.js / React / Vue / Express / Go / Python / Java / PHP 等），再严格按以下规范落地 **wimotek/Oauth** 统一身份认证、后台配置、入口模式切换以及新用户绑定/注册与解绑功能。

## 1. 业务系统后台需配置的参数（仅需 5 项，其余全部自动获取）
请在业务系统后台「认证设置 / OAuth 配置」与 «BT».env.example«BT» 中**只暴露以下 5 个配置项**，不要让管理员手动填写其他 OIDC 端点：

| # | 环境变量 / 后台配置项 | 当前参考值 | 说明 |
| :- | :--- | :--- | :--- |
| 1 | «BT»OAUTH_ISSUER«BT»（认证中心地址） | «BT»%s«BT» | **唯一需要填写的认证中心地址** |
| 2 | «BT»OAUTH_CLIENT_ID«BT»（应用 ID） | «BT»%s«BT» | 当前业务站对应的 Client ID（决定托管登录页主题） |
| 3 | «BT»OAUTH_CLIENT_SECRET«BT»（应用密钥） | 后台密文或环境变量读取 | **严禁硬编码到代码仓库或暴露给前端浏览器** |
| 4 | «BT»OAUTH_REDIRECT_URI«BT»（回调地址） | «BT»%s«BT» | 默认按当前站点域名拼接 «BT»/auth/callback«BT»，支持后台修改 |
| 5 | «BT»OAUTH_LOGIN_MODE«BT»（登录入口方式） | «BT»%s«BT» | 后台创建切换设置：**方式 A（直接跳转）** / **方式 B（原本地登录页加入口）** |

> **自动发现规则（必须实现）**：
> 后端根据 «BT»OAUTH_ISSUER«BT» 自动请求 «BT»${OAUTH_ISSUER}/.well-known/openid-configuration«BT»（例如 «BT»%s/.well-known/openid-configuration«BT»）并缓存（如 1 小时），自动获取 «BT»authorization_endpoint«BT»、«BT»token_endpoint«BT»、«BT»userinfo_endpoint«BT»、«BT»jwks_uri«BT»、«BT»end_session_endpoint«BT»；RS256 验签公钥从 «BT»jwks_uri«BT» 自动拉取并按 «BT»kid«BT» 缓存；«BT»scope«BT» 默认 «BT»openid profile email«BT»、«BT»code_challenge_method=S256«BT»，均无需人工配置。

## 2. 为被集成网站后台创建两种登录入口方式切换设置
请在被集成的业务系统后台「认证设置」中**创建「登录入口方式」切换设置**（初始默认可设为 **%s**，由业务站管理员在后台随时切换并实时生效），两种方式均需完整实现：

- **方式 A · 直接跳转统一登录页（«BT»direct_redirect«BT»）**：
  1. **禁止生成多余的「点击登录」空白中间页**。未登录访问首页（«BT»/«BT»）或任意受保护页面时，服务端中间件 / 路由守卫直接 «BT»302«BT»（或前端 «BT»window.location.replace('/login')«BT»）发起 OIDC 授权并跳转至 «BT»${authorization_endpoint}?client_id=%s&...«BT»。
  2. 自动跳转前保存原站内相对路径 «BT»returnTo«BT»（严格校验以 «BT»/«BT» 开头且非 «BT»//«BT»，防止开放重定向），回调成功后自动回跳。
  3. **防止重定向死循环**：用户主动点击退出登录后停留在静态 «BT»/logged-out«BT» 页（或 «BT»/callback«BT» 出错时停留在错误提示页），此时不自动跳转，仅提供「重新登录」链接。

- **方式 B · 在原本地登录页增加统一登录链接或按钮（«BT»local_button«BT»）**：
  1. **保留业务系统原有的本地登录页与账号密码登录表单**，不在首页强制跳转。
  2. 在**原本地登录页**（以及按需在导航栏登录入口）增加一个清晰的「使用统一认证登录 / SSO 登录」按钮或链接，用户点击后跳转 «BT»/login«BT» → «BT»${authorization_endpoint}?client_id=%s&...«BT»；原本地账号仍可照常使用本地表单登录。
  3. 未登录访问受保护页面时跳转至原本地登录页（携带安全相对路径 «BT»returnTo«BT»），由用户自主选择本地登录或点击统一认证登录。

## 3. 新用户首次登录：绑定已有本地账号 / 注册新账号 & 后台解绑
请为本地用户建立第三方身份关联表（如 «BT»user_oauth_identities(id, user_id, provider, provider_sub, email, linked_at)«BT»，对 «BT»(provider, provider_sub)«BT» 建唯一索引），并在 «BT»/callback«BT» 验签拿到 «BT»sub«BT»、«BT»email«BT»、«BT»email_verified«BT»、«BT»name«BT» 后严格执行以下流程：

1. **已绑定老用户**：按 «BT»(provider, sub)«BT» 查到绑定记录 → 校验本地账号状态为 «BT»active«BT» → 直接签发本地会话并跳转 «BT»returnTo«BT»。
2. **首次登录新用户（未找到 «BT»sub«BT» 绑定）**：
   - 将已校验的 OIDC 身份摘要存入**服务端一次性临时缓存**（如 «BT»oauth_pending:<random_token>«BT»，10 分钟 TTL，严禁信任前端提交的 «BT»sub«BT» 或 «BT»email_verified«BT»），跳转至「账号绑定 / 注册引导页」，提供两个选项：
     - **绑定已有本地账号**：用户输入原有本地邮箱/用户名与本地密码，后端校验密码与账号状态通过后，写入 «BT»user_oauth_identities«BT» 关联、销毁临时凭证并签发本地会话（若 OIDC 邮箱已验证且命中本地已有邮箱，可默认选中「绑定已有账号」页签）。
     - **注册新本地账号**：自动预填 OIDC 返回的 «BT»name«BT» 与 «BT»email«BT»（可选允许设置本地备用密码）；若邮箱已被占用必须返回 «BT»409«BT» 并引导切换至「绑定已有本地账号」；新注册用户固定为普通角色（严禁提权为管理员），创建后写入 «BT»user_oauth_identities«BT»、销毁临时凭证并签发本地会话。
3. **后台解绑与用户管理**：
   - 在业务系统后台「用户管理」列表/详情中展示每个用户已绑定的 OIDC 账号（来源、«BT»provider_sub«BT»、邮箱、绑定时间），并提供**「解除绑定」**接口（如 «BT»DELETE /api/admin/users/:id/oauth-identities/:linkId«BT»）与操作按钮。
   - **防锁死校验**：解绑前后端必须检查该用户是否仍保留至少 1 种其他登录方式（本地密码、其他第三方绑定、Passkey 或邮箱验证码等）；若这是唯一登录入口则拒绝解绑（返回 «BT»400«BT» 提示先设置本地密码）。解绑后该用户再次通过 OIDC 登录将重新提示绑定或注册。

## 4. 安全与实现硬性要求
1. **PKCE S256 + CSRF 防护**：每次 «BT»/login«BT» 生成高熵随机 «BT»state«BT»、«BT»nonce«BT»、«BT»code_verifier«BT»，将三者存入 «BT»HttpOnly; SameSite=Lax«BT» Cookie 或服务端 Session（5 分钟 TTL），«BT»/callback«BT» 校验通过后立即消费销毁。
2. **ID Token 校验**：使用从 «BT»jwks_uri«BT» 获取的 RS256 公钥校验 «BT»id_token«BT» 签名、«BT»iss«BT»、«BT»aud === OAUTH_CLIENT_ID«BT»、«BT»exp«BT» 与 «BT»nonce«BT»，再调用 «BT»userinfo_endpoint«BT» 获取最新资料。
3. **登出联动**：实现 «BT»/logout«BT» 清除本地会话并按需跳转 «BT»end_session_endpoint«BT»。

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
			issuer, clientID, redirectURI, modeCode, issuer,
			defaultModeLabel, clientID, clientID,
			submitURL, clientID, submitURL, themeJSON,
		)
		return strings.ReplaceAll(tpl, "«BT»", "`")
	}

	defaultModeLabelEn := "Mode A · Direct Auto-Redirect («BT»direct_redirect«BT»)"
	if modeCode == "local_button" {
		defaultModeLabelEn = "Mode B · Add SSO Button/Link on Existing Local Login Page («BT»local_button«BT»)"
	}
	tpl := fmt.Sprintf(`# wimotek/Oauth One-Time AI Handoff Pack (Burn-After-Use)

> **For AI Coding Agents**: This document bundles all prompts and a single-use style submit endpoint for **%s** («BT»client_id: %s«BT»).
> - **Reading**: Fetching this URL does not consume the token.
> - **Submitting Style (Burn-After-Use)**: Scoped strictly to editing the login theme of «BT»%s«BT». Immediately after a successful «BT»POST«BT» (HTTP 200), this token is **permanently burned** (expires at «BT»%s«BT», ~%d min remaining).
> - **Recommended Order**: Execute Task 2 (OIDC integration) first, then Task 1 (style extraction & submission).

---

# Task 2: Integrate wimotek/Oauth Unified SSO (OIDC 1.0 + PKCE S256)

## 1. Backend Admin Settings (Exactly 5 Configurable Parameters — Auto-Discover Everything Else)
Expose **only these 5 parameters** in Admin Settings and «BT».env.example«BT»:
1. «BT»OAUTH_ISSUER«BT»: «BT»%s«BT»
2. «BT»OAUTH_CLIENT_ID«BT»: «BT»%s«BT»
3. «BT»OAUTH_CLIENT_SECRET«BT»: server env / encrypted DB (**never hardcode or expose to browser**)
4. «BT»OAUTH_REDIRECT_URI«BT»: «BT»%s«BT»
5. «BT»OAUTH_LOGIN_MODE«BT»: «BT»%s«BT» (Admin toggle between Mode A and Mode B)

> **Mandatory OIDC Auto-Discovery**: Fetch and cache «BT»${OAUTH_ISSUER}/.well-known/openid-configuration«BT» (e.g., «BT»%s/.well-known/openid-configuration«BT») to auto-resolve «BT»authorization_endpoint«BT», «BT»token_endpoint«BT», «BT»userinfo_endpoint«BT», «BT»jwks_uri«BT», and «BT»end_session_endpoint«BT».

## 2. Two Login Entry Modes (With Live Admin Switch — Default: %s)
- **Mode A («BT»direct_redirect«BT»)**: Immediately redirect unauthenticated visitors to «BT»${authorization_endpoint}?client_id=%s&...«BT» (no blank splash page), preserve validated relative «BT»returnTo«BT», and keep «BT»/logged-out«BT» static.
- **Mode B («BT»local_button«BT»)**: Preserve the existing local login page & password form and add an SSO login button/link directly on the local login page pointing to «BT»/login«BT» -> «BT»${authorization_endpoint}?client_id=%s&...«BT».

## 3. First-Time OIDC Users: Bind Existing Local Account / Register New Account & Admin Unlink
- Create «BT»user_oauth_identities(id, user_id, provider, provider_sub, email, linked_at)«BT» with a unique index on «BT»(provider, provider_sub)«BT».
- First-time OIDC login stores verified OIDC profile in a single-use server-side pending cache (10m TTL) and prompts the user to either **Bind Existing Local Account** (with local password check) or **Register New Account** (409 on duplicate email, standard non-admin role).
- In Admin User Management, display bound OIDC identities and provide an **Unlink** action with a lockout safeguard refusing to remove the user's sole remaining login method.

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
		issuer, clientID, redirectURI, modeCode, issuer,
		defaultModeLabelEn, clientID, clientID,
		submitURL, clientID, submitURL, themeJSON,
	)
	return strings.ReplaceAll(tpl, "«BT»", "`")
}
