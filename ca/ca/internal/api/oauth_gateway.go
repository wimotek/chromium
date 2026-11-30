package api

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/wimotek/ca/internal/auth"
	"github.com/wimotek/ca/internal/store"
	"github.com/wimotek/ca/internal/wimotekoauth"
)

const (
	oauthGatewaySettingKey = "oauth:wimotek_gateway"
	oauthEncKeySettingKey  = "oauth:wimotek_enc_key"
)

var (
	validTenantRe        = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,128}$`)
	validLocalUsernameRe = regexp.MustCompile(`^[a-zA-Z0-9._-]{2,64}$`)
)

type pendingOAuthOnboarding struct {
	Provider      string `json:"provider"`
	ProviderID    string `json:"provider_id"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	DisplayName   string `json:"display_name"`
	PreferredUser string `json:"preferred_username"`
	ReturnTo      string `json:"return_to"`
	Attempts      int    `json:"attempts"`
	CreatedAt     int64  `json:"created_at"`
}

type storedOAuthGateway struct {
	Issuer                string   `json:"issuer"`
	ClientID              string   `json:"client_id"`
	ClientSecretEnc       string   `json:"client_secret_enc,omitempty"`
	RedirectURI           string   `json:"redirect_uri,omitempty"`
	Scopes                []string `json:"scopes,omitempty"`
	AuthorizationEndpoint string   `json:"authorization_endpoint,omitempty"`
	TokenEndpoint         string   `json:"token_endpoint,omitempty"`
	UserinfoEndpoint      string   `json:"userinfo_endpoint,omitempty"`
	UpdatedAt             int64    `json:"updated_at,omitempty"`
}

type storedDirectOAuth struct {
	ClientID        string `json:"client_id"`
	ClientSecretEnc string `json:"client_secret_enc,omitempty"`
	TenantID        string `json:"tenant_id,omitempty"`
	RedirectURI     string `json:"redirect_uri,omitempty"`
	UpdatedAt       int64  `json:"updated_at,omitempty"`
}

type resolvedDirectOAuth struct {
	Provider           string
	Label              string
	ClientID           string
	ClientSecret       string
	TenantID           string
	CustomRedirect     string
	DefaultCallbackURL string
	CallbackURL        string
	Configured         bool
	Source             string
}

type oauthProviderMeta struct {
	Provider            string `json:"provider"`
	Label               string `json:"label"`
	Configured          bool   `json:"configured"`
	Misconfigured       bool   `json:"misconfigured,omitempty"`
	MisconfiguredReason string `json:"misconfigured_reason,omitempty"`
	CallbackURL         string `json:"callback_url"`
	DefaultCallbackURL  string `json:"default_callback_url,omitempty"`
	Issuer              string `json:"issuer,omitempty"`
}

type oauthIdentity struct {
	Provider      string
	ProviderID    string
	Email         string
	EmailVerified bool
	DisplayName   string
	PreferredUser string
}

func isDirectOAuthProvider(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "microsoft", "github", "google":
		return true
	default:
		return false
	}
}

func isValidOAuthProvider(provider string) bool {
	p := strings.ToLower(strings.TrimSpace(provider))
	return p == "wimotek" || isDirectOAuthProvider(p)
}

func directProviderLabel(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "wimotek":
		return "wimotek/OAuth"
	case "microsoft":
		return "Microsoft Entra ID"
	case "github":
		return "GitHub"
	case "google":
		return "Google"
	default:
		return provider
	}
}

func directProviderSettingKey(provider string) string {
	return "oauth:direct:" + strings.ToLower(strings.TrimSpace(provider))
}

func (s *Server) resolveRequestBaseURL(r *http.Request) string {
	configured := strings.TrimRight(strings.TrimSpace(s.base), "/")
	if configured != "" {
		if u, err := url.Parse(configured); err == nil && u.Host != "" {
			hostLower := strings.ToLower(u.Hostname())
			if hostLower != "localhost" && hostLower != "127.0.0.1" && hostLower != "::1" {
				return configured
			}
		}
	}
	if r != nil {
		host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
		if idx := strings.Index(host, ","); idx > 0 {
			host = strings.TrimSpace(host[:idx])
		}
		if host == "" {
			host = strings.TrimSpace(r.Host)
		}
		if host != "" {
			scheme := "http"
			if isRequestHTTPS(r) {
				scheme = "https"
			}
			return scheme + "://" + host
		}
	}
	if configured != "" {
		return configured
	}
	return "https://localhost:8443"
}

func (s *Server) oauthEncKey(ctx context.Context) []byte {
	if raw, err := s.store.GetSetting(ctx, oauthEncKeySettingKey); err == nil && strings.TrimSpace(raw) != "" {
		sum := sha256.Sum256([]byte(raw))
		return sum[:]
	}
	generated := store.GenerateRandomID(32)
	_ = s.store.SetSetting(ctx, oauthEncKeySettingKey, generated)
	sum := sha256.Sum256([]byte(generated))
	return sum[:]
}

func (s *Server) encryptOAuthSecret(ctx context.Context, plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	block, err := aes.NewCipher(s.oauthEncKey(ctx))
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return base64.StdEncoding.EncodeToString(ct), nil
}

func (s *Server) decryptOAuthSecret(ctx context.Context, enc string) string {
	if strings.TrimSpace(enc) == "" {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return ""
	}
	block, err := aes.NewCipher(s.oauthEncKey(ctx))
	if err != nil {
		return ""
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(raw) < gcm.NonceSize() {
		return ""
	}
	nonce, ciphertext := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	pt, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return ""
	}
	return string(pt)
}

func maskOAuthSecret(secret string) string {
	s := strings.TrimSpace(secret)
	if s == "" {
		return ""
	}
	if len(s) <= 4 {
		return "****"
	}
	return "****" + s[len(s)-4:]
}

func validateOptionalHTTPURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", fmt.Errorf("invalid http(s) URL: %s", trimmed)
	}
	return trimmed, nil
}

func (s *Server) loadStoredOAuthGateway(ctx context.Context) (*storedOAuthGateway, bool) {
	raw, err := s.store.GetSetting(ctx, oauthGatewaySettingKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil, false
	}
	var rec storedOAuthGateway
	if json.Unmarshal([]byte(raw), &rec) != nil {
		return nil, false
	}
	return &rec, true
}

func (s *Server) loadStoredDirectOAuth(ctx context.Context, provider string) (*storedDirectOAuth, bool) {
	raw, err := s.store.GetSetting(ctx, directProviderSettingKey(provider))
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil, false
	}
	var rec storedDirectOAuth
	if json.Unmarshal([]byte(raw), &rec) != nil {
		return nil, false
	}
	return &rec, true
}

