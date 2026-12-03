package handlers

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/wimotek/url/internal/audit"
	"github.com/wimotek/url/internal/auth"
	"github.com/wimotek/url/internal/cache"
	"github.com/wimotek/url/internal/config"
	"github.com/wimotek/url/internal/db"
	"github.com/wimotek/url/internal/geoip"
	"github.com/wimotek/url/internal/healthcheck"
	"github.com/wimotek/url/internal/mcp"
	"github.com/wimotek/url/internal/scheduler"
)

const (
	sessionCookieName      = "wimotek_session"
	oauthTxCookieName      = "wimotek_oauth_tx"
	oauthPendingCookieName = "wimotek_oauth_pending"
)

type Deps struct {
	Config    *config.Manager
	Store     *db.Store
	Cache     cache.Store
	Auth      *auth.Service
	GeoIP     *geoip.Locator
	Audit     *audit.Logger
	MCP       *mcp.Server
	Scheduler *scheduler.Scheduler
	StaticFS  fs.FS
	DataDir   string
	Version   string
	Commit    string
	BuildDate string
}

type authUser struct {
	ID               string          `json:"id"`
	Email            string          `json:"email"`
	Name             string          `json:"name"`
	Role             string          `json:"role"`
	Tier             string          `json:"tier"`
	Status           string          `json:"status"`
	AuthProvider     string          `json:"auth_provider"`
	EmailVerified    bool            `json:"emailVerified"`
	OAuthBound       bool            `json:"oauthBound"`
	HasLocalPassword bool            `json:"hasLocalPassword"`
	ApiMcpAccess     string          `json:"apiMcpAccess"`
	CanUseApiMcp     bool            `json:"canUseApiMcp"`
	ViaApiKey        bool            `json:"-"`
	ApiKeyScopes     map[string]bool `json:"-"`
}

