package api

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/wimotek/oauth/internal/auth"
	"github.com/wimotek/oauth/internal/store"
)

type platformTierConfig struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	NameZh             string `json:"nameZh"`
	Description        string `json:"description"`
	DescriptionZh      string `json:"descriptionZh"`
	MaxApps            int    `json:"maxApps"` // 0 means unlimited
	AllowCleanCardPage bool   `json:"allowCleanCardPage"`
	SortOrder          int    `json:"sortOrder"`
}

type platformTierInput struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	NameZh             string `json:"nameZh"`
	Description        string `json:"description"`
	DescriptionZh      string `json:"descriptionZh"`
	MaxApps            int    `json:"maxApps"`
	AllowCleanCardPage *bool  `json:"allowCleanCardPage"`
	SortOrder          int    `json:"sortOrder"`
}

type appQuotaStatus struct {
	Used            int    `json:"used"`
	Limit           int    `json:"limit"` // 0 means unlimited
	Unlimited       bool   `json:"unlimited"`
	Remaining       *int   `json:"remaining"`
	CanCreate       bool   `json:"canCreate"`
	CanUseCleanCard bool   `json:"canUseCleanCard"`
	TierID          string `json:"tierId"`
	TierName        string `json:"tierName"`
	TierNameZh      string `json:"tierNameZh"`
	OverrideActive  bool   `json:"overrideActive"`
}

type platformUser struct {
	ID                     string
	Email                  string
	DisplayName            string
	Role                   string // "super_admin" | "developer"
	TierID                 string
	MaxAppsOverride        *int
	AllowCleanCardOverride *bool
	PasswordHash           string
	Status                 string // "active" | "banned"
	CreatedAt              string
	LastLoginAt            string
}

type platformUserDTO struct {
	ID                     string         `json:"id"`
	Email                  string         `json:"email"`
	DisplayName            string         `json:"displayName"`
	Role                   string         `json:"role"`
	TierID                 string         `json:"tierId"`
	MaxAppsOverride        *int           `json:"maxAppsOverride"`
	AllowCleanCardOverride *bool          `json:"allowCleanCardOverride"`
	Status                 string         `json:"status"`
	AppCount               int            `json:"appCount"`
	Quota                  appQuotaStatus `json:"quota"`
	CreatedAt              string         `json:"createdAt"`
	LastLoginAt            string         `json:"lastLoginAt"`
}

var tierIDSanitizeRe = regexp.MustCompile(`[^a-z0-9_-]`)

func defaultPlatformTiers() []platformTierConfig {
	return []platformTierConfig{
		{
			ID:                 "free",
			Name:               "Free",
			NameZh:             "免费版",
			Description:        "Starter tier for personal projects & testing",
			DescriptionZh:      "个人开发与基础测试接入",
			MaxApps:            2,
			AllowCleanCardPage: false,
			SortOrder:          1,
		},
		{
			ID:                 "pro",
			Name:               "Pro",
			NameZh:             "专业版",
			Description:        "Production teams running multiple OAuth apps",
			DescriptionZh:      "成长型团队与多应用生产接入",
			MaxApps:            10,
			AllowCleanCardPage: true,
			SortOrder:          2,
		},
		{
			ID:                 "business",
			Name:               "Business",
			NameZh:             "商业版",
			Description:        "Commercial multi-product suites & SaaS tenants",
			DescriptionZh:      "商业多产品矩阵与高并发租户",
			MaxApps:            50,
			AllowCleanCardPage: true,
			SortOrder:          3,
		},
		{
			ID:                 "enterprise",
			Name:               "Enterprise",
			NameZh:             "企业版",
			Description:        "Unlimited OAuth client applications for enterprise scale",
			DescriptionZh:      "大型企业不限应用创建配额",
			MaxApps:            0,
			AllowCleanCardPage: true,
			SortOrder:          4,
		},
	}
}