func envFirstNonEmpty(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func (s *Server) wimotekOAuthClient(ctx context.Context, r *http.Request, callbackPath string) (*wimotekoauth.Client, bool, string, string, string) {
	var (
		issuer         string
		clientID       string
		clientSecret   string
		customRedirect string
		scopes         []string
		authURL        string
		tokenURL       string
		userinfoURL    string
		source         = "unconfigured"
	)

	if saved, ok := s.loadStoredOAuthGateway(ctx); ok && (saved.Issuer != "" || saved.ClientID != "" || saved.ClientSecretEnc != "" || saved.RedirectURI != "" || saved.AuthorizationEndpoint != "" || saved.TokenEndpoint != "" || saved.UserinfoEndpoint != "") {
		issuer = strings.TrimSpace(saved.Issuer)
		clientID = strings.TrimSpace(saved.ClientID)
		clientSecret = s.decryptOAuthSecret(ctx, saved.ClientSecretEnc)
		customRedirect = strings.TrimSpace(saved.RedirectURI)
		scopes = saved.Scopes
		authURL = strings.TrimSpace(saved.AuthorizationEndpoint)
		tokenURL = strings.TrimSpace(saved.TokenEndpoint)
		userinfoURL = strings.TrimSpace(saved.UserinfoEndpoint)
		source = "database"
	} else {
		issuer = envFirstNonEmpty("OAUTH_ISSUER", "WIMOTEK_OAUTH_ISSUER")
		clientID = envFirstNonEmpty("OAUTH_CLIENT_ID", "WIMOTEK_OAUTH_CLIENT_ID")
		clientSecret = envFirstNonEmpty("OAUTH_SECRET", "WIMOTEK_OAUTH_CLIENT_SECRET")
		customRedirect = envFirstNonEmpty("OAUTH_REDIRECT_URI", "WIMOTEK_OAUTH_REDIRECT_URI")
		rawScopes := envFirstNonEmpty("WIMOTEK_OAUTH_SCOPES", "OAUTH_SCOPES")
		if rawScopes != "" {
			scopes = strings.Fields(strings.ReplaceAll(rawScopes, ",", " "))
		}
		authURL = envFirstNonEmpty("WIMOTEK_OAUTH_AUTH_URL", "OAUTH_AUTHORIZATION_ENDPOINT")
		tokenURL = envFirstNonEmpty("WIMOTEK_OAUTH_TOKEN_URL", "OAUTH_TOKEN_ENDPOINT")
		userinfoURL = envFirstNonEmpty("WIMOTEK_OAUTH_USERINFO_URL", "OAUTH_USERINFO_ENDPOINT")
		if issuer != "" || clientID != "" || clientSecret != "" || customRedirect != "" {
			source = "env"
		}
	}

	if issuer != "" {
		if norm, err := wimotekoauth.NormalizeIssuer(issuer); err == nil {
			issuer = norm
		}
	}
	if len(scopes) == 0 {
		scopes = []string{"openid", "profile", "email"}
	}

	base := s.resolveRequestBaseURL(r)
	defaultCallback := base + "/auth/callback"
	redirectURI := ""
	if callbackPath == "" {
		if customRedirect != "" {
			redirectURI = customRedirect
		} else {
			redirectURI = defaultCallback
		}
	} else {
		redirectURI = base + callbackPath
	}
	c := &wimotekoauth.Client{
		Issuer:                issuer,
		ClientID:              clientID,
		ClientSecret:          clientSecret,
		RedirectURI:           redirectURI,
		Scopes:                scopes,
		AuthorizationEndpoint: authURL,
		TokenEndpoint:         tokenURL,
		UserinfoEndpoint:      userinfoURL,
	}
	configured := issuer != "" && clientID != "" && clientSecret != ""
	return c, configured, source, customRedirect, defaultCallback
}

func (s *Server) wimotekGatewayMisconfiguration(c *wimotekoauth.Client, r *http.Request) string {
	base := s.resolveRequestBaseURL(r)
	if c.Issuer != "" && wimotekoauth.IsSameHostURL(c.Issuer, base) {
		return "Issuer URL points to this CA server itself (causes redirect loop). Set Issuer to your wimotek/OAuth host, e.g. https://auth.wimotek.com."
	}
	if c.AuthorizationEndpoint != "" && wimotekoauth.IsSameHostURL(c.AuthorizationEndpoint, base) {
		return "Authorization Endpoint points to this CA server itself (causes redirect loop)."
	}
	return ""
}

func (s *Server) resolveDirectOAuthConfig(ctx context.Context, r *http.Request, provider string) resolvedDirectOAuth {
	p := strings.ToLower(strings.TrimSpace(provider))
	base := s.resolveRequestBaseURL(r)
	defaultCallback := fmt.Sprintf("%s/api/auth/oauth/%s/callback", base, p)
	out := resolvedDirectOAuth{
		Provider:           p,
		Label:              directProviderLabel(p),
		DefaultCallbackURL: defaultCallback,
		CallbackURL:        defaultCallback,
		Source:             "unconfigured",
	}
	if p == "microsoft" {
		out.TenantID = "common"
	}

	if saved, ok := s.loadStoredDirectOAuth(ctx, p); ok && (saved.ClientID != "" || saved.ClientSecretEnc != "" || saved.RedirectURI != "" || (p == "microsoft" && saved.TenantID != "")) {
		out.ClientID = strings.TrimSpace(saved.ClientID)
		out.ClientSecret = s.decryptOAuthSecret(ctx, saved.ClientSecretEnc)
		out.CustomRedirect = strings.TrimSpace(saved.RedirectURI)
		if p == "microsoft" {
			if t := strings.TrimSpace(saved.TenantID); t != "" {
				out.TenantID = t
			}
		}
		out.Source = "database"
	} else {
		prefix := "OAUTH_" + strings.ToUpper(p) + "_"
		out.ClientID = strings.TrimSpace(os.Getenv(prefix + "CLIENT_ID"))
		out.ClientSecret = strings.TrimSpace(os.Getenv(prefix + "CLIENT_SECRET"))
		out.CustomRedirect = strings.TrimSpace(os.Getenv(prefix + "REDIRECT_URI"))
		if p == "microsoft" {
			if t := strings.TrimSpace(os.Getenv("OAUTH_MICROSOFT_TENANT_ID")); t != "" {
				out.TenantID = t
			}
		}
		if out.ClientID != "" || out.ClientSecret != "" || out.CustomRedirect != "" {
			out.Source = "env"
		}
	}

	if out.CustomRedirect != "" {
		out.CallbackURL = out.CustomRedirect
	}
	out.Configured = out.ClientID != "" && out.ClientSecret != ""
	return out
}

func (s *Server) directProvidersPayload(ctx context.Context, r *http.Request) []map[string]any {
	order := []string{"microsoft", "github", "google"}
	res := make([]map[string]any, 0, len(order))
	for _, p := range order {
		cfg := s.resolveDirectOAuthConfig(ctx, r, p)
		item := map[string]any{
			"provider":             cfg.Provider,
			"label":                cfg.Label,
			"client_id":            cfg.ClientID,
			"has_client_secret":    cfg.ClientSecret != "",
			"client_secret_masked": maskOAuthSecret(cfg.ClientSecret),
			"redirect_uri":         cfg.CustomRedirect,
			"callback_url":         cfg.CallbackURL,
			"default_callback_url": cfg.DefaultCallbackURL,
			"configured":           cfg.Configured,
			"source":               cfg.Source,
		}
		if cfg.Provider == "microsoft" {
			item["tenant_id"] = cfg.TenantID
		}
		res = append(res, item)
	}
	return res
}

func (s *Server) oauthProvidersMeta(r *http.Request) []oauthProviderMeta {
	ctx := context.Background()
	if r != nil {
		ctx = r.Context()
	}
	c, configured, _, _, defaultCallback := s.wimotekOAuthClient(ctx, r, "")
	misReason := s.wimotekGatewayMisconfiguration(c, r)
	effectiveConfigured := configured && misReason == ""
	out := []oauthProviderMeta{
		{
			Provider:            "wimotek",
			Label:               "wimotek/OAuth (Unified IdP)",
			Configured:          effectiveConfigured,
			Misconfigured:       misReason != "",
			MisconfiguredReason: misReason,
			CallbackURL:         c.RedirectURI,
			DefaultCallbackURL:  defaultCallback,
			Issuer:              c.Issuer,
		},
	}
	for _, p := range []string{"microsoft", "github", "google"} {
		cfg := s.resolveDirectOAuthConfig(ctx, r, p)
		out = append(out, oauthProviderMeta{
			Provider:           cfg.Provider,
			Label:              cfg.Label,
			Configured:         cfg.Configured,
			CallbackURL:        cfg.CallbackURL,
			DefaultCallbackURL: cfg.DefaultCallbackURL,
		})
	}
	return out
}

func (s *Server) registerOAuthGatewayRoutes() {
	s.mux.HandleFunc("GET /api/auth/oauth/providers", s.handleOAuthProviders)
	s.mux.HandleFunc("GET /api/auth/oauth/pending", s.handleGetOAuthPending)
	s.mux.HandleFunc("POST /api/auth/oauth/onboarding/bind", s.handleOAuthOnboardingBind)
	s.mux.HandleFunc("POST /api/auth/oauth/onboarding/create", s.handleOAuthOnboardingCreate)
	s.mux.HandleFunc("GET /api/auth/oauth/{provider}/url", s.handleOAuthURL)
	s.mux.HandleFunc("GET /api/auth/oauth/{provider}/callback", s.handleOAuthCallbackByProvider)
	s.mux.HandleFunc("GET /auth/callback", s.handleWimotekOAuthCallback)
	s.mux.HandleFunc("GET /auth/callback/", s.handleWimotekOAuthCallback)
	s.mux.HandleFunc("GET /callback", s.handleWimotekOAuthCallback)
	s.mux.HandleFunc("GET /callback/", s.handleWimotekOAuthCallback)
	s.mux.HandleFunc("GET /login", s.handleWimotekOAuthDirectLogin)
	s.mux.HandleFunc("GET /logout", s.handleWimotekOAuthLogout)
	s.mux.HandleFunc("GET /logged-out", s.handleLoggedOutPage)
	s.mux.HandleFunc("POST /webhooks/oauth-events", s.handleOAuthWebhookEvents)

	// Guard against misconfigured same-origin Issuer hitting /oauth/* on the CA host itself
	s.mux.HandleFunc("GET /oauth/{rest...}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/?auth=local&oauth_error=misconfigured_same_origin_issuer", http.StatusFound)
	})

	// Linked social account management for signed-in user
	s.mux.HandleFunc("DELETE /api/profile/social/{provider}", s.requireSession(s.handleUnlinkSocialAccount))

	// Admin-editable OAuth Gateway & Direct IdP configuration
	s.mux.HandleFunc("GET /api/admin/oauth/gateway", s.requireAdmin(s.handleGetOAuthGatewayConfig))
	s.mux.HandleFunc("PUT /api/admin/oauth/gateway", s.requireAdmin(s.handleSaveOAuthGatewayConfig))
	s.mux.HandleFunc("PUT /api/admin/oauth/providers/{provider}", s.requireAdmin(s.handleSaveDirectOAuthConfig))
}

func (s *Server) handleGetOAuthGatewayConfig(w http.ResponseWriter, r *http.Request, _ *auth.SessionInfo) {
	c, configured, source, customRedirect, defaultCallback := s.wimotekOAuthClient(r.Context(), r, "")
	misReason := s.wimotekGatewayMisconfiguration(c, r)
	issuerBase := strings.TrimRight(c.Issuer, "/")
	defaultAuthEP := ""
	defaultTokenEP := ""
	defaultUserinfoEP := ""
	defaultJWKS := ""
	defaultLogoutEP := ""
	if issuerBase != "" {
		defaultAuthEP = issuerBase + "/oauth/authorize"
		defaultTokenEP = issuerBase + "/oauth/token"
		defaultUserinfoEP = issuerBase + "/oauth/userinfo"
		defaultJWKS = issuerBase + "/.well-known/jwks.json"
		defaultLogoutEP = issuerBase + "/oauth/logout"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"gateway": map[string]any{
			"issuer":                         c.Issuer,
			"client_id":                      c.ClientID,
			"has_client_secret":              c.ClientSecret != "",
			"client_secret_masked":           maskOAuthSecret(c.ClientSecret),
			"redirect_uri":                   customRedirect,
			"scopes":                         strings.Join(c.Scopes, " "),
			"authorization_endpoint":         c.AuthorizationEndpoint,
			"token_endpoint":                 c.TokenEndpoint,
			"userinfo_endpoint":              c.UserinfoEndpoint,
			"default_authorization_endpoint": defaultAuthEP,
			"default_token_endpoint":         defaultTokenEP,
			"default_userinfo_endpoint":      defaultUserinfoEP,
			"jwks_uri":                       defaultJWKS,
			"end_session_endpoint":           defaultLogoutEP,
			"callback_url":                   c.RedirectURI,
			"default_callback_url":           defaultCallback,
			"configured":                     configured && misReason == "",
			"misconfigured":                  misReason != "",
			"misconfigured_reason":           misReason,
			"source":                         source,
		},
		"direct_providers": s.directProvidersPayload(r.Context(), r),
		"providers":        s.oauthProvidersMeta(r),
	})
}