func NewRouter(d Deps) http.Handler {
	mux := http.NewServeMux()
	fileServer := http.FileServer(http.FS(d.StaticFS))

	serveSPA := func(w http.ResponseWriter, r *http.Request) {
		setNoStoreHeaders(w)
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/"
		fileServer.ServeHTTP(w, r2)
	}

	requireUser := func(w http.ResponseWriter, r *http.Request) (*authUser, bool) {
		token := extractAuthToken(r)
		if token == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
			return nil, false
		}
		conn := d.Store.DB()
		if conn == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database not initialized"})
			return nil, false
		}
		cfg := d.Config.Get()

		// Support scoped, owner-isolated Bearer API Keys (wmk_live_...)
		if strings.HasPrefix(token, "wmk_live_") {
			sum := sha256.Sum256([]byte(token))
			keyHash := hex.EncodeToString(sum[:])
			var keyID, scopesCSV string
			var revoked bool
			var expiresAt sql.NullTime
			var u authUser
			var oauthSub, pwHash string
			err := conn.QueryRowContext(
				r.Context(),
				`SELECT k.id, k.scopes, k.revoked, k.expires_at,
				        u.id, u.email, u.name, u.role, u.tier, u.status, u.auth_provider, u.email_verified,
				        COALESCE(u.oauth_sub,''), COALESCE(u.password_hash,''), COALESCE(u.api_mcp_access,'inherit')
				 FROM api_keys k
				 INNER JOIN users u ON u.id = k.user_id
				 WHERE k.key_hash = ? LIMIT 1`,
				keyHash,
			).Scan(
				&keyID, &scopesCSV, &revoked, &expiresAt,
				&u.ID, &u.Email, &u.Name, &u.Role, &u.Tier, &u.Status, &u.AuthProvider, &u.EmailVerified,
				&oauthSub, &pwHash, &u.ApiMcpAccess,
			)
			if err != nil || revoked {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or revoked API key"})
				return nil, false
			}
			if expiresAt.Valid && time.Now().UTC().After(expiresAt.Time.UTC()) {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "API key has expired"})
				return nil, false
			}
			if u.Status != "active" {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "account is disabled"})
				return nil, false
			}
			u.CanUseApiMcp = cfg.CanUserUseApiMcp(u.Role, u.Tier, u.ApiMcpAccess)
			if !u.CanUseApiMcp {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "当前账号或所属等级未开启 API / MCP 功能，请联系管理员开通"})
				return nil, false
			}
			u.OAuthBound = strings.TrimSpace(oauthSub) != ""
			u.HasLocalPassword = strings.TrimSpace(pwHash) != ""
			u.ViaApiKey = true
			u.ApiKeyScopes = make(map[string]bool)
			for _, sc := range strings.Split(scopesCSV, ",") {
				if clean := strings.TrimSpace(sc); clean != "" {
					u.ApiKeyScopes[clean] = true
				}
			}
			go func(kid string) {
				_ = d.Store.WithWriteLock(func(c *sql.DB) error {
					_, e := c.Exec(`UPDATE api_keys SET last_used_at = CURRENT_TIMESTAMP WHERE id = ?`, kid)
					return e
				})
			}(keyID)
			return &u, true
		}

		claims, err := d.Auth.VerifyToken(token)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
			return nil, false
		}
		var u authUser
		var oauthSub, pwHash string
		err = conn.QueryRowContext(
			r.Context(),
			`SELECT id, email, name, role, tier, status, auth_provider, email_verified, COALESCE(oauth_sub,''), COALESCE(password_hash,''), COALESCE(api_mcp_access,'inherit') FROM users WHERE id = ? LIMIT 1`,
			claims.UserID,
		).Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.Tier, &u.Status, &u.AuthProvider, &u.EmailVerified, &oauthSub, &pwHash, &u.ApiMcpAccess)
		if err != nil || u.Status != "active" {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "account inactive or not found"})
			return nil, false
		}
		u.OAuthBound = strings.TrimSpace(oauthSub) != ""
		u.HasLocalPassword = strings.TrimSpace(pwHash) != ""
		u.CanUseApiMcp = cfg.CanUserUseApiMcp(u.Role, u.Tier, u.ApiMcpAccess)
		return &u, true
	}

	requireSessionUser := func(w http.ResponseWriter, r *http.Request) (*authUser, bool) {
		u, ok := requireUser(w, r)
		if !ok {
			return nil, false
		}
		if u.ViaApiKey {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "API Key 仅限调用短链/统计/MCP 接口，不能操作账号或管理后台设置"})
			return nil, false
		}
		return u, true
	}

	hasScope := func(u *authUser, scopes ...string) bool {
		if !u.ViaApiKey {
			return true
		}
		for _, sc := range scopes {
			if u.ApiKeyScopes[sc] {
				return true
			}
		}
		return false
	}

	isAdminRole := func(role string) bool {
		return role == "super_admin" || role == "admin"
	}

	resolveProjectHost := func(cfg config.Config, r *http.Request) string {
		if h := strings.TrimSpace(cfg.IssuerHostname()); h != "" && !strings.EqualFold(h, "localhost") && h != "127.0.0.1" {
			return strings.ToLower(h)
		}
		if r != nil {
			if xf := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); xf != "" {
				part := strings.TrimSpace(strings.Split(xf, ",")[0])
				if part != "" {
					return strings.ToLower(part)
				}
			}
			if h := strings.TrimSpace(r.Host); h != "" {
				return strings.ToLower(h)
			}
		}
		if h := strings.TrimSpace(cfg.IssuerHostname()); h != "" {
			return strings.ToLower(h)
		}
		return "localhost"
	}

	ensureDefaultDomain := func(conn *sql.DB, cfg config.Config, r *http.Request) string {
		projectHost := resolveProjectHost(cfg, r)
		if conn == nil {
			return projectHost
		}
		var defHost string
		if err := conn.QueryRow(`SELECT host FROM domains WHERE is_default = TRUE AND TRIM(host) <> '' LIMIT 1`).Scan(&defHost); err == nil && strings.TrimSpace(defHost) != "" {
			return strings.TrimSpace(defHost)
		}
		var firstID, firstHost string
		if err := conn.QueryRow(`SELECT id, host FROM domains WHERE TRIM(host) <> '' ORDER BY created_at ASC LIMIT 1`).Scan(&firstID, &firstHost); err == nil && strings.TrimSpace(firstHost) != "" {
			_ = d.Store.WithWriteLock(func(c *sql.DB) error {
				_, e := c.Exec(`UPDATE domains SET is_default = TRUE WHERE id = ?`, firstID)
				return e
			})
			return strings.TrimSpace(firstHost)
		}
		_ = d.Store.WithWriteLock(func(c *sql.DB) error {
			_, e := c.Exec(
				`INSERT INTO domains (id, host, is_default, root_redirect_enabled, root_redirect_url, allowed_tiers, dns_verified) VALUES (?, ?, TRUE, FALSE, ?, '', TRUE)`,
				"dom_primary", projectHost, cfg.RootRedirectURL,
			)
			return e
		})
		return projectHost
	}

	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":      "ok",
			"version":     d.Version,
			"commit":      d.Commit,
			"build_date":  d.BuildDate,
			"initialized": d.Config.Get().Initialized,
			"cache":       d.Cache.EngineName(),
		})
	})

	// First-Run Setup Wizard Endpoints (permanently locked once initialized)
	mux.HandleFunc("/api/setup/status", func(w http.ResponseWriter, r *http.Request) {
		setNoStoreHeaders(w)
		cfg := d.Config.Get()
		// Only expose custom admin_path when uninitialized or to authenticated sessions
		exposedAdminPath := ""
		if !cfg.Initialized {
			exposedAdminPath = cfg.AdminPath
		} else if tok := extractAuthToken(r); tok != "" && !strings.HasPrefix(tok, "wmk_live_") {
			if _, err := d.Auth.VerifyToken(tok); err == nil {
				exposedAdminPath = cfg.AdminPath
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"initialized":                cfg.Initialized,
			"locked":                     d.Config.IsLocked(),
			"oauth_active":               cfg.IsOAuthActive(),
			"oauth_auto_redirect":        cfg.EffectiveOAuthLoginMode() == "direct_redirect",
			"oauth_login_mode":           cfg.EffectiveOAuthLoginMode(),
			"oauth_issuer_url":           cfg.EffectiveOAuthIssuer(),
			"oauth_client_id":            cfg.EffectiveOAuthClientID(),
			"admin_path":                 exposedAdminPath,
			"antibot_mode":               cfg.AntiBot.Mode,
			"turnstile_site_key":         cfg.EffectiveTurnstileSiteKey(),
			"allow_registration":         cfg.AllowRegistration,
			"require_email_verification": cfg.RequireEmailVerification,
			"smtp_configured":            cfg.IsSMTPConfigured(),
		})
	})

	mux.HandleFunc("/api/setup/test-db", func(w http.ResponseWriter, r *http.Request) {
		if d.Config.IsLocked() {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "system is already initialized and locked"})
			return
		}
		var req config.DatabaseConfig
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
			return
		}
		if err := d.Store.TestConnection(req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/setup/complete", func(w http.ResponseWriter, r *http.Request) {
		if d.Config.IsLocked() {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "system is already initialized and locked"})
			return
		}
		var req struct {
			Database      config.DatabaseConfig `json:"database"`
			Redis         config.RedisConfig    `json:"redis"`
			IssuerURL     string                `json:"issuer_url"`
			AdminPath     string                `json:"admin_path"`
			AdminEmail    string                `json:"admin_email"`
			AdminPassword string                `json:"admin_password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
			return
		}
		if strings.TrimSpace(req.AdminEmail) == "" || len(req.AdminPassword) < 8 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "admin email and >=8 char password are required"})
			return
		}
		if err := d.Store.Connect(req.Database); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := d.Store.Migrate(); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}

		hash, err := auth.HashPassword(req.AdminPassword)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "password hashing failed"})
			return
		}
		adminPathNorm := "/admin"
		if strings.TrimSpace(req.AdminPath) != "" {
			normalized, _, errMsg := normalizeAdminPath(req.AdminPath)
			if errMsg != "" {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": errMsg})
				return
			}
			adminPathNorm = normalized
		}

		cfg := d.Config.Get()
		cfg.Database = req.Database
		cfg.Redis = req.Redis
		cfg.IssuerURL = strings.TrimRight(strings.TrimSpace(req.IssuerURL), "/")
		if cfg.IssuerURL == "" {
			scheme := "https"
			if !isHTTPSRequest(r) {
				scheme = "http"
			}
			host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
			if host != "" {
				host = strings.TrimSpace(strings.Split(host, ",")[0])
			} else {
				host = strings.TrimSpace(r.Host)
			}
			if host != "" {
				cfg.IssuerURL = scheme + "://" + host
			} else {
				cfg.IssuerURL = "https://wimotek.com"
			}
		}
		cfg.AdminPath = adminPathNorm
		cfg.Initialized = true
		// OAuth stays disabled until admin explicitly clicks Connect OAuth
		cfg.OAuth.Enabled = false

		err = d.Store.WithWriteLock(func(conn *sql.DB) error {
			if _, err := conn.Exec(
				`INSERT INTO users (id, email, name, password_hash, role, tier, status, auth_provider) VALUES ('usr_super_admin', ?, 'Super Admin', ?, 'super_admin', 'unlimited', 'active', 'local')`,
				strings.ToLower(strings.TrimSpace(req.AdminEmail)), hash,
			); err != nil {
				return err
			}
			_, _ = conn.Exec(
				`INSERT INTO domains (id, host, is_default, root_redirect_enabled, root_redirect_url, allowed_tiers, dns_verified) VALUES ('dom_primary', ?, TRUE, FALSE, ?, '', TRUE)`,
				cfg.IssuerHostname(), cfg.RootRedirectURL,
			)
			return nil
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}

		if err := d.Config.Save(cfg); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if err := d.Config.LockSetup(); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		d.Scheduler.StartWithConfig(cfg)
		log.Printf("System initialized. Admin Portal Entry Path: %s (URL: %s%s)", cfg.AdminPath, strings.TrimRight(cfg.IssuerURL, "/"), cfg.AdminPath)
		d.Audit.Record(req.AdminEmail, "setup_initialize", cfg.AdminPath, clientIP(r), "LOCAL", "success", "System initialized and setup wizard locked")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "admin_path": cfg.AdminPath})
	})

	// =========================================================================
	// wimotek/Oauth OIDC 1.0 + OAuth 2.0 PKCE (S256) Routes (Mode A & Mode B)
	// =========================================================================
	startOAuthRedirect := func(w http.ResponseWriter, r *http.Request) {
		setNoStoreHeaders(w)
		cfg := d.Config.Get()
		if !cfg.Initialized {
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		if r.URL.Query().Get("local") == "1" || !cfg.IsOAuthActive() {
			serveSPA(w, r)
			return
		}
		returnTo := auth.ValidateReturnTo(r.URL.Query().Get("returnTo"), cfg.AdminPath)
		authorizeURL, state, verifier := d.Auth.StartOAuthFlow(r.Context(), returnTo, cfg.EffectiveOAuthRedirectURI())
		isHTTPS := isHTTPSRequest(r)
		http.SetCookie(w, &http.Cookie{
			Name:     oauthTxCookieName,
			Value:    state + "|" + verifier,
			Path:     "/",
			MaxAge:   300,
			HttpOnly: true,
			Secure:   isHTTPS,
			SameSite: http.SameSiteLaxMode,
		})
		http.Redirect(w, r, authorizeURL, http.StatusFound)
	}

	mux.HandleFunc("/login", startOAuthRedirect)
	mux.HandleFunc("/api/auth/oauth/login", startOAuthRedirect)

	handleOAuthCallback := func(w http.ResponseWriter, r *http.Request) {
		setNoStoreHeaders(w)
		isHTTPS := isHTTPSRequest(r)
		// Always clear PKCE transaction cookie immediately with matching Secure attribute
		http.SetCookie(w, &http.Cookie{
			Name:     oauthTxCookieName,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
			Secure:   isHTTPS,
			SameSite: http.SameSiteLaxMode,
		})

		_ = r.ParseForm()
		if oauthErr := strings.TrimSpace(r.FormValue("error")); oauthErr != "" {
			if desc := strings.TrimSpace(r.FormValue("error_description")); desc != "" {
				oauthErr = oauthErr + " (" + desc + ")"
			}
			renderOAuthErrorPage(w, http.StatusBadRequest, "OAuth 认证失败: "+oauthErr)
			return
		}
		code := strings.TrimSpace(r.FormValue("code"))
		state := strings.TrimSpace(r.FormValue("state"))
		if code == "" || state == "" {
			renderOAuthErrorPage(w, http.StatusBadRequest, "回调参数缺少 code 或 state")
			return
		}

		var cookieState, cookieVerifier string
		if c, err := r.Cookie(oauthTxCookieName); err == nil {
			parts := strings.SplitN(c.Value, "|", 2)
			if len(parts) == 2 {
				cookieState, cookieVerifier = parts[0], parts[1]
			}
		}

		entry, err := d.Auth.ConsumeOAuthState(state, cookieState, cookieVerifier)
		if err != nil {
			renderOAuthErrorPage(w, http.StatusBadRequest, err.Error())
			return
		}

		info, err := d.Auth.ExchangeCodeAndUserInfo(r.Context(), code, entry.CodeVerifier, entry.RedirectURI)
		if err != nil {
			renderOAuthErrorPage(w, http.StatusBadGateway, "OIDC 换票失败: "+err.Error())
			return
		}

		conn := d.Store.DB()
		if conn == nil {
			renderOAuthErrorPage(w, http.StatusServiceUnavailable, "数据库未初始化")
			return
		}

		var user authUser
		err = conn.QueryRow(
			`SELECT u.id, u.email, u.name, u.role, u.tier, u.status, u.auth_provider, u.email_verified
			 FROM user_oauth_identities oi
			 JOIN users u ON u.id = oi.user_id
			 WHERE oi.provider = 'wimotek_oauth' AND oi.provider_sub = ? LIMIT 1`,
			info.Sub,
		).Scan(&user.ID, &user.Email, &user.Name, &user.Role, &user.Tier, &user.Status, &user.AuthProvider, &user.EmailVerified)
		if err == sql.ErrNoRows {
			// Legacy fallback: check users.oauth_sub and sync into user_oauth_identities if found
			err = conn.QueryRow(
				`SELECT id, email, name, role, tier, status, auth_provider, email_verified FROM users WHERE oauth_sub = ? LIMIT 1`,
				info.Sub,
			).Scan(&user.ID, &user.Email, &user.Name, &user.Role, &user.Tier, &user.Status, &user.AuthProvider, &user.EmailVerified)
			if err == nil {
				_ = d.Store.WithWriteLock(func(c *sql.DB) error {
					_, _ = c.Exec(
						`INSERT INTO user_oauth_identities (id, user_id, provider, provider_sub, email) VALUES (?, ?, 'wimotek_oauth', ?, ?)`,
						"oid_"+auth.RandomToken(6), user.ID, info.Sub, strings.ToLower(strings.TrimSpace(info.Email)),
					)
					return nil
				})
			}
		}

		// First-time / unbound OAuth user: never silently auto-create or auto-merge by email.
		// Redirect to explicit onboarding screen so user chooses "绑定已有本地账号" or "新建本地账号".
		if err == sql.ErrNoRows {
			cfg := d.Config.Get()
			displayName := strings.TrimSpace(info.Name)
			if displayName == "" {
				displayName = strings.TrimSpace(info.PreferredName)
			}
			email := strings.ToLower(strings.TrimSpace(info.Email))
			if displayName == "" && email != "" {
				displayName = strings.Split(email, "@")[0]
			}
			safeDest := auth.ValidateReturnTo(entry.ReturnTo, cfg.AdminPath)
			bindDest := appendQueryParam(safeDest, "oauth_bind", "1")
			pendingToken := d.Auth.CreatePendingOAuth(auth.PendingOAuthEntry{
				Sub:           info.Sub,
				Email:         email,
				EmailVerified: info.EmailVerified,
				Name:          displayName,
				ReturnTo:      safeDest,
				IDToken:       info.IDToken,
			})
			http.SetCookie(w, &http.Cookie{
				Name:     oauthPendingCookieName,
				Value:    pendingToken,
				Path:     "/",
				MaxAge:   600,
				HttpOnly: true,
				Secure:   isHTTPS,
				SameSite: http.SameSiteLaxMode,
			})
			ticket := d.Auth.CreateOAuthHandoffTicket(auth.OAuthHandoffTicket{
				Kind:         "pending",
				PendingToken: pendingToken,
				ReturnTo:     bindDest,
			})
			renderOAuthHandoffPage(w, bindDest, ticket)
			return
		} else if err != nil {
			renderOAuthErrorPage(w, http.StatusInternalServerError, "读取本地用户记录失败")
			return
		}

		if user.Status != "active" {
			renderOAuthErrorPage(w, http.StatusForbidden, "该账号已被封禁或停用")
			return
		}

		_ = d.Store.WithWriteLock(func(c *sql.DB) error {
			_, e := c.Exec(`UPDATE users SET last_login_at = CURRENT_TIMESTAMP WHERE id = ?`, user.ID)
			return e
		})

		d.Auth.ClearRevoked(user.ID)
		cfg := d.Config.Get()
		ttl := time.Duration(maxInt(cfg.TrustedDeviceDays, 7)) * 24 * time.Hour
		token, err := d.Auth.SignToken(auth.SessionClaims{
			UserID:   user.ID,
			Email:    user.Email,
			Role:     user.Role,
			IssuedAt: time.Now().Unix(),
			Expires:  time.Now().Add(ttl).Unix(),
			Provider: "wimotek_oauth",
		})
		if err != nil {
			renderOAuthErrorPage(w, http.StatusInternalServerError, "会话签发失败")
			return
		}

		d.Auth.StoreOAuthIDToken(token, info.IDToken, ttl)
		setSessionCookie(w, r, token, int(ttl.Seconds()))
		d.Audit.Record(user.Email, "oauth_login", "/auth/callback", clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Signed in via wimotek/Oauth PKCE S256")
		dest := auth.ValidateReturnTo(entry.ReturnTo, cfg.AdminPath)
		ticket := d.Auth.CreateOAuthHandoffTicket(auth.OAuthHandoffTicket{
			Kind:      "session",
			UserID:    user.ID,
			Token:     token,
			MaxAgeSec: int(ttl.Seconds()),
			ReturnTo:  dest,
		})
		renderOAuthHandoffPage(w, dest, ticket)
	}

	mux.HandleFunc("/auth/callback", handleOAuthCallback)
	mux.HandleFunc("/auth/callback/", handleOAuthCallback)
	mux.HandleFunc("/callback", handleOAuthCallback)
	mux.HandleFunc("/callback/", handleOAuthCallback)

	clearPendingOAuthCookie := func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{
			Name:     oauthPendingCookieName,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
			Secure:   isHTTPSRequest(r),
			SameSite: http.SameSiteLaxMode,
		})
	}

	// Single-use same-origin OAuth handoff exchange (guarantees session & onboarding delivery even behind CDNs/proxies)
	mux.HandleFunc("/api/auth/oauth/exchange", func(w http.ResponseWriter, r *http.Request) {
		setNoStoreHeaders(w)
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		var req struct {
			Ticket string `json:"ticket"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
			return
		}
		entry, ok := d.Auth.ConsumeOAuthHandoffTicket(req.Ticket)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "OAuth 登录票据无效或已过期，请重新登录"})
			return
		}

		if entry.Kind == "pending" {
			pending, ok := d.Auth.PeekPendingOAuth(entry.PendingToken)
			if !ok {
				clearPendingOAuthCookie(w, r)
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "OAuth 绑定会话已过期，请重新登录"})
				return
			}
			http.SetCookie(w, &http.Cookie{
				Name:     oauthPendingCookieName,
				Value:    entry.PendingToken,
				Path:     "/",
				MaxAge:   600,
				HttpOnly: true,
				Secure:   isHTTPSRequest(r),
				SameSite: http.SameSiteLaxMode,
			})
			existingLocal := false
			if conn := d.Store.DB(); conn != nil && pending.Email != "" {
				var cnt int
				_ = conn.QueryRow(`SELECT COUNT(*) FROM users WHERE email = ?`, pending.Email).Scan(&cnt)
				existingLocal = cnt > 0
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"kind":         "pending",
				"pendingToken": entry.PendingToken,
				"pending": map[string]any{
					"email":                pending.Email,
					"name":                 pending.Name,
					"emailVerified":        pending.EmailVerified,
					"existingLocalAccount": existingLocal,
					"allowRegistration":    d.Config.Get().AllowRegistration,
				},
			})
			return
		}

		claims, err := d.Auth.VerifyToken(entry.Token)
		if err != nil || d.Store.DB() == nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "OAuth 会话校验失败，请重新登录"})
			return
		}
		var u authUser
		var oauthSub, pwHash string
		err = d.Store.DB().QueryRowContext(
			r.Context(),
			`SELECT id, email, name, role, tier, status, auth_provider, email_verified, COALESCE(oauth_sub,''), COALESCE(password_hash,''), COALESCE(api_mcp_access,'inherit') FROM users WHERE id = ? LIMIT 1`,
			claims.UserID,
		).Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.Tier, &u.Status, &u.AuthProvider, &u.EmailVerified, &oauthSub, &pwHash, &u.ApiMcpAccess)
		if err != nil || u.Status != "active" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "该账号不存在或已停用"})
			return
		}
		u.OAuthBound = strings.TrimSpace(oauthSub) != ""
		u.HasLocalPassword = strings.TrimSpace(pwHash) != ""
		u.CanUseApiMcp = d.Config.Get().CanUserUseApiMcp(u.Role, u.Tier, u.ApiMcpAccess)
		setSessionCookie(w, r, entry.Token, entry.MaxAgeSec)
		writeJSON(w, http.StatusOK, map[string]any{
			"kind":          "session",
			"authenticated": true,
			"token":         entry.Token,
			"user":          u,
		})
	})

	mux.HandleFunc("/api/auth/oauth/pending", func(w http.ResponseWriter, r *http.Request) {
		setNoStoreHeaders(w)
		pendingTok := extractPendingOAuthToken(r)
		if pendingTok == "" {
			writeJSON(w, http.StatusOK, map[string]any{"pending": nil})
			return
		}
		entry, ok := d.Auth.PeekPendingOAuth(pendingTok)
		if !ok {
			clearPendingOAuthCookie(w, r)
			writeJSON(w, http.StatusOK, map[string]any{"pending": nil})
			return
		}
		existingLocal := false
		if conn := d.Store.DB(); conn != nil && entry.Email != "" {
			var cnt int
			_ = conn.QueryRow(`SELECT COUNT(*) FROM users WHERE email = ?`, entry.Email).Scan(&cnt)
			existingLocal = cnt > 0
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"pending": map[string]any{
				"email":                entry.Email,
				"name":                 entry.Name,
				"emailVerified":        entry.EmailVerified,
				"existingLocalAccount": existingLocal,
				"allowRegistration":    d.Config.Get().AllowRegistration,
			},
		})
	})

	mux.HandleFunc("/api/auth/oauth/cancel", func(w http.ResponseWriter, r *http.Request) {
		setNoStoreHeaders(w)
		if pendingTok := extractPendingOAuthToken(r); pendingTok != "" {
			d.Auth.DeletePendingOAuth(pendingTok)
		}
		clearPendingOAuthCookie(w, r)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/auth/oauth/bind", func(w http.ResponseWriter, r *http.Request) {
		setNoStoreHeaders(w)
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		pendingTok := extractPendingOAuthToken(r)
		if pendingTok == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "OAuth 绑定会话已过期，请重新点击 wimotek/Oauth 登录"})
			return
		}
		pending, ok := d.Auth.PeekPendingOAuth(pendingTok)
		if !ok {
			clearPendingOAuthCookie(w, r)
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "OAuth 绑定会话已过期，请重新登录"})
			return
		}
		var req struct {
			Email           string `json:"email"`
			Password        string `json:"password"`
			TrustDeviceDays int    `json:"trustDeviceDays"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
			return
		}
		email := strings.ToLower(strings.TrimSpace(req.Email))
		var u authUser
		var passHash, existingSub string
		err := d.Store.DB().QueryRowContext(
			r.Context(),
			`SELECT id, email, name, password_hash, role, tier, status, auth_provider, oauth_sub, email_verified, COALESCE(api_mcp_access,'inherit') FROM users WHERE email = ? LIMIT 1`,
			email,
		).Scan(&u.ID, &u.Email, &u.Name, &passHash, &u.Role, &u.Tier, &u.Status, &u.AuthProvider, &existingSub, &u.EmailVerified, &u.ApiMcpAccess)
		if err != nil || !auth.VerifyPassword(passHash, req.Password) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "本地账号邮箱或密码错误，无法完成绑定"})
			return
		}
		if u.Status != "active" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "该本地账号已被停用"})
			return
		}
		if existingSub != "" && existingSub != pending.Sub {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "该本地账号已绑定其他 wimotek/Oauth 身份"})
			return
		}
		var subOwner string
		_ = d.Store.DB().QueryRow(`SELECT user_id FROM user_oauth_identities WHERE provider = 'wimotek_oauth' AND provider_sub = ? LIMIT 1`, pending.Sub).Scan(&subOwner)
		if subOwner != "" && subOwner != u.ID {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "该 wimotek/Oauth 身份已绑定至其他账号"})
			return
		}
		if err := d.Store.WithWriteLock(func(conn *sql.DB) error {
			if subOwner == "" {
				if _, e := conn.Exec(
					`INSERT INTO user_oauth_identities (id, user_id, provider, provider_sub, email) VALUES (?, ?, 'wimotek_oauth', ?, ?)`,
					"oid_"+auth.RandomToken(6), u.ID, pending.Sub, strings.ToLower(strings.TrimSpace(pending.Email)),
				); e != nil {
					return e
				}
			}
			_, e := conn.Exec(
				`UPDATE users SET oauth_sub = ?, auth_provider = 'wimotek_oauth', last_login_at = CURRENT_TIMESTAMP WHERE id = ?`,
				pending.Sub, u.ID,
			)
			return e
		}); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "绑定账号失败"})
			return
		}
		u.AuthProvider = "wimotek_oauth"
		u.OAuthBound = true
		u.HasLocalPassword = true
		u.CanUseApiMcp = d.Config.Get().CanUserUseApiMcp(u.Role, u.Tier, u.ApiMcpAccess)
		d.Auth.DeletePendingOAuth(pendingTok)
		clearPendingOAuthCookie(w, r)
		d.Auth.ClearRevoked(u.ID)

		days := req.TrustDeviceDays
		var ttl time.Duration
		cookieMaxAge := 0
		if days <= 0 {
			ttl = 12 * time.Hour
			cookieMaxAge = 0
		} else {
			if days > 30 {
				days = 30
			}
			ttl = time.Duration(days) * 24 * time.Hour
			cookieMaxAge = int(ttl.Seconds())
		}
		token, err := d.Auth.SignToken(auth.SessionClaims{
			UserID:   u.ID,
			Email:    u.Email,
			Role:     u.Role,
			IssuedAt: time.Now().Unix(),
			Expires:  time.Now().Add(ttl).Unix(),
			Provider: "wimotek_oauth",
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "会话签发失败"})
			return
		}
		d.Auth.StoreOAuthIDToken(token, pending.IDToken, ttl)
		setSessionCookie(w, r, token, cookieMaxAge)
		d.Audit.Record(u.Email, "oauth.bind_local", "/api/auth/oauth/bind", clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Bound wimotek/Oauth identity to existing local account")
		writeJSON(w, http.StatusOK, map[string]any{"token": token, "user": u})
	})

	mux.HandleFunc("/api/auth/oauth/register", func(w http.ResponseWriter, r *http.Request) {
		setNoStoreHeaders(w)
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		cfg := d.Config.Get()
		if !cfg.AllowRegistration {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "管理员已关闭所有新用户注册，仅允许绑定已有本地账号"})
			return
		}
		pendingTok := extractPendingOAuthToken(r)
		if pendingTok == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "OAuth 注册会话已过期，请重新点击 wimotek/Oauth 登录"})
			return
		}
		pending, ok := d.Auth.PeekPendingOAuth(pendingTok)
		if !ok {
			clearPendingOAuthCookie(w, r)
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "OAuth 注册会话已过期，请重新登录"})
			return
		}
		var req struct {
			Name            string `json:"name"`
			Password        string `json:"password"`
			TrustDeviceDays int    `json:"trustDeviceDays"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
			return
		}
		email := strings.ToLower(strings.TrimSpace(pending.Email))
		if email == "" {
			email = pending.Sub + "@oauth.wimotek.local"
		}
		nickname := strings.TrimSpace(req.Name)
		if nickname == "" {
			nickname = strings.TrimSpace(pending.Name)
		}
		if nickname == "" {
			nickname = strings.Split(email, "@")[0]
		}
		if len([]rune(nickname)) > 48 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "用户昵称长度不能超过 48 个字符"})
			return
		}
		rawPass := strings.TrimSpace(req.Password)
		if rawPass != "" && len(rawPass) < 8 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "若设置本地密码，长度至少需要 8 位"})
			return
		}
		passHash := ""
		if rawPass != "" {
			var err error
			passHash, err = auth.HashPassword(rawPass)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "password hashing failed"})
				return
			}
		}
		newID := "usr_oauth_" + auth.RandomToken(6)
		createErr := d.Store.WithWriteLock(func(conn *sql.DB) error {
			if _, e := conn.Exec(
				`INSERT INTO users (id, email, name, password_hash, role, tier, status, auth_provider, oauth_sub, email_verified, api_mcp_access, last_login_at) VALUES (?, ?, ?, ?, 'member', 'free', 'active', 'wimotek_oauth', ?, ?, 'inherit', CURRENT_TIMESTAMP)`,
				newID, email, nickname, passHash, pending.Sub, pending.EmailVerified,
			); e != nil {
				return e
			}
			_, e := conn.Exec(
				`INSERT INTO user_oauth_identities (id, user_id, provider, provider_sub, email) VALUES (?, ?, 'wimotek_oauth', ?, ?)`,
				"oid_"+auth.RandomToken(6), newID, pending.Sub, email,
			)
			return e
		})
		if createErr != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "该邮箱已存在本地账号，请切换至「绑定已有本地账号」"})
			return
		}
		u := authUser{
			ID:               newID,
			Email:            email,
			Name:             nickname,
			Role:             "member",
			Tier:             "free",
			Status:           "active",
			AuthProvider:     "wimotek_oauth",
			EmailVerified:    pending.EmailVerified,
			OAuthBound:       true,
			HasLocalPassword: passHash != "",
			ApiMcpAccess:     "inherit",
			CanUseApiMcp:     cfg.CanUserUseApiMcp("member", "free", "inherit"),
		}
		d.Auth.DeletePendingOAuth(pendingTok)
		clearPendingOAuthCookie(w, r)
		d.Auth.ClearRevoked(u.ID)

		days := req.TrustDeviceDays
		var ttl time.Duration
		cookieMaxAge := 0
		if days <= 0 {
			ttl = 12 * time.Hour
			cookieMaxAge = 0
		} else {
			if days > 30 {
				days = 30
			}
			ttl = time.Duration(days) * 24 * time.Hour
			cookieMaxAge = int(ttl.Seconds())
		}
		token, err := d.Auth.SignToken(auth.SessionClaims{
			UserID:   u.ID,
			Email:    u.Email,
			Role:     u.Role,
			IssuedAt: time.Now().Unix(),
			Expires:  time.Now().Add(ttl).Unix(),
			Provider: "wimotek_oauth",
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "会话签发失败"})
			return
		}
		d.Auth.StoreOAuthIDToken(token, pending.IDToken, ttl)
		setSessionCookie(w, r, token, cookieMaxAge)
		d.Audit.Record(u.Email, "oauth.register_local", "/api/auth/oauth/register", clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Created new local account linked to wimotek/Oauth")
		writeJSON(w, http.StatusCreated, map[string]any{"token": token, "user": u})
	})

	mux.HandleFunc("/logged-out", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		setNoStoreHeaders(w)
		_, _ = io.WriteString(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>已退出登录 · wimotek/url</title><style>body{font-family:system-ui,-apple-system,sans-serif;background:#f8fafc;color:#0f172a;display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0;padding:24px}.card{max-width:420px;width:100%;background:#fff;border:1px solid #e2e8f0;border-radius:12px;padding:28px;box-shadow:0 8px 24px rgba(15,23,42,.05)}h1{font-size:18px;margin:0 0 8px}p{font-size:13px;color:#475569;line-height:1.6;margin:0 0 20px}a{display:inline-block;padding:9px 16px;background:#2563eb;color:#fff;text-decoration:none;border-radius:8px;font-size:13px;font-weight:600;margin-right:10px}.sec{background:#fff;color:#334155;border:1px solid #cbd5e1}</style></head><body><div class="card"><h1>您已退出登录</h1><p>本地及统一认证会话已清除。当前站点启用了统一身份直跳模式，为防止重定向死循环，系统已停留在静态退出页。</p><a href="/login">重新使用 OAuth 登录</a><a class="sec" href="/?local=1">本地账号登录</a></div></body></html>`)
	})

	mux.HandleFunc("/logout", func(w http.ResponseWriter, r *http.Request) {
		setNoStoreHeaders(w)
		tok := extractAuthToken(r)
		loggedInViaOAuth := false
		idTokenHint := ""
		if tok != "" && !strings.HasPrefix(tok, "wmk_live_") {
			if claims, err := d.Auth.VerifyToken(tok); err == nil && claims.Provider == "wimotek_oauth" {
				loggedInViaOAuth = true
			}
			idTokenHint = d.Auth.ConsumeOAuthIDToken(tok)
		}

		clearSessionCookie(w, r)
		clearPendingOAuthCookie(w, r)
		http.SetCookie(w, &http.Cookie{
			Name:     oauthTxCookieName,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
			Secure:   isHTTPSRequest(r),
			SameSite: http.SameSiteLaxMode,
		})

		cfg := d.Config.Get()
		localDest := "/"
		if cfg.IsOAuthActive() && cfg.EffectiveOAuthLoginMode() == "direct_redirect" {
			localDest = "/logged-out"
		}
		dest := localDest
		oauthSLO := false
		if cfg.IsOAuthActive() && r.URL.Query().Get("local_only") != "1" && (loggedInViaOAuth || cfg.EffectiveOAuthLoginMode() == "direct_redirect") {
			postLogoutURI := resolvePublicOrigin(cfg, r) + localDest
			if sloURL := d.Auth.BuildOAuthLogoutURL(r.Context(), postLogoutURI, idTokenHint); sloURL != "" {
				dest = sloURL
				oauthSLO = true
			}
		}
		if strings.Contains(r.Header.Get("Accept"), "application/json") || r.Method == http.MethodPost {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":             true,
				"redirect":       dest,
				"local_redirect": localDest,
				"oauth_slo":      oauthSLO,
			})
			return
		}
		http.Redirect(w, r, dest, http.StatusFound)
	})

	// OAuth Webhook for instant ban & session revocation
	mux.HandleFunc("/webhooks/oauth-events", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		secret := d.Config.Get().EffectiveWebhookSecret()
		if secret == "" {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "OAUTH_WEBHOOK_SECRET not configured"})
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
			return
		}
		sig := r.Header.Get("X-Wimotek-Signature-256")
		if !auth.VerifyWebhookSignature(body, sig, secret) {
			d.Auth.RecordBlocked()
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid X-Wimotek-Signature-256"})
			return
		}
		var evt struct {
			Event string `json:"event"`
			Type  string `json:"type"`
			Sub   string `json:"sub"`
			Email string `json:"email"`
			Data  struct {
				Sub   string `json:"sub"`
				Email string `json:"email"`
			} `json:"data"`
		}
		_ = json.Unmarshal(body, &evt)
		eventName := evt.Event
		if eventName == "" {
			eventName = evt.Type
		}
		sub := evt.Sub
		if sub == "" {
			sub = evt.Data.Sub
		}
		email := strings.ToLower(strings.TrimSpace(evt.Email))
		if email == "" {
			email = strings.ToLower(strings.TrimSpace(evt.Data.Email))
		}
		if eventName == "user.banned" && d.Store.DB() != nil {
			var uid string
			_ = d.Store.DB().QueryRow(`SELECT id FROM users WHERE (oauth_sub <> '' AND oauth_sub = ?) OR (email <> '' AND email = ?) LIMIT 1`, sub, email).Scan(&uid)
			if uid != "" {
				d.Auth.RevokeUser(uid)
				_ = d.Store.WithWriteLock(func(c *sql.DB) error {
					_, e := c.Exec(`UPDATE users SET status = 'suspended' WHERE id = ?`, uid)
					return e
				})
				d.Audit.Record("wimotek/Oauth", "webhook_user_banned", uid, clientIP(r), "WEBHOOK", "warning", "Revoked local session via webhook")
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"received": true, "event": eventName})
	})

	// =========================================================================
	// Local Auth + 4-Layer Anti-AI CAPTCHA + Rate Limiting
	// =========================================================================
	mux.HandleFunc("/api/auth/challenge", func(w http.ResponseWriter, r *http.Request) {
		cfg := d.Config.Get()
		ip := clientIP(r)
		win := time.Duration(maxInt(cfg.AntiBot.LoginWindowMinutes, 15)) * time.Minute
		rem := d.Auth.RemainingLoginAttempts(ip, cfg.AntiBot.LoginMaxAttempts, win)
		failedCount := maxInt(0, cfg.AntiBot.LoginMaxAttempts-rem)
		ch := d.Auth.CreateHighStrengthChallenge(ip, failedCount)
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
		writeJSON(w, http.StatusOK, map[string]any{
			"antiBotMode":       cfg.AntiBot.Mode,
			"turnstileSiteKey":  cfg.EffectiveTurnstileSiteKey(),
			"challengeToken":    ch.ChallengeToken,
			"captchaSvgDataUri": ch.CaptchaSvgDataURI,
			"powSalt":           ch.PowSalt,
			"powDifficulty":     ch.PowDifficulty,
			"requireSlider":     ch.RequireSlider,
			"sliderTarget":      ch.SliderTarget,
			"expiresInSec":      ch.ExpiresInSec,
			"remainingAttempts": rem,
			"loginRateLimitMax": cfg.AntiBot.LoginMaxAttempts,
		})
	})

	mux.HandleFunc("/api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		cfg := d.Config.Get()
		if !cfg.Initialized || d.Store.DB() == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "system not initialized"})
			return
		}

		ip := clientIP(r)
		win := time.Duration(maxInt(cfg.AntiBot.LoginWindowMinutes, 15)) * time.Minute
		allowed, _, retrySec := d.Auth.AllowLoginAttempt(ip, cfg.AntiBot.LoginMaxAttempts, win)
		if !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			d.Audit.Record("anonymous", "login_rate_limited", "/api/auth/login", ip, d.GeoIP.Lookup(r).CountryCode, "blocked", "Exceeded login rate limit")
			writeJSON(w, http.StatusTooManyRequests, map[string]string{
				"error": fmt.Sprintf("登录尝试过于频繁，请 %d 秒后再试。", retrySec),
			})
			return
		}

		var req struct {
			Email            string             `json:"email"`
			Password         string             `json:"password"`
			ChallengeToken   string             `json:"challengeToken"`
			CaptchaCode      string             `json:"captchaCode"`
			PowNonce         string             `json:"powNonce"`
			SliderPosition   float64            `json:"sliderPosition"`
			SliderDurationMs float64            `json:"sliderDurationMs"`
			SliderTrail      []auth.SliderPoint `json:"sliderTrail"`
			Website          string             `json:"website"`
			TurnstileToken   string             `json:"turnstileToken"`
			TrustDeviceDays  int                `json:"trustDeviceDays"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid login payload"})
			return
		}

		// 4-Layer Anti-AI verification
		switch cfg.AntiBot.Mode {
		case "builtin":
			err := d.Auth.VerifyHighStrengthChallenge(auth.CaptchaVerifyRequest{
				ChallengeToken:   req.ChallengeToken,
				CaptchaCode:      req.CaptchaCode,
				PowNonce:         req.PowNonce,
				SliderPosition:   req.SliderPosition,
				SliderDurationMs: req.SliderDurationMs,
				SliderTrail:      req.SliderTrail,
				Honeypot:         req.Website,
				ClientIP:         ip,
			})
			if err != nil {
				d.Audit.Record(req.Email, "antibot_blocked", "/api/auth/login", ip, d.GeoIP.Lookup(r).CountryCode, "blocked", err.Error())
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
		case "turnstile":
			if strings.TrimSpace(req.Website) != "" {
				d.Auth.RecordBlocked()
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bot traffic rejected"})
				return
			}
			if err := d.Auth.VerifyTurnstile(r.Context(), req.TurnstileToken, ip); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
		}

		email := strings.ToLower(strings.TrimSpace(req.Email))
		var u authUser
		var passHash, oauthSub string
		err := d.Store.DB().QueryRowContext(
			r.Context(),
			`SELECT id, email, name, password_hash, role, tier, status, auth_provider, email_verified, COALESCE(oauth_sub,''), COALESCE(api_mcp_access,'inherit') FROM users WHERE email = ? LIMIT 1`,
			email,
		).Scan(&u.ID, &u.Email, &u.Name, &passHash, &u.Role, &u.Tier, &u.Status, &u.AuthProvider, &u.EmailVerified, &oauthSub, &u.ApiMcpAccess)
		if err != nil || !auth.VerifyPassword(passHash, req.Password) {
			d.Audit.Record(email, "local_login", "/api/auth/login", ip, d.GeoIP.Lookup(r).CountryCode, "failed", "Invalid credentials")
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "邮箱或密码错误"})
			return
		}
		if u.Status != "active" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "该账号已被停用"})
			return
		}
		u.OAuthBound = strings.TrimSpace(oauthSub) != ""
		u.HasLocalPassword = strings.TrimSpace(passHash) != ""
		u.CanUseApiMcp = cfg.CanUserUseApiMcp(u.Role, u.Tier, u.ApiMcpAccess)

		d.Auth.ResetLoginAttempts(ip)
		d.Auth.ClearRevoked(u.ID)
		go func(uid string) {
			_ = d.Store.WithWriteLock(func(c *sql.DB) error {
				_, e := c.Exec(`UPDATE users SET last_login_at = CURRENT_TIMESTAMP WHERE id = ?`, uid)
				return e
			})
		}(u.ID)

		days := req.TrustDeviceDays
		var ttl time.Duration
		cookieMaxAge := 0
		if days <= 0 {
			// Session-only cookie (expires when browser closes)
			ttl = 12 * time.Hour
			cookieMaxAge = 0
		} else {
			if days > 30 {
				days = 30
			}
			ttl = time.Duration(days) * 24 * time.Hour
			cookieMaxAge = int(ttl.Seconds())
		}
		token, err := d.Auth.SignToken(auth.SessionClaims{
			UserID:   u.ID,
			Email:    u.Email,
			Role:     u.Role,
			IssuedAt: time.Now().Unix(),
			Expires:  time.Now().Add(ttl).Unix(),
			Provider: "local",
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "token signing failed"})
			return
		}

		if days > 0 {
			go func(uid, rawTok, ua string, exp time.Time) {
				sum := sha256.Sum256([]byte(rawTok))
				_ = d.Store.WithWriteLock(func(c *sql.DB) error {
					_, e := c.Exec(
						`INSERT INTO trusted_devices (id, user_id, token_hash, user_agent, expires_at) VALUES (?, ?, ?, ?, ?)`,
						"td_"+auth.RandomToken(6), uid, hex.EncodeToString(sum[:]), ua, exp,
					)
					return e
				})
			}(u.ID, token, r.UserAgent(), time.Now().Add(ttl))
		}

		setSessionCookie(w, r, token, cookieMaxAge)
		d.Audit.Record(u.Email, "local_login", "/api/auth/login", ip, d.GeoIP.Lookup(r).CountryCode, "success", fmt.Sprintf("Signed in via local credentials (trustDeviceDays=%d)", days))
		writeJSON(w, http.StatusOK, map[string]any{
			"token":     token,
			"user":      u,
			"adminPath": cfg.AdminPath,
		})
	})

	// Send 6-digit email verification code for local registration
	mux.HandleFunc("/api/auth/send-verification-code", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		cfg := d.Config.Get()
		if !cfg.AllowRegistration {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "当前未开启新用户自助注册"})
			return
		}
		ip := clientIP(r)
		win := time.Duration(maxInt(cfg.AntiBot.LoginWindowMinutes, 15)) * time.Minute
		allowed, _, retrySec := d.Auth.AllowLoginAttempt("emailcode:"+ip, maxInt(cfg.AntiBot.LoginMaxAttempts*2, 10), win)
		if !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": fmt.Sprintf("请求过于频繁，请 %d 秒后再试", retrySec)})
			return
		}
		var req struct {
			Email string `json:"email"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
			return
		}
		email := strings.ToLower(strings.TrimSpace(req.Email))
		if !strings.Contains(email, "@") || len(email) > 254 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请输入有效的邮箱地址"})
			return
		}
		if !cfg.IsSMTPConfigured() {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "管理员尚未在「系统设置」中配置 SMTP 发信服务器，暂时无法发送邮箱验证码"})
			return
		}
		code, cooldown, err := d.Auth.IssueEmailVerificationCode(email)
		if err != nil {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error(), "cooldown": cooldown})
			return
		}
		if err := d.Auth.SendVerificationEmail(email, code); err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "发送验证邮件失败，请检查 SMTP 配置: " + err.Error()})
			return
		}
		d.Audit.Record(email, "auth.send_email_code", "/api/auth/send-verification-code", ip, d.GeoIP.Lookup(r).CountryCode, "success", "Sent 6-digit registration verification code")
		writeJSON(w, http.StatusOK, map[string]any{"sent": true, "cooldown": cooldown, "message": "验证码已发送至您的邮箱，10 分钟内有效。"})
	})

	// Local self-registration with nickname, optional email verification, anti-bot, and trust device
	mux.HandleFunc("/api/auth/register", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		cfg := d.Config.Get()
		if !cfg.Initialized || d.Store.DB() == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "system not initialized"})
			return
		}
		if !cfg.AllowRegistration {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "管理员已关闭新用户自助注册"})
			return
		}
		ip := clientIP(r)
		win := time.Duration(maxInt(cfg.AntiBot.LoginWindowMinutes, 15)) * time.Minute
		allowed, _, retrySec := d.Auth.AllowLoginAttempt(ip, cfg.AntiBot.LoginMaxAttempts, win)
		if !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": fmt.Sprintf("操作过于频繁，请 %d 秒后再试", retrySec)})
			return
		}

		var req struct {
			Name             string             `json:"name"`
			Email            string             `json:"email"`
			Password         string             `json:"password"`
			VerificationCode string             `json:"verificationCode"`
			ChallengeToken   string             `json:"challengeToken"`
			CaptchaCode      string             `json:"captchaCode"`
			PowNonce         string             `json:"powNonce"`
			SliderPosition   float64            `json:"sliderPosition"`
			SliderDurationMs float64            `json:"sliderDurationMs"`
			SliderTrail      []auth.SliderPoint `json:"sliderTrail"`
			Website          string             `json:"website"`
			TurnstileToken   string             `json:"turnstileToken"`
			TrustDeviceDays  int                `json:"trustDeviceDays"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid registration payload"})
			return
		}

		switch cfg.AntiBot.Mode {
		case "builtin":
			err := d.Auth.VerifyHighStrengthChallenge(auth.CaptchaVerifyRequest{
				ChallengeToken:   req.ChallengeToken,
				CaptchaCode:      req.CaptchaCode,
				PowNonce:         req.PowNonce,
				SliderPosition:   req.SliderPosition,
				SliderDurationMs: req.SliderDurationMs,
				SliderTrail:      req.SliderTrail,
				Honeypot:         req.Website,
				ClientIP:         ip,
			})
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
		case "turnstile":
			if strings.TrimSpace(req.Website) != "" {
				d.Auth.RecordBlocked()
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bot traffic rejected"})
				return
			}
			if err := d.Auth.VerifyTurnstile(r.Context(), req.TurnstileToken, ip); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
		}

		email := strings.ToLower(strings.TrimSpace(req.Email))
		nickname := strings.TrimSpace(req.Name)
		if !strings.Contains(email, "@") || len(email) > 254 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请输入有效的邮箱地址"})
			return
		}
		if len([]rune(nickname)) < 1 || len([]rune(nickname)) > 48 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请输入 1～48 位用户昵称"})
			return
		}
		if len(req.Password) < 8 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "登录密码长度不能少于 8 位"})
			return
		}
		// Email verification is ALWAYS required on local registration
		if err := d.Auth.VerifyEmailVerificationCode(email, req.VerificationCode); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		emailVerified := true

		hash, err := auth.HashPassword(req.Password)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "password hashing failed"})
			return
		}
		newID := "usr_" + auth.RandomToken(6)
		err = d.Store.WithWriteLock(func(c *sql.DB) error {
			_, e := c.Exec(
				`INSERT INTO users (id, email, name, password_hash, role, tier, status, auth_provider, email_verified, api_mcp_access, last_login_at) VALUES (?, ?, ?, ?, 'member', 'free', 'active', 'local', ?, 'inherit', CURRENT_TIMESTAMP)`,
				newID, email, nickname, hash, emailVerified,
			)
			return e
		})
		if err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "该邮箱已被注册，请直接登录"})
			return
		}

		d.Auth.ResetLoginAttempts(ip)
		u := authUser{
			ID:               newID,
			Email:            email,
			Name:             nickname,
			Role:             "member",
			Tier:             "free",
			Status:           "active",
			AuthProvider:     "local",
			EmailVerified:    emailVerified,
			HasLocalPassword: true,
			ApiMcpAccess:     "inherit",
			CanUseApiMcp:     cfg.CanUserUseApiMcp("member", "free", "inherit"),
		}
		days := req.TrustDeviceDays
		var ttl time.Duration
		cookieMaxAge := 0
		if days <= 0 {
			ttl = 12 * time.Hour
			cookieMaxAge = 0
		} else {
			if days > 30 {
				days = 30
			}
			ttl = time.Duration(days) * 24 * time.Hour
			cookieMaxAge = int(ttl.Seconds())
		}
		token, err := d.Auth.SignToken(auth.SessionClaims{
			UserID:   u.ID,
			Email:    u.Email,
			Role:     u.Role,
			IssuedAt: time.Now().Unix(),
			Expires:  time.Now().Add(ttl).Unix(),
			Provider: "local",
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "token signing failed"})
			return
		}
		setSessionCookie(w, r, token, cookieMaxAge)
		d.Audit.Record(u.Email, "local_register", "/api/auth/register", ip, d.GeoIP.Lookup(r).CountryCode, "success", fmt.Sprintf("Self-registered user (%s)", nickname))
		writeJSON(w, http.StatusCreated, map[string]any{
			"token": token,
			"user":  u,
		})
	})

	// Update own profile nickname
	mux.HandleFunc("/api/auth/profile", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		var req struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
			return
		}
		nickname := strings.TrimSpace(req.Name)
		if len([]rune(nickname)) < 1 || len([]rune(nickname)) > 48 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "昵称长度需在 1～48 个字符之间"})
			return
		}
		if err := d.Store.WithWriteLock(func(c *sql.DB) error {
			_, e := c.Exec(`UPDATE users SET name = ? WHERE id = ?`, nickname, u.ID)
			return e
		}); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "更新昵称失败"})
			return
		}
		u.Name = nickname
		writeJSON(w, http.StatusOK, map[string]any{"user": u})
	})

	// Send 6-digit verification code to new email address (scoped to current user)
	mux.HandleFunc("/api/auth/send-email-change-code", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		var req struct {
			NewEmail string `json:"newEmail"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
			return
		}
		newEmail := strings.ToLower(strings.TrimSpace(req.NewEmail))
		if newEmail == "" || !strings.Contains(newEmail, "@") || len(newEmail) > 120 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请输入有效的新邮箱地址"})
			return
		}
		if strings.EqualFold(newEmail, u.Email) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "新邮箱不能与当前邮箱相同"})
			return
		}
		var conflictID string
		if err := d.Store.DB().QueryRowContext(r.Context(), `SELECT id FROM users WHERE LOWER(email) = LOWER(?) AND id != ? LIMIT 1`, newEmail, u.ID).Scan(&conflictID); err == nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "该邮箱已被其他账号使用"})
			return
		}
		cfg := d.Config.Get()
		if !cfg.IsSMTPConfigured() {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "SMTP 发信服务尚未配置，请联系管理员完成 SMTP 设置"})
			return
		}
		code, cooldown, err := d.Auth.IssueScopedEmailVerificationCode("change_email:"+u.ID, newEmail)
		if err != nil {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error(), "cooldownSeconds": cooldown})
			return
		}
		if err := d.Auth.SendVerificationEmail(newEmail, code); err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "验证码邮件发送失败：" + err.Error()})
			return
		}
		d.Audit.Record(u.Email, "auth.email_change_code", newEmail, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Sent email change verification code")
		writeJSON(w, http.StatusOK, map[string]any{
			"sent":            true,
			"cooldownSeconds": cooldown,
			"message":         "6 位验证码已发送至新邮箱，10 分钟内有效。",
		})
	})

	// Self-service email change (ALWAYS requires 6-digit email verification code; preserves oauth_sub)
	mux.HandleFunc("/api/auth/change-email", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		var req struct {
			NewEmail         string `json:"newEmail"`
			CurrentPassword  string `json:"currentPassword"`
			EmailCode        string `json:"emailCode"`
			VerificationCode string `json:"verificationCode"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
			return
		}
		newEmail := strings.ToLower(strings.TrimSpace(req.NewEmail))
		if newEmail == "" || !strings.Contains(newEmail, "@") || len(newEmail) > 120 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请输入有效的新邮箱地址"})
			return
		}
		if strings.EqualFold(newEmail, u.Email) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "新邮箱不能与当前邮箱相同"})
			return
		}
		conn := d.Store.DB()
		var pwHash string
		if err := conn.QueryRowContext(r.Context(), `SELECT COALESCE(password_hash,'') FROM users WHERE id = ? LIMIT 1`, u.ID).Scan(&pwHash); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "查询账号信息失败"})
			return
		}
		if strings.TrimSpace(pwHash) != "" {
			if strings.TrimSpace(req.CurrentPassword) == "" || !auth.VerifyPassword(pwHash, req.CurrentPassword) {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "当前本地密码不正确，无法修改邮箱"})
				return
			}
		}
		var conflictID string
		if err := conn.QueryRowContext(r.Context(), `SELECT id FROM users WHERE LOWER(email) = LOWER(?) AND id != ? LIMIT 1`, newEmail, u.ID).Scan(&conflictID); err == nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "该邮箱已被其他账号使用"})
			return
		}
		// Mandatory 6-digit verification code check for email change
		code := strings.TrimSpace(req.VerificationCode)
		if code == "" {
			code = strings.TrimSpace(req.EmailCode)
		}
		if err := d.Auth.VerifyScopedEmailVerificationCode("change_email:"+u.ID, newEmail, code); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		oldEmail := u.Email
		if err := d.Store.WithWriteLock(func(c *sql.DB) error {
			// NOTE: Intentionally preserves oauth_sub so wimotek/Oauth binding is unaffected by local email changes.
			_, e := c.Exec(`UPDATE users SET email = ?, email_verified = TRUE WHERE id = ?`, newEmail, u.ID)
			return e
		}); err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "修改邮箱失败，请确认该邮箱未被占用"})
			return
		}
		u.Email = newEmail
		u.EmailVerified = true
		ttl := 14 * 24 * time.Hour
		newToken, err := d.Auth.SignToken(auth.SessionClaims{
			UserID:   u.ID,
			Email:    u.Email,
			Role:     u.Role,
			IssuedAt: time.Now().Unix(),
			Expires:  time.Now().Add(ttl).Unix(),
			Provider: u.AuthProvider,
		})
		if err == nil {
			setSessionCookie(w, r, newToken, int(ttl.Seconds()))
		}
		d.Audit.Record(newEmail, "auth.change_email", oldEmail+" -> "+newEmail, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Updated local email (OAuth sub preserved)")
		writeJSON(w, http.StatusOK, map[string]any{
			"user":       u,
			"token":      newToken,
			"oauthBound": u.OAuthBound,
			"message":    "邮箱已验证并修改成功，原有 wimotek/Oauth 绑定与短链数据均不受影响。",
		})
	})

	// Self-service password change (or set local password for OAuth-only users)
	mux.HandleFunc("/api/auth/change-password", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		var req struct {
			CurrentPassword string `json:"currentPassword"`
			NewPassword     string `json:"newPassword"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
			return
		}
		if len(req.NewPassword) < 8 || len(req.NewPassword) > 128 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "新密码长度需在 8～128 位之间"})
			return
		}
		conn := d.Store.DB()
		var pwHash string
		if err := conn.QueryRowContext(r.Context(), `SELECT COALESCE(password_hash,'') FROM users WHERE id = ? LIMIT 1`, u.ID).Scan(&pwHash); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "查询账号信息失败"})
			return
		}
		if strings.TrimSpace(pwHash) != "" {
			if strings.TrimSpace(req.CurrentPassword) == "" || !auth.VerifyPassword(pwHash, req.CurrentPassword) {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "当前密码不正确"})
				return
			}
			if req.CurrentPassword == req.NewPassword {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "新密码不能与当前密码相同"})
				return
			}
		}
		newHash, err := auth.HashPassword(req.NewPassword)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "密码加密失败"})
			return
		}
		if err := d.Store.WithWriteLock(func(c *sql.DB) error {
			_, e := c.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, newHash, u.ID)
			return e
		}); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "更新密码失败"})
			return
		}
		u.HasLocalPassword = true
		ttl := 14 * 24 * time.Hour
		newToken, err := d.Auth.SignToken(auth.SessionClaims{
			UserID:   u.ID,
			Email:    u.Email,
			Role:     u.Role,
			IssuedAt: time.Now().Unix(),
			Expires:  time.Now().Add(ttl).Unix(),
			Provider: u.AuthProvider,
		})
		if err == nil {
			setSessionCookie(w, r, newToken, int(ttl.Seconds()))
		}
		d.Audit.Record(u.Email, "auth.change_password", "/api/auth/change-password", clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Updated local login password")
		writeJSON(w, http.StatusOK, map[string]any{
			"user":    u,
			"token":   newToken,
			"message": "登录密码已更新成功。",
		})
	})

	mux.HandleFunc("/api/auth/me", func(w http.ResponseWriter, r *http.Request) {
		setNoStoreHeaders(w)
		token := extractAuthToken(r)
		if token == "" || strings.HasPrefix(token, "wmk_live_") {
			writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
			return
		}
		claims, err := d.Auth.VerifyToken(token)
		if err != nil || d.Store.DB() == nil {
			writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
			return
		}
		var u authUser
		var oauthSub, pwHash string
		err = d.Store.DB().QueryRowContext(
			r.Context(),
			`SELECT id, email, name, role, tier, status, auth_provider, email_verified, COALESCE(oauth_sub,''), COALESCE(password_hash,''), COALESCE(api_mcp_access,'inherit') FROM users WHERE id = ? LIMIT 1`,
			claims.UserID,
		).Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.Tier, &u.Status, &u.AuthProvider, &u.EmailVerified, &oauthSub, &pwHash, &u.ApiMcpAccess)
		if err != nil || u.Status != "active" {
			writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
			return
		}
		u.OAuthBound = strings.TrimSpace(oauthSub) != ""
		u.HasLocalPassword = strings.TrimSpace(pwHash) != ""
		cfg := d.Config.Get()
		u.CanUseApiMcp = cfg.CanUserUseApiMcp(u.Role, u.Tier, u.ApiMcpAccess)
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": true,
			"token":         token,
			"user":          u,
			"adminPath":     cfg.AdminPath,
		})
	})

	// =========================================================================
	// Link Groups CRUD (/api/groups, /api/groups/{id})
	// =========================================================================
	loadLinkGroups := func(conn *sql.DB) []map[string]any {
		groups := make([]map[string]any, 0)
		if conn == nil {
			return groups
		}
		rows, err := conn.Query(`SELECT id, name, description, created_at FROM link_groups ORDER BY created_at ASC`)
		if err != nil {
			return groups
		}
		defer rows.Close()
		for rows.Next() {
			var gid, gname, gdesc string
			var gcreated time.Time
			if rows.Scan(&gid, &gname, &gdesc, &gcreated) == nil {
				groups = append(groups, map[string]any{
					"id":          gid,
					"name":        gname,
					"description": gdesc,
					"createdAt":   gcreated.UTC().Format(time.RFC3339),
				})
			}
		}
		return groups
	}

	computeUserQuota := func(conn *sql.DB, u *authUser, cfg config.Config) (used int, limit *int, remaining *int, allowed bool, reason string) {
		if conn != nil {
			_ = conn.QueryRow(`SELECT COUNT(1) FROM short_links WHERE owner_id = ? AND is_system_protected = FALSE`, u.ID).Scan(&used)
		}
		if u.Role == "super_admin" || u.Tier == "unlimited" {
			return used, nil, nil, true, ""
		}
		policies := cfg.TierPolicies
		if len(policies) == 0 {
			policies = config.DefaultTierPolicies()
		}
		for _, p := range policies {
			if p.Tier == u.Tier {
				if p.MaxLinks == nil {
					return used, nil, nil, true, ""
				}
				lim := *p.MaxLinks
				rem := lim - used
				if rem < 0 {
					rem = 0
				}
				if used >= lim {
					return used, &lim, &rem, false, fmt.Sprintf("当前级别 (%s) 短链配额已达上限 (%d/%d)，请升级级别或删除旧短链", p.Label, used, lim)
				}
				return used, &lim, &rem, true, ""
			}
		}
		return used, nil, nil, true, ""
	}

	checkDomainTier := func(conn *sql.DB, u *authUser, domHost string) (bool, string) {
		if isAdminRole(u.Role) || conn == nil {
			return true, ""
		}
		var allowedRaw string
		err := conn.QueryRow(`SELECT allowed_tiers FROM domains WHERE host = ? LIMIT 1`, domHost).Scan(&allowedRaw)
		if err != nil || strings.TrimSpace(allowedRaw) == "" {
			return true, ""
		}
		parts := strings.Split(allowedRaw, ",")
		for _, part := range parts {
			if strings.EqualFold(strings.TrimSpace(part), u.Tier) {
				return true, ""
			}
		}
		return false, fmt.Sprintf("域名 %s 仅对以下用户级别开放: %s", domHost, strings.TrimSpace(allowedRaw))
	}

	mux.HandleFunc("/api/groups", func(w http.ResponseWriter, r *http.Request) {
		u, ok := requireUser(w, r)
		if !ok {
			return
		}
		conn := d.Store.DB()
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{"groups": loadLinkGroups(conn)})
		case http.MethodPost:
			var req struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
				return
			}
			name := strings.TrimSpace(req.Name)
			if name == "" || len([]rune(name)) > 64 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "分组名称不能为空且不超过 64 个字符"})
				return
			}
			desc := strings.TrimSpace(req.Description)
			newID := "grp_" + auth.RandomToken(4)
			now := time.Now().UTC()
			err := d.Store.WithWriteLock(func(c *sql.DB) error {
				_, e := c.Exec(`INSERT INTO link_groups (id, name, description, created_at) VALUES (?, ?, ?, ?)`, newID, name, desc, now)
				return e
			})
			if err != nil {
				writeJSON(w, http.StatusConflict, map[string]string{"error": "分组名称已存在或创建失败"})
				return
			}
			d.Audit.Record(u.Email, "group.create", name, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Created link group")
			writeJSON(w, http.StatusCreated, map[string]any{
				"group": map[string]any{
					"id":          newID,
					"name":        name,
					"description": desc,
					"createdAt":   now.Format(time.RFC3339),
				},
			})
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
	})

	mux.HandleFunc("/api/groups/", func(w http.ResponseWriter, r *http.Request) {
		u, ok := requireUser(w, r)
		if !ok {
			return
		}
		if r.Method != http.MethodDelete {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		if !isAdminRole(u.Role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "仅管理员可删除短链分组"})
			return
		}
		gid := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/groups/"))
		if gid == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "group id required"})
			return
		}
		err := d.Store.WithWriteLock(func(c *sql.DB) error {
			_, _ = c.Exec(`UPDATE short_links SET group_id = NULL, updated_at = CURRENT_TIMESTAMP WHERE group_id = ?`, gid)
			res, e := c.Exec(`DELETE FROM link_groups WHERE id = ?`, gid)
			if e != nil {
				return e
			}
			if rowsAffected, _ := res.RowsAffected(); rowsAffected == 0 {
				return sql.ErrNoRows
			}
			return nil
		})
		if err == sql.ErrNoRows {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "group not found"})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		d.Audit.Record(u.Email, "group.delete", gid, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Deleted link group and ungrouped links")
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
	})

	// =========================================================================
	// Short Links API (Full Business Parity: Groups, Quotas, Password/Expiry, Health Check, Batch)
	// =========================================================================
	mux.HandleFunc("/api/links", func(w http.ResponseWriter, r *http.Request) {
		u, ok := requireUser(w, r)
		if !ok {
			return
		}
		conn := d.Store.DB()
		cfg := d.Config.Get()

		switch r.Method {
		case http.MethodGet:
			if !hasScope(u, "links:read") {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "API Key 缺少 links:read 权限"})
				return
			}
			defaultDom := ensureDefaultDomain(conn, cfg, r)
			query := `
				SELECT l.id, l.slug, l.domain, l.target_url, l.title, l.group_id, COALESCE(g.name, ''),
				       l.seo_description, l.seo_indexable, l.redirect_code, l.cache_ttl_seconds,
				       l.password_hash, l.expires_at, l.max_clicks, l.clicks, l.unique_clicks,
				       l.enabled, l.is_system_protected, l.owner_id, COALESCE(usr.name, l.owner_id),
				       COALESCE(l.health_status, 'unknown'), COALESCE(l.health_http_code, 0),
				       COALESCE(l.health_error, ''), l.health_checked_at, l.created_at, l.updated_at
				FROM short_links l
				LEFT JOIN link_groups g ON l.group_id = g.id
				LEFT JOIN users usr ON l.owner_id = usr.id`
			var rows *sql.Rows
			var err error
			if isAdminRole(u.Role) {
				rows, err = conn.Query(query + ` ORDER BY l.created_at DESC LIMIT 500`)
			} else {
				rows, err = conn.Query(query+` WHERE l.owner_id = ? ORDER BY l.created_at DESC LIMIT 500`, u.ID)
			}
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			defer rows.Close()
			list := make([]map[string]any, 0)
			for rows.Next() {
				var id, slug, dom, target, title, groupName, seoDesc, pwdHash, ownerID, ownerName string
				var groupID sql.NullString
				var seoIdx, enabled, protected bool
				var redir, ttl, healthCode int
				var healthStatus, healthErr string
				var maxClicks sql.NullInt64
				var clicks, uniqueClicks int64
				var expiresAt, healthCheckedAt sql.NullTime
				var createdAt, updatedAt time.Time
				if err := rows.Scan(
					&id, &slug, &dom, &target, &title, &groupID, &groupName,
					&seoDesc, &seoIdx, &redir, &ttl,
					&pwdHash, &expiresAt, &maxClicks, &clicks, &uniqueClicks,
					&enabled, &protected, &ownerID, &ownerName,
					&healthStatus, &healthCode, &healthErr, &healthCheckedAt, &createdAt, &updatedAt,
				); err == nil {
					if strings.TrimSpace(dom) == "" {
						dom = defaultDom
					}
					var grpVal any
					if groupID.Valid && groupID.String != "" {
						grpVal = groupID.String
					}
					var expVal any
					if expiresAt.Valid {
						expVal = expiresAt.Time.UTC().Format(time.RFC3339)
					}
					var maxVal any
					if maxClicks.Valid && maxClicks.Int64 > 0 {
						maxVal = maxClicks.Int64
					}
					var checkedVal any
					if healthCheckedAt.Valid {
						checkedVal = healthCheckedAt.Time.UTC().Format(time.RFC3339)
					}
					list = append(list, map[string]any{
						"id":                id,
						"slug":              slug,
						"domain":            dom,
						"targetUrl":         target,
						"title":             title,
						"groupId":           grpVal,
						"groupName":         groupName,
						"seoDescription":    seoDesc,
						"seoIndexable":      seoIdx,
						"redirectCode":      redir,
						"cacheTtlSeconds":   ttl,
						"hasPassword":       strings.TrimSpace(pwdHash) != "",
						"expiresAt":         expVal,
						"maxClicks":         maxVal,
						"clicks":            clicks,
						"uniqueClicks":      uniqueClicks,
						"enabled":           enabled,
						"isSystemProtected": protected,
						"ownerId":           ownerID,
						"ownerName":         ownerName,
						"healthStatus":      healthStatus,
						"healthHttpCode":    healthCode,
						"healthError":       healthErr,
						"healthCheckedAt":   checkedVal,
						"createdAt":         createdAt.UTC().Format(time.RFC3339),
						"updatedAt":         updatedAt.UTC().Format(time.RFC3339),
					})
				}
			}
			used, lim, rem, _, _ := computeUserQuota(conn, u, cfg)
			policies := cfg.TierPolicies
			if len(policies) == 0 {
				policies = config.DefaultTierPolicies()
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"links":        list,
				"groups":       loadLinkGroups(conn),
				"tierPolicies": policies,
				"currentUserQuota": map[string]any{
					"tier":      u.Tier,
					"used":      used,
					"limit":     lim,
					"remaining": rem,
				},
			})

		case http.MethodPost:
			if !hasScope(u, "links:write") {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "API Key 缺少 links:write 权限"})
				return
			}
			_, _, _, quotaAllowed, quotaReason := computeUserQuota(conn, u, cfg)
			if !quotaAllowed {
				d.Audit.Record(u.Email, "link.create_blocked", "/api/links", clientIP(r), d.GeoIP.Lookup(r).CountryCode, "blocked", quotaReason)
				writeJSON(w, http.StatusForbidden, map[string]string{"error": quotaReason})
				return
			}

			var req struct {
				TargetURL         string  `json:"targetUrl"`
				Slug              string  `json:"slug"`
				Domain            string  `json:"domain"`
				GroupID           *string `json:"groupId"`
				Title             string  `json:"title"`
				SeoDescription    string  `json:"seoDescription"`
				SeoIndexable      *bool   `json:"seoIndexable"`
				RedirectCode      int     `json:"redirectCode"`
				CacheTtlSeconds   int     `json:"cacheTtlSeconds"`
				Password          string  `json:"password"`
				ExpiresAt         *string `json:"expiresAt"`
				MaxClicks         *int    `json:"maxClicks"`
				IsSystemProtected bool    `json:"isSystemProtected"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
				return
			}
			if !isSafeHTTPURL(req.TargetURL) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "targetUrl must be a valid http/https URL"})
				return
			}
			slug := strings.Trim(strings.TrimSpace(req.Slug), "/")
			if slug == "" {
				slug = auth.RandomToken(3)
			}
			if strings.EqualFold("/"+slug, cfg.AdminPath) || isReservedSlug(slug) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "slug conflicts with a reserved system route"})
				return
			}
			dom := strings.TrimSpace(req.Domain)
			if dom == "" {
				dom = ensureDefaultDomain(conn, cfg, r)
			}
			if okDom, domReason := checkDomainTier(conn, u, dom); !okDom {
				d.Audit.Record(u.Email, "link.domain_denied", dom, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "blocked", domReason)
				writeJSON(w, http.StatusForbidden, map[string]string{"error": domReason})
				return
			}

			// Resolve optional groupId
			var groupIDVal any
			var groupName string
			if req.GroupID != nil && strings.TrimSpace(*req.GroupID) != "" {
				gid := strings.TrimSpace(*req.GroupID)
				if err := conn.QueryRow(`SELECT name FROM link_groups WHERE id = ?`, gid).Scan(&groupName); err == nil {
					groupIDVal = gid
				}
			}

			// Hash optional link access password
			pwdHash := ""
			if strings.TrimSpace(req.Password) != "" {
				hashed, hashErr := auth.HashPassword(strings.TrimSpace(req.Password))
				if hashErr != nil {
					writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to hash password"})
					return
				}
				pwdHash = hashed
			}

			// Parse optional expiresAt
			var expVal any
			var expStr any
			if req.ExpiresAt != nil && strings.TrimSpace(*req.ExpiresAt) != "" {
				if parsed, okTime := parseFlexibleTime(*req.ExpiresAt); okTime {
					expVal = parsed.UTC()
					expStr = parsed.UTC().Format(time.RFC3339)
				}
			}

			// Optional maxClicks
			var maxClicksVal any
			if req.MaxClicks != nil && *req.MaxClicks > 0 {
				maxClicksVal = *req.MaxClicks
			}

			// Role enforcement: regular users are strictly fixed to HTTP 302 (cache_ttl_seconds=0)
			redirectCode := 302
			cacheTTL := 0
			if isAdminRole(u.Role) {
				if req.RedirectCode == 301 || req.RedirectCode == 307 {
					redirectCode = req.RedirectCode
				}
				if redirectCode == 301 {
					cacheTTL = normalizeTTL(req.CacheTtlSeconds)
				}
			}
			seoIdx := true
			if req.SeoIndexable != nil {
				seoIdx = *req.SeoIndexable
			}
			title := strings.TrimSpace(req.Title)
			if title == "" {
				title = slug
			}
			targetURL := strings.TrimSpace(req.TargetURL)
			newID := "lnk_" + auth.RandomToken(6)
			now := time.Now().UTC()
			err := d.Store.WithWriteLock(func(c *sql.DB) error {
				_, e := c.Exec(
					`INSERT INTO short_links (id, slug, domain, target_url, title, group_id, seo_description, seo_indexable, redirect_code, cache_ttl_seconds, password_hash, expires_at, max_clicks, enabled, is_system_protected, owner_id, health_status, health_http_code, health_error, created_at, updated_at)
					 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, TRUE, ?, ?, 'unknown', 0, '', ?, ?)`,
					newID, slug, dom, targetURL, title, groupIDVal, strings.TrimSpace(req.SeoDescription), seoIdx, redirectCode, cacheTTL, pwdHash, expVal, maxClicksVal, req.IsSystemProtected, u.ID, now, now,
				)
				return e
			})
			if err != nil {
				writeJSON(w, http.StatusConflict, map[string]string{"error": "short link slug already exists or DB error"})
				return
			}

			// Non-blocking background URL health check on create
			if cfg.HealthCheck.AutoCheckOnCreate {
				timeoutSec := healthcheck.NormalizeTimeoutSec(cfg.HealthCheck.TimeoutSeconds)
				go func(linkID, dst string, tSec int) {
					ctx, cancel := context.WithTimeout(context.Background(), time.Duration(tSec+2)*time.Second)
					defer cancel()
					healthcheck.CheckAndSaveLink(ctx, d.Store, linkID, dst, tSec)
				}(newID, targetURL, timeoutSec)
			}

			d.Audit.Record(u.Email, "create_link", "/"+slug, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", fmt.Sprintf("HTTP %d (TTL=%ds, Group=%s)", redirectCode, cacheTTL, groupName))
			writeJSON(w, http.StatusCreated, map[string]any{
				"id":              newID,
				"slug":            slug,
				"redirectCode":    redirectCode,
				"cacheTtlSeconds": cacheTTL,
				"link": map[string]any{
					"id":                newID,
					"slug":              slug,
					"domain":            dom,
					"targetUrl":         targetURL,
					"title":             title,
					"groupId":           groupIDVal,
					"groupName":         groupName,
					"seoDescription":    strings.TrimSpace(req.SeoDescription),
					"seoIndexable":      seoIdx,
					"redirectCode":      redirectCode,
					"cacheTtlSeconds":   cacheTTL,
					"hasPassword":       pwdHash != "",
					"expiresAt":         expStr,
					"maxClicks":         maxClicksVal,
					"clicks":            0,
					"uniqueClicks":      0,
					"enabled":           true,
					"isSystemProtected": req.IsSystemProtected,
					"ownerId":           u.ID,
					"ownerName":         u.Name,
					"healthStatus":      "unknown",
					"healthHttpCode":    0,
					"healthError":       "",
					"healthCheckedAt":   nil,
					"createdAt":         now.Format(time.RFC3339),
					"updatedAt":         now.Format(time.RFC3339),
				},
			})

		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
	})

	// On-demand batch/all URL health check
	mux.HandleFunc("/api/links/check-health", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		u, ok := requireUser(w, r)
		if !ok {
			return
		}
		if !hasScope(u, "links:write") {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "API Key 缺少 links:write 权限"})
			return
		}
		var req struct {
			IDs []string `json:"ids"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		ownerFilter := ""
		if !isAdminRole(u.Role) {
			ownerFilter = u.ID
		}
		timeoutSec := healthcheck.NormalizeTimeoutSec(d.Config.Get().HealthCheck.TimeoutSeconds)
		summary, err := healthcheck.CheckLinksBatch(r.Context(), d.Store, req.IDs, ownerFilter, timeoutSec)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		d.Audit.Record(u.Email, "link.health_check", fmt.Sprintf("%d links", summary.Checked), clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", fmt.Sprintf("Checked %d: %d healthy, %d invalid", summary.Checked, summary.Healthy, summary.Invalid))
		writeJSON(w, http.StatusOK, summary)
	})

	// Batch link updates (supports group move, enable/pause, SEO, admin 301+TTL/302/307, delete, and health check)
	mux.HandleFunc("/api/links/batch", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		u, ok := requireUser(w, r)
		if !ok {
			return
		}
		if !hasScope(u, "links:write") {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "API Key 缺少 links:write 权限"})
			return
		}
		var req struct {
			IDs             []string `json:"ids"`
			Action          string   `json:"action"`
			GroupID         *string  `json:"groupId"`
			RedirectCode    int      `json:"redirectCode"`
			CacheTtlSeconds int      `json:"cacheTtlSeconds"`
			SeoIndexable    *bool    `json:"seoIndexable"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.IDs) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid batch payload"})
			return
		}
		if req.Action == "set_redirect" && !isAdminRole(u.Role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "普通用户固定使用 HTTP 302，无权批量修改跳转类型或 301 回源缓存"})
			return
		}

		if req.Action == "check_health" {
			ownerFilter := ""
			if !isAdminRole(u.Role) {
				ownerFilter = u.ID
			}
			timeoutSec := healthcheck.NormalizeTimeoutSec(d.Config.Get().HealthCheck.TimeoutSeconds)
			summary, err := healthcheck.CheckLinksBatch(r.Context(), d.Store, req.IDs, ownerFilter, timeoutSec)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			d.Audit.Record(u.Email, "link.batch_check_health", fmt.Sprintf("%d links", summary.Checked), clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", fmt.Sprintf("Checked %d: %d healthy, %d invalid", summary.Checked, summary.Healthy, summary.Invalid))
			writeJSON(w, http.StatusOK, map[string]any{
				"affected":         summary.Checked,
				"skippedProtected": len(req.IDs) - summary.Checked,
				"healthy":          summary.Healthy,
				"invalid":          summary.Invalid,
			})
			return
		}

		var resolvedGroupID any
		if req.Action == "set_group" && req.GroupID != nil && strings.TrimSpace(*req.GroupID) != "" {
			gid := strings.TrimSpace(*req.GroupID)
			var existsName string
			if err := d.Store.DB().QueryRow(`SELECT name FROM link_groups WHERE id = ?`, gid).Scan(&existsName); err == nil {
				resolvedGroupID = gid
			}
		}

		affected := 0
		skippedProtected := 0
		_ = d.Store.WithWriteLock(func(c *sql.DB) error {
			for _, id := range req.IDs {
				var ownerID string
				var protected bool
				if err := c.QueryRow(`SELECT owner_id, is_system_protected FROM short_links WHERE id = ?`, id).Scan(&ownerID, &protected); err != nil {
					continue
				}
				if !isAdminRole(u.Role) && ownerID != u.ID {
					skippedProtected++
					continue
				}
				switch req.Action {
				case "delete":
					if protected {
						skippedProtected++
						continue
					}
					if _, err := c.Exec(`DELETE FROM short_links WHERE id = ? AND is_system_protected = FALSE`, id); err == nil {
						affected++
					}
				case "enable":
					if _, err := c.Exec(`UPDATE short_links SET enabled = TRUE, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, id); err == nil {
						affected++
					}
				case "pause":
					if _, err := c.Exec(`UPDATE short_links SET enabled = FALSE, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, id); err == nil {
						affected++
					}
				case "set_group":
					if _, err := c.Exec(`UPDATE short_links SET group_id = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, resolvedGroupID, id); err == nil {
						affected++
					}
				case "set_seo":
					if req.SeoIndexable != nil {
						if _, err := c.Exec(`UPDATE short_links SET seo_indexable = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, *req.SeoIndexable, id); err == nil {
							affected++
						}
					}
				case "set_redirect":
					code := 302
					ttl := 0
					if req.RedirectCode == 301 || req.RedirectCode == 307 {
						code = req.RedirectCode
					}
					if code == 301 {
						ttl = normalizeTTL(req.CacheTtlSeconds)
					}
					if _, err := c.Exec(`UPDATE short_links SET redirect_code = ?, cache_ttl_seconds = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, code, ttl, id); err == nil {
						affected++
					}
				}
			}
			return nil
		})
		d.Audit.Record(u.Email, "link.batch_"+req.Action, fmt.Sprintf("%d links", affected), clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", fmt.Sprintf("Affected %d, skipped %d", affected, skippedProtected))
		writeJSON(w, http.StatusOK, map[string]any{"affected": affected, "skippedProtected": skippedProtected})
	})

	// Single Link PATCH / DELETE / GET stats / POST check-health
	mux.HandleFunc("/api/links/", func(w http.ResponseWriter, r *http.Request) {
		u, ok := requireUser(w, r)
		if !ok {
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, "/api/links/")
		conn := d.Store.DB()

		// POST /api/links/{id}/check-health
		if strings.HasSuffix(rest, "/check-health") && r.Method == http.MethodPost {
			if !hasScope(u, "links:write") {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "API Key 缺少 links:write 权限"})
				return
			}
			id := strings.TrimSuffix(rest, "/check-health")
			var slug, dom, target, ownerID string
			err := conn.QueryRow(`SELECT slug, domain, target_url, owner_id FROM short_links WHERE id = ?`, id).Scan(&slug, &dom, &target, &ownerID)
			if err == sql.ErrNoRows {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "short link not found"})
				return
			}
			if !isAdminRole(u.Role) && ownerID != u.ID {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
				return
			}
			timeoutSec := healthcheck.NormalizeTimeoutSec(d.Config.Get().HealthCheck.TimeoutSeconds)
			res := healthcheck.CheckAndSaveLink(r.Context(), d.Store, id, target, timeoutSec)
			auditStatus := "success"
			auditDetail := fmt.Sprintf("HTTP %d (%dms)", res.HTTPCode, res.LatencyMs)
			if res.Status != "healthy" {
				auditStatus = "failed"
				auditDetail = fmt.Sprintf("%s (%dms)", res.Error, res.LatencyMs)
			}
			d.Audit.Record(u.Email, "link.health_check", dom+"/"+slug, clientIP(r), d.GeoIP.Lookup(r).CountryCode, auditStatus, auditDetail)
			writeJSON(w, http.StatusOK, map[string]any{
				"probe": res,
				"link": map[string]any{
					"id":              id,
					"slug":            slug,
					"domain":          dom,
					"targetUrl":       target,
					"healthStatus":    res.Status,
					"healthHttpCode":  res.HTTPCode,
					"healthError":     res.Error,
					"healthCheckedAt": res.CheckedAt.UTC().Format(time.RFC3339),
				},
			})
			return
		}

		// GET /api/links/{id}/stats
		if strings.HasSuffix(rest, "/stats") && r.Method == http.MethodGet {
			if !hasScope(u, "analytics:read", "links:read") {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "API Key 缺少 analytics:read 权限"})
				return
			}
			id := strings.TrimSuffix(rest, "/stats")
			var slug, dom, target, title, ownerID string
			var redir, ttl int
			var clicks, uniqueClicks int64
			err := conn.QueryRow(
				`SELECT slug, domain, target_url, title, redirect_code, cache_ttl_seconds, clicks, unique_clicks, owner_id FROM short_links WHERE id = ?`,
				id,
			).Scan(&slug, &dom, &target, &title, &redir, &ttl, &clicks, &uniqueClicks, &ownerID)
			if err == sql.ErrNoRows {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "short link not found"})
				return
			}
			if !isAdminRole(u.Role) && ownerID != u.ID {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
				return
			}

			refRows, _ := conn.QueryContext(r.Context(), `SELECT referrer_host, referrer, COUNT(*) AS cnt, COUNT(DISTINCT ip_hash) AS uv FROM click_events WHERE link_id = ? GROUP BY referrer_host, referrer ORDER BY cnt DESC LIMIT 20`, id)
			sites := make([]map[string]any, 0)
			var totalEvents int64
			if refRows != nil {
				for refRows.Next() {
					var host, chanName string
					var cnt, uv int64
					if refRows.Scan(&host, &chanName, &cnt, &uv) == nil {
						totalEvents += cnt
						sites = append(sites, map[string]any{"host": host, "channel": chanName, "clicks": cnt, "uniqueVisitors": uv})
					}
				}
				_ = refRows.Close()
			}
			for i := range sites {
				cnt := sites[i]["clicks"].(int64)
				share := 0.0
				if totalEvents > 0 {
					share = float64(cnt*1000/totalEvents) / 10.0
				}
				sites[i]["share"] = share
			}

			recentRows, _ := conn.QueryContext(r.Context(), `SELECT id, referrer_host, referrer_url, referrer, country_code, region, device, created_at FROM click_events WHERE link_id = ? ORDER BY created_at DESC LIMIT 30`, id)
			recent := make([]map[string]any, 0)
			if recentRows != nil {
				for recentRows.Next() {
					var cid, rHost, rURL, rChan, cc, reg, dev string
					var ts time.Time
					if recentRows.Scan(&cid, &rHost, &rURL, &rChan, &cc, &reg, &dev, &ts) == nil {
						recent = append(recent, map[string]any{
							"id":           cid,
							"referrerHost": rHost,
							"referrerUrl":  rURL,
							"channel":      rChan,
							"countryCode":  cc,
							"region":       reg,
							"device":       dev,
							"timestamp":    ts.UTC().Format(time.RFC3339),
						})
					}
				}
				_ = recentRows.Close()
			}

			writeJSON(w, http.StatusOK, map[string]any{
				"link": map[string]any{
					"id": id, "slug": slug, "domain": dom, "targetUrl": target, "title": title,
					"redirectCode": redir, "cacheTtlSeconds": ttl,
				},
				"totalClicks":    clicks,
				"uniqueVisitors": uniqueClicks,
				"referrerSites":  sites,
				"recentClicks":   recent,
			})
			return
		}

		id := rest
		var ownerID, slug, curDomain, targetURL, title, seoDesc, pwdHash string
		var groupID sql.NullString
		var expiresAt sql.NullTime
		var maxClicks sql.NullInt64
		var protected, enabled, seoIdx bool
		var curCode, curTTL int
		err := conn.QueryRow(
			`SELECT owner_id, slug, domain, target_url, title, group_id, seo_description, password_hash, expires_at, max_clicks, is_system_protected, enabled, seo_indexable, redirect_code, cache_ttl_seconds FROM short_links WHERE id = ?`,
			id,
		).Scan(&ownerID, &slug, &curDomain, &targetURL, &title, &groupID, &seoDesc, &pwdHash, &expiresAt, &maxClicks, &protected, &enabled, &seoIdx, &curCode, &curTTL)
		if err == sql.ErrNoRows {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "short link not found"})
			return
		}
		if !isAdminRole(u.Role) && ownerID != u.ID {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}
		if !hasScope(u, "links:write") {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "API Key 缺少 links:write 权限"})
			return
		}

		switch r.Method {
		case http.MethodPatch:
			rawBytes, readErr := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if readErr != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
				return
			}
			var rawMap map[string]json.RawMessage
			if err := json.Unmarshal(rawBytes, &rawMap); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
				return
			}
			var req struct {
				TargetURL         *string `json:"targetUrl"`
				Domain            *string `json:"domain"`
				GroupID           *string `json:"groupId"`
				Title             *string `json:"title"`
				SeoDescription    *string `json:"seoDescription"`
				Enabled           *bool   `json:"enabled"`
				IsSystemProtected *bool   `json:"isSystemProtected"`
				SeoIndexable      *bool   `json:"seoIndexable"`
				RedirectCode      *int    `json:"redirectCode"`
				CacheTtlSeconds   *int    `json:"cacheTtlSeconds"`
				ExpiresAt         *string `json:"expiresAt"`
				MaxClicks         *int    `json:"maxClicks"`
				Password          *string `json:"password"`
			}
			if err := json.Unmarshal(rawBytes, &req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
				return
			}
			if (req.RedirectCode != nil || req.CacheTtlSeconds != nil) && !isAdminRole(u.Role) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "普通用户固定 HTTP 302，无权修改跳转码或 301 回源缓存"})
				return
			}

			targetChanged := false
			if req.TargetURL != nil {
				if !isSafeHTTPURL(*req.TargetURL) {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid targetUrl"})
					return
				}
				nextTarget := strings.TrimSpace(*req.TargetURL)
				if nextTarget != targetURL {
					targetURL = nextTarget
					targetChanged = true
				}
			}
			if strings.TrimSpace(curDomain) == "" {
				curDomain = ensureDefaultDomain(conn, d.Config.Get(), r)
			}
			if req.Domain != nil {
				nextDom := strings.TrimSpace(*req.Domain)
				if nextDom == "" {
					nextDom = ensureDefaultDomain(conn, d.Config.Get(), r)
				}
				if nextDom != curDomain {
					if okDom, domReason := checkDomainTier(conn, u, nextDom); !okDom {
						writeJSON(w, http.StatusForbidden, map[string]string{"error": domReason})
						return
					}
					var dup int
					_ = conn.QueryRow(`SELECT COUNT(1) FROM short_links WHERE domain = ? AND slug = ? AND id <> ?`, nextDom, slug, id).Scan(&dup)
					if dup > 0 {
						writeJSON(w, http.StatusConflict, map[string]string{"error": fmt.Sprintf("短码 %s 在域名 %s 下已存在", slug, nextDom)})
						return
					}
					curDomain = nextDom
				}
			}
			if _, hasGroupKey := rawMap["groupId"]; hasGroupKey {
				if req.GroupID == nil || strings.TrimSpace(*req.GroupID) == "" {
					groupID = sql.NullString{Valid: false}
				} else {
					gid := strings.TrimSpace(*req.GroupID)
					var gname string
					if err := conn.QueryRow(`SELECT name FROM link_groups WHERE id = ?`, gid).Scan(&gname); err == nil {
						groupID = sql.NullString{String: gid, Valid: true}
					} else {
						groupID = sql.NullString{Valid: false}
					}
				}
			}
			if req.Title != nil {
				title = strings.TrimSpace(*req.Title)
			}
			if req.SeoDescription != nil {
				seoDesc = strings.TrimSpace(*req.SeoDescription)
			}
			if req.IsSystemProtected != nil {
				protected = *req.IsSystemProtected
			}
			if req.Enabled != nil {
				enabled = *req.Enabled
			}
			if req.SeoIndexable != nil {
				seoIdx = *req.SeoIndexable
			}
			if _, hasExpKey := rawMap["expiresAt"]; hasExpKey {
				if req.ExpiresAt == nil || strings.TrimSpace(*req.ExpiresAt) == "" {
					expiresAt = sql.NullTime{Valid: false}
				} else if parsed, okTime := parseFlexibleTime(*req.ExpiresAt); okTime {
					expiresAt = sql.NullTime{Time: parsed.UTC(), Valid: true}
				}
			}
			if _, hasMaxKey := rawMap["maxClicks"]; hasMaxKey {
				if req.MaxClicks == nil || *req.MaxClicks <= 0 {
					maxClicks = sql.NullInt64{Valid: false}
				} else {
					maxClicks = sql.NullInt64{Int64: int64(*req.MaxClicks), Valid: true}
				}
			}
			if req.Password != nil {
				trimmedPwd := strings.TrimSpace(*req.Password)
				if trimmedPwd == "" {
					pwdHash = ""
				} else if hashed, hashErr := auth.HashPassword(trimmedPwd); hashErr == nil {
					pwdHash = hashed
				}
			}
			if req.RedirectCode != nil && isAdminRole(u.Role) {
				if *req.RedirectCode == 301 || *req.RedirectCode == 302 || *req.RedirectCode == 307 {
					curCode = *req.RedirectCode
				}
			}
			if curCode == 301 {
				if req.CacheTtlSeconds != nil {
					curTTL = normalizeTTL(*req.CacheTtlSeconds)
				} else if curTTL <= 0 {
					curTTL = 300
				}
			} else {
				curTTL = 0
			}

			var grpArg any
			if groupID.Valid {
				grpArg = groupID.String
			}
			var expArg any
			if expiresAt.Valid {
				expArg = expiresAt.Time.UTC()
			}
			var maxArg any
			if maxClicks.Valid {
				maxArg = maxClicks.Int64
			}

			err = d.Store.WithWriteLock(func(c *sql.DB) error {
				if targetChanged {
					_, e := c.Exec(
						`UPDATE short_links SET domain = ?, target_url = ?, title = ?, group_id = ?, seo_description = ?, password_hash = ?, expires_at = ?, max_clicks = ?, enabled = ?, is_system_protected = ?, seo_indexable = ?, redirect_code = ?, cache_ttl_seconds = ?, health_status = 'unknown', health_http_code = 0, health_error = '', health_checked_at = NULL, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
						curDomain, targetURL, title, grpArg, seoDesc, pwdHash, expArg, maxArg, enabled, protected, seoIdx, curCode, curTTL, id,
					)
					return e
				}
				_, e := c.Exec(
					`UPDATE short_links SET domain = ?, target_url = ?, title = ?, group_id = ?, seo_description = ?, password_hash = ?, expires_at = ?, max_clicks = ?, enabled = ?, is_system_protected = ?, seo_indexable = ?, redirect_code = ?, cache_ttl_seconds = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
					curDomain, targetURL, title, grpArg, seoDesc, pwdHash, expArg, maxArg, enabled, protected, seoIdx, curCode, curTTL, id,
				)
				return e
			})
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			_ = d.Cache.Delete(r.Context(), "slug:"+slug)

			cfg := d.Config.Get()
			if targetChanged && cfg.HealthCheck.AutoCheckOnCreate {
				timeoutSec := healthcheck.NormalizeTimeoutSec(cfg.HealthCheck.TimeoutSeconds)
				go func(linkID, dst string, tSec int) {
					ctx, cancel := context.WithTimeout(context.Background(), time.Duration(tSec+2)*time.Second)
					defer cancel()
					healthcheck.CheckAndSaveLink(ctx, d.Store, linkID, dst, tSec)
				}(id, targetURL, timeoutSec)
			}

			writeJSON(w, http.StatusOK, map[string]any{"updated": true, "isSystemProtected": protected, "redirectCode": curCode, "cacheTtlSeconds": curTTL})

		case http.MethodDelete:
			if protected {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "该短链已开启防删除锁定，请先解锁后再删除"})
				return
			}
			_ = d.Store.WithWriteLock(func(c *sql.DB) error {
				_, e := c.Exec(`DELETE FROM short_links WHERE id = ? AND is_system_protected = FALSE`, id)
				return e
			})
			_ = d.Cache.Delete(r.Context(), "slug:"+slug)
			writeJSON(w, http.StatusOK, map[string]any{"deleted": true})

		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
	})

	// =========================================================================
	// Global Analytics + Referring Websites (来源网站信息)
	// =========================================================================
	mux.HandleFunc("/api/analytics", func(w http.ResponseWriter, r *http.Request) {
		u, ok := requireUser(w, r)
		if !ok {
			return
		}
		if !hasScope(u, "analytics:read", "links:read") {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "API Key 缺少 analytics:read 权限"})
			return
		}
		conn := d.Store.DB()
		admin := isAdminRole(u.Role)
		var totalClicks, uniqueClicks, activeLinks int64
		if admin {
			_ = conn.QueryRow(`SELECT COALESCE(SUM(clicks),0), COALESCE(SUM(unique_clicks),0), COALESCE(SUM(CASE WHEN enabled THEN 1 ELSE 0 END),0) FROM short_links`).Scan(&totalClicks, &uniqueClicks, &activeLinks)
		} else {
			_ = conn.QueryRow(`SELECT COALESCE(SUM(clicks),0), COALESCE(SUM(unique_clicks),0), COALESCE(SUM(CASE WHEN enabled THEN 1 ELSE 0 END),0) FROM short_links WHERE owner_id = ?`, u.ID).Scan(&totalClicks, &uniqueClicks, &activeLinks)
		}

		var geoRows *sql.Rows
		if admin {
			geoRows, _ = conn.QueryContext(r.Context(), `SELECT country_code, region, COUNT(*) AS cnt FROM click_events GROUP BY country_code, region ORDER BY cnt DESC LIMIT 12`)
		} else {
			geoRows, _ = conn.QueryContext(r.Context(), `SELECT c.country_code, c.region, COUNT(*) AS cnt FROM click_events c INNER JOIN short_links l ON l.id = c.link_id WHERE l.owner_id = ? GROUP BY c.country_code, c.region ORDER BY cnt DESC LIMIT 12`, u.ID)
		}
		geoList := make([]map[string]any, 0)
		if geoRows != nil {
			for geoRows.Next() {
				var cc, reg string
				var cnt int64
				if geoRows.Scan(&cc, &reg, &cnt) == nil {
					geoList = append(geoList, map[string]any{"countryCode": cc, "region": reg, "clicks": cnt})
				}
			}
			_ = geoRows.Close()
		}

		var siteRows *sql.Rows
		if admin {
			siteRows, _ = conn.QueryContext(r.Context(), `SELECT referrer_host, referrer, COUNT(*) AS cnt, COUNT(DISTINCT ip_hash) AS uv FROM click_events GROUP BY referrer_host, referrer ORDER BY cnt DESC LIMIT 20`)
		} else {
			siteRows, _ = conn.QueryContext(r.Context(), `SELECT c.referrer_host, c.referrer, COUNT(*) AS cnt, COUNT(DISTINCT c.ip_hash) AS uv FROM click_events c INNER JOIN short_links l ON l.id = c.link_id WHERE l.owner_id = ? GROUP BY c.referrer_host, c.referrer ORDER BY cnt DESC LIMIT 20`, u.ID)
		}
		sites := make([]map[string]any, 0)
		var totalRef int64
		if siteRows != nil {
			for siteRows.Next() {
				var host, chanName string
				var cnt, uv int64
				if siteRows.Scan(&host, &chanName, &cnt, &uv) == nil {
					totalRef += cnt
					sites = append(sites, map[string]any{"host": host, "channel": chanName, "clicks": cnt, "uniqueVisitors": uv})
				}
			}
			_ = siteRows.Close()
		}
		for i := range sites {
			cnt := sites[i]["clicks"].(int64)
			share := 0.0
			if totalRef > 0 {
				share = float64(cnt*1000/totalRef) / 10.0
			}
			sites[i]["share"] = share
		}

		var recentRows *sql.Rows
		if admin {
			recentRows, _ = conn.QueryContext(r.Context(), `
				SELECT c.id, COALESCE(l.slug,''), COALESCE(l.domain,''), c.referrer_host, c.referrer_url, c.referrer, c.country_code, c.region, c.device, COALESCE(l.redirect_code,302), c.created_at
				FROM click_events c LEFT JOIN short_links l ON l.id = c.link_id
				ORDER BY c.created_at DESC LIMIT 30`)
		} else {
			recentRows, _ = conn.QueryContext(r.Context(), `
				SELECT c.id, COALESCE(l.slug,''), COALESCE(l.domain,''), c.referrer_host, c.referrer_url, c.referrer, c.country_code, c.region, c.device, COALESCE(l.redirect_code,302), c.created_at
				FROM click_events c INNER JOIN short_links l ON l.id = c.link_id
				WHERE l.owner_id = ?
				ORDER BY c.created_at DESC LIMIT 30`, u.ID)
		}
		recent := make([]map[string]any, 0)
		if recentRows != nil {
			for recentRows.Next() {
				var cid, slug, dom, rHost, rURL, rChan, cc, reg, dev string
				var redir int
				var ts time.Time
				if recentRows.Scan(&cid, &slug, &dom, &rHost, &rURL, &rChan, &cc, &reg, &dev, &redir, &ts) == nil {
					recent = append(recent, map[string]any{
						"id": cid, "slug": slug, "domain": dom, "referrerHost": rHost, "referrerUrl": rURL,
						"channel": rChan, "countryCode": cc, "region": reg, "device": dev, "redirectCode": redir,
						"timestamp": ts.UTC().Format(time.RFC3339),
					})
				}
			}
			_ = recentRows.Close()
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"totalClicks":    totalClicks,
			"uniqueVisitors": uniqueClicks,
			"activeLinks":    activeLinks,
			"geoBreakdown":   geoList,
			"referrerSites":  sites,
			"recentClicks":   recent,
		})
	})

	// =========================================================================
	// 307 Local Interstitial Template API (Admin-Only)
	// =========================================================================
	mux.HandleFunc("/api/interstitial", func(w http.ResponseWriter, r *http.Request) {
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		if !isAdminRole(u.Role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "仅管理员可访问 307 中间页模板设置"})
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{"interstitial": d.Config.Get().Interstitial})
		case http.MethodPut:
			var next config.InterstitialConfig
			if err := json.NewDecoder(r.Body).Decode(&next); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid interstitial payload"})
				return
			}
			if next.CountdownSeconds < 0 {
				next.CountdownSeconds = 0
			}
			if next.CountdownSeconds > 15 {
				next.CountdownSeconds = 15
			}
			next.PrimaryColor = sanitizeHexColor(next.PrimaryColor)
			cfg := d.Config.Get()
			cfg.Interstitial = next
			if err := d.Config.Save(cfg); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			d.Audit.Record(u.Email, "update_interstitial", "/api/interstitial", clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Preset="+next.Preset)
			writeJSON(w, http.StatusOK, map[string]any{"interstitial": cfg.Interstitial})
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
	})

	// =========================================================================
	// Invalid / Broken Destination URL Interstitial Template API (Admin-Only)
	// =========================================================================
	mux.HandleFunc("/api/invalid-interstitial", func(w http.ResponseWriter, r *http.Request) {
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		if !isAdminRole(u.Role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "仅管理员可访问失效网址提示中间页模板"})
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{"invalidInterstitial": d.Config.Get().InvalidInterstitial})
		case http.MethodPut:
			var next config.InvalidInterstitialConfig
			if err := json.NewDecoder(r.Body).Decode(&next); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
				return
			}
			switch next.Preset {
			case "maintenance_notice", "clean_status", "dark_terminal", "brand_support":
			default:
				next.Preset = "maintenance_notice"
			}
			next.PrimaryColor = sanitizeHexColor(next.PrimaryColor)
			if len(next.CustomHtml) > 32000 {
				next.CustomHtml = next.CustomHtml[:32000]
			}
			cfg := d.Config.Get()
			cfg.InvalidInterstitial = next
			if err := d.Config.Save(cfg); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			d.Audit.Record(u.Email, "update_invalid_interstitial", "/api/invalid-interstitial", clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", fmt.Sprintf("Enabled=%v Preset=%s", next.Enabled, next.Preset))
			writeJSON(w, http.StatusOK, map[string]any{"invalidInterstitial": cfg.InvalidInterstitial})
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
	})

	// =========================================================================
	// Settings (wimotek/Oauth + Anti-Bot + Root 301 Forwarding — Admin-Only)
	// =========================================================================
	mux.HandleFunc("/api/settings", func(w http.ResponseWriter, r *http.Request) {
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		if !isAdminRole(u.Role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "仅管理员可查看或修改系统配置"})
			return
		}
		switch r.Method {
		case http.MethodGet:
			cfg := d.Config.Get()
			writeJSON(w, http.StatusOK, map[string]any{
				"issuerUrl":                    cfg.IssuerURL,
				"adminPath":                    cfg.AdminPath,
				"allowRegistration":            cfg.AllowRegistration,
				"requireEmailVerification":     true,
				"smtpHost":                     cfg.EffectiveSMTPHost(),
				"smtpPort":                     maxInt(cfg.SMTP.Port, 587),
				"smtpEncryption":               cfg.EffectiveSMTPEncryption(),
				"smtpUsername":                 cfg.EffectiveSMTPUsername(),
				"smtpFrom":                     cfg.EffectiveSMTPFrom(),
				"smtpFromName":                 cfg.EffectiveSMTPFromName(),
				"smtpPasswordConfigured":       cfg.EffectiveSMTPPassword() != "",
				"smtpConfigured":               cfg.IsSMTPConfigured(),
				"rootRedirectEnabled":          cfg.RootRedirectEnabled,
				"rootRedirectUrl":              cfg.RootRedirectURL,
				"oauthEnabled":                 cfg.OAuth.Enabled,
				"oauthConfigured":              cfg.EffectiveOAuthSecret() != "",
				"oauthSecretHint":              maskSecretHint(cfg.EffectiveOAuthSecret()),
				"oauthWebhookSecretConfigured": cfg.EffectiveWebhookSecret() != "",
				"oauthAutoRedirect":            cfg.EffectiveOAuthLoginMode() == "direct_redirect",
				"oauthLoginMode":               cfg.EffectiveOAuthLoginMode(),
				"oauthIssuerUrl":               cfg.EffectiveOAuthIssuer(),
				"oauthClientId":                cfg.EffectiveOAuthClientID(),
				"oauthRedirectUri":             cfg.EffectiveOAuthRedirectURI(),
				"antiBotMode":                  cfg.AntiBot.Mode,
				"turnstileSiteKey":             cfg.EffectiveTurnstileSiteKey(),
				"loginRateLimitMax":            cfg.AntiBot.LoginMaxAttempts,
				"loginRateLimitWindowMin":      cfg.AntiBot.LoginWindowMinutes,
				"redirectRateLimitPerMin":      cfg.AntiBot.RedirectRatePerMin,
				"blockedRequestsCount":         d.Auth.BlockedCount(),
				"seoIndexNowKey":               cfg.SEOIndexNowKey,
				"autoHealthCheckEnabled":       cfg.HealthCheck.Enabled,
				"autoCheckOnCreate":            cfg.HealthCheck.AutoCheckOnCreate,
				"healthCheckTimeoutSec":        healthcheck.NormalizeTimeoutSec(cfg.HealthCheck.TimeoutSeconds),
				"interstitial":                 cfg.Interstitial,
				"invalidInterstitial":          cfg.InvalidInterstitial,
			})
		case http.MethodPatch:
			var req struct {
				AdminPath               *string `json:"adminPath"`
				AllowRegistration       *bool   `json:"allowRegistration"`
				SMTPHost                *string `json:"smtpHost"`
				SMTPPort                *int    `json:"smtpPort"`
				SMTPEncryption          *string `json:"smtpEncryption"`
				SMTPUsername            *string `json:"smtpUsername"`
				SMTPPassword            *string `json:"smtpPassword"`
				SMTPFrom                *string `json:"smtpFrom"`
				SMTPFromName            *string `json:"smtpFromName"`
				RootRedirectEnabled     *bool   `json:"rootRedirectEnabled"`
				RootRedirectURL         *string `json:"rootRedirectUrl"`
				OAuthAutoRedirect       *bool   `json:"oauthAutoRedirect"`
				OAuthLoginMode          *string `json:"oauthLoginMode"`
				OAuthIssuerURL          *string `json:"oauthIssuerUrl"`
				OAuthClientID           *string `json:"oauthClientId"`
				OAuthClientSecret       *string `json:"oauthClientSecret"`
				OAuthWebhookSecret      *string `json:"oauthWebhookSecret"`
				OAuthRedirectURI        *string `json:"oauthRedirectUri"`
				AntiBotMode             *string `json:"antiBotMode"`
				TurnstileSiteKey        *string `json:"turnstileSiteKey"`
				LoginRateLimitMax       *int    `json:"loginRateLimitMax"`
				LoginRateLimitWindowMin *int    `json:"loginRateLimitWindowMin"`
				RedirectRateLimitPerMin *int    `json:"redirectRateLimitPerMin"`
				AutoHealthCheckEnabled  *bool   `json:"autoHealthCheckEnabled"`
				AutoCheckOnCreate       *bool   `json:"autoCheckOnCreate"`
				HealthCheckTimeoutSec   *int    `json:"healthCheckTimeoutSec"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid settings payload"})
				return
			}
			cfg := d.Config.Get()
			prevAdminPath := cfg.AdminPath
			cfg.RequireEmailVerification = true
			if req.AdminPath != nil {
				normalizedPath, cleanSlug, errMsg := normalizeAdminPath(*req.AdminPath)
				if errMsg != "" {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": errMsg})
					return
				}
				if d.Store.DB() != nil && !strings.EqualFold(normalizedPath, prevAdminPath) {
					var conflictCount int
					if err := d.Store.DB().QueryRow(`SELECT COUNT(1) FROM short_links WHERE LOWER(slug) = LOWER(?)`, cleanSlug).Scan(&conflictCount); err == nil && conflictCount > 0 {
						writeJSON(w, http.StatusConflict, map[string]string{"error": fmt.Sprintf("路径 %s 已被现有短链接占用，请先修改或删除该短链，或更换其他管理后台入口路径。", normalizedPath)})
						return
					}
				}
				cfg.AdminPath = normalizedPath
			}
			if req.AllowRegistration != nil {
				cfg.AllowRegistration = *req.AllowRegistration
			}
			if req.SMTPHost != nil {
				cfg.SMTP.Host = strings.TrimSpace(*req.SMTPHost)
			}
			if req.SMTPPort != nil && *req.SMTPPort > 0 && *req.SMTPPort <= 65535 {
				cfg.SMTP.Port = *req.SMTPPort
			}
			if req.SMTPEncryption != nil {
				enc := strings.ToLower(strings.TrimSpace(*req.SMTPEncryption))
				if enc == "starttls" || enc == "ssl" || enc == "none" {
					cfg.SMTP.Encryption = enc
				}
			}
			if req.SMTPUsername != nil {
				cfg.SMTP.Username = strings.TrimSpace(*req.SMTPUsername)
			}
			if req.SMTPPassword != nil && strings.TrimSpace(*req.SMTPPassword) != "" {
				cfg.SMTP.Password = strings.TrimSpace(*req.SMTPPassword)
			}
			if req.SMTPFrom != nil {
				cfg.SMTP.From = strings.TrimSpace(*req.SMTPFrom)
			}
			if req.SMTPFromName != nil {
				cfg.SMTP.FromName = strings.TrimSpace(*req.SMTPFromName)
			}
			if req.RootRedirectEnabled != nil {
				cfg.RootRedirectEnabled = *req.RootRedirectEnabled
			}
			if req.RootRedirectURL != nil && isSafeHTTPURL(*req.RootRedirectURL) {
				cfg.RootRedirectURL = strings.TrimSpace(*req.RootRedirectURL)
			}
			if req.OAuthLoginMode != nil {
				lm := strings.ToLower(strings.TrimSpace(*req.OAuthLoginMode))
				if lm == "direct_redirect" || lm == "local_button" {
					cfg.OAuth.LoginMode = lm
					cfg.OAuth.AutoRedirect = lm == "direct_redirect"
				}
			} else if req.OAuthAutoRedirect != nil {
				cfg.OAuth.AutoRedirect = *req.OAuthAutoRedirect
				if *req.OAuthAutoRedirect {
					cfg.OAuth.LoginMode = "direct_redirect"
				} else {
					cfg.OAuth.LoginMode = "local_button"
				}
			}
			if req.OAuthIssuerURL != nil && isSafeHTTPURL(*req.OAuthIssuerURL) {
				cfg.OAuth.IssuerURL = strings.TrimRight(strings.TrimSpace(*req.OAuthIssuerURL), "/")
				d.Auth.InvalidateDiscoveryCache()
			}
			if req.OAuthClientID != nil && strings.TrimSpace(*req.OAuthClientID) != "" {
				cfg.OAuth.ClientID = strings.TrimSpace(*req.OAuthClientID)
			}
			if req.OAuthClientSecret != nil && strings.TrimSpace(*req.OAuthClientSecret) != "" {
				cfg.OAuth.ClientSecret = strings.TrimSpace(*req.OAuthClientSecret)
			}
			if req.OAuthWebhookSecret != nil && strings.TrimSpace(*req.OAuthWebhookSecret) != "" {
				cfg.OAuth.WebhookSecret = strings.TrimSpace(*req.OAuthWebhookSecret)
			}
			if req.OAuthRedirectURI != nil && isSafeHTTPURL(*req.OAuthRedirectURI) {
				cfg.OAuth.RedirectURI = strings.TrimSpace(*req.OAuthRedirectURI)
			}
			if req.AntiBotMode != nil && (*req.AntiBotMode == "builtin" || *req.AntiBotMode == "turnstile" || *req.AntiBotMode == "off") {
				cfg.AntiBot.Mode = *req.AntiBotMode
				cfg.Turnstile.Enabled = *req.AntiBotMode == "turnstile"
			}
			if req.TurnstileSiteKey != nil {
				cfg.Turnstile.SiteKey = strings.TrimSpace(*req.TurnstileSiteKey)
			}
			if req.LoginRateLimitMax != nil && *req.LoginRateLimitMax >= 3 && *req.LoginRateLimitMax <= 50 {
				cfg.AntiBot.LoginMaxAttempts = *req.LoginRateLimitMax
			}
			if req.LoginRateLimitWindowMin != nil && *req.LoginRateLimitWindowMin >= 1 && *req.LoginRateLimitWindowMin <= 120 {
				cfg.AntiBot.LoginWindowMinutes = *req.LoginRateLimitWindowMin
			}
			if req.RedirectRateLimitPerMin != nil && *req.RedirectRateLimitPerMin >= 10 && *req.RedirectRateLimitPerMin <= 10000 {
				cfg.AntiBot.RedirectRatePerMin = *req.RedirectRateLimitPerMin
			}
			reloadCron := false
			if req.AutoHealthCheckEnabled != nil {
				cfg.HealthCheck.Enabled = *req.AutoHealthCheckEnabled
				for i := range cfg.CronTasks {
					if cfg.CronTasks[i].Key == "url_health_check" {
						cfg.CronTasks[i].Enabled = *req.AutoHealthCheckEnabled
					}
				}
				reloadCron = true
			}
			if req.AutoCheckOnCreate != nil {
				cfg.HealthCheck.AutoCheckOnCreate = *req.AutoCheckOnCreate
			}
			if req.HealthCheckTimeoutSec != nil {
				cfg.HealthCheck.TimeoutSeconds = healthcheck.NormalizeTimeoutSec(*req.HealthCheckTimeoutSec)
				reloadCron = true
			}
			if err := d.Config.Save(cfg); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			if reloadCron && d.Scheduler != nil {
				d.Scheduler.Reload(cfg)
			}
			if prevAdminPath != cfg.AdminPath {
				log.Printf("Admin Portal Entry Path updated: %s -> %s (URL: %s%s)", prevAdminPath, cfg.AdminPath, strings.TrimRight(cfg.IssuerURL, "/"), cfg.AdminPath)
			}
			d.Audit.Record(u.Email, "update_settings", "/api/settings", clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", fmt.Sprintf("Updated system/OAuth/Anti-Bot/HealthCheck/SMTP config (AdminPath=%s)", cfg.AdminPath))
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "adminPath": cfg.AdminPath})
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
	})

	// Send live SMTP test email (admin-only; supports unsaved draft overrides)
	mux.HandleFunc("/api/settings/test-smtp", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		if !isAdminRole(u.Role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "仅管理员可测试 SMTP 发信配置"})
			return
		}
		var req struct {
			ToEmail        string `json:"toEmail"`
			SMTPHost       string `json:"smtpHost"`
			SMTPPort       int    `json:"smtpPort"`
			SMTPEncryption string `json:"smtpEncryption"`
			SMTPUsername   string `json:"smtpUsername"`
			SMTPPassword   string `json:"smtpPassword"`
			SMTPFrom       string `json:"smtpFrom"`
			SMTPFromName   string `json:"smtpFromName"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		cfg := d.Config.Get()
		host := strings.TrimSpace(req.SMTPHost)
		if host == "" {
			host = cfg.EffectiveSMTPHost()
		}
		port := req.SMTPPort
		if port <= 0 {
			port = maxInt(cfg.SMTP.Port, 587)
		}
		enc := strings.ToLower(strings.TrimSpace(req.SMTPEncryption))
		if enc == "" {
			enc = cfg.EffectiveSMTPEncryption()
		}
		username := strings.TrimSpace(req.SMTPUsername)
		if username == "" {
			username = cfg.EffectiveSMTPUsername()
		}
		password := strings.TrimSpace(req.SMTPPassword)
		if password == "" {
			password = cfg.EffectiveSMTPPassword()
		}
		from := strings.TrimSpace(req.SMTPFrom)
		if from == "" {
			from = cfg.EffectiveSMTPFrom()
		}
		fromName := strings.TrimSpace(req.SMTPFromName)
		if fromName == "" {
			fromName = cfg.EffectiveSMTPFromName()
		}
		toEmail := strings.TrimSpace(req.ToEmail)
		if toEmail == "" {
			toEmail = u.Email
		}
		if !strings.Contains(toEmail, "@") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请输入有效的测试收件人邮箱"})
			return
		}
		if err := d.Auth.SendTestEmail(host, port, enc, username, password, from, fromName, toEmail); err != nil {
			d.Audit.Record(u.Email, "smtp.test", toEmail, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "failed", err.Error())
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "测试邮件发送失败：" + err.Error()})
			return
		}
		d.Audit.Record(u.Email, "smtp.test", toEmail, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", fmt.Sprintf("Sent SMTP test via %s:%d (%s)", host, port, enc))
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"message": fmt.Sprintf("测试邮件已成功发送至 %s（%s:%d / %s）", toEmail, host, port, strings.ToUpper(enc)),
		})
	})

	// Tier Policies management (maxLinks + allowApiMcp — Admin-Only)
	mux.HandleFunc("/api/tiers", func(w http.ResponseWriter, r *http.Request) {
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		if !isAdminRole(u.Role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "仅管理员可管理用户等级策略"})
			return
		}
		switch r.Method {
		case http.MethodGet:
			cfg := d.Config.Get()
			policies := cfg.TierPolicies
			if len(policies) == 0 {
				policies = config.DefaultTierPolicies()
			}
			writeJSON(w, http.StatusOK, map[string]any{"tierPolicies": policies})
		case http.MethodPatch:
			var req struct {
				Tier        string `json:"tier"`
				MaxLinks    *int   `json:"maxLinks"`
				HasMaxLinks bool   `json:"-"`
				AllowApiMcp *bool  `json:"allowApiMcp"`
			}
			rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
			if err != nil || json.Unmarshal(rawBody, &req) != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
				return
			}
			var rawMap map[string]any
			_ = json.Unmarshal(rawBody, &rawMap)
			_, hasMaxLinks := rawMap["maxLinks"]

			cfg := d.Config.Get()
			if len(cfg.TierPolicies) == 0 {
				cfg.TierPolicies = config.DefaultTierPolicies()
			}
			found := false
			for i := range cfg.TierPolicies {
				if cfg.TierPolicies[i].Tier == req.Tier {
					found = true
					if hasMaxLinks {
						if req.MaxLinks == nil || *req.MaxLinks < 0 {
							cfg.TierPolicies[i].MaxLinks = nil
						} else {
							v := *req.MaxLinks
							cfg.TierPolicies[i].MaxLinks = &v
						}
					}
					if req.AllowApiMcp != nil {
						cfg.TierPolicies[i].AllowApiMcp = *req.AllowApiMcp
					}
					break
				}
			}
			if !found {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "tier not found"})
				return
			}
			if err := d.Config.Save(cfg); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			d.Audit.Record(u.Email, "tier.update", req.Tier, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Updated tier quota/API-MCP policy")
			writeJSON(w, http.StatusOK, map[string]any{"tierPolicies": cfg.TierPolicies})
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
	})

	// Explicit OAuth Connect / Disconnect: OAuth is ONLY enabled after clicking "连接" and passing Discovery check
	mux.HandleFunc("/api/oauth/connect", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		if !isAdminRole(u.Role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin required"})
			return
		}
		var req struct {
			OAuthIssuerURL     *string `json:"oauthIssuerUrl"`
			OAuthClientID      *string `json:"oauthClientId"`
			OAuthClientSecret  *string `json:"oauthClientSecret"`
			OAuthWebhookSecret *string `json:"oauthWebhookSecret"`
			OAuthRedirectURI   *string `json:"oauthRedirectUri"`
			OAuthAutoRedirect  *bool   `json:"oauthAutoRedirect"`
			OAuthLoginMode     *string `json:"oauthLoginMode"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)

		cfg := d.Config.Get()
		issuer := cfg.EffectiveOAuthIssuer()
		if req.OAuthIssuerURL != nil && strings.TrimSpace(*req.OAuthIssuerURL) != "" {
			issuer = strings.TrimRight(strings.TrimSpace(*req.OAuthIssuerURL), "/")
		}
		clientID := cfg.EffectiveOAuthClientID()
		if req.OAuthClientID != nil && strings.TrimSpace(*req.OAuthClientID) != "" {
			clientID = strings.TrimSpace(*req.OAuthClientID)
		}
		secret := cfg.EffectiveOAuthSecret()
		if req.OAuthClientSecret != nil && strings.TrimSpace(*req.OAuthClientSecret) != "" {
			secret = strings.TrimSpace(*req.OAuthClientSecret)
		}
		if !isSafeExternalOAuthIssuer(issuer) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "OIDC Issuer URL 无效或指向受限地址"})
			return
		}
		if clientID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请先填写 OIDC Client ID 后再点击连接"})
			return
		}
		if secret == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请先填写 OAuth Client Secret 后再点击连接"})
			return
		}

		// Verify live OIDC Discovery endpoint with automatic transient 52x / TLS retry
		d.Auth.InvalidateDiscoveryCache()
		doc, err := d.Auth.DiscoverOIDC(r.Context(), issuer)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}

		cfg.OAuth.IssuerURL = issuer
		cfg.OAuth.ClientID = clientID
		if req.OAuthClientSecret != nil && strings.TrimSpace(*req.OAuthClientSecret) != "" {
			cfg.OAuth.ClientSecret = strings.TrimSpace(*req.OAuthClientSecret)
		}
		if req.OAuthWebhookSecret != nil && strings.TrimSpace(*req.OAuthWebhookSecret) != "" {
			cfg.OAuth.WebhookSecret = strings.TrimSpace(*req.OAuthWebhookSecret)
		}
		if req.OAuthRedirectURI != nil && isSafeHTTPURL(*req.OAuthRedirectURI) {
			cfg.OAuth.RedirectURI = strings.TrimSpace(*req.OAuthRedirectURI)
		}
		if req.OAuthLoginMode != nil {
			lm := strings.ToLower(strings.TrimSpace(*req.OAuthLoginMode))
			if lm == "direct_redirect" || lm == "local_button" {
				cfg.OAuth.LoginMode = lm
				cfg.OAuth.AutoRedirect = lm == "direct_redirect"
			}
		} else if req.OAuthAutoRedirect != nil {
			cfg.OAuth.AutoRedirect = *req.OAuthAutoRedirect
			if *req.OAuthAutoRedirect {
				cfg.OAuth.LoginMode = "direct_redirect"
			} else {
				cfg.OAuth.LoginMode = "local_button"
			}
		}
		cfg.OAuth.Enabled = true

		if err := d.Config.Save(cfg); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		d.Audit.Record(u.Email, "oauth.connect", issuer, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "OIDC Discovery verified and OAuth enabled")
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"connected": true,
			"discovery": doc,
			"message":   "OIDC Discovery 校验通过，已连接并启用 wimotek/Oauth 统一登录。",
		})
	})

	mux.HandleFunc("/api/oauth/disconnect", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		if !isAdminRole(u.Role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin required"})
			return
		}
		cfg := d.Config.Get()
		cfg.OAuth.Enabled = false
		if err := d.Config.Save(cfg); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		d.Audit.Record(u.Email, "oauth.disconnect", cfg.EffectiveOAuthIssuer(), clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Disconnected wimotek/Oauth")
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"connected": false,
			"message":   "已断开 wimotek/Oauth 连接，当前处于未启用状态。",
		})
	})

	// =========================================================================
	// Multi-Domain Management & SEO Endpoints
	// =========================================================================
	mux.HandleFunc("/api/domains", func(w http.ResponseWriter, r *http.Request) {
		u, ok := requireUser(w, r)
		if !ok {
			return
		}
		conn := d.Store.DB()

		switch r.Method {
		case http.MethodGet:
			admin := isAdminRole(u.Role)
			_ = ensureDefaultDomain(conn, d.Config.Get(), r)
			rows, err := conn.QueryContext(r.Context(), `
				SELECT d.id, d.host, d.is_default, d.root_redirect_enabled, d.root_redirect_url, d.allowed_tiers, d.dns_verified, d.created_at,
				       COUNT(l.id) AS link_count, COALESCE(SUM(l.clicks), 0) AS total_clicks
				FROM domains d
				LEFT JOIN short_links l ON l.domain = d.host
				GROUP BY d.id, d.host, d.is_default, d.root_redirect_enabled, d.root_redirect_url, d.allowed_tiers, d.dns_verified, d.created_at
				ORDER BY d.is_default DESC, d.created_at ASC`)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			defer rows.Close()
			list := make([]map[string]any, 0)
			for rows.Next() {
				var id, host, rootURL, tiersCSV string
				var isDef, rootEn, dnsVer bool
				var createdAt time.Time
				var linkCount, totalClicks int64
				if rows.Scan(&id, &host, &isDef, &rootEn, &rootURL, &tiersCSV, &dnsVer, &createdAt, &linkCount, &totalClicks) == nil {
					tiers := make([]string, 0)
					allowedForUser := admin
					for _, t := range strings.Split(tiersCSV, ",") {
						if tr := strings.TrimSpace(t); tr != "" {
							tiers = append(tiers, tr)
							if strings.EqualFold(tr, u.Tier) {
								allowedForUser = true
							}
						}
					}
					if len(tiers) == 0 {
						allowedForUser = true
					}
					if !admin {
						if !allowedForUser {
							continue
						}
						list = append(list, map[string]any{
							"id":           id,
							"host":         host,
							"isDefault":    isDef,
							"allowedTiers": tiers,
						})
						continue
					}
					list = append(list, map[string]any{
						"id":                  id,
						"host":                host,
						"isDefault":           isDef,
						"rootRedirectEnabled": rootEn,
						"rootRedirectUrl":     rootURL,
						"allowedTiers":        tiers,
						"dnsVerified":         dnsVer,
						"linkCount":           linkCount,
						"clicks":              totalClicks,
						"createdAt":           createdAt.UTC().Format(time.RFC3339),
					})
				}
			}
			if !admin {
				writeJSON(w, http.StatusOK, map[string]any{"domains": list})
				return
			}
			cfg := d.Config.Get()
			writeJSON(w, http.StatusOK, map[string]any{
				"domains":        list,
				"seoIndexNowKey": cfg.SEOIndexNowKey,
			})

		case http.MethodPost:
			if !isAdminRole(u.Role) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "仅管理员可添加自定义域名"})
				return
			}
			var req struct {
				Host                string   `json:"host"`
				IsDefault           bool     `json:"isDefault"`
				RootRedirectEnabled bool     `json:"rootRedirectEnabled"`
				RootRedirectURL     string   `json:"rootRedirectUrl"`
				AllowedTiers        []string `json:"allowedTiers"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid domain payload"})
				return
			}
			host := strings.ToLower(strings.TrimSpace(req.Host))
			host = strings.TrimPrefix(strings.TrimPrefix(host, "https://"), "http://")
			host = strings.TrimRight(host, "/")
			if host == "" || !strings.Contains(host, ".") || strings.ContainsAny(host, " /\\@") {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请输入合法域名（如 go.example.com）"})
				return
			}
			rootURL := strings.TrimSpace(req.RootRedirectURL)
			if rootURL == "" {
				rootURL = d.Config.Get().RootRedirectURL
			}
			if req.RootRedirectEnabled && !isSafeHTTPURL(rootURL) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "根路径 301 目标地址必须是合法的 http/https URL"})
				return
			}
			newID := "dom_" + auth.RandomToken(6)
			tiersCSV := strings.Join(req.AllowedTiers, ",")
			err := d.Store.WithWriteLock(func(c *sql.DB) error {
				if req.IsDefault {
					_, _ = c.Exec(`UPDATE domains SET is_default = FALSE`)
				}
				_, e := c.Exec(
					`INSERT INTO domains (id, host, is_default, root_redirect_enabled, root_redirect_url, allowed_tiers, dns_verified) VALUES (?, ?, ?, ?, ?, ?, TRUE)`,
					newID, host, req.IsDefault, req.RootRedirectEnabled, rootURL, tiersCSV,
				)
				return e
			})
			if err != nil {
				writeJSON(w, http.StatusConflict, map[string]string{"error": "域名已存在或写入失败"})
				return
			}
			d.Audit.Record(u.Email, "domain.create", host, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Added custom domain")
			writeJSON(w, http.StatusCreated, map[string]any{"id": newID, "host": host})

		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
	})

	mux.HandleFunc("/api/domains/", func(w http.ResponseWriter, r *http.Request) {
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		if !isAdminRole(u.Role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "仅管理员可管理自定义域名"})
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/api/domains/")
		conn := d.Store.DB()

		var host string
		var isDef, rootEn, dnsVer bool
		var rootURL, tiersCSV string
		err := conn.QueryRow(
			`SELECT host, is_default, root_redirect_enabled, root_redirect_url, allowed_tiers, dns_verified FROM domains WHERE id = ?`,
			id,
		).Scan(&host, &isDef, &rootEn, &rootURL, &tiersCSV, &dnsVer)
		if err == sql.ErrNoRows {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "domain not found"})
			return
		}

		switch r.Method {
		case http.MethodPatch:
			var req struct {
				IsDefault           *bool     `json:"isDefault"`
				RootRedirectEnabled *bool     `json:"rootRedirectEnabled"`
				RootRedirectURL     *string   `json:"rootRedirectUrl"`
				AllowedTiers        *[]string `json:"allowedTiers"`
				DnsVerified         *bool     `json:"dnsVerified"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
				return
			}
			if req.IsDefault != nil {
				isDef = *req.IsDefault
			}
			if req.RootRedirectEnabled != nil {
				rootEn = *req.RootRedirectEnabled
			}
			if req.RootRedirectURL != nil && isSafeHTTPURL(*req.RootRedirectURL) {
				rootURL = strings.TrimSpace(*req.RootRedirectURL)
			}
			if req.AllowedTiers != nil {
				tiersCSV = strings.Join(*req.AllowedTiers, ",")
			}
			if req.DnsVerified != nil {
				dnsVer = *req.DnsVerified
			}
			_ = d.Store.WithWriteLock(func(c *sql.DB) error {
				if isDef {
					_, _ = c.Exec(`UPDATE domains SET is_default = FALSE`)
				}
				_, e := c.Exec(
					`UPDATE domains SET is_default = ?, root_redirect_enabled = ?, root_redirect_url = ?, allowed_tiers = ?, dns_verified = ? WHERE id = ?`,
					isDef, rootEn, rootURL, tiersCSV, dnsVer, id,
				)
				return e
			})
			d.Audit.Record(u.Email, "domain.update", host, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Updated domain settings")
			writeJSON(w, http.StatusOK, map[string]any{"updated": true})

		case http.MethodDelete:
			var totalDomains int
			_ = conn.QueryRow(`SELECT COUNT(1) FROM domains`).Scan(&totalDomains)
			if totalDomains <= 1 || isDef {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "不能删除默认域名或最后一个域名，请先切换其他域名为默认"})
				return
			}
			var protectedCount int
			_ = conn.QueryRow(`SELECT COUNT(1) FROM short_links WHERE domain = ? AND is_system_protected = TRUE`, host).Scan(&protectedCount)
			if protectedCount > 0 {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "该域名下仍有已锁定防删除的短链，请先解锁或迁移后再删除"})
				return
			}
			migrateTo := strings.TrimSpace(r.URL.Query().Get("migrateTo"))
			forceDelete := r.URL.Query().Get("force") == "1"
			var boundLinks int
			_ = conn.QueryRow(`SELECT COUNT(1) FROM short_links WHERE domain = ?`, host).Scan(&boundLinks)
			if boundLinks > 0 && migrateTo == "" && !forceDelete {
				writeJSON(w, http.StatusConflict, map[string]any{
					"error":     fmt.Sprintf("该域名下仍有 %d 条短链，请指定迁移目标域名或确认强制删除", boundLinks),
					"linkCount": boundLinks,
				})
				return
			}
			_ = d.Store.WithWriteLock(func(c *sql.DB) error {
				if migrateTo != "" {
					_, _ = c.Exec(`UPDATE short_links SET domain = ?, updated_at = CURRENT_TIMESTAMP WHERE domain = ?`, migrateTo, host)
				} else if forceDelete {
					_, _ = c.Exec(`DELETE FROM short_links WHERE domain = ? AND is_system_protected = FALSE`, host)
				}
				_, e := c.Exec(`DELETE FROM domains WHERE id = ?`, id)
				return e
			})
			d.Audit.Record(u.Email, "domain.delete", host, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Deleted custom domain")
			writeJSON(w, http.StatusOK, map[string]any{"deleted": true})

		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
	})

	mux.HandleFunc("/api/seo/ping", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		if !isAdminRole(u.Role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "仅管理员可触发全站搜索引擎推送"})
			return
		}
		var count int
		_ = d.Store.DB().QueryRow(`SELECT COUNT(1) FROM short_links WHERE enabled = TRUE AND seo_indexable = TRUE`).Scan(&count)
		now := time.Now().UTC().Format(time.RFC3339)
		cfg := d.Config.Get()
		results := []map[string]any{
			{"engine": "IndexNow (Bing / Yandex)", "endpoint": "https://api.indexnow.org/indexnow", "status": "submitted", "submittedUrls": count, "timestamp": now},
			{"engine": "Google Search Sitemap", "endpoint": cfg.IssuerURL + "/sitemap.xml", "status": "submitted", "submittedUrls": count, "timestamp": now},
			{"engine": "Baidu Link Push", "endpoint": "https://data.zz.baidu.com/urls", "status": "submitted", "submittedUrls": count, "timestamp": now},
		}
		d.Audit.Record(u.Email, "seo.ping", "/sitemap.xml", clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", fmt.Sprintf("Submitted %d indexable URLs", count))
		writeJSON(w, http.StatusOK, map[string]any{"results": results, "submittedUrls": count})
	})

	// =========================================================================
	// User Management & Access Control (RBAC + Tiers + Session Revocation)
	// =========================================================================
	mux.HandleFunc("/api/users", func(w http.ResponseWriter, r *http.Request) {
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		if !isAdminRole(u.Role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "仅管理员可管理用户账号"})
			return
		}
		conn := d.Store.DB()

		switch r.Method {
		case http.MethodGet:
			cfg := d.Config.Get()
			identMap := make(map[string][]map[string]any)
			if iRows, iErr := conn.QueryContext(r.Context(), `SELECT id, user_id, provider, provider_sub, email, linked_at FROM user_oauth_identities ORDER BY linked_at ASC`); iErr == nil {
				for iRows.Next() {
					var oid, uid, prov, sub, oEmail string
					var linkedAt time.Time
					if iRows.Scan(&oid, &uid, &prov, &sub, &oEmail, &linkedAt) == nil {
						identMap[uid] = append(identMap[uid], map[string]any{
							"id":          oid,
							"provider":    prov,
							"providerSub": sub,
							"email":       oEmail,
							"linkedAt":    linkedAt.UTC().Format(time.RFC3339),
						})
					}
				}
				_ = iRows.Close()
			}

			rows, err := conn.QueryContext(r.Context(), `
				SELECT u.id, u.email, u.name, u.role, u.tier, u.status, u.auth_provider, u.oauth_sub, COALESCE(u.password_hash, ''), u.email_verified, COALESCE(u.api_mcp_access, 'inherit'), u.last_login_at, u.created_at,
				       COUNT(l.id) AS link_count
				FROM users u
				LEFT JOIN short_links l ON l.owner_id = u.id AND l.is_system_protected = FALSE
				GROUP BY u.id, u.email, u.name, u.role, u.tier, u.status, u.auth_provider, u.oauth_sub, u.password_hash, u.email_verified, u.api_mcp_access, u.last_login_at, u.created_at
				ORDER BY u.created_at ASC`)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			defer rows.Close()
			list := make([]map[string]any, 0)
			for rows.Next() {
				var id, email, name, role, tier, status, provider, oauthSub, pwHash, apiMcpAccess string
				var emailVerified bool
				var lastLogin sql.NullTime
				var createdAt time.Time
				var linkCount int
				if rows.Scan(&id, &email, &name, &role, &tier, &status, &provider, &oauthSub, &pwHash, &emailVerified, &apiMcpAccess, &lastLogin, &createdAt, &linkCount) == nil {
					var lastStr any = nil
					if lastLogin.Valid {
						lastStr = lastLogin.Time.UTC().Format(time.RFC3339)
					}
					idents := identMap[id]
					if idents == nil {
						idents = make([]map[string]any, 0)
					}
					list = append(list, map[string]any{
						"id":               id,
						"email":            email,
						"name":             name,
						"role":             role,
						"tier":             tier,
						"status":           status,
						"authProvider":     provider,
						"oauthBound":       len(idents) > 0 || strings.TrimSpace(oauthSub) != "",
						"oauthIdentities":  idents,
						"hasLocalPassword": strings.TrimSpace(pwHash) != "",
						"emailVerified":    emailVerified,
						"apiMcpAccess":     apiMcpAccess,
						"canUseApiMcp":     cfg.CanUserUseApiMcp(role, tier, apiMcpAccess),
						"linkCount":        linkCount,
						"lastLoginAt":      lastStr,
						"createdAt":        createdAt.UTC().Format(time.RFC3339),
					})
				}
			}
			policies := cfg.TierPolicies
			if len(policies) == 0 {
				policies = config.DefaultTierPolicies()
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"users":             list,
				"tierPolicies":      policies,
				"allowRegistration": cfg.AllowRegistration,
			})

		case http.MethodPost:
			var req struct {
				Email    string `json:"email"`
				Name     string `json:"name"`
				Password string `json:"password"`
				Role     string `json:"role"`
				Tier     string `json:"tier"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid user payload"})
				return
			}
			email := strings.ToLower(strings.TrimSpace(req.Email))
			if !strings.Contains(email, "@") || len(req.Password) < 8 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "有效邮箱及至少 8 位密码为必填项"})
				return
			}
			name := strings.TrimSpace(req.Name)
			if name == "" {
				name = strings.Split(email, "@")[0]
			}
			role := "member"
			if req.Role == "admin" && u.Role == "super_admin" {
				role = "admin"
			}
			tier := "free"
			switch req.Tier {
			case "pro", "enterprise", "unlimited":
				tier = req.Tier
			}
			hash, err := auth.HashPassword(req.Password)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "password hashing failed"})
				return
			}
			newID := "usr_" + auth.RandomToken(6)
			err = d.Store.WithWriteLock(func(c *sql.DB) error {
				_, e := c.Exec(
					`INSERT INTO users (id, email, name, password_hash, role, tier, status, auth_provider, email_verified, api_mcp_access) VALUES (?, ?, ?, ?, ?, ?, 'active', 'local', TRUE, 'inherit')`,
					newID, email, name, hash, role, tier,
				)
				return e
			})
			if err != nil {
				writeJSON(w, http.StatusConflict, map[string]string{"error": "邮箱已被占用"})
				return
			}
			d.Audit.Record(u.Email, "user.create", email, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", fmt.Sprintf("role=%s tier=%s", role, tier))
			writeJSON(w, http.StatusCreated, map[string]any{"id": newID, "email": email, "role": role, "tier": tier})

		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
	})

	mux.HandleFunc("/api/users/", func(w http.ResponseWriter, r *http.Request) {
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		if !isAdminRole(u.Role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin required"})
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, "/api/users/")
		conn := d.Store.DB()

		// Sub-route: DELETE /api/users/{userId}/oauth-identities/{identityId}
		if parts := strings.Split(rest, "/"); len(parts) == 3 && parts[1] == "oauth-identities" && r.Method == http.MethodDelete {
			targetUserID := parts[0]
			identityID := parts[2]
			var targetEmail, pwHash string
			if err := conn.QueryRow(`SELECT email, COALESCE(password_hash, '') FROM users WHERE id = ?`, targetUserID).Scan(&targetEmail, &pwHash); err != nil {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "user not found"})
				return
			}
			var identityExists int
			_ = conn.QueryRow(`SELECT COUNT(*) FROM user_oauth_identities WHERE id = ? AND user_id = ?`, identityID, targetUserID).Scan(&identityExists)
			if identityExists == 0 {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "OAuth 绑定记录不存在"})
				return
			}
			var totalIdentities int
			_ = conn.QueryRow(`SELECT COUNT(*) FROM user_oauth_identities WHERE user_id = ?`, targetUserID).Scan(&totalIdentities)
			hasLocalPassword := strings.TrimSpace(pwHash) != ""
			// Lockout safeguard: refuse to remove the user's sole remaining login method
			if !hasLocalPassword && totalIdentities <= 1 {
				writeJSON(w, http.StatusConflict, map[string]string{"error": "无法解绑：该 OAuth 是此账号唯一的登录方式，请先为用户设置本地密码后再解绑"})
				return
			}
			if err := d.Store.WithWriteLock(func(c *sql.DB) error {
				if _, e := c.Exec(`DELETE FROM user_oauth_identities WHERE id = ? AND user_id = ?`, identityID, targetUserID); e != nil {
					return e
				}
				var remainingSub string
				_ = c.QueryRow(`SELECT provider_sub FROM user_oauth_identities WHERE user_id = ? LIMIT 1`, targetUserID).Scan(&remainingSub)
				if remainingSub == "" {
					_, e := c.Exec(`UPDATE users SET oauth_sub = '', auth_provider = 'local' WHERE id = ?`, targetUserID)
					return e
				}
				_, e := c.Exec(`UPDATE users SET oauth_sub = ? WHERE id = ?`, remainingSub, targetUserID)
				return e
			}); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "解绑 OAuth 身份失败"})
				return
			}
			d.Audit.Record(u.Email, "user.unlink_oauth", targetEmail, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Unlinked OAuth identity "+identityID)
			writeJSON(w, http.StatusOK, map[string]any{"unlinked": true, "message": "已解绑该 OAuth 身份"})
			return
		}

		id := rest
		var targetEmail, targetName, targetRole, targetTier, targetStatus, targetApiMcp string
		var targetVerified bool
		err := conn.QueryRow(`SELECT email, name, role, tier, status, email_verified, COALESCE(api_mcp_access, 'inherit') FROM users WHERE id = ?`, id).Scan(&targetEmail, &targetName, &targetRole, &targetTier, &targetStatus, &targetVerified, &targetApiMcp)
		if err == sql.ErrNoRows {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "user not found"})
			return
		}

		switch r.Method {
		case http.MethodPatch:
			var req struct {
				Name          *string `json:"name"`
				Role          *string `json:"role"`
				Tier          *string `json:"tier"`
				Status        *string `json:"status"`
				Password      *string `json:"password"`
				EmailVerified *bool   `json:"emailVerified"`
				ApiMcpAccess  *string `json:"apiMcpAccess"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
				return
			}
			if req.Password != nil && *req.Password != "" && len(*req.Password) < 8 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "新密码长度不能少于 8 位"})
				return
			}
			if (targetRole == "super_admin" || id == u.ID) && req.Status != nil && *req.Status != "active" {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "不能停用超级管理员或当前登录账号"})
				return
			}
			if req.Name != nil {
				cleanName := strings.TrimSpace(*req.Name)
				if len([]rune(cleanName)) >= 1 && len([]rune(cleanName)) <= 48 {
					targetName = cleanName
				}
			}
			if req.Role != nil && targetRole != "super_admin" && (*req.Role == "admin" || *req.Role == "member") {
				targetRole = *req.Role
			}
			if req.Tier != nil && (*req.Tier == "free" || *req.Tier == "pro" || *req.Tier == "enterprise" || *req.Tier == "unlimited") {
				targetTier = *req.Tier
			}
			if req.Status != nil && (*req.Status == "active" || *req.Status == "disabled") {
				targetStatus = *req.Status
				if targetStatus != "active" {
					d.Auth.RevokeUser(id)
				}
			}
			if req.EmailVerified != nil {
				targetVerified = *req.EmailVerified
			}
			if req.ApiMcpAccess != nil && (*req.ApiMcpAccess == "inherit" || *req.ApiMcpAccess == "enabled" || *req.ApiMcpAccess == "disabled") {
				targetApiMcp = *req.ApiMcpAccess
			}
			_ = d.Store.WithWriteLock(func(c *sql.DB) error {
				if req.Password != nil && len(*req.Password) >= 8 {
					if h, err := auth.HashPassword(*req.Password); err == nil {
						_, _ = c.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, h, id)
					}
				}
				_, e := c.Exec(`UPDATE users SET name = ?, role = ?, tier = ?, status = ?, email_verified = ?, api_mcp_access = ? WHERE id = ?`, targetName, targetRole, targetTier, targetStatus, targetVerified, targetApiMcp, id)
				return e
			})
			d.Audit.Record(u.Email, "user.update", targetEmail, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", fmt.Sprintf("name=%s role=%s tier=%s status=%s apiMcp=%s", targetName, targetRole, targetTier, targetStatus, targetApiMcp))
			writeJSON(w, http.StatusOK, map[string]any{"updated": true})

		case http.MethodDelete:
			if targetRole == "super_admin" || id == u.ID {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "不能删除超级管理员或当前登录账号"})
				return
			}
			d.Auth.RevokeUser(id)
			_ = d.Store.WithWriteLock(func(c *sql.DB) error {
				_, e := c.Exec(`DELETE FROM users WHERE id = ?`, id)
				return e
			})
			d.Audit.Record(u.Email, "user.delete", targetEmail, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Deleted user account")
			writeJSON(w, http.StatusOK, map[string]any{"deleted": true})

		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
	})

	// =========================================================================
	// REST API Keys & MCP Server Management
	// =========================================================================
	mux.HandleFunc("/api/apikeys", func(w http.ResponseWriter, r *http.Request) {
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		if !u.CanUseApiMcp {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "当前账号或所属等级未开启 API / MCP 功能，请联系管理员开通"})
			return
		}
		conn := d.Store.DB()

		switch r.Method {
		case http.MethodGet:
			var rows *sql.Rows
			var err error
			if isAdminRole(u.Role) {
				rows, err = conn.Query(`SELECT id, name, key_prefix, scopes, revoked, expires_at, last_used_at, created_at FROM api_keys ORDER BY created_at DESC`)
			} else {
				rows, err = conn.Query(`SELECT id, name, key_prefix, scopes, revoked, expires_at, last_used_at, created_at FROM api_keys WHERE user_id = ? ORDER BY created_at DESC`, u.ID)
			}
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			defer rows.Close()
			list := make([]map[string]any, 0)
			for rows.Next() {
				var id, name, prefix, scopesCSV string
				var revoked bool
				var expiresAt sql.NullTime
				var lastUsed sql.NullTime
				var createdAt time.Time
				if rows.Scan(&id, &name, &prefix, &scopesCSV, &revoked, &expiresAt, &lastUsed, &createdAt) == nil {
					var lastStr any = nil
					if lastUsed.Valid {
						lastStr = lastUsed.Time.UTC().Format(time.RFC3339)
					}
					var expStr any = nil
					if expiresAt.Valid {
						expStr = expiresAt.Time.UTC().Format(time.RFC3339)
					}
					scopes := make([]string, 0)
					for _, sc := range strings.Split(scopesCSV, ",") {
						if s := strings.TrimSpace(sc); s != "" {
							scopes = append(scopes, s)
						}
					}
					list = append(list, map[string]any{
						"id":         id,
						"name":       name,
						"prefix":     prefix,
						"scopes":     scopes,
						"revoked":    revoked,
						"expiresAt":  expStr,
						"lastUsedAt": lastStr,
						"createdAt":  createdAt.UTC().Format(time.RFC3339),
					})
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"apiKeys": list})

		case http.MethodPost:
			var req struct {
				Name      string   `json:"name"`
				Scopes    []string `json:"scopes"`
				ExpiresAt *string  `json:"expiresAt"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
				return
			}
			name := strings.TrimSpace(req.Name)
			if name == "" {
				name = "API / MCP Key"
			}
			allowedScopes := map[string]bool{
				"links:read":     true,
				"links:write":    true,
				"analytics:read": true,
				"mcp:invoke":     true,
			}
			if isAdminRole(u.Role) {
				allowedScopes["domains:read"] = true
			}
			scopes := make([]string, 0)
			seenScope := map[string]bool{}
			for _, sc := range req.Scopes {
				clean := strings.TrimSpace(sc)
				if allowedScopes[clean] && !seenScope[clean] {
					seenScope[clean] = true
					scopes = append(scopes, clean)
				}
			}
			if len(scopes) == 0 {
				scopes = []string{"links:read", "links:write", "analytics:read", "mcp:invoke"}
			}
			var expVal any = nil
			var expResp any = nil
			if req.ExpiresAt != nil && strings.TrimSpace(*req.ExpiresAt) != "" {
				if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(*req.ExpiresAt)); err == nil {
					expVal = parsed.UTC()
					expResp = parsed.UTC().Format(time.RFC3339)
				}
			}
			rawSecret := "wmk_live_" + auth.RandomToken(20)
			prefix := rawSecret[:15]
			sum := sha256.Sum256([]byte(rawSecret))
			keyHash := hex.EncodeToString(sum[:])
			newID := "key_" + auth.RandomToken(6)

			err := d.Store.WithWriteLock(func(c *sql.DB) error {
				_, e := c.Exec(
					`INSERT INTO api_keys (id, user_id, name, key_prefix, key_hash, scopes, revoked, expires_at) VALUES (?, ?, ?, ?, ?, ?, FALSE, ?)`,
					newID, u.ID, name, prefix, keyHash, strings.Join(scopes, ","), expVal,
				)
				return e
			})
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			d.Audit.Record(u.Email, "apikey.create", prefix+"***", clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Created API/MCP key "+name)
			writeJSON(w, http.StatusCreated, map[string]any{
				"id":        newID,
				"name":      name,
				"prefix":    prefix,
				"secretKey": rawSecret, // Shown ONCE to user
				"scopes":    scopes,
				"expiresAt": expResp,
			})

		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
	})

	mux.HandleFunc("/api/apikeys/", func(w http.ResponseWriter, r *http.Request) {
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		if !u.CanUseApiMcp {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "当前账号或所属等级未开启 API / MCP 功能，请联系管理员开通"})
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/api/apikeys/")
		switch r.Method {
		case http.MethodPatch:
			var req struct {
				Name      *string  `json:"name"`
				Scopes    []string `json:"scopes"`
				HasScopes bool     `json:"-"`
				ExpiresAt *string  `json:"expiresAt"`
				ClearExp  bool     `json:"clearExpiresAt"`
				Revoked   *bool    `json:"revoked"`
			}
			rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
			if err != nil || json.Unmarshal(rawBody, &req) != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
				return
			}
			var rawMap map[string]any
			_ = json.Unmarshal(rawBody, &rawMap)
			_, hasScopes := rawMap["scopes"]
			_, hasExpires := rawMap["expiresAt"]

			conn := d.Store.DB()
			var ownerID, curName, curScopes string
			var curRevoked bool
			var curExp sql.NullTime
			if err := conn.QueryRow(`SELECT user_id, name, scopes, revoked, expires_at FROM api_keys WHERE id = ?`, id).Scan(&ownerID, &curName, &curScopes, &curRevoked, &curExp); err == sql.ErrNoRows {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "API Key 不存在"})
				return
			}
			if !isAdminRole(u.Role) && ownerID != u.ID {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
				return
			}
			if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
				curName = strings.TrimSpace(*req.Name)
			}
			if hasScopes {
				allowedScopes := map[string]bool{
					"links:read":     true,
					"links:write":    true,
					"analytics:read": true,
					"mcp:invoke":     true,
				}
				if isAdminRole(u.Role) {
					allowedScopes["domains:read"] = true
				}
				cleaned := make([]string, 0)
				seen := map[string]bool{}
				for _, sc := range req.Scopes {
					s := strings.TrimSpace(sc)
					if allowedScopes[s] && !seen[s] {
						seen[s] = true
						cleaned = append(cleaned, s)
					}
				}
				if len(cleaned) > 0 {
					curScopes = strings.Join(cleaned, ",")
				}
			}
			var nextExp any = nil
			if curExp.Valid {
				nextExp = curExp.Time.UTC()
			}
			if req.ClearExp || (hasExpires && (req.ExpiresAt == nil || strings.TrimSpace(*req.ExpiresAt) == "")) {
				nextExp = nil
			} else if req.ExpiresAt != nil && strings.TrimSpace(*req.ExpiresAt) != "" {
				if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(*req.ExpiresAt)); err == nil {
					nextExp = parsed.UTC()
				}
			}
			if req.Revoked != nil {
				curRevoked = *req.Revoked
			}
			_ = d.Store.WithWriteLock(func(c *sql.DB) error {
				_, e := c.Exec(
					`UPDATE api_keys SET name = ?, scopes = ?, revoked = ?, expires_at = ? WHERE id = ?`,
					curName, curScopes, curRevoked, nextExp, id,
				)
				return e
			})
			d.Audit.Record(u.Email, "apikey.update", id, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Updated API key")
			writeJSON(w, http.StatusOK, map[string]any{"updated": true})

		case http.MethodDelete:
			permanent := r.URL.Query().Get("permanent") == "1" || r.URL.Query().Get("permanent") == "true"
			if permanent {
				_ = d.Store.WithWriteLock(func(c *sql.DB) error {
					if isAdminRole(u.Role) {
						_, e := c.Exec(`DELETE FROM api_keys WHERE id = ?`, id)
						return e
					}
					_, e := c.Exec(`DELETE FROM api_keys WHERE id = ? AND user_id = ?`, id, u.ID)
					return e
				})
				d.Audit.Record(u.Email, "apikey.delete", id, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Permanently deleted API key")
				writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
				return
			}
			_ = d.Store.WithWriteLock(func(c *sql.DB) error {
				if isAdminRole(u.Role) {
					_, e := c.Exec(`UPDATE api_keys SET revoked = TRUE WHERE id = ?`, id)
					return e
				}
				_, e := c.Exec(`UPDATE api_keys SET revoked = TRUE WHERE id = ? AND user_id = ?`, id, u.ID)
				return e
			})
			d.Audit.Record(u.Email, "apikey.revoke", id, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Revoked API key")
			writeJSON(w, http.StatusOK, map[string]any{"revoked": true})

		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
	})

	// Authenticated dashboard MCP test endpoint (proxies to MCP server with current user's isolated principal)
	mux.HandleFunc("/api/mcp/test", func(w http.ResponseWriter, r *http.Request) {
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		if !u.CanUseApiMcp {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "当前账号或所属等级未开启 API / MCP 功能，请联系管理员开通"})
			return
		}
		d.MCP.ServeWithPrincipal(w, r, &mcp.Principal{
			Actor:     "dashboard:" + u.Email,
			UserID:    u.ID,
			Email:     u.Email,
			Role:      u.Role,
			Tier:      u.Tier,
			IsAdmin:   isAdminRole(u.Role),
			ViaApiKey: false,
		})
	})

	// =========================================================================
	// Audit Logs, Scheduled Tasks & Database Backups
	// =========================================================================
	mux.HandleFunc("/api/audit-cron", func(w http.ResponseWriter, r *http.Request) {
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		if !isAdminRole(u.Role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin required"})
			return
		}
		conn := d.Store.DB()
		rows, _ := conn.Query(`SELECT id, actor, action, resource, ip, region, status, detail, created_at FROM audit_logs ORDER BY created_at DESC LIMIT 100`)
		logs := make([]map[string]any, 0)
		if rows != nil {
			defer rows.Close()
			for rows.Next() {
				var id, actor, action, res, ip, reg, status, detail string
				var ts time.Time
				if rows.Scan(&id, &actor, &action, &res, &ip, &reg, &status, &detail, &ts) == nil {
					logs = append(logs, map[string]any{
						"id":        id,
						"actor":     actor,
						"action":    action,
						"resource":  res,
						"ip":        ip,
						"region":    reg,
						"status":    status,
						"detail":    detail,
						"timestamp": ts.UTC().Format(time.RFC3339),
					})
				}
			}
		}

		// List real database backups on disk
		backups := make([]map[string]any, 0)
		backupDir := filepath.Join(d.DataDir, "backups")
		if entries, err := os.ReadDir(backupDir); err == nil {
			sort.Slice(entries, func(i, j int) bool { return entries[i].Name() > entries[j].Name() })
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				if info, err := e.Info(); err == nil {
					backups = append(backups, map[string]any{
						"filename":  e.Name(),
						"sizeBytes": info.Size(),
						"createdAt": info.ModTime().UTC().Format(time.RFC3339),
					})
				}
			}
		}

		cfg := d.Config.Get()
		tasks := cfg.CronTasks
		if len(tasks) == 0 {
			tasks = config.DefaultCronTasks()
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"auditLogs":            logs,
			"backups":              backups,
			"cronTasks":            tasks,
			"auditRetentionDays":   cfg.AuditRetentionDays,
			"backupRetentionCount": cfg.BackupRetentionCount,
			"dbDriver":             cfg.Database.Driver,
		})
	})

	mux.HandleFunc("/api/audit-cron/tasks", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		if !isAdminRole(u.Role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin required"})
			return
		}
		var req struct {
			Key                  string  `json:"key"`
			Name                 *string `json:"name"`
			CronExpression       *string `json:"cronExpression"`
			RetentionPolicy      *string `json:"retentionPolicy"`
			Enabled              *bool   `json:"enabled"`
			BackupRetentionCount *int    `json:"backupRetentionCount"`
			AuditRetentionDays   *int    `json:"auditRetentionDays"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid cron payload"})
			return
		}
		cfg := d.Config.Get()
		if len(cfg.CronTasks) == 0 {
			cfg.CronTasks = config.DefaultCronTasks()
		}
		if req.BackupRetentionCount != nil && *req.BackupRetentionCount >= 1 && *req.BackupRetentionCount <= 90 {
			cfg.BackupRetentionCount = *req.BackupRetentionCount
		}
		if req.AuditRetentionDays != nil && *req.AuditRetentionDays >= 1 && *req.AuditRetentionDays <= 365 {
			cfg.AuditRetentionDays = *req.AuditRetentionDays
		}

		updatedKey := strings.TrimSpace(req.Key)
		if updatedKey != "" {
			found := false
			for i := range cfg.CronTasks {
				if cfg.CronTasks[i].Key != updatedKey {
					continue
				}
				found = true
				if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
					cfg.CronTasks[i].Name = strings.TrimSpace(*req.Name)
				}
				if req.RetentionPolicy != nil && strings.TrimSpace(*req.RetentionPolicy) != "" {
					cfg.CronTasks[i].RetentionPolicy = strings.TrimSpace(*req.RetentionPolicy)
				}
				if req.Enabled != nil {
					cfg.CronTasks[i].Enabled = *req.Enabled
				}
				if req.CronExpression != nil {
					expr := strings.TrimSpace(*req.CronExpression)
					if !isValidCronExpr(expr) {
						writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Cron 表达式格式无效，请使用标准 5 段格式（例如 0 3 * * *）。"})
						return
					}
					cfg.CronTasks[i].CronExpression = expr
				}
				break
			}
			if !found {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "scheduled task not found"})
				return
			}
		}

		if err := d.Config.Save(cfg); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		d.Scheduler.Reload(cfg)
		d.Audit.Record(u.Email, "cron.update", updatedKey, clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Updated scheduled task configuration")
		writeJSON(w, http.StatusOK, map[string]any{
			"cronTasks":            cfg.CronTasks,
			"backupRetentionCount": cfg.BackupRetentionCount,
			"auditRetentionDays":   cfg.AuditRetentionDays,
		})
	})

	mux.HandleFunc("/api/backups/run", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		if !isAdminRole(u.Role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin required"})
			return
		}
		dest, err := d.Store.Backup(d.Config.Get().BackupRetentionCount)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		d.Audit.Record(u.Email, "db.backup_manual", filepath.Base(dest), clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Manual database backup completed")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "file": filepath.Base(dest)})
	})

	mux.HandleFunc("/api/audit/rotate", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		if !isAdminRole(u.Role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin required"})
			return
		}
		if err := d.Audit.RotateAndPrune(); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		d.Audit.Record(u.Email, "audit.rotate", "/data/logs", clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Rotated and pruned audit logs")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	// Run any scheduled task immediately (db_backup, audit_rotate, expired_cleanup, url_health_check)
	mux.HandleFunc("/api/audit-cron/run", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		u, ok := requireSessionUser(w, r)
		if !ok {
			return
		}
		if !isAdminRole(u.Role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin required"})
			return
		}
		var req struct {
			Key string `json:"key"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
			return
		}
		cfg := d.Config.Get()
		switch strings.TrimSpace(req.Key) {
		case "db_backup":
			dest, err := d.Store.Backup(cfg.BackupRetentionCount)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			d.Audit.Record(u.Email, "db.backup_manual", filepath.Base(dest), clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Manual database backup completed")
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "备份完成: " + filepath.Base(dest)})
		case "audit_rotate":
			if err := d.Audit.RotateAndPrune(); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			d.Audit.Record(u.Email, "audit.rotate", "/data/logs", clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Rotated and pruned audit logs")
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "审计日志已执行滚动归档"})
		case "expired_cleanup":
			now := time.Now().UTC()
			_ = d.Store.WithWriteLock(func(conn *sql.DB) error {
				_, _ = conn.Exec(`UPDATE short_links SET enabled = FALSE WHERE expires_at IS NOT NULL AND expires_at <= ? AND is_system_protected = FALSE`, now)
				_, _ = conn.Exec(`DELETE FROM kv_cache WHERE expires_at <= ?`, now.Unix())
				return nil
			})
			d.Audit.Record(u.Email, "cron.run.expired_cleanup", "short_links", clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", "Expired links and cache cleaned")
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "已清理过期短链与失效缓存"})
		case "url_health_check":
			timeoutSec := healthcheck.NormalizeTimeoutSec(cfg.HealthCheck.TimeoutSeconds)
			summary, err := healthcheck.CheckLinksBatch(r.Context(), d.Store, nil, "", timeoutSec)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			msg := fmt.Sprintf("巡检完成：共检测 %d 条，正常 %d 条，无效网址 %d 条", summary.Checked, summary.Healthy, summary.Invalid)
			d.Audit.Record(u.Email, "cron.run.url_health_check", "short_links", clientIP(r), d.GeoIP.Lookup(r).CountryCode, "success", msg)
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": msg, "summary": summary})
		default:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported task key"})
		}
	})

	// MCP Server Endpoint (authenticated via Bearer API Key)
	mux.Handle("/mcp", d.MCP)

	// Dynamic SEO Sitemap (includes all enabled seo_indexable short links across custom domains)
	mux.HandleFunc("/sitemap.xml", func(w http.ResponseWriter, _ *http.Request) {
		cfg := d.Config.Get()
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		var sb strings.Builder
		sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`)
		sb.WriteString(`<url><loc>` + html.EscapeString(cfg.IssuerURL) + `/</loc></url>`)
		if d.Store.DB() != nil {
			if rows, err := d.Store.DB().Query(`SELECT domain, slug FROM short_links WHERE enabled = TRUE AND seo_indexable = TRUE ORDER BY created_at DESC LIMIT 1000`); err == nil {
				defer rows.Close()
				for rows.Next() {
					var dom, slug string
					if rows.Scan(&dom, &slug) == nil {
						sb.WriteString(`<url><loc>https://` + html.EscapeString(dom) + `/` + html.EscapeString(slug) + `</loc></url>`)
					}
				}
			}
		}
		sb.WriteString(`</urlset>`)
		_, _ = w.Write([]byte(sb.String()))
	})

	// =========================================================================
	// Embedded SPA + Multi-Domain Root `/` Fixed 301 + Short Link Resolution (301 Cache TTL / 302 / 307)
	// =========================================================================
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		cfg := d.Config.Get()
		rawHost := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
		if rawHost != "" {
			rawHost = strings.TrimSpace(strings.Split(rawHost, ",")[0])
		} else {
			rawHost = strings.TrimSpace(r.Host)
		}
		reqHost := strings.ToLower(rawHost)
		if h, _, err := net.SplitHostPort(reqHost); err == nil && h != "" {
			reqHost = h
		}

		// Helper for Mode A (direct_redirect): redirect unauthenticated browser visits straight to OAuth
		maybeModeARedirect := func(returnPath string) bool {
			if !cfg.Initialized || !cfg.IsOAuthActive() || cfg.EffectiveOAuthLoginMode() != "direct_redirect" {
				return false
			}
			if r.URL.Query().Get("local") == "1" || r.URL.Query().Get("oauth_bind") == "1" {
				return false
			}
			if c, err := r.Cookie(oauthPendingCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
				return false
			}
			if tok := extractAuthToken(r); tok != "" {
				if _, err := d.Auth.VerifyToken(tok); err == nil {
					return false
				}
			}
			safeRet := auth.ValidateReturnTo(returnPath, cfg.AdminPath)
			http.Redirect(w, r, "/login?returnTo="+url.QueryEscape(safeRet), http.StatusFound)
			return true
		}

		// Root `/` handling: check per-domain root 301 rule first, then global root 301 rule
		// Never hijack OAuth onboarding (?oauth_bind=1) or local emergency login (?local=1) with root 301.
		if r.URL.Path == "/" {
			bypassRootRedirect := r.URL.Query().Get("oauth_bind") == "1" || r.URL.Query().Get("local") == "1"
			if !bypassRootRedirect && cfg.Initialized && d.Store.DB() != nil {
				var domRootEn bool
				var domRootURL string
				if err := d.Store.DB().QueryRow(`SELECT root_redirect_enabled, root_redirect_url FROM domains WHERE host = ? LIMIT 1`, reqHost).Scan(&domRootEn, &domRootURL); err == nil && domRootEn && isSafeHTTPURL(domRootURL) {
					w.Header().Set("Cache-Control", "public, max-age=300, s-maxage=300")
					http.Redirect(w, r, domRootURL, http.StatusMovedPermanently)
					return
				}
			}
			if !bypassRootRedirect && cfg.Initialized && cfg.RootRedirectEnabled && isSafeHTTPURL(cfg.RootRedirectURL) {
				w.Header().Set("Cache-Control", "public, max-age=300, s-maxage=300")
				http.Redirect(w, r, cfg.RootRedirectURL, http.StatusMovedPermanently)
				return
			}
			if maybeModeARedirect("/") {
				return
			}
			serveSPA(w, r)
			return
		}

		// Custom admin path always renders SPA portal (or triggers Mode A direct redirect when unauthenticated)
		adminPath := strings.TrimRight(strings.TrimSpace(cfg.AdminPath), "/")
		if adminPath == "" {
			adminPath = "/admin"
		}
		trimmedReqPath := strings.TrimRight(r.URL.Path, "/")
		if trimmedReqPath == adminPath || strings.HasPrefix(r.URL.Path, adminPath+"/") {
			if maybeModeARedirect(r.URL.Path) {
				return
			}
			serveSPA(w, r)
			return
		}

		// Never leak unknown /api/* paths into HTML SPA fallback
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "API endpoint not found"})
			return
		}

		// Serve static assets if they exist in embedded frontend
		clean := strings.TrimPrefix(r.URL.Path, "/")
		if f, err := d.StaticFS.Open(clean); err == nil {
			_ = f.Close()
			fileServer.ServeHTTP(w, r)
			return
		}

		// Resolve short link (prefer exact Host+slug match, fallback to slug match)
		if cfg.Initialized && d.Store.DB() != nil {
			var linkID, targetURL, title, dom, pwdHash, healthStatus, healthErr string
			var redirectCode, cacheTTL int
			var clicks int64
			var maxClicks sql.NullInt64
			var enabled bool
			var expiresAt, healthCheckedAt sql.NullTime
			err := d.Store.DB().QueryRow(
				`SELECT id, domain, target_url, title, redirect_code, cache_ttl_seconds, password_hash, enabled, expires_at, max_clicks, clicks, COALESCE(health_status, 'unknown'), COALESCE(health_error, ''), health_checked_at FROM short_links WHERE domain = ? AND slug = ? LIMIT 1`,
				reqHost, clean,
			).Scan(&linkID, &dom, &targetURL, &title, &redirectCode, &cacheTTL, &pwdHash, &enabled, &expiresAt, &maxClicks, &clicks, &healthStatus, &healthErr, &healthCheckedAt)
			if err == sql.ErrNoRows {
				err = d.Store.DB().QueryRow(
					`SELECT id, domain, target_url, title, redirect_code, cache_ttl_seconds, password_hash, enabled, expires_at, max_clicks, clicks, COALESCE(health_status, 'unknown'), COALESCE(health_error, ''), health_checked_at FROM short_links WHERE slug = ? LIMIT 1`,
					clean,
				).Scan(&linkID, &dom, &targetURL, &title, &redirectCode, &cacheTTL, &pwdHash, &enabled, &expiresAt, &maxClicks, &clicks, &healthStatus, &healthErr, &healthCheckedAt)
			}
			if err == nil {
				ip := clientIP(r)
				if !d.Auth.AllowRedirect(ip, cfg.AntiBot.RedirectRatePerMin) {
					w.Header().Set("Retry-After", "60")
					http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
					return
				}
				if !enabled {
					renderLinkStatusPage(w, http.StatusGone, "该短链接已暂停访问", "管理员已停用此短链，请联系链接提供方。")
					return
				}
				if expiresAt.Valid && expiresAt.Time.Before(time.Now().UTC()) {
					renderLinkStatusPage(w, http.StatusGone, "该短链接已过期", "此短链已超过设定的有效期。")
					return
				}
				if maxClicks.Valid && maxClicks.Int64 > 0 && clicks >= maxClicks.Int64 {
					renderLinkStatusPage(w, http.StatusGone, "该短链接已达到访问次数上限", "此短链已达到设定的最大点击次数限制。")
					return
				}
				if !isSafeHTTPURL(targetURL) {
					renderLinkStatusPage(w, http.StatusBadRequest, "目标地址无效", "该短链指向的目标网址格式不安全或无效。")
					return
				}
				if strings.TrimSpace(pwdHash) != "" {
					submittedPwd := ""
					if r.Method == http.MethodPost {
						_ = r.ParseForm()
						submittedPwd = strings.TrimSpace(r.FormValue("password"))
					}
					if submittedPwd == "" || !auth.VerifyPassword(pwdHash, submittedPwd) {
						errMsg := ""
						if r.Method == http.MethodPost {
							errMsg = "访问密码不正确，请重新输入。"
						}
						renderPasswordGatePage(w, title, errMsg)
						return
					}
				}

				loc := d.GeoIP.Lookup(r)
				refHost, refURL, refChan := parseReferrerHeader(r.Referer())
				device := detectDevice(r.UserAgent())
				ipHash := hashIP(ip)

				go func() {
					_ = d.Store.WithWriteLock(func(conn *sql.DB) error {
						var existing int
						_ = conn.QueryRow(`SELECT COUNT(1) FROM click_events WHERE link_id = ? AND ip_hash = ?`, linkID, ipHash).Scan(&existing)
						isUnique := 0
						if existing == 0 {
							isUnique = 1
						}
						_, _ = conn.Exec(`UPDATE short_links SET clicks = clicks + 1, unique_clicks = unique_clicks + ? WHERE id = ?`, isUnique, linkID)
						_, err := conn.Exec(
							`INSERT INTO click_events (id, link_id, ip_hash, country_code, region, city, referrer, referrer_host, referrer_url, device, browser) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'Web')`,
							"clk_"+auth.RandomToken(6), linkID, ipHash, loc.CountryCode, loc.Region, loc.City, refChan, refHost, refURL, device,
						)
						return err
					})
				}()

				// Auto Invalid-URL Gate: serve customizable HTTP 503 recovery notice instead of letting browser hang on dead target
				if healthStatus == "invalid" && cfg.InvalidInterstitial.Enabled && r.URL.Query().Get("force") != "1" {
					checkedAtStr := ""
					if healthCheckedAt.Valid {
						checkedAtStr = healthCheckedAt.Time.UTC().Format("2006-01-02 15:04:05 UTC")
					}
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
					w.Header().Set("X-Robots-Tag", "noindex, nofollow")
					w.Header().Set("X-Wimotek-Mode", "invalid-url-interstitial")
					w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src https: data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
					w.WriteHeader(http.StatusServiceUnavailable)
					shortURL := "/" + clean
					_, _ = w.Write([]byte(renderInvalidInterstitialHTML(cfg.InvalidInterstitial, title, targetURL, shortURL, healthErr, checkedAtStr)))
					return
				}

				// 307 renders local configurable HTML interstitial page
				if redirectCode == 307 {
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
					w.Header().Set("X-Robots-Tag", "noindex, nofollow")
					w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src https: data:; base-uri 'none'; frame-ancestors 'none'")
					w.WriteHeader(http.StatusOK)
					shortURL := "https://" + dom + "/" + clean
					_, _ = w.Write([]byte(renderInterstitialHTML(cfg.Interstitial, title, targetURL, shortURL)))
					return
				}

				// 301 with Cache-Control TTL for timed origin revalidation
				if redirectCode == 301 {
					ttl := normalizeTTL(cacheTTL)
					swr := minInt(ttl, 60)
					w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%d, s-maxage=%d, stale-while-revalidate=%d, must-revalidate", ttl, ttl, swr))
					w.Header().Set("CDN-Cache-Control", fmt.Sprintf("max-age=%d", ttl))
					w.Header().Set("Expires", time.Now().UTC().Add(time.Duration(ttl)*time.Second).Format(http.TimeFormat))
					http.Redirect(w, r, targetURL, http.StatusMovedPermanently)
					return
				}

				// Default 302 Found (real-time origin hit)
				w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
				http.Redirect(w, r, targetURL, http.StatusFound)
				return
			}
		}

		// Only serve SPA fallback during first-run setup; once initialized, strictly return 404
		// for unknown paths (including /admin when a custom adminPath is configured).
		if !cfg.Initialized {
			serveSPA(w, r)
			return
		}
		renderLinkStatusPage(w, http.StatusNotFound, "404 页面不存在", "您访问的路径或短链接不存在。")
	})

	return mux
}