func sanitizePlatformTierInputs(in []platformTierInput) []platformTierConfig {
	defaults := defaultPlatformTiers()
	if len(in) == 0 {
		return defaults
	}
	fallbackByID := make(map[string]platformTierConfig, len(defaults))
	for _, d := range defaults {
		fallbackByID[d.ID] = d
	}
	seen := make(map[string]bool)
	out := make([]platformTierConfig, 0, len(in))
	for idx, raw := range in {
		id := tierIDSanitizeRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(raw.ID)), "")
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		fb, hasFb := fallbackByID[id]
		name := strings.TrimSpace(raw.Name)
		if name == "" {
			if hasFb {
				name = fb.Name
			} else {
				name = strings.ToUpper(id)
			}
		}
		nameZh := strings.TrimSpace(raw.NameZh)
		if nameZh == "" {
			if hasFb {
				nameZh = fb.NameZh
			} else {
				nameZh = name
			}
		}
		desc := strings.TrimSpace(raw.Description)
		if desc == "" && hasFb {
			desc = fb.Description
		}
		descZh := strings.TrimSpace(raw.DescriptionZh)
		if descZh == "" {
			if hasFb {
				descZh = fb.DescriptionZh
			} else {
				descZh = desc
			}
		}
		maxApps := raw.MaxApps
		if maxApps < 0 {
			if hasFb {
				maxApps = fb.MaxApps
			} else {
				maxApps = 2
			}
		}
		if maxApps > 100000 {
			maxApps = 100000
		}
		order := raw.SortOrder
		if order <= 0 {
			order = idx + 1
		}
		allowClean := id != "free"
		if hasFb {
			allowClean = fb.AllowCleanCardPage
		}
		if raw.AllowCleanCardPage != nil {
			allowClean = *raw.AllowCleanCardPage
		}
		out = append(out, platformTierConfig{
			ID:                 id,
			Name:               truncateRunes(name, 48),
			NameZh:             truncateRunes(nameZh, 48),
			Description:        truncateRunes(desc, 200),
			DescriptionZh:      truncateRunes(descZh, 200),
			MaxApps:            maxApps,
			AllowCleanCardPage: allowClean,
			SortOrder:          order,
		})
	}
	if len(out) == 0 {
		return defaults
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].SortOrder < out[j].SortOrder
	})
	return out
}

func (s *appServer) normalizePlatformTierIDLocked(tierID string) string {
	tiers := s.platformTiers
	if len(tiers) == 0 {
		tiers = defaultPlatformTiers()
		s.platformTiers = tiers
	}
	candidate := strings.ToLower(strings.TrimSpace(tierID))
	for _, t := range tiers {
		if t.ID == candidate {
			return t.ID
		}
	}
	return tiers[0].ID
}

func (s *appServer) loadPlatformStateLocked(ctx context.Context) {
	if len(s.platformTiers) == 0 {
		s.platformTiers = defaultPlatformTiers()
	}
	if s.repo == nil {
		return
	}
	if rawTiers, ok, err := s.repo.GetSetting(ctx, "platform_tiers"); err == nil && ok && rawTiers != "" {
		var parsed []platformTierInput
		if json.Unmarshal([]byte(rawTiers), &parsed) == nil && len(parsed) > 0 {
			s.platformTiers = sanitizePlatformTierInputs(parsed)
		}
	}
	cleanOverrides := make(map[string]bool)
	if rawOv, ok, err := s.repo.GetSetting(ctx, "platform_user_clean_card_overrides"); err == nil && ok && rawOv != "" {
		_ = json.Unmarshal([]byte(rawOv), &cleanOverrides)
	}
	if recs, err := s.repo.ListPlatformUsers(ctx); err == nil {
		users := make([]platformUser, 0, len(recs))
		for _, rec := range recs {
			role := rec.Role
			if role != "super_admin" {
				role = "developer"
			}
			var cleanOv *bool
			if v, exists := cleanOverrides[rec.ID]; exists {
				vc := v
				cleanOv = &vc
			}
			users = append(users, platformUser{
				ID:                     rec.ID,
				Email:                  strings.ToLower(strings.TrimSpace(rec.Email)),
				DisplayName:            defaultStr(strings.TrimSpace(rec.DisplayName), rec.Email),
				Role:                   role,
				TierID:                 s.normalizePlatformTierIDLocked(rec.TierID),
				MaxAppsOverride:        rec.MaxAppsOverride,
				AllowCleanCardOverride: cleanOv,
				PasswordHash:           rec.PasswordHash,
				Status:                 defaultStr(rec.Status, "active"),
				CreatedAt:              formatUnixISO(rec.CreatedAt),
				LastLoginAt:            formatUnixISO(rec.LastLoginAt),
			})
		}
		s.platformUsers = users
	}
	cfg := s.cfgMgr.Get()
	if cfg.Initialized && strings.TrimSpace(cfg.AdminEmail) != "" {
		s.syncSuperAdminPlatformUserLocked(cfg.AdminEmail, cfg.AdminPasswordHash)
	}
}