func (s *Server) handleSaveOAuthGatewayConfig(w http.ResponseWriter, r *http.Request, sess *auth.SessionInfo) {
	var body struct {
		Issuer                string `json:"issuer"`
		ClientID              string `json:"client_id"`
		ClientSecret          string `json:"client_secret"`
		ClearSecret           bool   `json:"clear_secret"`
		RedirectURI           string `json:"redirect_uri"`
		Scopes                string `json:"scopes"`
		AuthorizationEndpoint string `json:"authorization_endpoint"`
		TokenEndpoint         string `json:"token_endpoint"`
		UserinfoEndpoint      string `json:"userinfo_endpoint"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json payload")
		return
	}

	baseOrigin := s.resolveRequestBaseURL(r)
	issuer := strings.TrimSpace(body.Issuer)
	if issuer != "" {
		norm, err := wimotekoauth.NormalizeIssuer(issuer)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if wimotekoauth.IsSameHostURL(norm, baseOrigin) {
			writeErr(w, http.StatusBadRequest, "Issuer URL cannot point to this CA server itself (causes an infinite redirect loop). Enter your wimotek/OAuth server URL, e.g. https://auth.wimotek.com.")
			return
		}
		issuer = norm
	}

	redirectURI, err := validateOptionalHTTPURL(body.RedirectURI)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "redirect_uri: "+err.Error())
		return
	}
	authURL, err := validateOptionalHTTPURL(body.AuthorizationEndpoint)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "authorization_endpoint: "+err.Error())
		return
	}
	if authURL != "" && wimotekoauth.IsSameHostURL(authURL, baseOrigin) {
		writeErr(w, http.StatusBadRequest, "Authorization Endpoint cannot point to this CA server itself (causes a redirect loop).")
		return
	}
	tokenURL, err := validateOptionalHTTPURL(body.TokenEndpoint)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "token_endpoint: "+err.Error())
		return
	}
	userinfoURL, err := validateOptionalHTTPURL(body.UserinfoEndpoint)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "userinfo_endpoint: "+err.Error())
		return
	}

	existing, _ := s.loadStoredOAuthGateway(r.Context())
	secretEnc := ""
	if body.ClearSecret {
		secretEnc = ""
	} else if trimmedSec := strings.TrimSpace(body.ClientSecret); trimmedSec != "" {
		enc, encErr := s.encryptOAuthSecret(r.Context(), trimmedSec)
		if encErr != nil {
			writeErr(w, http.StatusInternalServerError, "failed to encrypt client secret")
			return
		}
		secretEnc = enc
	} else if existing != nil {
		secretEnc = existing.ClientSecretEnc
	}

	scopes := strings.Fields(strings.ReplaceAll(strings.TrimSpace(body.Scopes), ",", " "))
	if len(scopes) == 0 {
		scopes = []string{"openid", "profile", "email"}
	}

	rec := storedOAuthGateway{
		Issuer:                issuer,
		ClientID:              strings.TrimSpace(body.ClientID),
		ClientSecretEnc:       secretEnc,
		RedirectURI:           redirectURI,
		Scopes:                scopes,
		AuthorizationEndpoint: authURL,
		TokenEndpoint:         tokenURL,
		UserinfoEndpoint:      userinfoURL,
		UpdatedAt:             time.Now().Unix(),
	}
	raw, _ := json.Marshal(rec)
	if err := s.store.SetSetting(r.Context(), oauthGatewaySettingKey, string(raw)); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	_ = s.store.AppendAudit(r.Context(), store.AuditRecord{
		ID:         store.GenerateRandomID(8),
		Actor:      sess.Username,
		Action:     "oauth.gateway_update",
		ClientIP:   clientIP(r),
		DetailJSON: fmt.Sprintf(`{"issuer":%q,"client_id":%q,"redirect_uri":%q}`, rec.Issuer, rec.ClientID, rec.RedirectURI),
		CreatedAt:  time.Now().Unix(),
	})

	s.handleGetOAuthGatewayConfig(w, r, sess)
}

func (s *Server) handleSaveDirectOAuthConfig(w http.ResponseWriter, r *http.Request, sess *auth.SessionInfo) {
	provider := strings.ToLower(strings.TrimSpace(r.PathValue("provider")))
	if !isDirectOAuthProvider(provider) {
		writeErr(w, http.StatusBadRequest, "unsupported direct OAuth provider")
		return
	}

	var body struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		ClearSecret  bool   `json:"clear_secret"`
		TenantID     string `json:"tenant_id"`
		RedirectURI  string `json:"redirect_uri"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json payload")
		return
	}

	redirectURI, err := validateOptionalHTTPURL(body.RedirectURI)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "redirect_uri: "+err.Error())
		return
	}

	tenantID := ""
	if provider == "microsoft" {
		tenantID = strings.TrimSpace(body.TenantID)
		if tenantID == "" {
			tenantID = "common"
		}
		if !validTenantRe.MatchString(tenantID) {
			writeErr(w, http.StatusBadRequest, "invalid tenant_id format")
			return
		}
	}

	existing, _ := s.loadStoredDirectOAuth(r.Context(), provider)
	secretEnc := ""
	if body.ClearSecret {
		secretEnc = ""
	} else if trimmedSec := strings.TrimSpace(body.ClientSecret); trimmedSec != "" {
		enc, encErr := s.encryptOAuthSecret(r.Context(), trimmedSec)
		if encErr != nil {
			writeErr(w, http.StatusInternalServerError, "failed to encrypt client secret")
			return
		}
		secretEnc = enc
	} else if existing != nil {
		secretEnc = existing.ClientSecretEnc
	}

	clientID := strings.TrimSpace(body.ClientID)
	// If cleared completely, reset stored entry so env fallback or clean unconfigured state applies
	rec := storedDirectOAuth{
		ClientID:        clientID,
		ClientSecretEnc: secretEnc,
		TenantID:        tenantID,
		RedirectURI:     redirectURI,
		UpdatedAt:       time.Now().Unix(),
	}
	if clientID == "" && secretEnc == "" && redirectURI == "" {
		rec.TenantID = ""
	}
	raw, _ := json.Marshal(rec)
	if err := s.store.SetSetting(r.Context(), directProviderSettingKey(provider), string(raw)); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	_ = s.store.AppendAudit(r.Context(), store.AuditRecord{
		ID:         store.GenerateRandomID(8),
		Actor:      sess.Username,
		Action:     "oauth.provider_update",
		ClientIP:   clientIP(r),
		DetailJSON: fmt.Sprintf(`{"provider":%q,"client_id":%q,"redirect_uri":%q}`, provider, rec.ClientID, rec.RedirectURI),
		CreatedAt:  time.Now().Unix(),
	})

	s.handleGetOAuthGatewayConfig(w, r, sess)
}

func (s *Server) handleOAuthProviders(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"providers": s.oauthProvidersMeta(r),
	})
}

func (s *Server) handleUnlinkSocialAccount(w http.ResponseWriter, r *http.Request, sess *auth.SessionInfo) {
	provider := strings.ToLower(strings.TrimSpace(r.PathValue("provider")))
	if !isValidOAuthProvider(provider) {
		writeErr(w, http.StatusBadRequest, "unsupported OAuth provider")
		return
	}
	if err := s.store.DeleteUserSocialAccount(r.Context(), sess.Username, provider); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.store.AppendAudit(r.Context(), store.AuditRecord{
		ID:         store.GenerateRandomID(8),
		Actor:      sess.Username,
		Action:     "profile.social_unbind",
		ClientIP:   clientIP(r),
		DetailJSON: fmt.Sprintf(`{"provider":%q}`, provider),
		CreatedAt:  time.Now().Unix(),
	})
	userRec, err := s.store.GetUser(r.Context(), sess.Username)
	if err != nil || userRec == nil {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"unlinked": true,
		"user":     userRec,
	})
}

func (s *Server) resolveBindActor(r *http.Request) (string, string, int, error) {
	if r.URL.Query().Get("mode") != "bind" {
		return "login", "", 0, nil
	}
	tok, _ := extractSessionToken(r)
	if tok == "" {
		return "bind", "", http.StatusUnauthorized, errors.New("sign in required to bind SSO account")
	}
	sess, err := s.auth.VerifySession(tok)
	if err != nil {
		return "bind", "", http.StatusUnauthorized, errors.New("invalid session")
	}
	return "bind", sess.Username, 0, nil
}