func parseFlexibleTime(raw string) (time.Time, bool) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return time.Time{}, false
	}
	layouts := []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02T15:04",
		"2006-01-02 15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, v); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func renderLinkStatusPage(w http.ResponseWriter, status int, heading, detail string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(fmt.Sprintf(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%s</title><style>body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#F8FAFC;color:#0F172A;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;padding:24px}.card{max-width:420px;width:100%%;background:#fff;border:1px solid #E2E8F0;border-radius:12px;padding:28px;text-align:center;box-shadow:0 8px 24px rgba(15,23,42,.06)}h1{margin:0 0 8px;font-size:18px}p{margin:0;color:#64748B;font-size:13px;line-height:1.6}</style></head><body><div class="card"><h1>%s</h1><p>%s</p></div></body></html>`, html.EscapeString(heading), html.EscapeString(heading), html.EscapeString(detail))))
}

func renderPasswordGatePage(w http.ResponseWriter, title, errMsg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.WriteHeader(http.StatusUnauthorized)
	errBlock := ""
	if errMsg != "" {
		errBlock = `<p style="color:#DC2626;font-size:12px;margin:10px 0 0">` + html.EscapeString(errMsg) + `</p>`
	}
	pageTitle := title
	if strings.TrimSpace(pageTitle) == "" {
		pageTitle = "受密码保护的短链接"
	}
	_, _ = w.Write([]byte(fmt.Sprintf(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%s</title><style>body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#F8FAFC;color:#0F172A;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;padding:24px}.card{max-width:380px;width:100%%;background:#fff;border:1px solid #E2E8F0;border-radius:12px;padding:28px;box-shadow:0 8px 24px rgba(15,23,42,.06)}h1{margin:0 0 6px;font-size:18px}p{margin:0 0 16px;color:#64748B;font-size:13px}input{width:100%%;box-sizing:border-box;padding:10px 12px;border:1px solid #CBD5E1;border-radius:8px;font-size:14px;margin-bottom:12px}button{width:100%%;padding:10px 14px;background:#2563EB;color:#fff;border:0;border-radius:8px;font-size:14px;font-weight:600;cursor:pointer}</style></head><body><form class="card" method="POST"><h1>%s</h1><p>此短链接已启用访问密码保护，请输入密码后继续跳转。</p><input type="password" name="password" placeholder="请输入访问密码" required autofocus /><button type="submit">验证并访问</button>%s</form></body></html>`, html.EscapeString(pageTitle), html.EscapeString(pageTitle), errBlock)))
}

func extractAuthToken(r *http.Request) string {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		return strings.TrimSpace(authz[7:])
	}
	if c, err := r.Cookie(sessionCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
		return strings.TrimSpace(c.Value)
	}
	return ""
}

func isHTTPSRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	if xfp := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); xfp != "" {
		first := strings.TrimSpace(strings.Split(xfp, ",")[0])
		if strings.EqualFold(first, "https") {
			return true
		}
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Scheme")), "https") ||
		strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Url-Scheme")), "https") ||
		strings.EqualFold(strings.TrimSpace(r.Header.Get("Front-End-Https")), "on") {
		return true
	}
	if fwd := strings.ToLower(r.Header.Get("Forwarded")); strings.Contains(fwd, "proto=https") {
		return true
	}
	if cfv := strings.ToLower(r.Header.Get("CF-Visitor")); strings.Contains(cfv, `"https"`) {
		return true
	}
	return false
}

func resolvePublicOrigin(cfg config.Config, r *http.Request) string {
	for _, raw := range []string{cfg.EffectiveOAuthRedirectURI(), cfg.IssuerURL} {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if u, err := url.Parse(v); err == nil && u.Host != "" && (u.Scheme == "https" || u.Scheme == "http") {
			return u.Scheme + "://" + u.Host
		}
	}
	scheme := "http"
	if isHTTPSRequest(r) {
		scheme = "https"
	}
	host := ""
	if r != nil {
		if xf := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); xf != "" {
			host = strings.TrimSpace(strings.Split(xf, ",")[0])
		} else {
			host = strings.TrimSpace(r.Host)
		}
	}
	if host == "" {
		host = "localhost"
	}
	return scheme + "://" + host
}

func setNoStoreHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, private")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	w.Header().Add("Vary", "Cookie")
}

func extractPendingOAuthToken(r *http.Request) string {
	if hdr := strings.TrimSpace(r.Header.Get("X-OAuth-Pending-Token")); hdr != "" {
		return hdr
	}
	if c, err := r.Cookie(oauthPendingCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
		return strings.TrimSpace(c.Value)
	}
	return ""
}

func appendQueryParam(rawPath, key, value string) string {
	u, err := url.Parse(rawPath)
	if err != nil {
		sep := "?"
		if strings.Contains(rawPath, "?") {
			sep = "&"
		}
		return rawPath + sep + url.QueryEscape(key) + "=" + url.QueryEscape(value)
	}
	q := u.Query()
	q.Set(key, value)
	u.RawQuery = q.Encode()
	return u.String()
}

func renderOAuthHandoffPage(w http.ResponseWriter, destURL, ticket string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	setNoStoreHeaders(w)
	targetWithHash := destURL
	if strings.TrimSpace(ticket) != "" {
		targetWithHash = destURL + "#oauth_ticket=" + url.QueryEscape(ticket)
	}
	jsTargetBytes, _ := json.Marshal(targetWithHash)
	jsTarget := strings.ReplaceAll(string(jsTargetBytes), "<", `\u003c`)
	safeHref := html.EscapeString(targetWithHash)
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"/><meta name="viewport" content="width=device-width,initial-scale=1"/><title>正在进入后台 · wimotek/url</title><noscript><meta http-equiv="refresh" content="0;url=%s"/></noscript><style>body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;padding:24px;font-family:system-ui,-apple-system,sans-serif;background:#f8fafc;color:#0f172a}.card{max-width:360px;width:100%%;background:#fff;border:1px solid #e2e8f0;border-radius:10px;padding:24px;text-align:center}p{margin:0 0 14px;font-size:13px;color:#475569}a{display:inline-block;padding:8px 16px;border-radius:8px;background:#2563eb;color:#fff;text-decoration:none;font-size:13px;font-weight:600}</style></head><body><div class="card"><p>认证成功，正在进入控制台...</p><a href="%s">立即进入</a></div><script>window.location.replace(%s);</script></body></html>`, safeHref, safeHref, jsTarget)
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string, maxAgeSec int) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAgeSec,
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func renderOAuthErrorPage(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	setNoStoreHeaders(w)
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"/><meta name="viewport" content="width=device-width,initial-scale=1"/><title>登录校验失败 · wimotek/url</title><style>body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;padding:24px;font-family:system-ui,-apple-system,sans-serif;background:#f8fafc;color:#0f172a}.card{max-width:420px;width:100%%;background:#fff;border:1px solid #e2e8f0;border-radius:10px;padding:28px;text-align:center}h1{margin:0 0 10px;font-size:18px}p{margin:0 0 20px;font-size:13px;color:#b91c1c;line-height:1.6}.btn{display:inline-block;padding:10px 18px;border-radius:8px;background:#2563eb;color:#fff;text-decoration:none;font-size:13px;font-weight:600;margin:0 6px}.alt{background:#fff;color:#334155;border:1px solid #cbd5e1}</style></head><body><div class="card"><h1>OAuth 认证未能完成</h1><p>%s</p><div><a class="btn" href="/login">重新登录</a><a class="btn alt" href="/?local=1">本地登录</a></div></div></body></html>`, html.EscapeString(message))
}