func (s *appServer) syncSuperAdminPlatformUserLocked(email, pwHash string) {
	normEmail := strings.ToLower(strings.TrimSpace(email))
	if normEmail == "" {
		return
	}
	nowISO := time.Now().UTC().Format(time.RFC3339)
	for i := range s.platformUsers {
		if s.platformUsers[i].ID == "usr_super_admin" {
			s.platformUsers[i].Email = normEmail
			s.platformUsers[i].Role = "super_admin"
			s.platformUsers[i].TierID = "enterprise"
			s.platformUsers[i].Status = "active"
			if pwHash != "" {
				s.platformUsers[i].PasswordHash = pwHash
			}
			s.persistPlatformUserLocked(s.platformUsers[i])
			return
		}
	}
	adminPU := platformUser{
		ID:           "usr_super_admin",
		Email:        normEmail,
		DisplayName:  "System Admin",
		Role:         "super_admin",
		TierID:       "enterprise",
		PasswordHash: pwHash,
		Status:       "active",
		CreatedAt:    nowISO,
		LastLoginAt:  nowISO,
	}
	s.platformUsers = append([]platformUser{adminPU}, s.platformUsers...)
	s.persistPlatformUserLocked(adminPU)
}

func (s *appServer) persistPlatformTiersLocked() {
	if s.repo == nil {
		return
	}
	if raw, err := json.Marshal(s.platformTiers); err == nil {
		_ = s.repo.SetSetting(context.Background(), "platform_tiers", string(raw))
	}
}

func (s *appServer) persistPlatformUserLocked(u platformUser) error {
	if s.repo == nil {
		return nil
	}
	return s.repo.UpsertPlatformUser(context.Background(), store.PlatformUserRecord{
		ID:              u.ID,
		Email:           u.Email,
		DisplayName:     u.DisplayName,
		Role:            u.Role,
		TierID:          u.TierID,
		MaxAppsOverride: u.MaxAppsOverride,
		PasswordHash:    u.PasswordHash,
		Status:          u.Status,
		CreatedAt:       parseISOUnix(u.CreatedAt),
		LastLoginAt:     parseISOUnix(u.LastLoginAt),
	})
}

func (s *appServer) persistPlatformUserCleanCardOverridesLocked() {
	if s.repo == nil {
		return
	}
	out := make(map[string]bool)
	for _, u := range s.platformUsers {
		if u.AllowCleanCardOverride != nil {
			out[u.ID] = *u.AllowCleanCardOverride
		}
	}
	if raw, err := json.Marshal(out); err == nil {
		_ = s.repo.SetSetting(context.Background(), "platform_user_clean_card_overrides", string(raw))
	}
}

func (s *appServer) persistDeletePlatformUserLocked(id string) {
	if s.repo == nil {
		return
	}
	_ = s.repo.DeletePlatformUser(context.Background(), id)
	s.persistPlatformUserCleanCardOverridesLocked()
}

func (s *appServer) countActivePlatformAdminsLocked() int {
	n := 0
	for _, u := range s.platformUsers {
		if u.Role == "super_admin" && u.Status == "active" {
			n++
		}
	}
	return n
}

func (s *appServer) countOwnedAppsLocked(userID string) int {
	n := 0
	for _, a := range s.apps {
		owner := a.OwnerID
		if owner == "" {
			owner = "usr_super_admin"
		}
		if owner == userID {
			n++
		}
	}
	return n
}