func (s *Server) handleOAuthURL(w http.ResponseWriter, r *http.Request) {
	provider := strings.ToLower(strings.TrimSpace(r.PathValue("provider")))
	if !isValidOAuthProvider(provider) {
		writeErr(w, http.StatusBadRequest, "unsupported OAuth provider")
		return
	}

	if provider == "wimotek" {
		s.handleWimotekOAuthURL(w, r)
		return
	}

	cfg := s.resolveDirectOAuthConfig(r.Context(), r, provider)
	if !cfg.Configured {
		writeJSON(w, http.StatusOK, map[string]any{
			"configured":   false,
			"callback_url": cfg.CallbackURL,
		})
		return
	}

	mode, actor, status, err := s.resolveBindActor(r)
	if err != nil {
		writeErr(w, status, err.Error())
		return
	}

	state := store.GenerateRandomID(24)
	payload, _ := json.Marshal(map[string]string{
		"state":        state,
		"provider":     provider,
		"mode":         mode,
		"actor":        actor,
		"redirect_uri": cfg.CallbackURL,
	})
	_ = s.cache.Set(r.Context(), "oauth:state:"+provider+":"+state, payload, 10*time.Minute)

	var authURL string
	switch provider {
	case "microsoft":
		q := url.Values{}
		q.Set("client_id", cfg.ClientID)
		q.Set("response_type", "code")
		q.Set("redirect_uri", cfg.CallbackURL)
		q.Set("response_mode", "query")
		q.Set("scope", "openid profile email User.Read")
		q.Set("prompt", "select_account")
		q.Set("state", state)
		authURL = fmt.Sprintf("https://login.microsoftonline.com/%s/oauth2/v2.0/authorize?%s", url.PathEscape(cfg.TenantID), q.Encode())
	case "github":
		q := url.Values{}
		q.Set("client_id", cfg.ClientID)
		q.Set("redirect_uri", cfg.CallbackURL)
		q.Set("scope", "read:user user:email")
		q.Set("state", state)
		authURL = "https://github.com/login/oauth/authorize?" + q.Encode()
	case "google":
		q := url.Values{}
		q.Set("client_id", cfg.ClientID)
		q.Set("redirect_uri", cfg.CallbackURL)
		q.Set("response_type", "code")
		q.Set("scope", "openid email profile")
		q.Set("access_type", "online")
		q.Set("prompt", "select_account")
		q.Set("state", state)
		authURL = "https://accounts.google.com/o/oauth2/v2/auth?" + q.Encode()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"configured":   true,
		"url":          authURL,
		"callback_url": cfg.CallbackURL,
	})
}

func (s *Server) handleWimotekOAuthURL(w http.ResponseWriter, r *http.Request) {
	client, configured, _, _, _ := s.wimotekOAuthClient(r.Context(), r, "")
	if misReason := s.wimotekGatewayMisconfiguration(client, r); misReason != "" {
		writeErr(w, http.StatusBadRequest, misReason)
		return
	}
	if !configured {
		writeJSON(w, http.StatusOK, map[string]any{
			"configured":   false,
			"callback_url": client.RedirectURI,
			"issuer":       client.Issuer,
		})
		return
	}
	mode, actor, status, err := s.resolveBindActor(r)
	if err != nil {
		writeErr(w, status, err.Error())
		return
	}
	returnTo := wimotekoauth.SanitizeReturnTo(r.URL.Query().Get("returnTo"))
	loginURL, state, verifier := client.BuildLoginURLWithParams(r.Context(), "", "")
	if wimotekoauth.IsSameHostURL(loginURL, s.resolveRequestBaseURL(r)) {
		writeErr(w, http.StatusBadRequest, "OAuth authorization endpoint resolves to this CA host (redirect loop prevented)")
		return
	}
	payload, _ := json.Marshal(map[string]string{
		"state":        state,
		"verifier":     verifier,
		"mode":         mode,
		"actor":        actor,
		"redirect_uri": client.RedirectURI,
		"return_to":    returnTo,
	})
	_ = s.cache.Set(r.Context(), "oauth:pkce:"+state, payload, 5*time.Minute)

	writeJSON(w, http.StatusOK, map[string]any{
		"configured":   true,
		"url":          loginURL,
		"callback_url": client.RedirectURI,
		"issuer":       client.Issuer,
		"pkce":         "S256",
	})
}

// handleWimotekOAuthDirectLogin implements Method A standard OIDC /login redirect (supports ?mode=local fallback and safe returnTo).
func (s *Server) handleWimotekOAuthDirectLogin(w http.ResponseWriter, r *http.Request) {
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("mode")), "local") {
		http.Redirect(w, r, "/?auth=local", http.StatusFound)
		return
	}
	client, configured, _, _, _ := s.wimotekOAuthClient(r.Context(), r, "")
	if misReason := s.wimotekGatewayMisconfiguration(client, r); misReason != "" {
		http.Redirect(w, r, "/?auth=local&oauth_error="+url.QueryEscape(misReason), http.StatusFound)
		return
	}
	if !configured {
		http.Redirect(w, r, "/?auth=local", http.StatusFound)
		return
	}
	returnTo := wimotekoauth.SanitizeReturnTo(r.URL.Query().Get("returnTo"))
	loginURL, state, verifier := client.BuildLoginURLWithParams(r.Context(), "", "")
	if wimotekoauth.IsSameHostURL(loginURL, s.resolveRequestBaseURL(r)) {
		http.Redirect(w, r, "/?auth=local&oauth_error="+url.QueryEscape("OAuth authorization endpoint points to this CA host (redirect loop prevented)."), http.StatusFound)
		return
	}
	payload, _ := json.Marshal(map[string]string{
		"state":        state,
		"verifier":     verifier,
		"mode":         "login",
		"redirect_uri": client.RedirectURI,
		"return_to":    returnTo,
	})
	_ = s.cache.Set(r.Context(), "oauth:pkce:"+state, payload, 5*time.Minute)
	secure := isRequestHTTPS(r)
	sameSite := http.SameSiteLaxMode
	if secure {
		sameSite = http.SameSiteNoneMode
	}
	http.SetCookie(w, &http.Cookie{Name: "oauth_state", Value: state, Path: "/", HttpOnly: true, Secure: secure, SameSite: sameSite, MaxAge: 300})
	http.SetCookie(w, &http.Cookie{Name: "oauth_verifier", Value: verifier, Path: "/", HttpOnly: true, Secure: secure, SameSite: sameSite, MaxAge: 300})
	http.SetCookie(w, &http.Cookie{Name: "oauth_return_to", Value: returnTo, Path: "/", HttpOnly: true, Secure: secure, SameSite: sameSite, MaxAge: 300})
	http.Redirect(w, r, loginURL, http.StatusFound)
}

func (s *Server) handleWimotekOAuthLogout(w http.ResponseWriter, r *http.Request) {
	s.clearSessionCookie(w, r)
	w.Header().Set("Cache-Control", "no-store")
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("local")), "1") {
		http.Redirect(w, r, "/?auth=local", http.StatusFound)
		return
	}
	base := s.resolveRequestBaseURL(r)
	loginReturnURL := base + "/login"
	client, configured, _, _, _ := s.wimotekOAuthClient(r.Context(), r, "")
	if configured && s.wimotekGatewayMisconfiguration(client, r) == "" {
		logoutURL := client.BuildLogoutURL(r.Context(), loginReturnURL)
		if logoutURL != "" && !wimotekoauth.IsSameHostURL(logoutURL, base) {
			http.Redirect(w, r, logoutURL, http.StatusFound)
			return
		}
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

// handleLoggedOutPage redirects legacy post-logout callbacks directly back to the login page.
func (s *Server) handleLoggedOutPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	client, configured, _, _, _ := s.wimotekOAuthClient(r.Context(), r, "")
	if configured && s.wimotekGatewayMisconfiguration(client, r) == "" {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

// handleOAuthWebhookEvents handles instant revocation events (e.g. user.banned) signed with X-Wimotek-Signature-256.
func (s *Server) handleOAuthWebhookEvents(w http.ResponseWriter, r *http.Request) {
	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, 256*1024))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "failed to read webhook body")
		return
	}
	secret := envFirstNonEmpty("OAUTH_WEBHOOK_SECRET", "WIMOTEK_OAUTH_WEBHOOK_SECRET")
	if secret == "" {
		c, _, _, _, _ := s.wimotekOAuthClient(r.Context(), r, "")
		secret = c.ClientSecret
	}
	if secret == "" {
		writeErr(w, http.StatusServiceUnavailable, "OAuth webhook secret is not configured")
		return
	}
	sigHeader := r.Header.Get("X-Wimotek-Signature-256")
	if !wimotekoauth.VerifyWebhookSignature(bodyBytes, sigHeader, secret) {
		writeErr(w, http.StatusUnauthorized, "invalid X-Wimotek-Signature-256 signature")
		return
	}

	var evt struct {
		Event string `json:"event"`
		Type  string `json:"type"`
		Sub   string `json:"sub"`
		Email string `json:"email"`
		Data  struct {
			Sub    string `json:"sub"`
			UserID string `json:"user_id"`
			Email  string `json:"email"`
		} `json:"data"`
	}
	if err := json.Unmarshal(bodyBytes, &evt); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON webhook payload")
		return
	}
	eventType := strings.ToLower(strings.TrimSpace(evt.Event))
	if eventType == "" {
		eventType = strings.ToLower(strings.TrimSpace(evt.Type))
	}
	if eventType != "user.banned" {
		writeJSON(w, http.StatusOK, map[string]any{"received": true, "ignored": eventType})
		return
	}

	sub := strings.TrimSpace(evt.Data.Sub)
	if sub == "" {
		sub = strings.TrimSpace(evt.Data.UserID)
	}
	if sub == "" {
		sub = strings.TrimSpace(evt.Sub)
	}
	email := strings.ToLower(strings.TrimSpace(evt.Data.Email))
	if email == "" {
		email = strings.ToLower(strings.TrimSpace(evt.Email))
	}

	var targetUser *store.UserRecord
	if sub != "" {
		if uname, err := s.store.FindUsernameBySocialAccount(r.Context(), "wimotek", sub); err == nil && uname != "" {
			targetUser, _ = s.store.GetUser(r.Context(), uname)
		}
	}
	if targetUser == nil && email != "" {
		if all, err := s.store.ListUsers(r.Context()); err == nil {
			for i := range all {
				if strings.EqualFold(strings.TrimSpace(all[i].Email), email) {
					targetUser, _ = s.store.GetUser(r.Context(), all[i].Username)
					break
				}
			}
		}
	}

	if targetUser != nil {
		now := time.Now().Unix()
		targetUser.Enabled = false
		targetUser.UpdatedAt = now
		_ = s.store.UpsertUser(r.Context(), *targetUser)
		_ = s.cache.Set(r.Context(), "oauth:revoked:"+targetUser.Username, []byte(fmt.Sprintf("%d", now)), 24*time.Hour)
		_ = s.store.AppendAudit(r.Context(), store.AuditRecord{
			ID:         store.GenerateRandomID(8),
			Actor:      "oauth_webhook",
			Action:     "oauth.webhook_user_banned",
			ClientIP:   clientIP(r),
			DetailJSON: fmt.Sprintf(`{"username":%q,"sub":%q}`, targetUser.Username, sub),
			CreatedAt:  now,
		})
		writeJSON(w, http.StatusOK, map[string]any{"received": true, "revoked_user": targetUser.Username})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"received": true, "revoked_user": ""})
}