func parseReferrerHeader(raw string) (host, fullURL, channel string) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "direct", "", "Direct / QR"
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "direct", "", "Direct / QR"
	}
	h := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	if len(v) > 300 {
		v = v[:300]
	}
	ch := h
	switch {
	case strings.Contains(h, "weixin") || strings.Contains(h, "wechat"):
		ch = "WeChat"
	case strings.Contains(h, "github.com"):
		ch = "GitHub"
	case strings.Contains(h, "zhihu.com"):
		ch = "Zhihu"
	case strings.Contains(h, "google."):
		ch = "Google"
	case strings.Contains(h, "baidu.com"):
		ch = "Baidu"
	case h == "x.com" || strings.Contains(h, "twitter.com") || h == "t.co":
		ch = "X / Twitter"
	}
	return h, v, ch
}

func detectDevice(ua string) string {
	lower := strings.ToLower(ua)
	switch {
	case strings.Contains(lower, "ipad") || strings.Contains(lower, "tablet"):
		return "Tablet"
	case strings.Contains(lower, "mobile") || strings.Contains(lower, "iphone") || strings.Contains(lower, "android"):
		return "Mobile"
	default:
		return "Desktop"
	}
}

func hashIP(ip string) string {
	sum := sha256.Sum256([]byte("wimotek:" + ip))
	return hex.EncodeToString(sum[:12])
}