func (s *appServer) computeQuotaLocked(role, tierID string, maxAppsOverride *int, allowCleanCardOverride *bool, status string, used int) appQuotaStatus {
	if len(s.platformTiers) == 0 {
		s.platformTiers = defaultPlatformTiers()
	}
	if used < 0 {
		used = 0
	}
	if role == "super_admin" {
		ent := s.platformTiers[len(s.platformTiers)-1]
		for _, t := range s.platformTiers {
			if t.ID == "enterprise" {
				ent = t
				break
			}
		}
		return appQuotaStatus{
			Used:            used,
			Limit:           0,
			Unlimited:       true,
			Remaining:       nil,
			CanCreate:       status != "banned",
			CanUseCleanCard: status != "banned",
			TierID:          ent.ID,
			TierName:        ent.Name,
			TierNameZh:      ent.NameZh,
			OverrideActive:  false,
		}
	}
	resolvedID := s.normalizePlatformTierIDLocked(tierID)
	tier := s.platformTiers[0]
	for _, t := range s.platformTiers {
		if t.ID == resolvedID {
			tier = t
			break
		}
	}
	limit := tier.MaxApps
	overrideActive := false
	if maxAppsOverride != nil && *maxAppsOverride >= 0 {
		limit = *maxAppsOverride
		overrideActive = true
	}
	unlimited := limit == 0
	var rem *int
	if !unlimited {
		r := limit - used
		if r < 0 {
			r = 0
		}
		rem = &r
	}
	canCreate := status != "banned" && (unlimited || used < limit)
	canUseCleanCard := false
	if status != "banned" {
		if allowCleanCardOverride != nil {
			canUseCleanCard = *allowCleanCardOverride
		} else {
			canUseCleanCard = tier.AllowCleanCardPage
		}
	}
	return appQuotaStatus{
		Used:            used,
		Limit:           limit,
		Unlimited:       unlimited,
		Remaining:       rem,
		CanCreate:       canCreate,
		CanUseCleanCard: canUseCleanCard,
		TierID:          tier.ID,
		TierName:        tier.Name,
		TierNameZh:      tier.NameZh,
		OverrideActive:  overrideActive,
	}
}

func (s *appServer) isAppCleanCardEligibleLocked(app oauthApplication) bool {
	if app.CleanCardAuthorized {
		return true
	}
	ownerID := app.OwnerID
	if ownerID == "" || ownerID == "usr_super_admin" {
		return true
	}
	for _, pu := range s.platformUsers {
		if pu.ID == ownerID {
			q := s.computeQuotaLocked(pu.Role, pu.TierID, pu.MaxAppsOverride, pu.AllowCleanCardOverride, pu.Status, s.countOwnedAppsLocked(pu.ID))
			return q.CanUseCleanCard
		}
	}
	return false
}

func (s *appServer) effectivePublicThemeLocked(app oauthApplication) loginThemeConfig {
	theme := defaultLoginTheme(app.Name)
	if app.LoginTheme != nil {
		theme = normalizeLoginTheme(*app.LoginTheme, app.Name)
	}
	if !s.isAppCleanCardEligibleLocked(app) {
		theme.CleanCardMode = false
		theme.OAuthIdpOnly = false
	}
	return theme
}

func (s *appServer) serializePlatformUserLocked(u platformUser) platformUserDTO {
	appCount := s.countOwnedAppsLocked(u.ID)
	q := s.computeQuotaLocked(u.Role, u.TierID, u.MaxAppsOverride, u.AllowCleanCardOverride, u.Status, appCount)
	return platformUserDTO{
		ID:                     u.ID,
		Email:                  u.Email,
		DisplayName:            u.DisplayName,
		Role:                   u.Role,
		TierID:                 q.TierID,
		MaxAppsOverride:        u.MaxAppsOverride,
		AllowCleanCardOverride: u.AllowCleanCardOverride,
		Status:                 u.Status,
		AppCount:               appCount,
		Quota:                  q,
		CreatedAt:              u.CreatedAt,
		LastLoginAt:            u.LastLoginAt,
	}
}

func (s *appServer) serializeAllPlatformUsersLocked() []platformUserDTO {
	out := make([]platformUserDTO, 0, len(s.platformUsers))
	for _, u := range s.platformUsers {
		out = append(out, s.serializePlatformUserLocked(u))
	}
	return out
}

func (s *appServer) buildConsoleAuthUserLocked(pUser platformUser, provider string) authUser {
	q := s.computeQuotaLocked(pUser.Role, pUser.TierID, pUser.MaxAppsOverride, pUser.AllowCleanCardOverride, pUser.Status, s.countOwnedAppsLocked(pUser.ID))
	return authUser{
		Sub:      pUser.ID,
		Email:    pUser.Email,
		Name:     pUser.DisplayName,
		Role:     pUser.Role,
		Provider: provider,
		TierID:   q.TierID,
		TierName: q.TierName,
		Quota:    &q,
	}
}