func (s *Server) handleOAuthCallbackByProvider(w http.ResponseWriter, r *http.Request) {
	provider := strings.ToLower(strings.TrimSpace(r.PathValue("provider")))
	if provider == "wimotek" {
		s.handleWimotekOAuthCallback(w, r)
		return
	}
	if !isDirectOAuthProvider(provider) {
		writeOAuthPopupHTML(w, map[string]any{"type": "OAUTH_AUTH_ERROR", "error": "unsupported OAuth provider"})
		return
	}
	s.handleDirectOAuthCallback(w, r, provider)
}

func (s *Server) handleWimotekOAuthCallback(w http.ResponseWriter, r *http.Request) {
	// Always clear transient OAuth PKCE cookies on response headers before writing any body
	// (r.Cookie still reads incoming request headers normally).
	secure := isRequestHTTPS(r)
	sameSite := http.SameSiteLaxMode
	if secure {
		sameSite = http.SameSiteNoneMode
	}
	http.SetCookie(w, &http.Cookie{Name: "oauth_state", Value: "", Path: "/", HttpOnly: true, Secure: secure, SameSite: sameSite, MaxAge: -1})
	http.SetCookie(w, &http.Cookie{Name: "oauth_verifier", Value: "", Path: "/", HttpOnly: true, Secure: secure, SameSite: sameSite, MaxAge: -1})
	http.SetCookie(w, &http.Cookie{Name: "oauth_return_to", Value: "", Path: "/", HttpOnly: true, Secure: secure, SameSite: sameSite, MaxAge: -1})

	client, configured, _, _, _ := s.wimotekOAuthClient(r.Context(), r, "")
	if !configured {
		writeOAuthPopupHTML(w, map[string]any{"type": "OAUTH_AUTH_ERROR", "error": "wimotek/OAuth is not configured"})
		return
	}
	if errParam := strings.TrimSpace(r.URL.Query().Get("error")); errParam != "" {
		desc := strings.TrimSpace(r.URL.Query().Get("error_description"))
		if desc == "" {
			desc = errParam
		}
		writeOAuthPopupHTML(w, map[string]any{"type": "OAUTH_AUTH_ERROR", "error": desc})
		return
	}

	code := strings.TrimSpace(r.URL.Query().Get("code"))
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	if code == "" || state == "" {
		writeOAuthPopupHTML(w, map[string]any{"type": "OAUTH_AUTH_ERROR", "error": "missing OAuth code or state"})
		return
	}

	var expectedState, verifier, bindActor string
	mode := "login"
	returnTo := "/"

	if raw, hit, _ := s.cache.Get(r.Context(), "oauth:pkce:"+state); hit && len(raw) > 0 {
		_ = s.cache.Del(r.Context(), "oauth:pkce:"+state)
		var saved map[string]string
		if json.Unmarshal(raw, &saved) == nil {
			expectedState = saved["state"]
			verifier = saved["verifier"]
			if saved["mode"] != "" {
				mode = saved["mode"]
			}
			bindActor = strings.TrimSpace(saved["actor"])
			if saved["redirect_uri"] != "" {
				client.RedirectURI = saved["redirect_uri"]
			}
			if saved["return_to"] != "" {
				returnTo = wimotekoauth.SanitizeReturnTo(saved["return_to"])
			}
		}
	} else {
		sc, err1 := r.Cookie("oauth_state")
		vc, err2 := r.Cookie("oauth_verifier")
		if err1 == nil && err2 == nil {
			expectedState = sc.Value
			verifier = vc.Value
		}
	}
	if rc, err := r.Cookie("oauth_return_to"); err == nil && strings.TrimSpace(rc.Value) != "" && returnTo == "/" {
		returnTo = wimotekoauth.SanitizeReturnTo(rc.Value)
	}

	res, err := client.HandleCallback(r.Context(), code, state, expectedState, verifier)
	if err != nil {
		writeOAuthPopupHTML(w, map[string]any{"type": "OAUTH_AUTH_ERROR", "mode": mode, "error": err.Error()})
		return
	}

	email := strings.ToLower(strings.TrimSpace(fmt.Sprintf("%v", res.User["email"])))
	if email == "<nil>" {
		email = ""
	}
	emailVerified := false
	switch v := res.User["email_verified"].(type) {
	case bool:
		emailVerified = v
	case string:
		emailVerified = strings.EqualFold(strings.TrimSpace(v), "true")
	case float64:
		emailVerified = v == 1
	}
	displayName := strings.TrimSpace(fmt.Sprintf("%v", res.User["name"]))
	if displayName == "" || displayName == "<nil>" {
		displayName = email
	}
	preferredUser := strings.TrimSpace(fmt.Sprintf("%v", res.User["preferred_username"]))
	if preferredUser == "<nil>" {
		preferredUser = ""
	}
	sub := strings.TrimSpace(fmt.Sprintf("%v", res.User["sub"]))
	if sub == "<nil>" {
		sub = ""
	}
	if sub == "" {
		writeOAuthPopupHTML(w, map[string]any{"type": "OAUTH_AUTH_ERROR", "mode": mode, "error": "OAuth provider returned no subject identifier"})
		return
	}

	s.completeOAuthIdentity(w, r, mode, bindActor, returnTo, oauthIdentity{
		Provider:      "wimotek",
		ProviderID:    sub,
		Email:         email,
		EmailVerified: emailVerified,
		DisplayName:   displayName,
		PreferredUser: preferredUser,
	})
}

func (s *Server) handleDirectOAuthCallback(w http.ResponseWriter, r *http.Request, provider string) {
	cfg := s.resolveDirectOAuthConfig(r.Context(), r, provider)
	if !cfg.Configured {
		writeOAuthPopupHTML(w, map[string]any{"type": "OAUTH_AUTH_ERROR", "error": fmt.Sprintf("%s OAuth is not configured", cfg.Label)})
		return
	}
	if errParam := strings.TrimSpace(r.URL.Query().Get("error")); errParam != "" {
		desc := strings.TrimSpace(r.URL.Query().Get("error_description"))
		if desc == "" {
			desc = errParam
		}
		writeOAuthPopupHTML(w, map[string]any{"type": "OAUTH_AUTH_ERROR", "error": desc})
		return
	}

	code := strings.TrimSpace(r.URL.Query().Get("code"))
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	if code == "" || state == "" {
		writeOAuthPopupHTML(w, map[string]any{"type": "OAUTH_AUTH_ERROR", "error": "missing OAuth code or state"})
		return
	}

	cacheKey := "oauth:state:" + provider + ":" + state
	raw, hit, _ := s.cache.Get(r.Context(), cacheKey)
	if !hit || len(raw) == 0 {
		writeOAuthPopupHTML(w, map[string]any{"type": "OAUTH_AUTH_ERROR", "error": "expired or invalid OAuth state"})
		return
	}
	_ = s.cache.Del(r.Context(), cacheKey)

	var saved map[string]string
	if err := json.Unmarshal(raw, &saved); err != nil || subtle.ConstantTimeCompare([]byte(state), []byte(saved["state"])) != 1 {
		writeOAuthPopupHTML(w, map[string]any{"type": "OAUTH_AUTH_ERROR", "error": "mismatched OAuth state"})
		return
	}
	mode := saved["mode"]
	if mode == "" {
		mode = "login"
	}
	bindActor := strings.TrimSpace(saved["actor"])
	redirectURI := saved["redirect_uri"]
	if redirectURI == "" {
		redirectURI = cfg.CallbackURL
	}

	ident, err := exchangeDirectOAuth(r.Context(), cfg, code, redirectURI)
	if err != nil {
		writeOAuthPopupHTML(w, map[string]any{"type": "OAUTH_AUTH_ERROR", "mode": mode, "error": err.Error()})
		return
	}

	s.completeOAuthIdentity(w, r, mode, bindActor, "/", ident)
}

func formatOAuthNetError(stage string, err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if strings.Contains(msg, "no such host") || strings.Contains(msg, "127.0.0.11") {
		return fmt.Errorf("%s failed: %w (hint: Docker container DNS could not resolve the OAuth hostname; check container dns/extra_hosts or network egress)", stage, err)
	}
	return fmt.Errorf("%s failed: %w", stage, err)
}