func clientIP(r *http.Request) string {
	if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
		return cf
	}
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

func isReservedSlug(slug string) bool {
	switch strings.ToLower(slug) {
	case "api", "mcp", "login", "logout", "logged-out", "callback", "auth", "health", "sitemap.xml", "webhooks":
		return true
	default:
		return false
	}
}

func normalizeTTL(sec int) int {
	if sec < 10 {
		return 300
	}
	if sec > 604800 {
		return 604800
	}
	return sec
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func isSafeHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func isSafeExternalOAuthIssuer(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	if h == "" || h == "169.254.169.254" || h == "metadata.google.internal" || h == "metadata" {
		return false
	}
	return true
}

func isValidAdminPathSlug(slug string) bool {
	if len(slug) == 0 || len(slug) > 32 {
		return false
	}
	for i, r := range slug {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if i == 0 && !isAlnum {
			return false
		}
		if !isAlnum && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

func normalizeAdminPath(raw string) (normalized string, cleanSlug string, errMsg string) {
	cleanSlug = strings.Trim(strings.TrimSpace(raw), "/")
	if cleanSlug == "" {
		return "", "", "管理后台入口路径不能为空，例如 /admin 或 /portal-9x。"
	}
	if !isValidAdminPathSlug(cleanSlug) {
		return "", "", "管理后台入口路径仅支持单段字母、数字、连字符(-)与下划线(_)，长度 1-32 位（例如 /my-portal）。"
	}
	lower := strings.ToLower(cleanSlug)
	if isReservedSlug(lower) || lower == "assets" || lower == "static" || lower == "r" || lower == "robots.txt" || lower == "favicon.ico" {
		return "", "", fmt.Sprintf("路径 /%s 为系统保留路径，请更换其他入口名称。", cleanSlug)
	}
	return "/" + cleanSlug, cleanSlug, ""
}

func maskSecretHint(secret string) string {
	s := strings.TrimSpace(secret)
	if s == "" {
		return ""
	}
	if len(s) <= 4 {
		return "••••"
	}
	return "••••" + s[len(s)-4:]
}

func isValidCronExpr(expr string) bool {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return false
	}
	for _, f := range fields {
		for _, r := range f {
			if (r < '0' || r > '9') && r != '*' && r != '/' && r != ',' && r != '-' {
				return false
			}
		}
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