func (s *appServer) resolveActorQuotaLocked(actor authUser) appQuotaStatus {
	for _, pu := range s.platformUsers {
		if pu.ID == actor.Sub {
			return s.computeQuotaLocked(pu.Role, pu.TierID, pu.MaxAppsOverride, pu.AllowCleanCardOverride, pu.Status, s.countOwnedAppsLocked(pu.ID))
		}
	}
	return s.computeQuotaLocked(actor.Role, actor.TierID, nil, nil, "active", s.countOwnedAppsLocked(actor.Sub))
}

func (s *appServer) canManageAppLocked(actor authUser, app oauthApplication) bool {
	if actor.Role == "super_admin" {
		return true
	}
	if actor.Role == "developer" && actor.Sub != "" && app.OwnerID != "" && app.OwnerID == actor.Sub {
		return true
	}
	return false
}

func (s *appServer) serializeAppForActorLocked(app oauthApplication, actor authUser) oauthApplication {
	cp := app
	if cp.OwnerID == "" {
		cp.OwnerID = "usr_super_admin"
	}
	cp.CleanCardAuthorized = app.CleanCardAuthorized
	cp.CleanCardEligible = s.isAppCleanCardEligibleLocked(app)
	if cp.LoginTheme != nil && !cp.CleanCardEligible && (cp.LoginTheme.CleanCardMode || cp.LoginTheme.OAuthIdpOnly) {
		tCopy := *cp.LoginTheme
		tCopy.CleanCardMode = false
		tCopy.OAuthIdpOnly = false
		cp.LoginTheme = &tCopy
	}
	if actor.Role == "super_admin" {
		for _, pu := range s.platformUsers {
			if pu.ID == cp.OwnerID {
				cp.OwnerEmail = pu.Email
				cp.OwnerName = pu.DisplayName
				break
			}
		}
		if cp.OwnerEmail == "" {
			cp.OwnerEmail = s.cfgMgr.Get().AdminEmail
			cp.OwnerName = "System Admin"
		}
	} else {
		cp.OwnerEmail = ""
		cp.OwnerName = ""
	}
	return cp
}

func (s *appServer) listAppsForActorLocked(actor authUser) []oauthApplication {
	out := make([]oauthApplication, 0, len(s.apps))
	for _, a := range s.apps {
		if !s.canManageAppLocked(actor, a) {
			continue
		}
		out = append(out, s.serializeAppForActorLocked(a, actor))
	}
	return out
}

func (s *appServer) revokeUserSessionsLocked(userID string) {
	for tok, sess := range s.sessions {
		if sess.Sub == userID {
			delete(s.sessions, tok)
			if s.repo != nil {
				_ = s.repo.DeleteSession(context.Background(), tok)
			}
		}
	}
}

func (s *appServer) resolveConsoleActorLocked(r *http.Request) (authUser, bool, bool) {
	tok, _ := extractSessionToken(r)
	if tok == "" {
		return authUser{}, false, true
	}
	u, ok := s.resolveSessionLocked(tok)
	if !ok {
		return authUser{}, false, true
	}
	for _, pu := range s.platformUsers {
		if pu.ID == u.Sub {
			if pu.Status != "active" {
				delete(s.sessions, tok)
				if s.repo != nil {
					_ = s.repo.DeleteSession(context.Background(), tok)
				}
				return authUser{}, true, false
			}
			fresh := s.buildConsoleAuthUserLocked(pu, u.Provider)
			s.sessions[tok] = fresh
			return fresh, true, true
		}
	}
	if u.Role != "super_admin" {
		return authUser{}, true, false
	}
	for _, usr := range s.users {
		if usr.ID == u.Sub && usr.Status != "active" {
			return authUser{}, true, false
		}
	}
	q := s.resolveActorQuotaLocked(u)
	u.Quota = &q
	return u, true, true
}