func exchangeDirectOAuth(ctx context.Context, cfg resolvedDirectOAuth, code, redirectURI string) (oauthIdentity, error) {
	hc := &http.Client{Timeout: 12 * time.Second}
	ident := oauthIdentity{Provider: cfg.Provider}

	switch cfg.Provider {
	case "microsoft":
		form := url.Values{}
		form.Set("client_id", cfg.ClientID)
		form.Set("client_secret", cfg.ClientSecret)
		form.Set("code", code)
		form.Set("redirect_uri", redirectURI)
		form.Set("grant_type", "authorization_code")
		form.Set("scope", "openid profile email User.Read")

		tokenURL := fmt.Sprintf("https://login.microsoftonline.com/%s/oauth2/v2.0/token", url.PathEscape(cfg.TenantID))
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
		if err != nil {
			return ident, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		resp, err := hc.Do(req)
		if err != nil {
			return ident, formatOAuthNetError("Microsoft token exchange", err)
		}
		defer resp.Body.Close()
		var tok struct {
			AccessToken      string `json:"access_token"`
			Error            string `json:"error"`
			ErrorDescription string `json:"error_description"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&tok); err != nil {
			return ident, fmt.Errorf("failed to parse Microsoft token response: %w", err)
		}
		if resp.StatusCode >= 400 || tok.AccessToken == "" {
			if tok.ErrorDescription != "" {
				return ident, errors.New(tok.ErrorDescription)
			}
			if tok.Error != "" {
				return ident, errors.New(tok.Error)
			}
			return ident, fmt.Errorf("Microsoft token exchange HTTP %d", resp.StatusCode)
		}

		meReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://graph.microsoft.com/v1.0/me", nil)
		if err != nil {
			return ident, err
		}
		meReq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
		meReq.Header.Set("Accept", "application/json")
		meResp, err := hc.Do(meReq)
		if err != nil {
			return ident, formatOAuthNetError("Microsoft Graph profile fetch", err)
		}
		defer meResp.Body.Close()
		var me struct {
			ID                string `json:"id"`
			Mail              string `json:"mail"`
			UserPrincipalName string `json:"userPrincipalName"`
			DisplayName       string `json:"displayName"`
		}
		if err := json.NewDecoder(io.LimitReader(meResp.Body, 64*1024)).Decode(&me); err != nil {
			return ident, fmt.Errorf("failed to parse Microsoft profile: %w", err)
		}
		if strings.TrimSpace(me.ID) == "" {
			return ident, errors.New("Microsoft Graph returned no user id")
		}
		email := strings.ToLower(strings.TrimSpace(me.Mail))
		if email == "" {
			email = strings.ToLower(strings.TrimSpace(me.UserPrincipalName))
		}
		ident.ProviderID = strings.TrimSpace(me.ID)
		ident.Email = email
		ident.EmailVerified = email != ""
		ident.DisplayName = strings.TrimSpace(me.DisplayName)
		if ident.DisplayName == "" {
			ident.DisplayName = email
		}
		return ident, nil

	case "github":
		form := url.Values{}
		form.Set("client_id", cfg.ClientID)
		form.Set("client_secret", cfg.ClientSecret)
		form.Set("code", code)
		form.Set("redirect_uri", redirectURI)

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://github.com/login/oauth/access_token", strings.NewReader(form.Encode()))
		if err != nil {
			return ident, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		resp, err := hc.Do(req)
		if err != nil {
			return ident, formatOAuthNetError("GitHub token exchange", err)
		}
		defer resp.Body.Close()
		var tok struct {
			AccessToken      string `json:"access_token"`
			Error            string `json:"error"`
			ErrorDescription string `json:"error_description"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&tok); err != nil {
			return ident, fmt.Errorf("failed to parse GitHub token response: %w", err)
		}
		if resp.StatusCode >= 400 || tok.AccessToken == "" {
			if tok.ErrorDescription != "" {
				return ident, errors.New(tok.ErrorDescription)
			}
			if tok.Error != "" {
				return ident, errors.New(tok.Error)
			}
			return ident, fmt.Errorf("GitHub token exchange HTTP %d", resp.StatusCode)
		}

		meReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/user", nil)
		if err != nil {
			return ident, err
		}
		meReq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
		meReq.Header.Set("Accept", "application/vnd.github+json")
		meReq.Header.Set("User-Agent", "wimotek-ca")
		meResp, err := hc.Do(meReq)
		if err != nil {
			return ident, formatOAuthNetError("GitHub profile fetch", err)
		}
		defer meResp.Body.Close()
		var gh struct {
			ID    int64  `json:"id"`
			Login string `json:"login"`
			Name  string `json:"name"`
			Email string `json:"email"`
		}
		if err := json.NewDecoder(io.LimitReader(meResp.Body, 64*1024)).Decode(&gh); err != nil {
			return ident, fmt.Errorf("failed to parse GitHub profile: %w", err)
		}
		if gh.ID == 0 {
			return ident, errors.New("GitHub returned no user id")
		}
		email := strings.ToLower(strings.TrimSpace(gh.Email))
		emailVerified := false
		// Fetch verified primary email from GitHub /user/emails
		emReq, emErr := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/user/emails", nil)
		if emErr == nil {
			emReq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
			emReq.Header.Set("Accept", "application/vnd.github+json")
			emReq.Header.Set("User-Agent", "wimotek-ca")
			if emResp, doErr := hc.Do(emReq); doErr == nil {
				defer emResp.Body.Close()
				if emResp.StatusCode == http.StatusOK {
					var emails []struct {
						Email    string `json:"email"`
						Primary  bool   `json:"primary"`
						Verified bool   `json:"verified"`
					}
					if json.NewDecoder(io.LimitReader(emResp.Body, 64*1024)).Decode(&emails) == nil {
						for _, item := range emails {
							if item.Primary && item.Verified && strings.TrimSpace(item.Email) != "" {
								email = strings.ToLower(strings.TrimSpace(item.Email))
								emailVerified = true
								break
							}
						}
						if !emailVerified {
							for _, item := range emails {
								if item.Verified && strings.TrimSpace(item.Email) != "" {
									email = strings.ToLower(strings.TrimSpace(item.Email))
									emailVerified = true
									break
								}
							}
						}
					}
				}
			}
		}
		ident.ProviderID = fmt.Sprintf("%d", gh.ID)
		ident.Email = email
		ident.EmailVerified = emailVerified
		ident.DisplayName = strings.TrimSpace(gh.Name)
		if ident.DisplayName == "" {
			ident.DisplayName = strings.TrimSpace(gh.Login)
		}
		ident.PreferredUser = strings.TrimSpace(gh.Login)
		return ident, nil

	case "google":
		form := url.Values{}
		form.Set("client_id", cfg.ClientID)
		form.Set("client_secret", cfg.ClientSecret)
		form.Set("code", code)
		form.Set("redirect_uri", redirectURI)
		form.Set("grant_type", "authorization_code")

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://oauth2.googleapis.com/token", strings.NewReader(form.Encode()))
		if err != nil {
			return ident, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		resp, err := hc.Do(req)
		if err != nil {
			return ident, formatOAuthNetError("Google token exchange", err)
		}
		defer resp.Body.Close()
		var tok struct {
			AccessToken      string `json:"access_token"`
			Error            string `json:"error"`
			ErrorDescription string `json:"error_description"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&tok); err != nil {
			return ident, fmt.Errorf("failed to parse Google token response: %w", err)
		}
		if resp.StatusCode >= 400 || tok.AccessToken == "" {
			if tok.ErrorDescription != "" {
				return ident, errors.New(tok.ErrorDescription)
			}
			if tok.Error != "" {
				return ident, errors.New(tok.Error)
			}
			return ident, fmt.Errorf("Google token exchange HTTP %d", resp.StatusCode)
		}

		meReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://openidconnect.googleapis.com/v1/userinfo", nil)
		if err != nil {
			return ident, err
		}
		meReq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
		meReq.Header.Set("Accept", "application/json")
		meResp, err := hc.Do(meReq)
		if err != nil {
			return ident, formatOAuthNetError("Google userinfo fetch", err)
		}
		defer meResp.Body.Close()
		var g struct {
			Sub           string `json:"sub"`
			Email         string `json:"email"`
			EmailVerified bool   `json:"email_verified"`
			Name          string `json:"name"`
		}
		if err := json.NewDecoder(io.LimitReader(meResp.Body, 64*1024)).Decode(&g); err != nil {
			return ident, fmt.Errorf("failed to parse Google profile: %w", err)
		}
		if strings.TrimSpace(g.Sub) == "" {
			return ident, errors.New("Google returned no subject identifier")
		}
		ident.ProviderID = strings.TrimSpace(g.Sub)
		ident.Email = strings.ToLower(strings.TrimSpace(g.Email))
		ident.EmailVerified = g.EmailVerified
		ident.DisplayName = strings.TrimSpace(g.Name)
		if ident.DisplayName == "" {
			ident.DisplayName = ident.Email
		}
		return ident, nil
	}

	return ident, errors.New("unsupported OAuth provider")
}

func (s *Server) suggestOAuthUsername(ctx context.Context, ident oauthIdentity) string {
	subHash := fmt.Sprintf("%x", sha256.Sum256([]byte(ident.Provider+":"+ident.ProviderID)))
	baseUsername := strings.TrimSpace(ident.PreferredUser)
	if baseUsername == "" {
		if idx := strings.Index(ident.Email, "@"); idx > 0 {
			baseUsername = ident.Email[:idx]
		} else {
			baseUsername = "sso_" + subHash[:10]
		}
	}
	baseUsername = strings.ToLower(strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			return r
		}
		return '_'
	}, baseUsername))
	baseUsername = strings.Trim(baseUsername, "._-")
	if len(baseUsername) > 40 {
		baseUsername = baseUsername[:40]
	}
	if len(baseUsername) < 2 {
		baseUsername = "sso_" + subHash[:10]
	}
	candidate := baseUsername
	if existing, _ := s.store.GetUser(ctx, candidate); existing != nil {
		candidate = baseUsername + "_" + subHash[:6]
	}
	return candidate
}

func (s *Server) completeOAuthIdentity(w http.ResponseWriter, r *http.Request, mode, bindActor, returnTo string, ident oauthIdentity) {
	returnTo = wimotekoauth.SanitizeReturnTo(returnTo)
	now := time.Now().Unix()
	legacyWimotekKey := ""
	if ident.Provider == "wimotek" {
		wHash := fmt.Sprintf("%x", sha256.Sum256([]byte(ident.ProviderID)))
		legacyWimotekKey = "oauth:sub:wimotek:" + wHash[:32]
	}

	if mode == "bind" && bindActor != "" {
		actorRec, err := s.store.GetUser(r.Context(), bindActor)
		if err != nil || actorRec == nil {
			writeOAuthPopupHTML(w, map[string]any{"type": "OAUTH_AUTH_ERROR", "mode": "bind", "error": "target user account not found"})
			return
		}
		if existingOwner, err := s.store.FindUsernameBySocialAccount(r.Context(), ident.Provider, ident.ProviderID); err == nil && existingOwner != "" && existingOwner != actorRec.Username {
			writeOAuthPopupHTML(w, map[string]any{"type": "OAUTH_AUTH_ERROR", "mode": "bind", "error": "this OAuth identity is already linked to another local account"})
			return
		}
		if err := s.store.UpsertUserSocialAccount(r.Context(), store.SocialAccountRecord{
			Provider:    ident.Provider,
			ProviderID:  ident.ProviderID,
			Username:    actorRec.Username,
			Email:       ident.Email,
			DisplayName: ident.DisplayName,
			LinkedAt:    now,
		}); err != nil {
			writeOAuthPopupHTML(w, map[string]any{"type": "OAUTH_AUTH_ERROR", "mode": "bind", "error": "failed to save linked SSO account"})
			return
		}
		if legacyWimotekKey != "" {
			_ = s.store.SetSetting(r.Context(), legacyWimotekKey, actorRec.Username)
		}
		_ = s.store.AppendAudit(r.Context(), store.AuditRecord{
			ID:         store.GenerateRandomID(8),
			Actor:      actorRec.Username,
			Action:     "profile.social_bind",
			ClientIP:   clientIP(r),
			DetailJSON: fmt.Sprintf(`{"provider":%q,"email":%q}`, ident.Provider, ident.Email),
			CreatedAt:  now,
		})
		refreshed, _ := s.store.GetUser(r.Context(), actorRec.Username)
		if refreshed != nil {
			actorRec = refreshed
		}
		writeOAuthPopupHTML(w, map[string]any{
			"type":     "OAUTH_AUTH_SUCCESS",
			"mode":     "bind",
			"provider": ident.Provider,
			"user":     actorRec,
		})
		return
	}

	var userRec *store.UserRecord
	// Strictly match ONLY already-bound OAuth identities (no silent email matching or silent auto-registration).
	if mappedUsername, err := s.store.FindUsernameBySocialAccount(r.Context(), ident.Provider, ident.ProviderID); err == nil && mappedUsername != "" {
		userRec, _ = s.store.GetUser(r.Context(), mappedUsername)
	}
	if userRec == nil && legacyWimotekKey != "" {
		if mappedUsername, err := s.store.GetSetting(r.Context(), legacyWimotekKey); err == nil && strings.TrimSpace(mappedUsername) != "" {
			userRec, _ = s.store.GetUser(r.Context(), strings.TrimSpace(mappedUsername))
		}
	}

	if userRec == nil {
		pendingToken := store.GenerateRandomID(24)
		pending := pendingOAuthOnboarding{
			Provider:      ident.Provider,
			ProviderID:    ident.ProviderID,
			Email:         ident.Email,
			EmailVerified: ident.EmailVerified,
			DisplayName:   ident.DisplayName,
			PreferredUser: ident.PreferredUser,
			ReturnTo:      returnTo,
			Attempts:      0,
			CreatedAt:     now,
		}
		if raw, err := json.Marshal(pending); err != nil || s.cache.Set(r.Context(), "oauth:pending:"+pendingToken, raw, 10*time.Minute) != nil {
			writeOAuthPopupHTML(w, map[string]any{"type": "OAUTH_AUTH_ERROR", "mode": "login", "error": "failed to initialize OAuth account onboarding session"})
			return
		}
		suggested := s.suggestOAuthUsername(r.Context(), ident)
		profile := map[string]any{
			"provider":           ident.Provider,
			"provider_label":     directProviderLabel(ident.Provider),
			"email":              ident.Email,
			"email_verified":     ident.EmailVerified,
			"display_name":       ident.DisplayName,
			"preferred_username": ident.PreferredUser,
			"suggested_username": suggested,
		}
		writeOAuthPopupHTML(w, map[string]any{
			"type":          "OAUTH_ONBOARDING_REQUIRED",
			"mode":          "login",
			"provider":      ident.Provider,
			"pending_token": pendingToken,
			"profile":       profile,
			"return_to":     returnTo,
		})
		return
	}

	if !userRec.Enabled {
		writeOAuthPopupHTML(w, map[string]any{"type": "OAUTH_AUTH_ERROR", "error": "account is disabled"})
		return
	}

	// Keep bound social account metadata fresh
	_ = s.store.UpsertUserSocialAccount(r.Context(), store.SocialAccountRecord{
		Provider:    ident.Provider,
		ProviderID:  ident.ProviderID,
		Username:    userRec.Username,
		Email:       ident.Email,
		DisplayName: ident.DisplayName,
		LinkedAt:    now,
	})
	if legacyWimotekKey != "" {
		_ = s.store.SetSetting(r.Context(), legacyWimotekKey, userRec.Username)
	}
	if refreshed, err := s.store.GetUser(r.Context(), userRec.Username); err == nil && refreshed != nil {
		userRec = refreshed
	}

	token := s.auth.IssueSessionTokenWithRole(userRec.Username, userRec.Role)
	s.setSessionCookie(w, r, token)
	_ = s.store.AppendAudit(r.Context(), store.AuditRecord{
		ID:        store.GenerateRandomID(8),
		Actor:     userRec.Username,
		Action:    "auth.oauth_" + ident.Provider,
		ClientIP:  clientIP(r),
		CreatedAt: now,
	})

	writeOAuthPopupHTML(w, map[string]any{
		"type":      "OAUTH_AUTH_SUCCESS",
		"mode":      mode,
		"provider":  ident.Provider,
		"token":     token,
		"username":  userRec.Username,
		"role":      userRec.Role,
		"user":      userRec,
		"return_to": returnTo,
	})
}

func (s *Server) loadPendingOAuth(ctx context.Context, pendingToken string) (*pendingOAuthOnboarding, bool) {
	tok := strings.TrimSpace(pendingToken)
	if len(tok) < 16 || len(tok) > 128 {
		return nil, false
	}
	raw, hit, err := s.cache.Get(ctx, "oauth:pending:"+tok)
	if err != nil || !hit || len(raw) == 0 {
		return nil, false
	}
	var p pendingOAuthOnboarding
	if json.Unmarshal(raw, &p) != nil || p.Provider == "" || p.ProviderID == "" {
		return nil, false
	}
	return &p, true
}

func (s *Server) handleGetOAuthPending(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	tok := strings.TrimSpace(r.URL.Query().Get("token"))
	p, ok := s.loadPendingOAuth(r.Context(), tok)
	if !ok {
		writeErr(w, http.StatusNotFound, "OAuth onboarding session expired or invalid")
		return
	}
	suggested := s.suggestOAuthUsername(r.Context(), oauthIdentity{
		Provider:      p.Provider,
		ProviderID:    p.ProviderID,
		Email:         p.Email,
		DisplayName:   p.DisplayName,
		PreferredUser: p.PreferredUser,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"valid":              true,
		"provider":           p.Provider,
		"provider_label":     directProviderLabel(p.Provider),
		"email":              p.Email,
		"email_verified":     p.EmailVerified,
		"display_name":       p.DisplayName,
		"preferred_username": p.PreferredUser,
		"suggested_username": suggested,
		"return_to":          wimotekoauth.SanitizeReturnTo(p.ReturnTo),
	})
}

func (s *Server) handleOAuthOnboardingBind(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var body struct {
		PendingToken string `json:"pending_token"`
		Username     string `json:"username"`
		Password     string `json:"password"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	tok := strings.TrimSpace(body.PendingToken)
	username := strings.TrimSpace(body.Username)
	if tok == "" || username == "" || body.Password == "" {
		writeErr(w, http.StatusBadRequest, "pending_token, username, and password are required")
		return
	}
	p, ok := s.loadPendingOAuth(r.Context(), tok)
	if !ok {
		writeErr(w, http.StatusBadRequest, "OAuth onboarding session expired or invalid; please sign in again")
		return
	}

	userRec, err := s.auth.VerifyLocalPassword(r.Context(), username, body.Password, clientIP(r))
	if err != nil {
		p.Attempts++
		if p.Attempts >= 5 {
			_ = s.cache.Del(r.Context(), "oauth:pending:"+tok)
			writeErr(w, http.StatusTooManyRequests, "too many failed password attempts; please restart OAuth sign-in")
			return
		}
		if raw, mErr := json.Marshal(p); mErr == nil {
			_ = s.cache.Set(r.Context(), "oauth:pending:"+tok, raw, 10*time.Minute)
		}
		if errors.Is(err, auth.ErrLockedOut) {
			writeErr(w, http.StatusTooManyRequests, err.Error())
			return
		}
		writeErr(w, http.StatusUnauthorized, "invalid local username or password")
		return
	}

	if existingOwner, err := s.store.FindUsernameBySocialAccount(r.Context(), p.Provider, p.ProviderID); err == nil && existingOwner != "" && existingOwner != userRec.Username {
		writeErr(w, http.StatusConflict, "this OAuth identity is already bound to another local account")
		return
	}

	now := time.Now().Unix()
	if err := s.store.UpsertUserSocialAccount(r.Context(), store.SocialAccountRecord{
		Provider:    p.Provider,
		ProviderID:  p.ProviderID,
		Username:    userRec.Username,
		Email:       p.Email,
		DisplayName: p.DisplayName,
		LinkedAt:    now,
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to bind OAuth account")
		return
	}
	if p.Provider == "wimotek" {
		wHash := fmt.Sprintf("%x", sha256.Sum256([]byte(p.ProviderID)))
		_ = s.store.SetSetting(r.Context(), "oauth:sub:wimotek:"+wHash[:32], userRec.Username)
	}
	_ = s.cache.Del(r.Context(), "oauth:pending:"+tok)

	if refreshed, err := s.store.GetUser(r.Context(), userRec.Username); err == nil && refreshed != nil {
		userRec = refreshed
	}
	token := s.auth.IssueSessionTokenWithRole(userRec.Username, userRec.Role)
	s.setSessionCookie(w, r, token)
	_ = s.store.AppendAudit(r.Context(), store.AuditRecord{
		ID:         store.GenerateRandomID(8),
		Actor:      userRec.Username,
		Action:     "auth.oauth_onboarding_bind",
		ClientIP:   clientIP(r),
		DetailJSON: fmt.Sprintf(`{"provider":%q,"email":%q}`, p.Provider, p.Email),
		CreatedAt:  now,
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"token":     token,
		"username":  userRec.Username,
		"role":      userRec.Role,
		"user":      userRec,
		"return_to": wimotekoauth.SanitizeReturnTo(p.ReturnTo),
	})
}

func (s *Server) handleOAuthOnboardingCreate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ip := clientIP(r)
	if n, err := s.cache.IncrWindow(r.Context(), "rl:oauth_create:"+ip, 15*time.Minute); err == nil && n > 20 {
		writeErr(w, http.StatusTooManyRequests, "too many account creation attempts; try again later")
		return
	}

	var body struct {
		PendingToken string `json:"pending_token"`
		Username     string `json:"username"`
		DisplayName  string `json:"display_name"`
		Password     string `json:"password"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	tok := strings.TrimSpace(body.PendingToken)
	username := strings.ToLower(strings.TrimSpace(body.Username))
	if tok == "" {
		writeErr(w, http.StatusBadRequest, "pending_token is required")
		return
	}
	if !validLocalUsernameRe.MatchString(username) {
		writeErr(w, http.StatusBadRequest, "username must be 2-64 characters using letters, numbers, '.', '_', or '-'")
		return
	}

	p, ok := s.loadPendingOAuth(r.Context(), tok)
	if !ok {
		writeErr(w, http.StatusBadRequest, "OAuth onboarding session expired or invalid; please sign in again")
		return
	}

	if existingOwner, err := s.store.FindUsernameBySocialAccount(r.Context(), p.Provider, p.ProviderID); err == nil && existingOwner != "" {
		writeErr(w, http.StatusConflict, "this OAuth identity is already bound to a local account")
		return
	}
	if existingUser, _ := s.store.GetUser(r.Context(), username); existingUser != nil {
		writeErr(w, http.StatusConflict, "username is already taken")
		return
	}

	passHash := ""
	if body.Password != "" {
		if len(body.Password) < 8 || len(body.Password) > 128 {
			writeErr(w, http.StatusBadRequest, "optional local password must be 8-128 characters")
			return
		}
		h, err := auth.HashPassword(body.Password)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to hash local password")
			return
		}
		passHash = h
	}

	displayName := strings.TrimSpace(body.DisplayName)
	if displayName == "" {
		displayName = strings.TrimSpace(p.DisplayName)
	}
	if displayName == "" {
		displayName = username
	}
	if runes := []rune(displayName); len(runes) > 128 {
		displayName = string(runes[:128])
	}

	now := time.Now().Unix()
	newUser := store.UserRecord{
		Username:     username,
		Role:         store.RoleStandard,
		CertQuota:    store.DefaultQuotaForRole(store.RoleStandard),
		FullName:     displayName,
		Email:        p.Email,
		UPN:          p.Email,
		Enabled:      true,
		PasswordHash: passHash,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.store.UpsertUser(r.Context(), newUser); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to create local account")
		return
	}
	if err := s.store.UpsertUserSocialAccount(r.Context(), store.SocialAccountRecord{
		Provider:    p.Provider,
		ProviderID:  p.ProviderID,
		Username:    username,
		Email:       p.Email,
		DisplayName: displayName,
		LinkedAt:    now,
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to bind OAuth account")
		return
	}
	if p.Provider == "wimotek" {
		wHash := fmt.Sprintf("%x", sha256.Sum256([]byte(p.ProviderID)))
		_ = s.store.SetSetting(r.Context(), "oauth:sub:wimotek:"+wHash[:32], username)
	}
	_ = s.cache.Del(r.Context(), "oauth:pending:"+tok)

	userRec := &newUser
	if refreshed, err := s.store.GetUser(r.Context(), username); err == nil && refreshed != nil {
		userRec = refreshed
	}
	token := s.auth.IssueSessionTokenWithRole(userRec.Username, userRec.Role)
	s.setSessionCookie(w, r, token)
	_ = s.store.AppendAudit(r.Context(), store.AuditRecord{
		ID:         store.GenerateRandomID(8),
		Actor:      userRec.Username,
		Action:     "auth.oauth_onboarding_create",
		ClientIP:   ip,
		DetailJSON: fmt.Sprintf(`{"provider":%q,"has_local_password":%t}`, p.Provider, passHash != ""),
		CreatedAt:  now,
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"token":     token,
		"username":  userRec.Username,
		"role":      userRec.Role,
		"user":      userRec,
		"return_to": wimotekoauth.SanitizeReturnTo(p.ReturnTo),
	})
}

func writeOAuthPopupHTML(w http.ResponseWriter, payload map[string]any) {
	raw, _ := json.Marshal(payload)
	safe := strings.ReplaceAll(string(raw), "<", `\u003c`)
	isError := fmt.Sprintf("%v", payload["type"]) == "OAUTH_AUTH_ERROR"
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if isError {
		w.WriteHeader(http.StatusBadRequest)
	}
	_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <title>Wimotek CA OAuth</title>
  <style>
    body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#F8FAFC;color:#0F172A;font-family:system-ui,-apple-system,Segoe UI,Roboto,sans-serif;padding:24px;}
    .card{max-width:440px;width:100%%;background:#FFFFFF;border:1px solid #E2E8F0;border-radius:16px;padding:30px;box-shadow:0 1px 3px rgba(15,23,42,.06);}
    h1{margin:0 0 8px;font-size:19px;font-weight:700;}
    p{margin:0 0 18px;font-size:13.5px;color:#475569;line-height:1.55;word-break:break-word;}
    .err{background:#FEF2F2;border:1px solid #FECACA;color:#991B1B;border-radius:10px;padding:12px 14px;font-size:13px;margin-bottom:20px;word-break:break-word;}
    .actions{display:flex;flex-direction:column;gap:10px;}
    a.primary{display:block;text-align:center;padding:10px 16px;border-radius:10px;background:#0F766E;color:#FFFFFF;text-decoration:none;font-size:14px;font-weight:600;}
    a.primary:hover{background:#115E59;}
    a.secondary{display:block;text-align:center;padding:10px 16px;border-radius:10px;border:1px solid #CBD5E1;color:#334155;text-decoration:none;font-size:13px;font-weight:500;}
    a.secondary:hover{background:#F1F5F9;}
  </style>
</head>
<body>
  <main class="card" id="oauth-card">
    <h1 id="oauth-title">Authentication complete</h1>
    <p id="oauth-msg">Returning to Wimotek CA...</p>
    <div id="oauth-err" class="err" style="display:none"></div>
    <div id="oauth-actions" class="actions" style="display:none">
      <a class="primary" href="/login">Sign In Again / 重新登录</a>
      <a class="secondary" href="/?auth=local">Use Local Account / 使用本地账号登录</a>
    </div>
  </main>
<script>
(function(){
  var data = %s;
  if (window.opener) {
    window.opener.postMessage(data, window.location.origin);
    window.close();
    return;
  }
  if (data && data.mode === 'bind') {
    if (data.type === 'OAUTH_AUTH_SUCCESS') {
      var prov = encodeURIComponent(String(data.provider || 'wimotek'));
      window.location.replace('/?oauth_linked=' + prov + '#oauth');
    } else {
      var bErr = encodeURIComponent(String((data && data.error) || 'oauth_bind_failed'));
      window.location.replace('/?oauth_bind_error=' + bErr + '#oauth');
    }
    return;
  }
  if (data && data.type === 'OAUTH_ONBOARDING_REQUIRED' && data.pending_token) {
    window.location.replace('/?oauth_pending=' + encodeURIComponent(String(data.pending_token)));
    return;
  }
  if (data && data.type === 'OAUTH_AUTH_SUCCESS') {
    var target = (typeof data.return_to === 'string' && data.return_to.charAt(0) === '/' && data.return_to.indexOf('//') !== 0) ? data.return_to : '/';
    window.location.replace(target);
    return;
  }
  // Stay directly on callback error page with NO auto-redirect to prevent redirect loops
  document.getElementById('oauth-title').textContent = 'Sign-In Failed / 登录验证失败';
  document.getElementById('oauth-msg').textContent = 'OAuth callback verification failed. Automatic redirect has been paused to prevent a redirect loop.';
  var errBox = document.getElementById('oauth-err');
  errBox.textContent = (data && data.error) ? String(data.error) : 'OAuth authentication failed';
  errBox.style.display = 'block';
  document.getElementById('oauth-actions').style.display = 'flex';
})();
</script>
</body></html>`, safe)
}