func (s *appServer) requireConsoleAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok, fromCookie := extractSessionToken(r)
		if tok == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized", "message": "Authentication required."})
			return
		}
		if fromCookie && !verifyCookieCSRF(r) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "csrf_rejected", "message": "Cross-site state-changing request rejected."})
			return
		}
		s.mu.Lock()
		u, found, active := s.resolveConsoleActorLocked(r)
		s.mu.Unlock()
		if !found {
			if fromCookie {
				s.clearSessionCookie(w, r)
			}
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized", "message": "Session expired. Please sign in again."})
			return
		}
		if !active {
			if fromCookie {
				s.clearSessionCookie(w, r)
			}
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "account_banned", "message": "This platform account is suspended or lacks console privileges."})
			return
		}
		if u.Role != "super_admin" && u.Role != "developer" {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden", "message": "Platform console access is required."})
			return
		}
		next(w, r)
	}
}

// ============================================================================
// Commercial Platform Tiers & Platform User Admin Handlers (Super Admin Only)
// ============================================================================

func (s *appServer) handleListPlatformTiers(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	tiers := append([]platformTierConfig(nil), s.platformTiers...)
	s.mu.RUnlock()
	if len(tiers) == 0 {
		tiers = defaultPlatformTiers()
	}
	writeJSON(w, http.StatusOK, map[string]any{"tiers": tiers})
}

func (s *appServer) handleUpdatePlatformTiers(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Tiers []platformTierInput `json:"tiers"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Tiers) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_tiers", "message": "At least one platform tier configuration is required."})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.platformTiers = sanitizePlatformTierInputs(body.Tiers)
	s.persistPlatformTiersLocked()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"tiers": s.platformTiers,
		"users": s.serializeAllPlatformUsersLocked(),
	})
}

func (s *appServer) handleListPlatformUsers(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"users": s.serializeAllPlatformUsersLocked(),
		"tiers": s.platformTiers,
	})
}

func (s *appServer) handleCreatePlatformUser(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email                  string `json:"email"`
		DisplayName            string `json:"displayName"`
		Password               string `json:"password"`
		Role                   string `json:"role"`
		TierID                 string `json:"tierId"`
		MaxAppsOverride        *int   `json:"maxAppsOverride"`
		AllowCleanCardOverride *bool  `json:"allowCleanCardOverride"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": "Invalid JSON payload"})
		return
	}
	normEmail := strings.ToLower(strings.TrimSpace(body.Email))
	if !strings.Contains(normEmail, "@") || len(normEmail) < 5 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_email", "message": "Valid email address is required."})
		return
	}
	if len(body.Password) < 8 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "weak_password", "message": "Password must be at least 8 characters."})
		return
	}
	if body.MaxAppsOverride != nil && (*body.MaxAppsOverride < 0 || *body.MaxAppsOverride > 100000) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_override", "message": "Custom app quota override must be between 0 and 100000."})
		return
	}
	hash, err := auth.HashPasswordArgon2id(body.Password)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "hash_error", "message": err.Error()})
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.platformUsers {
		if strings.EqualFold(existing.Email, normEmail) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "email_exists", "message": "A platform user with this email already exists."})
			return
		}
	}

	role := "developer"
	if body.Role == "super_admin" {
		role = "super_admin"
	}
	tierID := "enterprise"
	var overridePtr *int
	var cleanCardOverridePtr *bool
	if role != "super_admin" {
		tierID = s.normalizePlatformTierIDLocked(body.TierID)
		if body.MaxAppsOverride != nil {
			v := *body.MaxAppsOverride
			overridePtr = &v
		}
		if body.AllowCleanCardOverride != nil {
			vc := *body.AllowCleanCardOverride
			cleanCardOverridePtr = &vc
		}
	}
	displayName := strings.TrimSpace(body.DisplayName)
	if displayName == "" {
		displayName = strings.Split(normEmail, "@")[0]
	}
	nowISO := time.Now().UTC().Format(time.RFC3339)
	created := platformUser{
		ID:                     "pusr_" + randomHex(5),
		Email:                  normEmail,
		DisplayName:            truncateRunes(displayName, 64),
		Role:                   role,
		TierID:                 tierID,
		MaxAppsOverride:        overridePtr,
		AllowCleanCardOverride: cleanCardOverridePtr,
		PasswordHash:           hash,
		Status:                 "active",
		CreatedAt:              nowISO,
		LastLoginAt:            nowISO,
	}
	if err := s.persistPlatformUserLocked(created); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "db_write_error", "message": err.Error()})
		return
	}
	s.platformUsers = append(s.platformUsers, created)
	s.persistPlatformUserCleanCardOverridesLocked()
	writeJSON(w, http.StatusCreated, map[string]any{
		"user":  s.serializePlatformUserLocked(created),
		"users": s.serializeAllPlatformUsersLocked(),
	})
}

func (s *appServer) handleUpdatePlatformUser(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		Email                  *string         `json:"email"`
		DisplayName            *string         `json:"displayName"`
		Role                   *string         `json:"role"`
		TierID                 *string         `json:"tierId"`
		MaxAppsOverride        json.RawMessage `json:"maxAppsOverride"`
		AllowCleanCardOverride json.RawMessage `json:"allowCleanCardOverride"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": "Invalid JSON payload"})
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	me, _, _ := s.resolveConsoleActorLocked(r)

	idx := -1
	for i := range s.platformUsers {
		if s.platformUsers[i].ID == id {
			idx = i
			break
		}
	}
	if idx == -1 {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "user_not_found", "message": "Platform user not found."})
		return
	}

	if body.Email != nil {
		norm := strings.ToLower(strings.TrimSpace(*body.Email))
		if !strings.Contains(norm, "@") {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_email", "message": "Invalid email address."})
			return
		}
		for i, u := range s.platformUsers {
			if i != idx && strings.EqualFold(u.Email, norm) {
				writeJSON(w, http.StatusConflict, map[string]any{"error": "email_exists", "message": "Email already assigned to another platform user."})
				return
			}
		}
		s.platformUsers[idx].Email = norm
	}
	if body.DisplayName != nil && strings.TrimSpace(*body.DisplayName) != "" {
		s.platformUsers[idx].DisplayName = truncateRunes(strings.TrimSpace(*body.DisplayName), 64)
	}
	if body.Role != nil {
		nextRole := "developer"
		if *body.Role == "super_admin" {
			nextRole = "super_admin"
		}
		if s.platformUsers[idx].Role == "super_admin" && nextRole != "super_admin" {
			if s.platformUsers[idx].ID == me.Sub {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "cannot_demote_self", "message": "You cannot demote your own super-admin account."})
				return
			}
			if s.countActivePlatformAdminsLocked() <= 1 {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "last_super_admin", "message": "At least one active super administrator must remain."})
				return
			}
		}
		s.platformUsers[idx].Role = nextRole
	}
	if s.platformUsers[idx].Role == "super_admin" {
		s.platformUsers[idx].TierID = "enterprise"
		s.platformUsers[idx].MaxAppsOverride = nil
		s.platformUsers[idx].AllowCleanCardOverride = nil
	} else {
		if body.TierID != nil {
			s.platformUsers[idx].TierID = s.normalizePlatformTierIDLocked(*body.TierID)
		}
		if len(body.MaxAppsOverride) > 0 {
			trimmed := strings.TrimSpace(string(body.MaxAppsOverride))
			if trimmed == "null" || trimmed == `""` {
				s.platformUsers[idx].MaxAppsOverride = nil
			} else {
				var parsed int
				if err := json.Unmarshal(body.MaxAppsOverride, &parsed); err != nil || parsed < 0 || parsed > 100000 {
					writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_override", "message": "Custom app quota override must be a non-negative integer."})
					return
				}
				s.platformUsers[idx].MaxAppsOverride = &parsed
			}
		}
		if len(body.AllowCleanCardOverride) > 0 {
			trimmed := strings.TrimSpace(string(body.AllowCleanCardOverride))
			if trimmed == "null" || trimmed == `""` {
				s.platformUsers[idx].AllowCleanCardOverride = nil
			} else {
				var parsed bool
				if err := json.Unmarshal(body.AllowCleanCardOverride, &parsed); err != nil {
					writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_clean_card_override", "message": "Clean card override must be boolean or null."})
					return
				}
				s.platformUsers[idx].AllowCleanCardOverride = &parsed
			}
		}
	}

	if err := s.persistPlatformUserLocked(s.platformUsers[idx]); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "db_write_error", "message": err.Error()})
		return
	}
	s.persistPlatformUserCleanCardOverridesLocked()
	if s.platformUsers[idx].ID == "usr_super_admin" {
		cfg := s.cfgMgr.Get()
		if !strings.EqualFold(cfg.AdminEmail, s.platformUsers[idx].Email) {
			cfg.AdminEmail = s.platformUsers[idx].Email
			_ = s.cfgMgr.Update(cfg)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":  s.serializePlatformUserLocked(s.platformUsers[idx]),
		"users": s.serializeAllPlatformUsersLocked(),
	})
}

func (s *appServer) handleResetPlatformUserPassword(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Password) < 8 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "weak_password", "message": "Password must be at least 8 characters."})
		return
	}
	hash, err := auth.HashPasswordArgon2id(body.Password)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "hash_error", "message": err.Error()})
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.platformUsers {
		if s.platformUsers[i].ID == id {
			s.platformUsers[i].PasswordHash = hash
			if err := s.persistPlatformUserLocked(s.platformUsers[i]); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "db_write_error", "message": err.Error()})
				return
			}
			if s.platformUsers[i].ID == "usr_super_admin" {
				cfg := s.cfgMgr.Get()
				cfg.AdminPasswordHash = hash
				_ = s.cfgMgr.Update(cfg)
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":   true,
				"user": s.serializePlatformUserLocked(s.platformUsers[i]),
			})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"error": "user_not_found", "message": "Platform user not found."})
}

func (s *appServer) handlePlatformUserStatus(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		Status string `json:"status"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	nextStatus := "active"
	if body.Status == "banned" {
		nextStatus = "banned"
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	me, _, _ := s.resolveConsoleActorLocked(r)
	for i := range s.platformUsers {
		if s.platformUsers[i].ID == id {
			if nextStatus == "banned" {
				if s.platformUsers[i].ID == me.Sub {
					writeJSON(w, http.StatusBadRequest, map[string]any{"error": "cannot_ban_self", "message": "You cannot suspend your own active account."})
					return
				}
				if s.platformUsers[i].Role == "super_admin" && s.countActivePlatformAdminsLocked() <= 1 {
					writeJSON(w, http.StatusBadRequest, map[string]any{"error": "last_super_admin", "message": "Cannot suspend the last active super administrator."})
					return
				}
				s.revokeUserSessionsLocked(id)
			}
			s.platformUsers[i].Status = nextStatus
			if err := s.persistPlatformUserLocked(s.platformUsers[i]); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "db_write_error", "message": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":    true,
				"user":  s.serializePlatformUserLocked(s.platformUsers[i]),
				"users": s.serializeAllPlatformUsersLocked(),
			})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"error": "user_not_found", "message": "Platform user not found."})
}

func (s *appServer) handleDeletePlatformUser(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	cascade := r.URL.Query().Get("cascade") == "true"

	s.mu.Lock()
	defer s.mu.Unlock()
	me, _, _ := s.resolveConsoleActorLocked(r)
	for i, u := range s.platformUsers {
		if u.ID == id {
			if u.ID == me.Sub {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "cannot_delete_self", "message": "You cannot delete your own active account."})
				return
			}
			if u.Role == "super_admin" && s.countActivePlatformAdminsLocked() <= 1 {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "last_super_admin", "message": "Cannot delete the last active super administrator."})
				return
			}
			owned := s.countOwnedAppsLocked(u.ID)
			if owned > 0 && !cascade {
				writeJSON(w, http.StatusConflict, map[string]any{
					"error":   "user_owns_applications",
					"message": "This user still owns OAuth applications. Delete or reassign them first, or confirm cascade delete.",
				})
				return
			}
			if cascade && owned > 0 {
				kept := make([]oauthApplication, 0, len(s.apps))
				for _, a := range s.apps {
					if a.OwnerID == u.ID {
						s.persistDeleteAppLocked(a.ID)
						continue
					}
					kept = append(kept, a)
				}
				s.apps = kept
				s.persistAppLocksLocked()
				s.persistAppDisabledLocked()
			}
			s.platformUsers = append(s.platformUsers[:i], s.platformUsers[i+1:]...)
			s.persistDeletePlatformUserLocked(id)
			s.revokeUserSessionsLocked(id)
			writeJSON(w, http.StatusOK, map[string]any{
				"deleted": true,
				"users":   s.serializeAllPlatformUsersLocked(),
			})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"error": "user_not_found", "message": "Platform user not found."})
}
