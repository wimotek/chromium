package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"
	"github.com/wimotek/oauth/internal/auth"
	"github.com/wimotek/oauth/internal/cache"
	"github.com/wimotek/oauth/internal/config"
	"github.com/wimotek/oauth/internal/crypto"
	"github.com/wimotek/oauth/internal/oidc"
	"github.com/wimotek/oauth/internal/risk"
	"github.com/wimotek/oauth/internal/store"
	"github.com/wimotek/oauth/web"
)

type apiConfigPayload struct {
	Initialized         bool   `json:"initialized"`
	DBDriver            string `json:"dbDriver"`
	DBDsn               string `json:"dbDsn"`
	SQLiteWalEnabled    bool   `json:"sqliteWalEnabled"`
	SQLiteBusyTimeoutMs int    `json:"sqliteBusyTimeoutMs"`
	SQLiteMaxWriteConns int    `json:"sqliteMaxWriteConns"`
	RedisEnabled        bool   `json:"redisEnabled"`
	RedisAddr           string `json:"redisAddr"`
	RedisSimulatedDown  bool   `json:"redisSimulatedDown"`
	ActiveCacheMode     string `json:"activeCacheMode"`
	IssuerURL           string `json:"issuerUrl"`
	ConfiguredIssuerURL string `json:"configuredIssuerUrl,omitempty"`
	IssuerLocked        bool   `json:"issuerLocked"`
	AdminEmail          string `json:"adminEmail"`
	TLSSource           string `json:"tlsSource"`
}

type authUser struct {
	Sub       string          `json:"sub"`
	Email     string          `json:"email"`
	Name      string          `json:"name"`
	Role      string          `json:"role"`
	Provider  string          `json:"provider"`
	TierID    string          `json:"tierId,omitempty"`
	TierName  string          `json:"tierName,omitempty"`
	Quota     *appQuotaStatus `json:"quota,omitempty"`
	AuthTime  int64           `json:"authTime,omitempty"`
	ExpiresAt int64           `json:"expiresAt,omitempty"`
}

type authPolicyConfig struct {
	EnablePasswordArgon2id   bool   `json:"enablePasswordArgon2id"`
	EnableEmailOtpMagicLink  bool   `json:"enableEmailOtpMagicLink"`
	EnableTotp2fa            bool   `json:"enableTotp2fa"`
	EnablePasskeysWebAuthn   bool   `json:"enablePasskeysWebAuthn"`
	EnableDeviceFlowRfc8628  bool   `json:"enableDeviceFlowRfc8628"`
	JitVerifiedEmailAutoLink bool   `json:"jitVerifiedEmailAutoLink"`
	IpRateLimitPerMin        int    `json:"ipRateLimitPerMin"`
	LockoutThreshold         int    `json:"lockoutThreshold"`
	CaptchaProvider          string `json:"captchaProvider"`
	CaptchaSiteKey           string `json:"captchaSiteKey"`
	SessionTtlHours          int    `json:"sessionTtlHours"`
}

type loginThemeConfig struct {
	Layout          string `json:"layout"`
	SurfaceMode     string `json:"surfaceMode"`
	CleanCardMode   bool   `json:"cleanCardMode"`
	OAuthIdpOnly    bool   `json:"oauthIdpOnly"`
	BrandTitle      string `json:"brandTitle"`
	BrandSubtitle   string `json:"brandSubtitle"`
	HeroTitle       string `json:"heroTitle"`
	HeroSubtitle    string `json:"heroSubtitle"`
	LogoURL         string `json:"logoUrl"`
	PrimaryColor    string `json:"primaryColor"`
	BackgroundColor string `json:"backgroundColor"`
	CardColor       string `json:"cardColor"`
	TextColor       string `json:"textColor"`
	BorderRadius    string `json:"borderRadius"`
	FontFamily      string `json:"fontFamily"`
	SocialLayout    string `json:"socialLayout"`
	FooterText      string `json:"footerText"`
	CustomCSS       string `json:"customCss"`
}

type oauthApplication struct {
	ID                  string            `json:"id"`
	Name                string            `json:"name"`
	Description         string            `json:"description"`
	ClientID            string            `json:"clientId"`
	ClientSecret        string            `json:"clientSecret"`
	RedirectUris        []string          `json:"redirectUris"`
	RedirectUriRemarks  map[string]string `json:"redirectUriRemarks,omitempty"`
	SessionTtlHours     *int              `json:"sessionTtlHours"`
	RequirePkce         bool              `json:"requirePkce"`
	Scopes              []string          `json:"scopes"`
	OwnerID             string            `json:"ownerId,omitempty"`
	OwnerEmail          string            `json:"ownerEmail,omitempty"`
	OwnerName           string            `json:"ownerName,omitempty"`
	Locked              bool              `json:"locked"`
	Disabled            bool              `json:"disabled"`
	CleanCardAuthorized bool              `json:"cleanCardAuthorized"`
	CleanCardEligible   bool              `json:"cleanCardEligible"`
	CreatedAt           string            `json:"createdAt"`
	LoginTheme          *loginThemeConfig `json:"loginTheme,omitempty"`
}

type storedConnector struct {
	ID              string
	Provider        string
	DisplayName     string
	Enabled         bool
	ClientID        string
	EncryptedSecret string
	SecretPreview   string
	Extra           map[string]string
	UpdatedAt       string
}

type connectorDTO struct {
	ID           string            `json:"id"`
	Provider     string            `json:"provider"`
	DisplayName  string            `json:"displayName"`
	Enabled      bool              `json:"enabled"`
	ClientID     string            `json:"clientId"`
	HasSecret    bool              `json:"hasSecret"`
	SecretMasked string            `json:"secretMasked"`
	Extra        map[string]string `json:"extra"`
	UpdatedAt    string            `json:"updatedAt"`
}

type userIdentityLink struct {
	ID            string `json:"id"`
	Provider      string `json:"provider"`
	ProviderLabel string `json:"providerLabel"`
	ProviderSub   string `json:"providerSub"`
	Email         string `json:"email"`
	LinkedAt      string `json:"linkedAt"`
}

type identityUser struct {
	ID             string             `json:"id"`
	Email          string             `json:"email"`
	EmailVerified  bool               `json:"emailVerified"`
	DisplayName    string             `json:"displayName"`
	Role           string             `json:"role"`
	Status         string             `json:"status"`
	PasswordAlgo   string             `json:"passwordAlgo"`
	PasswordHash   string             `json:"-"`
	TotpEnabled    bool               `json:"totpEnabled"`
	TotpSecretEnc  string             `json:"-"`
	RecoveryHashes string             `json:"-"`
	PasskeyCount   int                `json:"passkeyCount"`
	AllowedMethods *userAuthMethods   `json:"allowedMethods,omitempty"`
	Identities     []userIdentityLink `json:"identities"`
	CreatedAt      string             `json:"createdAt"`
	LastLoginAt    string             `json:"lastLoginAt"`
}

type storedWebhook struct {
	ID           string
	Name         string
	TargetURL    string
	Events       []string
	Enabled      bool
	SecretEnc    string
	SecretMasked string
	CreatedAt    string
}

type webhookDTO struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	TargetURL    string   `json:"targetUrl"`
	Events       []string `json:"events"`
	Enabled      bool     `json:"enabled"`
	SecretMasked string   `json:"secretMasked"`
	CreatedAt    string   `json:"createdAt"`
}

type webhookDeliveryLog struct {
	ID              string `json:"id"`
	WebhookID       string `json:"webhookId"`
	TargetURL       string `json:"targetUrl"`
	Event           string `json:"event"`
	UserEmail       string `json:"userEmail"`
	SignatureHeader string `json:"signatureHeader"`
	PayloadPreview  string `json:"payloadPreview"`
	Status          string `json:"status"`
	Timestamp       string `json:"timestamp"`
}

type memEntry struct {
	Value     string
	ExpiresAt time.Time
}

type authCodeRecord struct {
	ClientID      string
	RedirectURI   string
	CodeChallenge string
	Nonce         string
	Scope         string
	Sub           string
	Email         string
	EmailVerified bool
	Name          string
	Role          string
	Provider      string
	ExpiresAt     time.Time
}

type pendingAuthorizeRequest struct {
	ClientID        string `json:"clientId"`
	AppName         string `json:"appName"`
	RedirectURI     string `json:"redirectUri"`
	State           string `json:"state"`
	Nonce           string `json:"nonce"`
	CodeChallenge   string `json:"codeChallenge"`
	Scope           string `json:"scope"`
	Prompt          string `json:"prompt"`
	ForceLogin      bool   `json:"forceLogin,omitempty"`
	PrevSessionHash string `json:"prevSessionHash,omitempty"`
	CreatedAt       int64  `json:"createdAt"`
}

type deviceSessionRecord struct {
	DeviceCode      string
	UserCode        string
	VerificationURI string
	ClientID        string
	Status          string
	ApprovedEmail   string
	ExpiresAt       time.Time
}

type totpRecord struct {
	SecretEnc     string
	RecoveryCodes []string
}

type appServer struct {
	mu           sync.RWMutex
	cfgMgr       *config.Manager
	keys         *crypto.KeyManager
	certSource   string
	repo         *store.SQLRepository
	resilient    *cache.ResilientCache
	oidcProvider *oidc.Provider

	policy          authPolicyConfig
	backupCfg       backupSettings
	adminTokens     []adminApiToken
	aiHandoffTokens []aiHandoffToken
	aiHandoffRate   map[string]aiRateBucket
	platformTiers   []platformTierConfig
	platformUsers   []platformUser
	apps            []oauthApplication
	connectors      []storedConnector
	users           []identityUser
	passkeys        []storedPasskey
	webhooks        []storedWebhook
	webhookLogs     []webhookDeliveryLog
	sessions        map[string]authUser
	memCache        map[string]memEntry
	authCodes       map[string]authCodeRecord
	refreshToks     map[string]authCodeRecord
	deviceCodes     map[string]*deviceSessionRecord
	deviceByUser    map[string]string
	totpPending     map[string]totpRecord
	totpEnrolled    map[string]totpRecord
	loginFails      map[string]int
	lockUntil       map[string]time.Time
}

func NewRouter(cfgMgr *config.Manager, keys *crypto.KeyManager, certSources ...string) (http.Handler, func(), error) {
	certSource := "auto-generated self-signed (/data/certs/selfsigned.crt)"
	if len(certSources) > 0 && certSources[0] != "" {
		certSource = certSources[0]
	}

	s := &appServer{
		cfgMgr:     cfgMgr,
		keys:       keys,
		certSource: certSource,
		policy: authPolicyConfig{
			EnablePasswordArgon2id:   true,
			EnableEmailOtpMagicLink:  true,
			EnableTotp2fa:            true,
			EnablePasskeysWebAuthn:   true,
			EnableDeviceFlowRfc8628:  true,
			JitVerifiedEmailAutoLink: true,
			IpRateLimitPerMin:        60,
			LockoutThreshold:         5,
			CaptchaProvider:          "none",
			CaptchaSiteKey:           "",
			SessionTtlHours:          defaultGlobalSessionTtlHours,
		},
		backupCfg:       defaultBackupSettings(),
		platformTiers:   defaultPlatformTiers(),
		platformUsers:   make([]platformUser, 0),
		apps:            make([]oauthApplication, 0),
		connectors:      make([]storedConnector, 0),
		users:           make([]identityUser, 0),
		passkeys:        make([]storedPasskey, 0),
		webhooks:        make([]storedWebhook, 0),
		webhookLogs:     make([]webhookDeliveryLog, 0),
		sessions:        make(map[string]authUser),
		memCache:        make(map[string]memEntry),
		authCodes:       make(map[string]authCodeRecord),
		refreshToks:     make(map[string]authCodeRecord),
		deviceCodes:     make(map[string]*deviceSessionRecord),
		deviceByUser:    make(map[string]string),
		totpPending:     make(map[string]totpRecord),
		totpEnrolled:    make(map[string]totpRecord),
		loginFails:      make(map[string]int),
		lockUntil:       make(map[string]time.Time),
		aiHandoffTokens: make([]aiHandoffToken, 0),
		aiHandoffRate:   make(map[string]aiRateBucket),
	}
	s.connectors = s.defaultBuiltinConnectorsLocked()

	// Open SQLite/MySQL & ResilientCache if already initialized and restore all persisted data
	cfg := cfgMgr.Get()
	if cfg.Initialized {
		if repo, err := store.Open(cfg.Database.Driver, cfg.Database.DSN); err == nil {
			if migErr := repo.Migrate(context.Background()); migErr != nil {
				log.Printf("[WARN] database migration failed: %v", migErr)
			}
			s.repo = repo
			var rdb *redis.Client
			if cfg.Redis.Enabled && cfg.Redis.Addr != "" && !cfg.Redis.SimulatedDown {
				rdb = redis.NewClient(&redis.Options{
					Addr:     cfg.Redis.Addr,
					Password: cfg.Redis.Password,
					DB:       cfg.Redis.DB,
				})
			}
			s.resilient = cache.NewResilientCache(rdb, repo.DB(), repo.Driver())
			s.seedAndLoadDBLocked(context.Background())
		}
	}
	s.oidcProvider = oidc.NewProvider(cfg.IssuerURL, keys, s.resilient)

	stopBackupCh := make(chan struct{})
	s.startBackupScheduler(stopBackupCh)

	cleanup := func() {
		close(stopBackupCh)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.resilient != nil {
			_ = s.resilient.Close()
		}
		if s.repo != nil {
			_ = s.repo.Close()
		}
	}

	mux := http.NewServeMux()

	// Health & OIDC Protocol Endpoints
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /.well-known/openid-configuration", s.handleDiscovery)
	mux.HandleFunc("GET /.well-known/jwks.json", s.oidcProvider.JWKSHandler)
	mux.HandleFunc("GET /oauth/authorize", s.handleAuthorize)
	mux.HandleFunc("GET /oauth/authorize/resume", s.handleAuthorizeResume)
	mux.HandleFunc("POST /oauth/token", s.handleToken)
	mux.HandleFunc("POST /oauth/device_authorization", s.handleDeviceAuth)
	mux.HandleFunc("GET /oauth/userinfo", s.handleUserInfo)
	mux.HandleFunc("GET /oauth/logout", s.handleLogout)
	mux.HandleFunc("POST /oauth/logout", s.handleLogout)
	mux.HandleFunc("GET /oauth/social/{provider}/start", s.handleSocialStart)
	mux.HandleFunc("GET /oauth/callback/{provider}", s.handleSocialCallback)
	mux.HandleFunc("POST /oauth/callback/{provider}", s.handleSocialCallback)

	// Device Flow Approval (authenticated) & Poll
	mux.HandleFunc("POST /api/oauth/device/approve", s.requireAdmin(s.handleDeviceApprove))
	mux.HandleFunc("POST /api/oauth/device/poll", s.handleDevicePoll)

	// Setup Wizard (mutation routes are unmounted at boot when already initialized
	// and permanently return 404 immediately once CompleteSetup succeeds)
	mux.HandleFunc("GET /api/setup/status", s.handleSetupStatus)
	if !s.cfgMgr.Get().Initialized {
		mux.HandleFunc("POST /api/setup/test-db", s.requireUninitialized(s.handleTestDB))
		mux.HandleFunc("POST /api/setup/test-redis", s.requireUninitialized(s.handleTestRedis))
		mux.HandleFunc("POST /api/setup/complete", s.requireUninitialized(s.handleSetupComplete))
	}

	// Authentication & Passkey Flows
	mux.HandleFunc("POST /api/auth/login", s.handlePasswordLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleAdminLogout)
	mux.HandleFunc("GET /api/auth/social/pending", s.handleSocialPending)
	mux.HandleFunc("POST /api/auth/social/bind", s.handleSocialBind)
	mux.HandleFunc("POST /api/auth/social/register", s.handleSocialRegister)
	mux.HandleFunc("POST /api/auth/email-otp/send", s.handleSendEmailOTP)
	mux.HandleFunc("POST /api/auth/email-otp/verify", s.handleVerifyEmailOTP)
	mux.HandleFunc("POST /api/auth/passkey/challenge", s.handlePasskeyChallenge)
	mux.HandleFunc("POST /api/auth/passkey/authenticate", s.handlePasskeyAuth)
	mux.HandleFunc("GET /api/auth/passkey/credentials", s.requireAdmin(s.handleListPasskeys))
	mux.HandleFunc("POST /api/auth/passkey/register/options", s.requireAdmin(s.handlePasskeyRegisterOptions))
	mux.HandleFunc("POST /api/auth/passkey/register/verify", s.requireAdmin(s.handlePasskeyRegisterVerify))
	mux.HandleFunc("DELETE /api/auth/passkey/credentials/{id}", s.requireAdmin(s.handleDeletePasskey))
	mux.HandleFunc("POST /api/auth/totp/enroll", s.requireAdmin(s.handleTotpEnroll))
	mux.HandleFunc("POST /api/auth/totp/verify", s.requireAdmin(s.handleTotpVerify))
	mux.HandleFunc("GET /api/auth/me", s.requireConsoleAuth(s.handleAuthMe))

	// Commercial Platform Users & Tier Quotas (Super Admin Only — Separated from End-User Directory)
	mux.HandleFunc("GET /api/platform-tiers", s.requireAdmin(s.handleListPlatformTiers))
	mux.HandleFunc("PUT /api/platform-tiers", s.requireAdmin(s.handleUpdatePlatformTiers))
	mux.HandleFunc("GET /api/platform-users", s.requireAdmin(s.handleListPlatformUsers))
	mux.HandleFunc("POST /api/platform-users", s.requireAdmin(s.handleCreatePlatformUser))
	mux.HandleFunc("PUT /api/platform-users/{id}", s.requireAdmin(s.handleUpdatePlatformUser))
	mux.HandleFunc("POST /api/platform-users/{id}/password", s.requireAdmin(s.handleResetPlatformUserPassword))
	mux.HandleFunc("POST /api/platform-users/{id}/status", s.requireAdmin(s.handlePlatformUserStatus))
	mux.HandleFunc("DELETE /api/platform-users/{id}", s.requireAdmin(s.handleDeletePlatformUser))

	// Overview, Cache Failover, Issuer URL & Database Backups
	mux.HandleFunc("GET /api/system/overview", s.requireAdmin(s.handleOverview))
	mux.HandleFunc("PUT /api/system/issuer", s.requireAdmin(s.handleUpdateIssuerURL))
	mux.HandleFunc("POST /api/system/cache-sim", s.requireAdmin(s.handleCacheSim))
	mux.HandleFunc("GET /api/system/backups", s.requireAdmin(s.handleListBackups))
	mux.HandleFunc("PUT /api/system/backups/settings", s.requireAdmin(s.handleUpdateBackupSettings))
	mux.HandleFunc("POST /api/system/backups/now", s.requireAdmin(s.handleCreateBackupNow))
	mux.HandleFunc("GET /api/system/backups/{id}/download", s.requireAdmin(s.handleDownloadBackup))
	mux.HandleFunc("DELETE /api/system/backups/{id}", s.requireAdmin(s.handleDeleteBackup))

	// Applications CRUD, Lock, Disable & Per-Client Hosted Login Theme APIs (Tenant-Isolated & Quota-Enforced)
	mux.HandleFunc("GET /api/public/theme", s.handlePublicTheme)
	mux.HandleFunc("GET /api/applications", s.requireConsoleAuth(s.handleListApps))
	mux.HandleFunc("POST /api/applications", s.requireConsoleAuth(s.handleCreateApp))
	mux.HandleFunc("PUT /api/applications/{id}", s.requireConsoleAuth(s.handleUpdateApp))
	mux.HandleFunc("POST /api/applications/{id}/lock", s.requireConsoleAuth(s.handleToggleAppLock))
	mux.HandleFunc("POST /api/applications/{id}/disable", s.requireConsoleAuth(s.handleToggleAppDisable))
	mux.HandleFunc("POST /api/applications/{id}/clean-card", s.requireAdmin(s.handleToggleAppCleanCard))
	mux.HandleFunc("POST /api/applications/{id}/reset-secret", s.requireConsoleAuth(s.handleResetAppSecret))
	mux.HandleFunc("DELETE /api/applications/{id}", s.requireConsoleAuth(s.handleDeleteApp))
	mux.HandleFunc("GET /api/applications/{clientId}/theme", s.requireConsoleAuth(s.handleGetAppTheme))
	mux.HandleFunc("PUT /api/applications/{clientId}/theme", s.handleUpdateAppThemeAuth)
	mux.HandleFunc("POST /api/applications/{clientId}/ai-handoff-token", s.requireConsoleAuth(s.handleCreateAIHandoffToken))
	mux.HandleFunc("GET /api/applications/{clientId}/ai-handoff-tokens", s.requireConsoleAuth(s.handleListAIHandoffTokens))
	mux.HandleFunc("DELETE /api/applications/{clientId}/ai-handoff-token/{id}", s.requireConsoleAuth(s.handleRevokeAIHandoffToken))
	mux.HandleFunc("GET /api/ai/handoff/{token}", s.handleGetAIHandoffDoc)
	mux.HandleFunc("POST /api/ai/handoff/{token}/theme", s.handleSubmitAIHandoffTheme)
	mux.HandleFunc("PUT /api/ai/handoff/{token}/theme", s.handleSubmitAIHandoffTheme)

	// Social Connectors CRUD + Reorder + OIDC Auto-Discovery
	mux.HandleFunc("GET /api/connectors/public", s.handlePublicConnectors)
	mux.HandleFunc("GET /api/connectors", s.requireAdmin(s.handleListConnectors))
	mux.HandleFunc("POST /api/connectors/discover", s.requireAdmin(s.handleDiscoverConnectorOIDC))
	mux.HandleFunc("PUT /api/connectors/reorder", s.requireAdmin(s.handleReorderConnectors))
	mux.HandleFunc("PUT /api/connectors/{id}", s.requireAdmin(s.handleUpdateConnector))
	mux.HandleFunc("DELETE /api/connectors/{id}", s.requireAdmin(s.handleDeleteConnector))
	mux.HandleFunc("POST /api/connectors", s.requireAdmin(s.handleCreateConnector))

	// Identity Directory, User CRUD, Per-User Security Factors, JIT Linking & Account Ban Webhooks
	mux.HandleFunc("GET /api/users", s.requireAdmin(s.handleListUsers))
	mux.HandleFunc("POST /api/users", s.requireAdmin(s.handleCreateUser))
	mux.HandleFunc("PUT /api/users/{id}", s.requireAdmin(s.handleUpdateUser))
	mux.HandleFunc("PUT /api/users/{id}/factors", s.requireAdmin(s.handleUpdateUserFactors))
	mux.HandleFunc("POST /api/users/{id}/password", s.requireAdmin(s.handleResetUserPassword))
	mux.HandleFunc("DELETE /api/users/{id}/password", s.requireAdmin(s.handleDeleteUserPassword))
	mux.HandleFunc("POST /api/users/{id}/totp/enroll", s.requireAdmin(s.handleAdminTotpEnroll))
	mux.HandleFunc("POST /api/users/{id}/totp/verify", s.requireAdmin(s.handleAdminTotpVerify))
	mux.HandleFunc("DELETE /api/users/{id}/totp", s.requireAdmin(s.handleAdminTotpDisable))
	mux.HandleFunc("DELETE /api/users/{id}", s.requireAdmin(s.handleDeleteUser))
	mux.HandleFunc("DELETE /api/users/{id}/identities/{identId}", s.requireAdmin(s.handleDeleteUserIdentity))
	mux.HandleFunc("POST /api/users/jit-simulate", s.requireAdmin(s.handleSimulateJit))
	mux.HandleFunc("POST /api/users/{id}/status", s.requireAdmin(s.handleUserStatus))
	mux.HandleFunc("POST /api/webhooks", s.requireAdmin(s.handleCreateWebhook))
	mux.HandleFunc("DELETE /api/webhooks/{id}", s.requireAdmin(s.handleDeleteWebhook))

	// Security & Risk Policy
	mux.HandleFunc("GET /api/security/policy/public", s.handleGetPolicy)
	mux.HandleFunc("GET /api/security/policy", s.requireAdmin(s.handleGetPolicy))
	mux.HandleFunc("PUT /api/security/policy", s.requireAdmin(s.handleUpdatePolicy))
	mux.HandleFunc("POST /api/security/risk/test-bruteforce", s.requireAdmin(s.handleTestBruteForce))
	mux.HandleFunc("POST /api/security/signing-key/rotate", s.requireAdmin(s.handleRotateSigningKey))
	mux.HandleFunc("POST /api/security/signing-key/purge-retiring", s.requireAdmin(s.handlePurgeRetiringKeys))

	// Admin API Tokens (Personal Access Tokens) & MCP JSON-RPC 2.0 Server
	mux.HandleFunc("GET /api/admin/tokens", s.requireAdmin(s.handleListAdminTokens))
	mux.HandleFunc("POST /api/admin/tokens", s.requireAdmin(s.handleCreateAdminToken))
	mux.HandleFunc("DELETE /api/admin/tokens/{id}", s.requireAdmin(s.handleDeleteAdminToken))
	mux.HandleFunc("GET /api/mcp", s.requireAdmin(s.handleMCPInfo))
	mux.HandleFunc("POST /api/mcp", s.requireAdmin(s.handleMCPRequest))

	// Embedded React SPA with pre-compressed immutable assets & zero-round-trip HTML bootstrap
	subFS, err := fs.Sub(web.DistFS, "dist")
	if err == nil {
		assetCache := newStaticAssetCache(subFS)
		indexBytes, _ := fs.ReadFile(subFS, "index.html")
		serveBootHTML := func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store, private")
			_, _ = w.Write(injectBootScript(indexBytes, s.buildPublicBootPayload(r)))
		}
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
			if clean == "" || clean == "." || clean == "index.html" {
				serveBootHTML(w, r)
				return
			}
			if info, statErr := fs.Stat(subFS, clean); statErr == nil && !info.IsDir() {
				if assetCache.serve(w, r, clean) {
					return
				}
			}
			serveBootHTML(w, r)
		})
	}

	wrapped := gzipMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[PANIC] %s %s: %v", r.Method, r.URL.Path, rec)
				writeJSON(w, http.StatusInternalServerError, map[string]any{
					"error":   "internal_server_error",
					"message": "Internal server error while processing request.",
				})
			}
		}()
		mux.ServeHTTP(w, r)
	}))

	return wrapped, cleanup, nil
}

// ============================================================================
// Helpers
// ============================================================================

func extractHostName(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return ""
	}
	if parsedHost, _, err := net.SplitHostPort(h); err == nil {
		h = parsedHost
	}
	return strings.Trim(h, "[]")
}

func isLocalHostName(host string) bool {
	h := extractHostName(host)
	if h == "" {
		return true
	}
	return h == "localhost" || h == "127.0.0.1" || h == "::1" || h == "0.0.0.0" || strings.HasSuffix(h, ".localhost")
}

func isPublicDomainHost(host string) bool {
	h := extractHostName(host)
	if h == "" || isLocalHostName(h) {
		return false
	}
	if ip := net.ParseIP(h); ip != nil {
		return !ip.IsLoopback() && !ip.IsPrivate() && !ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() && !ip.IsUnspecified()
	}
	return strings.Contains(h, ".")
}

func detectRequestHost(r *http.Request) string {
	for _, hdr := range []string{"X-Forwarded-Host", "X-Original-Host"} {
		if val := strings.TrimSpace(r.Header.Get(hdr)); val != "" {
			if idx := strings.Index(val, ","); idx != -1 {
				val = strings.TrimSpace(val[:idx])
			}
			if val != "" {
				return val
			}
		}
	}
	if fwd := r.Header.Get("Forwarded"); fwd != "" {
		for _, part := range strings.Split(fwd, ";") {
			p := strings.TrimSpace(part)
			if len(p) > 5 && strings.EqualFold(p[:5], "host=") {
				h := strings.Trim(strings.TrimSpace(p[5:]), `"`)
				if idx := strings.Index(h, ","); idx != -1 {
					h = strings.TrimSpace(h[:idx])
				}
				if h != "" {
					return h
				}
			}
		}
	}
	return strings.TrimSpace(r.Host)
}

// detectRequestScheme accurately detects HTTPS behind Nginx, Caddy, Traefik, Cloudflare, 1Panel, BaoTa, Lucky, or multi-hop reverse proxies.
func detectRequestScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	for _, hdr := range []string{"X-Forwarded-Proto", "X-Forwarded-Scheme", "X-Scheme", "X-Original-Proto", "X-Url-Scheme"} {
		if val := strings.TrimSpace(r.Header.Get(hdr)); val != "" {
			for _, part := range strings.Split(val, ",") {
				if strings.EqualFold(strings.TrimSpace(part), "https") {
					return "https"
				}
			}
		}
	}
	if fwd := strings.ToLower(r.Header.Get("Forwarded")); strings.Contains(fwd, "proto=https") {
		return "https"
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Ssl")), "on") ||
		strings.EqualFold(strings.TrimSpace(r.Header.Get("Front-End-Https")), "on") {
		return "https"
	}
	if xfpPort := strings.TrimSpace(r.Header.Get("X-Forwarded-Port")); xfpPort != "" {
		if idx := strings.Index(xfpPort, ","); idx != -1 {
			xfpPort = strings.TrimSpace(xfpPort[:idx])
		}
		if xfpPort == "443" {
			return "https"
		}
	}
	if cfv := strings.ToLower(r.Header.Get("CF-Visitor")); strings.Contains(cfv, `"https"`) {
		return "https"
	}
	// Fallback for reverse proxies that omit X-Forwarded-Proto: inspect Origin / Referer sent by HTTPS browsers.
	reqHostName := extractHostName(detectRequestHost(r))
	for _, hdr := range []string{"Origin", "Referer"} {
		if raw := strings.TrimSpace(r.Header.Get(hdr)); raw != "" {
			if parsed, err := url.Parse(raw); err == nil && strings.EqualFold(parsed.Scheme, "https") {
				parsedHostName := extractHostName(parsed.Host)
				if reqHostName == "" || isLocalHostName(reqHostName) || strings.EqualFold(parsedHostName, reqHostName) {
					return "https"
				}
			}
		}
	}
	return "http"
}

func (s *appServer) getIssuer(r *http.Request) string {
	cfg := s.cfgMgr.Get()
	reqScheme := detectRequestScheme(r)
	reqHost := detectRequestHost(r)
	reqHostName := extractHostName(reqHost)

	// 1. Explicit environment variable always takes precedence when set by operator.
	envIssuer := strings.TrimRight(strings.TrimSpace(defaultStr(
		os.Getenv("WIMOTEK_ISSUER_URL"),
		defaultStr(os.Getenv("ISSUER_URL"), os.Getenv("PUBLIC_URL")),
	)), "/")
	if envIssuer != "" {
		if u, err := url.Parse(envIssuer); err == nil && u.Host != "" && !isLocalHostName(u.Host) {
			return envIssuer
		}
	}

	configured := strings.TrimRight(strings.TrimSpace(cfg.IssuerURL), "/")
	var configuredURL *url.URL
	if configured != "" {
		if u, err := url.Parse(configured); err == nil && u.Host != "" && !isLocalHostName(u.Host) {
			configuredURL = u
		}
	}

	// 2. If admin explicitly locked a custom Issuer URL, respect it (still upgrading http->https on same-host HTTPS requests).
	if cfg.IssuerLocked && configuredURL != nil {
		if strings.EqualFold(configuredURL.Scheme, "http") && reqScheme == "https" &&
			(reqHostName == "" || isLocalHostName(reqHostName) || strings.EqualFold(extractHostName(configuredURL.Host), reqHostName)) {
			uCopy := *configuredURL
			uCopy.Scheme = "https"
			if uCopy.Port() == "80" {
				uCopy.Host = uCopy.Hostname()
			}
			return strings.TrimRight(uCopy.String(), "/")
		}
		return configured
	}

	// 3. Auto-detect mode (default for fresh installs and legacy config.json without issuer_locked):
	// Follow the incoming public domain & scheme from reverse proxy headers so changing domains (e.g. ca -> auth) works immediately.
	if isPublicDomainHost(reqHost) {
		effectiveScheme := reqScheme
		// Preserve HTTPS if config.json already stored https:// for this exact same hostname (e.g. OAuth callback without X-Forwarded-Proto).
		if effectiveScheme == "http" && configuredURL != nil &&
			strings.EqualFold(configuredURL.Scheme, "https") &&
			strings.EqualFold(extractHostName(configuredURL.Host), reqHostName) {
			effectiveScheme = "https"
		}
		cleanHost := reqHost
		if effectiveScheme == "https" {
			if hostOnly, port, err := net.SplitHostPort(cleanHost); err == nil && port == "80" {
				cleanHost = hostOnly
			}
		}
		return fmt.Sprintf("%s://%s", effectiveScheme, cleanHost)
	}

	// 4. For internal/localhost requests (e.g. container-to-container calls), fall back to saved non-local IssuerURL if present.
	if configuredURL != nil {
		if strings.EqualFold(configuredURL.Scheme, "http") && reqScheme == "https" {
			uCopy := *configuredURL
			uCopy.Scheme = "https"
			if uCopy.Port() == "80" {
				uCopy.Host = uCopy.Hostname()
			}
			return strings.TrimRight(uCopy.String(), "/")
		}
		return configured
	}

	if reqHost == "" {
		return "http://localhost:8080"
	}
	if reqScheme == "https" {
		if hostOnly, port, err := net.SplitHostPort(reqHost); err == nil && port == "80" {
			reqHost = hostOnly
		}
	}
	return fmt.Sprintf("%s://%s", reqScheme, reqHost)
}

func (s *appServer) activeCacheModeLocked() string {
	cfg := s.cfgMgr.Get()
	if cfg.Redis.Enabled && !cfg.Redis.SimulatedDown {
		if s.resilient != nil {
			return s.resilient.Mode()
		}
		return "redis"
	}
	return "sql_fallback"
}

func (s *appServer) buildConfigPayloadLocked(r *http.Request) apiConfigPayload {
	cfg := s.cfgMgr.Get()
	return apiConfigPayload{
		Initialized:         cfg.Initialized,
		DBDriver:            cfg.Database.Driver,
		DBDsn:               cfg.Database.DSN,
		SQLiteWalEnabled:    true,
		SQLiteBusyTimeoutMs: 5000,
		SQLiteMaxWriteConns: 1,
		RedisEnabled:        cfg.Redis.Enabled,
		RedisAddr:           cfg.Redis.Addr,
		RedisSimulatedDown:  cfg.Redis.SimulatedDown,
		ActiveCacheMode:     s.activeCacheModeLocked(),
		IssuerURL:           s.getIssuer(r),
		ConfiguredIssuerURL: cfg.IssuerURL,
		IssuerLocked:        cfg.IssuerLocked,
		AdminEmail:          cfg.AdminEmail,
		TLSSource:           s.certSource,
	}
}

func (s *appServer) cacheStatsLocked() map[string]any {
	mode := s.activeCacheModeLocked()
	count := len(s.memCache)
	if mode == "redis" {
		return map[string]any{"mode": mode, "redisKeys": count, "sqlFallbackKeys": 0}
	}
	return map[string]any{"mode": mode, "redisKeys": 0, "sqlFallbackKeys": count}
}

func (s *appServer) cacheSetLocked(key, val string, ttl time.Duration) {
	s.memCache[key] = memEntry{Value: val, ExpiresAt: time.Now().Add(ttl)}
	if s.resilient != nil {
		_ = s.resilient.Set(context.Background(), key, val, ttl)
	}
}

func (s *appServer) cacheGetLocked(key string) (string, bool) {
	if e, ok := s.memCache[key]; ok {
		if time.Now().Before(e.ExpiresAt) {
			return e.Value, true
		}
		delete(s.memCache, key)
	}
	if s.resilient != nil {
		if val, err := s.resilient.Get(context.Background(), key); err == nil {
			return val, true
		}
	}
	return "", false
}

func (s *appServer) cacheDeleteLocked(key string) {
	delete(s.memCache, key)
	if s.resilient != nil {
		_ = s.resilient.Delete(context.Background(), key)
	}
}

func (s *appServer) serializeConnectorsLocked() []connectorDTO {
	out := make([]connectorDTO, 0, len(s.connectors))
	for _, c := range s.connectors {
		out = append(out, connectorDTO{
			ID:           c.ID,
			Provider:     c.Provider,
			DisplayName:  c.DisplayName,
			Enabled:      c.Enabled,
			ClientID:     c.ClientID,
			HasSecret:    c.EncryptedSecret != "",
			SecretMasked: c.SecretPreview,
			Extra:        c.Extra,
			UpdatedAt:    c.UpdatedAt,
		})
	}
	return out
}

func (s *appServer) serializeWebhooksLocked() []webhookDTO {
	out := make([]webhookDTO, 0, len(s.webhooks))
	for _, wh := range s.webhooks {
		out = append(out, webhookDTO{
			ID:           wh.ID,
			Name:         wh.Name,
			TargetURL:    wh.TargetURL,
			Events:       wh.Events,
			Enabled:      wh.Enabled,
			SecretMasked: wh.SecretMasked,
			CreatedAt:    wh.CreatedAt,
		})
	}
	return out
}

func (s *appServer) signJWT(claims jwt.MapClaims) (string, error) {
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = s.keys.KeyID()
	return tok.SignedString(s.keys.PrivateKey())
}

func (s *appServer) verifyJWT(tokenStr string) (jwt.MapClaims, bool) {
	parsed, err := jwt.Parse(tokenStr, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodRSA); !ok {
			return nil, fmt.Errorf("unexpected signing method")
		}
		kid, _ := t.Header["kid"].(string)
		pub := s.keys.PublicKeyByID(kid)
		if pub == nil {
			return nil, fmt.Errorf("unknown or revoked signing key")
		}
		return pub, nil
	})
	if err != nil || !parsed.Valid {
		return nil, false
	}
	claims, ok := parsed.Claims.(jwt.MapClaims)
	return claims, ok
}

func (s *appServer) resolveOrLinkIdentityLocked(provider, providerLabel, providerSub, email, displayName string, emailVerified bool) (string, identityUser) {
	normEmail := strings.ToLower(strings.TrimSpace(email))
	nowISO := time.Now().UTC().Format(time.RFC3339)

	// 1. Exact provider + sub match
	for i := range s.users {
		for _, ident := range s.users[i].Identities {
			if ident.Provider == provider && ident.ProviderSub == providerSub {
				s.users[i].LastLoginAt = nowISO
				s.persistUserLocked(s.users[i])
				return "matched_existing_identity", s.users[i]
			}
		}
	}

	// 2. Smooth linking by verified email onto existing legacy account
	if s.policy.JitVerifiedEmailAutoLink && emailVerified && normEmail != "" {
		for i := range s.users {
			if strings.ToLower(s.users[i].Email) == normEmail && s.users[i].EmailVerified {
				newIdent := userIdentityLink{
					ID:            "ident_" + randomHex(4),
					Provider:      provider,
					ProviderLabel: providerLabel,
					ProviderSub:   providerSub,
					Email:         normEmail,
					LinkedAt:      nowISO,
				}
				s.users[i].Identities = append(s.users[i].Identities, newIdent)
				s.users[i].LastLoginAt = nowISO
				s.persistUserLocked(s.users[i])
				s.persistIdentityLocked(s.users[i].ID, newIdent)
				return "linked_existing_verified_email", s.users[i]
			}
		}
	}

	// 3. JIT provision new lightweight identity (never escalates to super_admin)
	if displayName == "" {
		displayName = strings.Split(normEmail, "@")[0]
	}
	newIdent := userIdentityLink{
		ID:            "ident_" + randomHex(4),
		Provider:      provider,
		ProviderLabel: providerLabel,
		ProviderSub:   providerSub,
		Email:         normEmail,
		LinkedAt:      nowISO,
	}
	newUser := identityUser{
		ID:            "usr_" + randomHex(4),
		Email:         normEmail,
		EmailVerified: emailVerified,
		DisplayName:   displayName,
		Role:          "member",
		Status:        "active",
		PasswordAlgo:  "none",
		TotpEnabled:   false,
		PasskeyCount:  0,
		Identities:    []userIdentityLink{newIdent},
		CreatedAt:     nowISO,
		LastLoginAt:   nowISO,
	}
	s.users = append([]identityUser{newUser}, s.users...)
	s.persistUserLocked(newUser)
	s.persistIdentityLocked(newUser.ID, newIdent)
	return "provisioned_new_user", newUser
}

func (s *appServer) issueSessionForUserLocked(r *http.Request, matched identityUser, clientID, providerLabel, authMethod, jitAction string) map[string]any {
	started := time.Now()
	issuer := s.getIssuer(r)
	if clientID == "" && len(s.apps) > 0 {
		clientID = s.apps[0].ClientID
	}

	verifier := randomHex(24)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	code := "wm_code_" + randomHex(10)
	nonce := randomHex(8)
	now := time.Now()

	role := matched.Role
	if role != "super_admin" {
		role = "member"
	}

	idClaims := jwt.MapClaims{
		"iss":            issuer,
		"sub":            matched.ID,
		"aud":            clientID,
		"nonce":          nonce,
		"email":          matched.Email,
		"email_verified": matched.EmailVerified,
		"name":           matched.DisplayName,
		"role":           role,
		"provider":       providerLabel,
		"amr":            []string{authMethod},
		"iat":            now.Unix(),
		"exp":            now.Add(1 * time.Hour).Unix(),
	}
	idToken, _ := s.signJWT(idClaims)
	accessToken, _ := s.signJWT(jwt.MapClaims{
		"iss":      issuer,
		"sub":      matched.ID,
		"aud":      clientID,
		"scope":    "openid profile email",
		"email":    matched.Email,
		"name":     matched.DisplayName,
		"role":     role,
		"provider": providerLabel,
		"iat":      now.Unix(),
		"exp":      now.Add(1 * time.Hour).Unix(),
	})

	u := authUser{
		Sub:      matched.ID,
		Email:    matched.Email,
		Name:     matched.DisplayName,
		Role:     role,
		Provider: providerLabel,
	}
	sessionTok := "wm_sess_" + randomHex(18)
	s.persistSessionForClientLocked(sessionTok, u, clientID)

	elapsed := time.Since(started).Milliseconds()
	if elapsed < 1 {
		elapsed = 1
	}

	return map[string]any{
		"user":         u,
		"sessionToken": sessionTok,
		"config":       s.buildConfigPayloadLocked(r),
		"trace": map[string]any{
			"clientId":          clientID,
			"provider":          providerLabel,
			"authMethod":        authMethod,
			"jitAction":         jitAction,
			"codeChallenge":     challenge,
			"authorizationCode": code,
			"cacheBackendUsed":  s.activeCacheModeLocked(),
			"idToken":           idToken,
			"accessToken":       accessToken,
			"decodedIdToken": map[string]any{
				"header":            map[string]any{"alg": "RS256", "typ": "JWT", "kid": s.keys.KeyID()},
				"payload":           idClaims,
				"signatureVerified": true,
			},
			"userInfo": map[string]any{
				"sub":            matched.ID,
				"email":          matched.Email,
				"email_verified": matched.EmailVerified,
				"name":           matched.DisplayName,
				"role":           role,
				"provider":       providerLabel,
			},
			"elapsedMs": elapsed,
		},
	}
}

func (s *appServer) issueLiveTraceLocked(r *http.Request, clientID, email, name, providerKey, providerLabel, authMethod string) map[string]any {
	jitAction, matched := s.resolveOrLinkIdentityLocked(providerKey, providerLabel, providerKey+"_"+randomHex(4), email, name, true)
	return s.issueSessionForUserLocked(r, matched, clientID, providerLabel, authMethod, jitAction)
}

func (s *appServer) requireUninitialized(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.cfgMgr.Get().Initialized {
			writeJSON(w, http.StatusNotFound, map[string]any{
				"error":   "not_found",
				"message": "Setup wizard is permanently locked and disabled after installation.",
			})
			return
		}
		next(w, r)
	}
}

func (s *appServer) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return s.requireConsoleAuth(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		u, ok, active := s.resolveConsoleActorLocked(r)
		s.mu.Unlock()
		if !ok || !active || u.Role != "super_admin" {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden", "message": "System administrator privileges are required."})
			return
		}
		next(w, r)
	})
}

// ============================================================================
// Standard OIDC / OAuth 2.0 Handlers
// ============================================================================

func (s *appServer) handleDiscovery(w http.ResponseWriter, r *http.Request) {
	issuer := s.getIssuer(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                issuer,
		"authorization_endpoint":                issuer + "/oauth/authorize",
		"token_endpoint":                        issuer + "/oauth/token",
		"device_authorization_endpoint":         issuer + "/oauth/device_authorization",
		"userinfo_endpoint":                     issuer + "/oauth/userinfo",
		"end_session_endpoint":                  issuer + "/oauth/logout",
		"jwks_uri":                              issuer + "/.well-known/jwks.json",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"S256"},
		"scopes_supported":                      []string{"openid", "profile", "email", "offline_access"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token", "urn:ietf:params:oauth:grant-type:device_code"},
	})
}

func (s *appServer) resolveActiveBrowserSessionLocked(r *http.Request) (authUser, bool, bool) {
	tok, fromCookie := extractSessionToken(r)
	if tok == "" || strings.HasPrefix(tok, "wmk_pat_") {
		return authUser{}, false, false
	}
	u, ok := s.resolveSessionLocked(tok)
	if !ok {
		return authUser{}, false, fromCookie
	}
	if len(s.users) > 0 {
		found := false
		for _, usr := range s.users {
			if usr.ID == u.Sub {
				found = true
				if usr.Status != "active" {
					delete(s.sessions, tok)
					if s.repo != nil {
						_ = s.repo.DeleteSession(r.Context(), tok)
					}
					return authUser{}, false, fromCookie
				}
				u.Email = usr.Email
				u.Name = defaultStr(usr.DisplayName, usr.Email)
				if usr.Role == "super_admin" {
					u.Role = "super_admin"
				} else {
					u.Role = "member"
				}
				break
			}
		}
		if !found {
			for _, pu := range s.platformUsers {
				if pu.ID == u.Sub {
					if pu.Status != "active" {
						delete(s.sessions, tok)
						if s.repo != nil {
							_ = s.repo.DeleteSession(r.Context(), tok)
						}
						return authUser{}, false, fromCookie
					}
					u.Email = pu.Email
					u.Name = defaultStr(pu.DisplayName, pu.Email)
					u.Role = pu.Role
					return u, true, false
				}
			}
			delete(s.sessions, tok)
			if s.repo != nil {
				_ = s.repo.DeleteSession(r.Context(), tok)
			}
			return authUser{}, false, fromCookie
		}
	}
	return u, true, false
}

func (s *appServer) issueAuthorizationCodeRedirectLocked(
	w http.ResponseWriter,
	r *http.Request,
	clientID, redirectURI, challenge, nonce, scope, state string,
	u authUser,
) {
	emailVerified := true
	for _, usr := range s.users {
		if usr.ID == u.Sub {
			emailVerified = usr.EmailVerified
			break
		}
	}
	role := u.Role
	if role != "super_admin" {
		role = "member"
	}
	code := "wm_code_" + randomHex(18)
	s.authCodes[code] = authCodeRecord{
		ClientID:      clientID,
		RedirectURI:   redirectURI,
		CodeChallenge: challenge,
		Nonce:         nonce,
		Scope:         defaultStr(scope, "openid profile email"),
		Sub:           u.Sub,
		Email:         u.Email,
		EmailVerified: emailVerified,
		Name:          defaultStr(u.Name, u.Email),
		Role:          role,
		Provider:      defaultStr(u.Provider, "local_session"),
		ExpiresAt:     time.Now().Add(5 * time.Minute),
	}

	target, _ := url.Parse(redirectURI)
	params := target.Query()
	params.Set("code", code)
	if state != "" {
		params.Set("state", state)
	}
	target.RawQuery = params.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}

func validateAuthorizePKCE(requirePkce bool, challenge, method string) (string, string, bool) {
	c := strings.TrimSpace(challenge)
	m := strings.TrimSpace(method)
	if requirePkce {
		if m != "S256" || c == "" {
			return "", "PKCE S256 code_challenge is required", false
		}
		return c, "", true
	}
	if c == "" && m == "" {
		return "", "", true
	}
	if m != "S256" || c == "" {
		return "", "Only PKCE S256 is supported when code_challenge is provided", false
	}
	return c, "", true
}

func validateTokenPKCE(requirePkce bool, expectedChallenge, verifier string) (string, bool) {
	c := strings.TrimSpace(expectedChallenge)
	v := strings.TrimSpace(verifier)
	if requirePkce || c != "" {
		if !oidc.VerifyPKCES256(v, c) {
			return "PKCE S256 verification failed", false
		}
		return "", true
	}
	if v != "" {
		return "Unexpected code_verifier for authorization code without PKCE challenge", false
	}
	return "", true
}

func (s *appServer) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, private")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	w.Header().Add("Vary", "Cookie")

	q := r.URL.Query()
	responseType := strings.TrimSpace(q.Get("response_type"))
	if responseType != "" && responseType != "code" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported_response_type", "error_description": "Only response_type=code is supported"})
		return
	}
	clientID := strings.TrimSpace(q.Get("client_id"))
	redirectURI := strings.TrimSpace(q.Get("redirect_uri"))
	state := q.Get("state")
	challenge := strings.TrimSpace(q.Get("code_challenge"))
	method := strings.TrimSpace(q.Get("code_challenge_method"))
	nonce := q.Get("nonce")
	scope := defaultStr(strings.TrimSpace(q.Get("scope")), "openid profile email")
	prompt := strings.ToLower(strings.TrimSpace(q.Get("prompt")))
	maxAge := strings.TrimSpace(q.Get("max_age"))

	s.mu.Lock()
	defer s.mu.Unlock()

	var matchedApp *oauthApplication
	for i := range s.apps {
		if s.apps[i].ClientID == clientID {
			matchedApp = &s.apps[i]
			break
		}
	}
	if matchedApp == nil || !isAllowedRedirect(redirectURI, matchedApp.RedirectUris) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request", "error_description": "Invalid client_id or redirect_uri"})
		return
	}
	if matchedApp.Disabled {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "access_denied", "error_description": "This OAuth application is currently disabled by an administrator"})
		return
	}
	validatedChallenge, pkceErrDesc, pkceOK := validateAuthorizePKCE(matchedApp.RequirePkce, challenge, method)
	if !pkceOK {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request", "error_description": pkceErrDesc})
		return
	}
	challenge = validatedChallenge

	u, authed, clearCookie := s.resolveActiveBrowserSessionLocked(r)
	if clearCookie {
		s.clearSessionCookie(w, r)
	}

	sessionFresh := authed && s.isSessionFreshForAppLocked(u.AuthTime, matchedApp, maxAge)
	forceLogin := prompt == "login" || maxAge == "0" || (authed && !sessionFresh)
	if !authed || forceLogin {
		if (!authed || !sessionFresh) && prompt == "none" {
			target, _ := url.Parse(redirectURI)
			params := target.Query()
			params.Set("error", "login_required")
			if state != "" {
				params.Set("state", state)
			}
			target.RawQuery = params.Encode()
			http.Redirect(w, r, target.String(), http.StatusFound)
			return
		}

		prevHash := ""
		if forceLogin && authed {
			if curTok, _ := extractSessionToken(r); curTok != "" {
				sum := sha256.Sum256([]byte(curTok))
				prevHash = hex.EncodeToString(sum[:])
			}
		}

		reqID := "wm_ar_" + randomHex(18)
		pendingBytes, _ := json.Marshal(pendingAuthorizeRequest{
			ClientID:        matchedApp.ClientID,
			AppName:         matchedApp.Name,
			RedirectURI:     redirectURI,
			State:           state,
			Nonce:           nonce,
			CodeChallenge:   challenge,
			Scope:           scope,
			Prompt:          prompt,
			ForceLogin:      forceLogin,
			PrevSessionHash: prevHash,
			CreatedAt:       time.Now().UTC().Unix(),
		})
		s.cacheSetLocked("oauth_req:"+reqID, string(pendingBytes), 10*time.Minute)

		loginURL := "/?client_id=" + url.QueryEscape(matchedApp.ClientID) + "&auth_req=" + url.QueryEscape(reqID)
		http.Redirect(w, r, loginURL, http.StatusFound)
		return
	}

	s.issueAuthorizationCodeRedirectLocked(w, r, matchedApp.ClientID, redirectURI, challenge, nonce, scope, state, u)
}

func (s *appServer) handleAuthorizeResume(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, private")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	w.Header().Add("Vary", "Cookie")

	reqID := strings.TrimSpace(r.URL.Query().Get("auth_req"))
	if reqID == "" || !strings.HasPrefix(reqID, "wm_ar_") {
		http.Redirect(w, r, "/?auth_error="+url.QueryEscape("Invalid or missing authorization request."), http.StatusFound)
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	raw, ok := s.cacheGetLocked("oauth_req:" + reqID)
	if !ok {
		http.Redirect(w, r, "/?auth_error="+url.QueryEscape("Authorization request expired or already completed. Please sign in again."), http.StatusFound)
		return
	}
	var pending pendingAuthorizeRequest
	if err := json.Unmarshal([]byte(raw), &pending); err != nil {
		s.cacheDeleteLocked("oauth_req:" + reqID)
		http.Redirect(w, r, "/?auth_error="+url.QueryEscape("Corrupted authorization request state."), http.StatusFound)
		return
	}

	u, authed, clearCookie := s.resolveActiveBrowserSessionLocked(r)
	if clearCookie {
		s.clearSessionCookie(w, r)
	}
	reauthNeeded := false
	if authed && pending.ForceLogin && pending.PrevSessionHash != "" {
		if curTok, _ := extractSessionToken(r); curTok != "" {
			sum := sha256.Sum256([]byte(curTok))
			if hex.EncodeToString(sum[:]) == pending.PrevSessionHash {
				reauthNeeded = true
			}
		}
	}
	if !authed || reauthNeeded {
		loginURL := "/?client_id=" + url.QueryEscape(pending.ClientID) + "&auth_req=" + url.QueryEscape(reqID)
		http.Redirect(w, r, loginURL, http.StatusFound)
		return
	}

	// Consume the authorization transaction (one-time use)
	s.cacheDeleteLocked("oauth_req:" + reqID)

	var matchedApp *oauthApplication
	for i := range s.apps {
		if s.apps[i].ClientID == pending.ClientID {
			matchedApp = &s.apps[i]
			break
		}
	}
	if matchedApp == nil || matchedApp.Disabled || !isAllowedRedirect(pending.RedirectURI, matchedApp.RedirectUris) {
		http.Redirect(w, r, "/?auth_error="+url.QueryEscape("OAuth application is unavailable, disabled, or redirect URI is no longer permitted."), http.StatusFound)
		return
	}
	if matchedApp.RequirePkce && strings.TrimSpace(pending.CodeChallenge) == "" {
		http.Redirect(w, r, "/?auth_error="+url.QueryEscape("PKCE S256 is required for this application. Please sign in again."), http.StatusFound)
		return
	}

	s.issueAuthorizationCodeRedirectLocked(w, r, matchedApp.ClientID, pending.RedirectURI, pending.CodeChallenge, pending.Nonce, pending.Scope, pending.State, u)
}

func (s *appServer) handleToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, private")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	w.Header().Add("Vary", "Authorization")

	var body struct {
		GrantType    string `json:"grant_type"`
		Code         string `json:"code"`
		RedirectURI  string `json:"redirect_uri"`
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		CodeVerifier string `json:"code_verifier"`
		RefreshToken string `json:"refresh_token"`
		DeviceCode   string `json:"device_code"`
	}
	if strings.Contains(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		_ = r.ParseForm()
		body.GrantType = r.FormValue("grant_type")
		body.Code = r.FormValue("code")
		body.RedirectURI = r.FormValue("redirect_uri")
		body.ClientID = r.FormValue("client_id")
		body.ClientSecret = r.FormValue("client_secret")
		body.CodeVerifier = r.FormValue("code_verifier")
		body.RefreshToken = r.FormValue("refresh_token")
		body.DeviceCode = r.FormValue("device_code")
	} else {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	if basicID, basicSecret, ok := r.BasicAuth(); ok {
		if body.ClientID == "" {
			body.ClientID = basicID
		}
		if body.ClientSecret == "" {
			body.ClientSecret = basicSecret
		}
	}

	issuer := s.getIssuer(r)
	now := time.Now()

	s.mu.Lock()
	defer s.mu.Unlock()

	isUserActiveLocked := func(sub string) bool {
		if len(s.users) == 0 {
			return true
		}
		for _, usr := range s.users {
			if usr.ID == sub {
				return usr.Status == "active"
			}
		}
		return false
	}

	if body.GrantType == "refresh_token" {
		rec, ok := s.refreshToks[body.RefreshToken]
		if !ok {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
			return
		}
		if !rec.ExpiresAt.IsZero() && now.After(rec.ExpiresAt) {
			delete(s.refreshToks, body.RefreshToken)
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant", "error_description": "Refresh token expired"})
			return
		}
		if body.ClientID != "" && body.ClientID != rec.ClientID {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_client"})
			return
		}
		var rtApp *oauthApplication
		for i := range s.apps {
			if s.apps[i].ClientID == rec.ClientID {
				rtApp = &s.apps[i]
				if s.apps[i].ClientSecret != "" && body.ClientSecret != "" &&
					subtle.ConstantTimeCompare([]byte(s.apps[i].ClientSecret), []byte(body.ClientSecret)) != 1 {
					writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_client"})
					return
				}
				if s.apps[i].Disabled {
					writeJSON(w, http.StatusForbidden, map[string]any{"error": "access_denied", "error_description": "This OAuth application is currently disabled"})
					return
				}
				break
			}
		}
		if !isUserActiveLocked(rec.Sub) {
			delete(s.refreshToks, body.RefreshToken)
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "access_denied", "error_description": "User account is suspended or unavailable"})
			return
		}
		delete(s.refreshToks, body.RefreshToken)
		nextRT := "wm_rt_" + randomHex(14)
		ttlHours := s.effectiveAppSessionTtlHoursLocked(rtApp)
		rec.ExpiresAt = now.Add(time.Duration(ttlHours) * time.Hour)
		s.refreshToks[nextRT] = rec
		at, _ := s.signJWT(jwt.MapClaims{"iss": issuer, "sub": rec.Sub, "aud": rec.ClientID, "scope": rec.Scope, "email": rec.Email, "name": rec.Name, "role": defaultStr(rec.Role, "member"), "provider": rec.Provider, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})
		idt, _ := s.signJWT(jwt.MapClaims{"iss": issuer, "sub": rec.Sub, "aud": rec.ClientID, "email": rec.Email, "email_verified": rec.EmailVerified, "name": rec.Name, "role": defaultStr(rec.Role, "member"), "provider": rec.Provider, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})
		writeJSON(w, http.StatusOK, map[string]any{"token_type": "Bearer", "expires_in": 3600, "access_token": at, "refresh_token": nextRT, "id_token": idt, "scope": rec.Scope})
		return
	}

	if body.GrantType == "urn:ietf:params:oauth:grant-type:device_code" {
		sess, ok := s.deviceCodes[body.DeviceCode]
		if !ok || time.Now().After(sess.ExpiresAt) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "expired_token"})
			return
		}
		if sess.Status != "approved" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "authorization_pending"})
			return
		}
		for i := range s.apps {
			if s.apps[i].ClientID == sess.ClientID && s.apps[i].Disabled {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "access_denied", "error_description": "This OAuth application is currently disabled by an administrator"})
				return
			}
		}
		delete(s.deviceCodes, body.DeviceCode)
		delete(s.deviceByUser, sess.UserCode)
		sub := "usr_super_admin"
		name := "Wimotek Admin"
		role := "member"
		emailVerified := true
		for _, usr := range s.users {
			if strings.EqualFold(usr.Email, sess.ApprovedEmail) {
				if usr.Status != "active" {
					writeJSON(w, http.StatusForbidden, map[string]any{"error": "access_denied", "error_description": "User account is suspended"})
					return
				}
				sub = usr.ID
				name = defaultStr(usr.DisplayName, usr.Email)
				role = usr.Role
				emailVerified = usr.EmailVerified
				break
			}
		}
		at, _ := s.signJWT(jwt.MapClaims{"iss": issuer, "sub": sub, "aud": sess.ClientID, "scope": "openid profile email", "email": sess.ApprovedEmail, "name": name, "role": role, "provider": "Device Flow (RFC 8628)", "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})
		idt, _ := s.signJWT(jwt.MapClaims{"iss": issuer, "sub": sub, "aud": sess.ClientID, "email": sess.ApprovedEmail, "email_verified": emailVerified, "name": name, "role": role, "provider": "Device Flow (RFC 8628)", "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})
		writeJSON(w, http.StatusOK, map[string]any{"token_type": "Bearer", "expires_in": 3600, "access_token": at, "id_token": idt, "scope": "openid profile email"})
		return
	}

	if body.GrantType != "authorization_code" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported_grant_type"})
		return
	}

	var matchedApp *oauthApplication
	for i := range s.apps {
		if s.apps[i].ClientID == body.ClientID {
			matchedApp = &s.apps[i]
			break
		}
	}
	if matchedApp == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_client", "error_description": "Unknown client_id"})
		return
	}
	if matchedApp.ClientSecret != "" &&
		subtle.ConstantTimeCompare([]byte(matchedApp.ClientSecret), []byte(body.ClientSecret)) != 1 {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_client", "error_description": "Client authentication failed"})
		return
	}
	if matchedApp.Disabled {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "access_denied", "error_description": "This OAuth application is currently disabled"})
		return
	}

	rec, ok := s.authCodes[body.Code]
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant", "error_description": "Authorization code expired or already used"})
		return
	}
	delete(s.authCodes, body.Code)

	if !rec.ExpiresAt.IsZero() && now.After(rec.ExpiresAt) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant", "error_description": "Authorization code expired"})
		return
	}
	if rec.ClientID != body.ClientID || rec.RedirectURI != body.RedirectURI {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant", "error_description": "client_id or redirect_uri mismatch"})
		return
	}
	if pkceErrDesc, pkceOK := validateTokenPKCE(matchedApp.RequirePkce, rec.CodeChallenge, body.CodeVerifier); !pkceOK {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant", "error_description": pkceErrDesc})
		return
	}
	if !isUserActiveLocked(rec.Sub) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "access_denied", "error_description": "User account is suspended or unavailable"})
		return
	}

	at, _ := s.signJWT(jwt.MapClaims{"iss": issuer, "sub": rec.Sub, "aud": rec.ClientID, "scope": rec.Scope, "email": rec.Email, "name": rec.Name, "role": defaultStr(rec.Role, "member"), "provider": rec.Provider, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})
	idClaims := jwt.MapClaims{"iss": issuer, "sub": rec.Sub, "aud": rec.ClientID, "email": rec.Email, "email_verified": rec.EmailVerified, "name": rec.Name, "role": defaultStr(rec.Role, "member"), "provider": rec.Provider, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()}
	if rec.Nonce != "" {
		idClaims["nonce"] = rec.Nonce
	}
	idt, _ := s.signJWT(idClaims)
	rt := "wm_rt_" + randomHex(14)
	rtRec := rec
	rtRec.ExpiresAt = now.Add(time.Duration(s.effectiveAppSessionTtlHoursLocked(matchedApp)) * time.Hour)
	s.refreshToks[rt] = rtRec

	writeJSON(w, http.StatusOK, map[string]any{
		"token_type":    "Bearer",
		"expires_in":    3600,
		"access_token":  at,
		"refresh_token": rt,
		"id_token":      idt,
		"scope":         rec.Scope,
	})
}

func (s *appServer) handleDeviceAuth(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ClientID string `json:"client_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.policy.EnableDeviceFlowRfc8628 {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "auth_method_disabled", "message": "Device Flow (RFC 8628) is disabled by Auth Policy."})
		return
	}
	if body.ClientID == "" && len(s.apps) > 0 {
		body.ClientID = s.apps[0].ClientID
	}
	for i := range s.apps {
		if s.apps[i].ClientID == body.ClientID && s.apps[i].Disabled {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "access_denied", "error_description": "This OAuth application is currently disabled by an administrator"})
			return
		}
	}
	devCode := "wm_dev_" + randomHex(12)
	userCode := generateUserCode()
	verifyURI := s.getIssuer(r) + "/device"
	sess := &deviceSessionRecord{
		DeviceCode:      devCode,
		UserCode:        userCode,
		VerificationURI: verifyURI,
		ClientID:        body.ClientID,
		Status:          "pending",
		ExpiresAt:       time.Now().Add(10 * time.Minute),
	}
	s.deviceCodes[devCode] = sess
	s.deviceByUser[userCode] = devCode

	writeJSON(w, http.StatusOK, map[string]any{
		"device_code":               devCode,
		"user_code":                 userCode,
		"verification_uri":          verifyURI,
		"verification_uri_complete": verifyURI + "?user_code=" + userCode,
		"expires_in":                600,
		"interval":                  5,
	})
}

func (s *appServer) handleDeviceApprove(w http.ResponseWriter, r *http.Request) {
	me, _ := s.currentSessionUser(r)
	var body struct {
		UserCode string `json:"user_code"`
		Email    string `json:"email"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	s.mu.Lock()
	defer s.mu.Unlock()
	codeKey := strings.ToUpper(strings.TrimSpace(body.UserCode))
	devCode, ok := s.deviceByUser[codeKey]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "invalid_user_code", "message": "Device code not found or expired"})
		return
	}
	sess := s.deviceCodes[devCode]
	sess.Status = "approved"
	sess.ApprovedEmail = defaultStr(strings.TrimSpace(body.Email), defaultStr(me.Email, s.cfgMgr.Get().AdminEmail))
	writeJSON(w, http.StatusOK, map[string]any{"approved": true, "user_code": sess.UserCode})
}

func (s *appServer) handleDevicePoll(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DeviceCode string `json:"device_code"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.deviceCodes[body.DeviceCode]
	if !ok || time.Now().After(sess.ExpiresAt) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "expired_token"})
		return
	}
	if sess.Status != "approved" {
		writeJSON(w, http.StatusAccepted, map[string]any{"status": "authorization_pending"})
		return
	}
	for i := range s.apps {
		if s.apps[i].ClientID == sess.ClientID && s.apps[i].Disabled {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "access_denied", "error_description": "This OAuth application is currently disabled by an administrator"})
			return
		}
	}
	delete(s.deviceCodes, body.DeviceCode)
	delete(s.deviceByUser, sess.UserCode)
	issued := s.issueLiveTraceLocked(r, sess.ClientID, defaultStr(sess.ApprovedEmail, "admin@wimotek.dev"), strings.Split(defaultStr(sess.ApprovedEmail, "user"), "@")[0], "device_flow", "Device Flow (RFC 8628)", "device_code_qr")
	if tok, ok := issued["sessionToken"].(string); ok && tok != "" {
		s.setSessionCookie(w, r, tok)
	}
	writeJSON(w, http.StatusOK, issued)
}

func (s *appServer) handleUserInfo(w http.ResponseWriter, r *http.Request) {
	hdr := r.Header.Get("Authorization")
	if !strings.HasPrefix(hdr, "Bearer ") {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_token"})
		return
	}
	claims, ok := s.verifyJWT(strings.TrimSpace(strings.TrimPrefix(hdr, "Bearer ")))
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_token"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sub":            claims["sub"],
		"email":          claims["email"],
		"email_verified": true,
		"name":           claims["name"],
		"provider":       claims["provider"],
	})
}

func (s *appServer) isAllowedPostLogoutURILocked(r *http.Request, raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	candidateOrigin := strings.ToLower(u.Scheme + "://" + u.Host)
	if issuerURL, err := url.Parse(s.getIssuer(r)); err == nil && issuerURL.Host != "" {
		if strings.EqualFold(issuerURL.Scheme+"://"+issuerURL.Host, candidateOrigin) {
			return true
		}
	}
	for _, a := range s.apps {
		for _, ru := range a.RedirectUris {
			if parsed, pErr := url.Parse(ru); pErr == nil && parsed.Host != "" {
				if strings.EqualFold(parsed.Scheme+"://"+parsed.Host, candidateOrigin) {
					return true
				}
			}
		}
	}
	return false
}

func (s *appServer) handleLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, private")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	w.Header().Add("Vary", "Cookie")

	tok, _ := extractSessionToken(r)
	postLogout := strings.TrimSpace(r.URL.Query().Get("post_logout_redirect_uri"))
	if postLogout == "" && r.Method == http.MethodPost {
		_ = r.ParseForm()
		postLogout = strings.TrimSpace(r.FormValue("post_logout_redirect_uri"))
	}

	s.mu.Lock()
	if tok != "" && !strings.HasPrefix(tok, "wmk_pat_") {
		delete(s.sessions, tok)
		if s.repo != nil {
			_ = s.repo.DeleteSession(r.Context(), tok)
		}
	}
	allowRedirect := postLogout != "" && s.isAllowedPostLogoutURILocked(r, postLogout)
	s.mu.Unlock()

	s.clearSessionCookie(w, r)

	if allowRedirect {
		http.Redirect(w, r, postLogout, http.StatusFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "logged_out"})
}

// ============================================================================
// Setup Wizard Handlers
// ============================================================================

func (s *appServer) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store, private")
	writeJSON(w, http.StatusOK, s.buildPublicBootPayload(r))
}

func (s *appServer) handleTestDB(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DBDriver string `json:"dbDriver"`
		DBDsn    string `json:"dbDsn"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body.DBDriver != "sqlite3" && body.DBDriver != "mysql" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": "Driver must be sqlite3 or mysql"})
		return
	}
	if strings.TrimSpace(body.DBDsn) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": "Database path or DSN is required"})
		return
	}
	start := time.Now()
	repo, err := store.Open(body.DBDriver, body.DBDsn)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": err.Error()})
		return
	}
	defer repo.Close()
	if err := repo.Ping(r.Context()); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": err.Error()})
		return
	}
	details := "SQLite3 verified · PRAGMA journal_mode=WAL · busy_timeout=5000ms · MaxOpenConns(1)"
	if body.DBDriver == "mysql" {
		details = "MySQL 8 connection pool verified · utf8mb4 · MaxOpenConns(25)"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"latencyMs": time.Since(start).Milliseconds(),
		"details":   details,
	})
}

func (s *appServer) handleTestRedis(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RedisAddr string `json:"redisAddr"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if !strings.Contains(body.RedisAddr, ":") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": "Provide host:port (e.g. 127.0.0.1:6379)"})
		return
	}
	start := time.Now()
	rdb := redis.NewClient(&redis.Options{Addr: strings.TrimSpace(body.RedisAddr)})
	defer rdb.Close()
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": "Redis unreachable: " + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"latencyMs": time.Since(start).Milliseconds(),
		"details":   "Redis PONG from " + body.RedisAddr,
	})
}

func (s *appServer) handleSetupComplete(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DBDriver      string `json:"dbDriver"`
		DBDsn         string `json:"dbDsn"`
		RedisEnabled  bool   `json:"redisEnabled"`
		RedisAddr     string `json:"redisAddr"`
		IssuerURL     string `json:"issuerUrl"`
		AdminEmail    string `json:"adminEmail"`
		AdminPassword string `json:"adminPassword"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	if !strings.Contains(body.AdminEmail, "@") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_email", "message": "Valid super-admin email is required"})
		return
	}
	if len(body.AdminPassword) < 8 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "weak_password", "message": "Admin password must be at least 8 characters"})
		return
	}

	hash, err := auth.HashPasswordArgon2id(body.AdminPassword)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "hash_error", "message": err.Error()})
		return
	}

	driver := "sqlite3"
	if body.DBDriver == "mysql" {
		driver = "mysql"
	}
	dsn := defaultStr(strings.TrimSpace(body.DBDsn), s.cfgMgr.Get().Database.DSN)

	repo, err := store.Open(driver, dsn)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "db_open_failed", "message": err.Error()})
		return
	}
	if err := repo.Migrate(r.Context()); err != nil {
		_ = repo.Close()
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "db_migrate_failed", "message": err.Error()})
		return
	}

	newCfg := config.SystemConfig{
		Initialized:       true,
		IssuerURL:         strings.TrimRight(defaultStr(strings.TrimSpace(body.IssuerURL), s.getIssuer(r)), "/"),
		AdminEmail:        strings.TrimSpace(body.AdminEmail),
		AdminPasswordHash: hash,
		Database:          config.DBConfig{Driver: driver, DSN: dsn},
		Redis:             config.RedisConfig{Enabled: body.RedisEnabled, Addr: strings.TrimSpace(body.RedisAddr)},
	}

	if err := s.cfgMgr.CompleteSetup(newCfg); err != nil {
		_ = repo.Close()
		writeJSON(w, http.StatusConflict, map[string]any{"error": "already_initialized", "message": err.Error()})
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.repo != nil {
		_ = s.repo.Close()
	}
	s.repo = repo
	var rdb *redis.Client
	if newCfg.Redis.Enabled && newCfg.Redis.Addr != "" {
		rdb = redis.NewClient(&redis.Options{Addr: newCfg.Redis.Addr})
	}
	if s.resilient != nil {
		_ = s.resilient.Close()
	}
	s.resilient = cache.NewResilientCache(rdb, repo.DB(), repo.Driver())
	s.seedAndLoadDBLocked(r.Context())

	normAdminEmail := strings.ToLower(strings.TrimSpace(newCfg.AdminEmail))
	nowISO := time.Now().UTC().Format(time.RFC3339)
	adminIdx := -1
	for i := range s.users {
		if s.users[i].ID == "usr_super_admin" || strings.EqualFold(s.users[i].Email, normAdminEmail) {
			adminIdx = i
			break
		}
	}
	if adminIdx >= 0 {
		s.users[adminIdx].Email = normAdminEmail
		s.users[adminIdx].Role = "super_admin"
		s.users[adminIdx].Status = "active"
		s.users[adminIdx].EmailVerified = true
		s.users[adminIdx].PasswordAlgo = "argon2id"
		s.users[adminIdx].PasswordHash = hash
		s.users[adminIdx].LastLoginAt = nowISO
		s.persistUserLocked(s.users[adminIdx])
	} else {
		adminUser := identityUser{
			ID:            "usr_super_admin",
			Email:         normAdminEmail,
			EmailVerified: true,
			DisplayName:   "System Admin",
			Role:          "super_admin",
			Status:        "active",
			PasswordAlgo:  "argon2id",
			PasswordHash:  hash,
			TotpEnabled:   false,
			PasskeyCount:  0,
			Identities:    []userIdentityLink{},
			CreatedAt:     nowISO,
			LastLoginAt:   nowISO,
		}
		s.users = append([]identityUser{adminUser}, s.users...)
		s.persistUserLocked(adminUser)
		adminIdx = 0
	}

	s.syncSuperAdminPlatformUserLocked(normAdminEmail, hash)

	u := authUser{
		Sub:      s.users[adminIdx].ID,
		Email:    s.users[adminIdx].Email,
		Name:     s.users[adminIdx].DisplayName,
		Role:     "super_admin",
		Provider: "local_setup",
	}
	for _, pu := range s.platformUsers {
		if pu.ID == "usr_super_admin" {
			u = s.buildConsoleAuthUserLocked(pu, "local_setup")
			break
		}
	}
	tok := "wm_sess_" + randomHex(18)
	s.persistSessionLocked(tok, u)
	s.setSessionCookie(w, r, tok)

	writeJSON(w, http.StatusOK, map[string]any{
		"initialized":  true,
		"config":       s.buildConfigPayloadLocked(r),
		"user":         u,
		"sessionToken": tok,
	})
}

// ============================================================================
// Authentication Handlers (Argon2id, Email OTP, Passkey, TOTP)
// ============================================================================

func (s *appServer) handlePasswordLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email        string `json:"email"`
		Password     string `json:"password"`
		LoginContext string `json:"loginContext"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	normEmail := strings.ToLower(strings.TrimSpace(body.Email))
	isOAuthEndUser := body.LoginContext == "oauth"

	// Phase 1: snapshot candidate hash and policy under read lock (no Argon2id CPU work under lock).
	s.mu.RLock()
	if until, locked := s.lockUntil[normEmail]; locked && time.Now().Before(until) {
		retry := int(time.Until(until).Seconds()) + 1
		s.mu.RUnlock()
		writeJSON(w, http.StatusLocked, map[string]any{"error": "account_locked", "message": fmt.Sprintf("Account locked due to repeated failures. Retry in %ds.", retry)})
		return
	}

	cfg := s.cfgMgr.Get()
	if !cfg.Initialized && cfg.AdminPasswordHash == "" {
		s.mu.RUnlock()
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "setup_required", "message": "Complete the first-run setup wizard to configure the administrator account."})
		return
	}

	if !s.policy.EnablePasswordArgon2id {
		s.mu.RUnlock()
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "auth_method_disabled", "message": "Password login is disabled by administrator Security Policy."})
		return
	}

	candidateHash := ""
	if !isOAuthEndUser {
		// Console login: strictly authenticate against Platform Users (super_admin + tiered developers)
		pIdx := -1
		for i := range s.platformUsers {
			if strings.EqualFold(s.platformUsers[i].Email, normEmail) {
				pIdx = i
				break
			}
		}
		if pIdx >= 0 {
			if s.platformUsers[pIdx].Status != "active" {
				s.mu.RUnlock()
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "account_banned", "message": "This platform account has been suspended by an administrator."})
				return
			}
			candidateHash = s.platformUsers[pIdx].PasswordHash
			if candidateHash == "" && strings.EqualFold(normEmail, cfg.AdminEmail) {
				candidateHash = cfg.AdminPasswordHash
			}
		} else if strings.EqualFold(normEmail, cfg.AdminEmail) && cfg.AdminPasswordHash != "" {
			candidateHash = cfg.AdminPasswordHash
		} else {
			for _, eu := range s.users {
				if strings.EqualFold(eu.Email, normEmail) && eu.Role != "super_admin" {
					s.mu.RUnlock()
					writeJSON(w, http.StatusForbidden, map[string]any{
						"error":   "end_user_console_forbidden",
						"message": "This account belongs to the integrated website End-User Directory and does not have OAuth Console access.",
					})
					return
				}
			}
		}
		s.mu.RUnlock()

		// Phase 2: verify Argon2id password without holding global mutex.
		verified := false
		if candidateHash != "" {
			verified, _ = auth.VerifyPasswordArgon2id(body.Password, candidateHash)
		}

		// Phase 3: write lock for lockout tracking or console session creation.
		s.mu.Lock()
		defer s.mu.Unlock()
		if !verified {
			s.loginFails[normEmail]++
			dur := risk.BackoffDuration(s.loginFails[normEmail])
			if dur > 0 {
				s.lockUntil[normEmail] = time.Now().Add(dur)
				writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_credentials", "message": fmt.Sprintf("Invalid credentials. Exponential backoff active (%ds).", int(dur.Seconds()))})
				return
			}
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_credentials", "message": "Invalid email or password."})
			return
		}

		delete(s.loginFails, normEmail)
		delete(s.lockUntil, normEmail)
		nowISO := time.Now().UTC().Format(time.RFC3339)

		pIdx = -1
		for i := range s.platformUsers {
			if strings.EqualFold(s.platformUsers[i].Email, normEmail) {
				pIdx = i
				break
			}
		}
		var u authUser
		if pIdx >= 0 {
			if s.platformUsers[pIdx].Status != "active" {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "account_banned", "message": "This platform account has been suspended by an administrator."})
				return
			}
			s.platformUsers[pIdx].LastLoginAt = nowISO
			_ = s.persistPlatformUserLocked(s.platformUsers[pIdx])
			u = s.buildConsoleAuthUserLocked(s.platformUsers[pIdx], "argon2id_password")
		} else {
			s.syncSuperAdminPlatformUserLocked(cfg.AdminEmail, cfg.AdminPasswordHash)
			u = authUser{
				Sub:      "usr_super_admin",
				Email:    cfg.AdminEmail,
				Name:     "System Admin",
				Role:     "super_admin",
				Provider: "argon2id_password",
			}
			q := s.resolveActorQuotaLocked(u)
			u.Quota = &q
		}
		tok := "wm_sess_" + randomHex(18)
		s.persistSessionLocked(tok, u)
		s.setSessionCookie(w, r, tok)
		writeJSON(w, http.StatusOK, map[string]any{"user": u, "quota": u.Quota, "sessionToken": tok})
		return
	}

	// OAuth Downstream Website Login: authenticate against Integrated Website End-User Directory (users)
	matchedIdx := -1
	for i := range s.users {
		if strings.ToLower(s.users[i].Email) == normEmail {
			matchedIdx = i
			break
		}
	}

	if matchedIdx >= 0 {
		if s.users[matchedIdx].Status != "active" {
			s.mu.RUnlock()
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "account_banned", "message": "This account has been suspended by an administrator."})
			return
		}
		if !s.effectiveUserMethodsLocked(s.users[matchedIdx]).Password {
			s.mu.RUnlock()
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "factor_disabled_for_user", "message": "Password sign-in is disabled for this account. Use an enabled factor such as Passkey."})
			return
		}
		if s.users[matchedIdx].PasswordHash != "" {
			candidateHash = s.users[matchedIdx].PasswordHash
		} else if strings.EqualFold(normEmail, cfg.AdminEmail) && cfg.AdminPasswordHash != "" {
			candidateHash = cfg.AdminPasswordHash
		}
	} else if strings.EqualFold(normEmail, cfg.AdminEmail) && cfg.AdminPasswordHash != "" {
		candidateHash = cfg.AdminPasswordHash
	}
	s.mu.RUnlock()

	// Phase 2: run CPU-intensive Argon2id verification without holding global server mutex.
	verified := false
	if candidateHash != "" {
		verified, _ = auth.VerifyPasswordArgon2id(body.Password, candidateHash)
	}

	// Phase 3: acquire write lock only for fast lockout bookkeeping or session creation.
	s.mu.Lock()
	defer s.mu.Unlock()

	if !verified {
		s.loginFails[normEmail]++
		dur := risk.BackoffDuration(s.loginFails[normEmail])
		if dur > 0 {
			s.lockUntil[normEmail] = time.Now().Add(dur)
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_credentials", "message": fmt.Sprintf("Invalid credentials. Exponential backoff active (%ds).", int(dur.Seconds()))})
			return
		}
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_credentials", "message": "Invalid email or password."})
		return
	}

	delete(s.loginFails, normEmail)
	delete(s.lockUntil, normEmail)
	nowISO := time.Now().UTC().Format(time.RFC3339)

	// Re-resolve index under write lock in case s.users mutated while verifying.
	matchedIdx = -1
	for i := range s.users {
		if strings.ToLower(s.users[i].Email) == normEmail {
			matchedIdx = i
			break
		}
	}

	var u authUser
	if matchedIdx >= 0 {
		if s.users[matchedIdx].Status != "active" {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "account_banned", "message": "This account has been suspended by an administrator."})
			return
		}
		s.users[matchedIdx].LastLoginAt = nowISO
		s.persistUserLocked(s.users[matchedIdx])
		role := s.users[matchedIdx].Role
		if role != "super_admin" {
			role = "member"
		}
		u = authUser{
			Sub:      s.users[matchedIdx].ID,
			Email:    s.users[matchedIdx].Email,
			Name:     defaultStr(s.users[matchedIdx].DisplayName, s.users[matchedIdx].Email),
			Role:     role,
			Provider: "argon2id_password",
		}
	} else {
		u = authUser{
			Sub:      "usr_super_admin",
			Email:    cfg.AdminEmail,
			Name:     "System Admin",
			Role:     "super_admin",
			Provider: "argon2id_password",
		}
	}

	tok := "wm_sess_" + randomHex(18)
	s.persistSessionLocked(tok, u)
	s.setSessionCookie(w, r, tok)
	writeJSON(w, http.StatusOK, map[string]any{"user": u, "sessionToken": tok})
}

func (s *appServer) handleSendEmailOTP(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	enabled := s.policy.EnableEmailOtpMagicLink
	s.mu.RUnlock()
	if !enabled {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "auth_method_disabled", "message": "Email OTP / Magic Link is disabled by Auth Policy."})
		return
	}
	var body struct {
		Email string `json:"email"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	email := strings.ToLower(strings.TrimSpace(body.Email))
	if !strings.Contains(email, "@") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_email", "message": "Please enter a valid email address"})
		return
	}

	code := randomDigits(6)
	magicTok := randomHex(16)
	payload, _ := json.Marshal(map[string]string{"code": code, "magicToken": magicTok})

	s.mu.Lock()
	for _, u := range s.users {
		if strings.ToLower(u.Email) == email && !s.effectiveUserMethodsLocked(u).EmailOtp {
			s.mu.Unlock()
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "factor_disabled_for_user", "message": "Email OTP sign-in is disabled for this account."})
			return
		}
	}
	s.cacheSetLocked("otp:email:"+email, string(payload), 5*time.Minute)
	s.cacheSetLocked("otp:magic:"+magicTok, email, 5*time.Minute)
	mode := s.activeCacheModeLocked()
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"sent":         true,
		"email":        email,
		"expiresInSec": 300,
		"cacheBackend": mode,
	})
}

func (s *appServer) handleVerifyEmailOTP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email      string `json:"email"`
		Code       string `json:"code"`
		MagicToken string `json:"magicToken"`
		ClientID   string `json:"clientId"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	s.mu.Lock()
	defer s.mu.Unlock()

	var verifiedEmail string
	if body.MagicToken != "" {
		found, ok := s.cacheGetLocked("otp:magic:" + strings.TrimSpace(body.MagicToken))
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_magic_link", "message": "Magic link expired or already consumed"})
			return
		}
		verifiedEmail = found
		s.cacheDeleteLocked("otp:magic:" + strings.TrimSpace(body.MagicToken))
		s.cacheDeleteLocked("otp:email:" + found)
	} else {
		email := strings.ToLower(strings.TrimSpace(body.Email))
		raw, ok := s.cacheGetLocked("otp:email:" + email)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "expired_otp", "message": "OTP expired or not requested"})
			return
		}
		var saved map[string]string
		_ = json.Unmarshal([]byte(raw), &saved)
		if saved["code"] != strings.TrimSpace(body.Code) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_otp", "message": "Incorrect 6-digit verification code"})
			return
		}
		verifiedEmail = email
		s.cacheDeleteLocked("otp:email:" + email)
		s.cacheDeleteLocked("otp:magic:" + saved["magicToken"])
	}

	label := "Email OTP (Passwordless)"
	method := "email_otp"
	if body.MagicToken != "" {
		label = "Magic Link (Passwordless)"
		method = "magic_link"
	}
	issued := s.issueLiveTraceLocked(r, body.ClientID, verifiedEmail, strings.Split(verifiedEmail, "@")[0], "email_otp", label, method)
	if tok, ok := issued["sessionToken"].(string); ok && tok != "" {
		s.setSessionCookie(w, r, tok)
	}
	writeJSON(w, http.StatusOK, issued)
}

func (s *appServer) handlePasskeyChallenge(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email string `json:"email"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	normEmail := strings.ToLower(strings.TrimSpace(body.Email))

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.policy.EnablePasskeysWebAuthn {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "auth_method_disabled", "message": "Passkeys (WebAuthn) are disabled by Auth Policy."})
		return
	}

	activeUserByID := make(map[string]identityUser, len(s.users))
	for _, u := range s.users {
		if u.Status == "active" {
			activeUserByID[u.ID] = u
		}
	}

	allow := make([]map[string]string, 0)
	for _, pk := range s.passkeys {
		owner, ok := activeUserByID[pk.UserID]
		if !ok {
			continue
		}
		if normEmail != "" && !strings.EqualFold(owner.Email, normEmail) {
			continue
		}
		allow = append(allow, map[string]string{
			"id":   pk.CredentialID,
			"type": "public-key",
		})
	}

	if len(allow) == 0 {
		msg := "No Passkey has been registered in the system yet. Please sign in with your administrator email and password first, then register a Passkey under Identity Directory."
		if normEmail != "" {
			msg = "No registered Passkey was found for this account. Sign in with password and register a Passkey first."
		}
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error":   "no_passkeys_registered",
			"message": msg,
		})
		return
	}

	ch := randomBase64URL(32)
	rpID := s.requestRPID(r)
	s.cacheSetLocked("webauthn:ch:"+ch, rpID, 2*time.Minute)
	writeJSON(w, http.StatusOK, map[string]any{
		"challenge":        ch,
		"rpId":             rpID,
		"timeout":          60000,
		"userVerification": "preferred",
		"allowCredentials": allow,
	})
}

func (s *appServer) handlePasskeyAuth(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Challenge         string `json:"challenge"`
		CredentialID      string `json:"credentialId"`
		ClientDataJSON    string `json:"clientDataJSON"`
		AuthenticatorData string `json:"authenticatorData"`
		Signature         string `json:"signature"`
		ClientID          string `json:"clientId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": "Invalid JSON payload"})
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.policy.EnablePasskeysWebAuthn {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "auth_method_disabled", "message": "Passkeys (WebAuthn) are disabled by Auth Policy."})
		return
	}
	rpID, ok := s.cacheGetLocked("webauthn:ch:" + strings.TrimSpace(body.Challenge))
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_challenge", "message": "WebAuthn challenge expired or invalid."})
		return
	}
	s.cacheDeleteLocked("webauthn:ch:" + strings.TrimSpace(body.Challenge))

	credID := strings.TrimSpace(body.CredentialID)
	if credID == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "passkey_not_registered", "message": "Passkey credential ID is required and must be pre-registered."})
		return
	}

	pkIdx := -1
	for i := range s.passkeys {
		if s.passkeys[i].CredentialID == credID {
			pkIdx = i
			break
		}
	}
	if pkIdx == -1 {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "passkey_not_registered", "message": "Unknown Passkey credential. Register this Passkey inside the console first."})
		return
	}

	pk := s.passkeys[pkIdx]
	userIdx := -1
	for i := range s.users {
		if s.users[i].ID == pk.UserID {
			userIdx = i
			break
		}
	}
	if userIdx == -1 || s.users[userIdx].Status != "active" {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "account_unavailable", "message": "The account linked to this Passkey is unavailable or suspended."})
		return
	}

	expectedRP := pk.RPID
	if expectedRP == "" {
		expectedRP = rpID
	}
	newSignCount, err := auth.VerifyWebAuthnAssertion(
		body.Challenge,
		expectedRP,
		pk.PublicKeySPKI,
		body.ClientDataJSON,
		body.AuthenticatorData,
		body.Signature,
		pk.SignCount,
	)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "passkey_verification_failed", "message": err.Error()})
		return
	}

	nowISO := time.Now().UTC().Format(time.RFC3339)
	s.passkeys[pkIdx].SignCount = newSignCount
	s.passkeys[pkIdx].LastUsedAt = nowISO
	s.persistPasskeyUsageLocked(s.passkeys[pkIdx])

	s.users[userIdx].LastLoginAt = nowISO
	s.persistUserLocked(s.users[userIdx])

	issued := s.issueSessionForUserLocked(
		r,
		s.users[userIdx],
		body.ClientID,
		fmt.Sprintf("Passkey (%s · RP: %s)", defaultStr(pk.Label, "FIDO2"), expectedRP),
		"hwk_webauthn",
		"matched_existing_identity",
	)
	issued["rpId"] = expectedRP
	if tok, ok := issued["sessionToken"].(string); ok && tok != "" {
		s.setSessionCookie(w, r, tok)
	}
	writeJSON(w, http.StatusOK, issued)
}

func (s *appServer) handleTotpEnroll(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	totpAllowed := s.policy.EnableTotp2fa
	s.mu.RUnlock()
	if !totpAllowed {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "auth_method_disabled", "message": "TOTP 2FA is globally disabled by administrator Security Policy."})
		return
	}
	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	me, ok := s.currentSessionUser(r)
	email := defaultStr(s.cfgMgr.Get().AdminEmail, "admin@wimotek.dev")
	if ok && me.Email != "" {
		email = me.Email
	}
	uri := auth.BuildOTPAuthURI("Wimotek", email, secret)
	code, _ := auth.GenerateTOTP(secret, time.Now())
	codes := make([]string, 8)
	for i := range codes {
		h := strings.ToUpper(randomHex(4))
		codes[i] = h[:4] + "-" + h[4:8]
	}
	enc, _ := s.keys.EncryptSecret(secret)

	s.mu.Lock()
	s.totpPending[email] = totpRecord{SecretEnc: enc, RecoveryCodes: codes}
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"secret":        secret,
		"otpauthUri":    uri,
		"currentCode":   code,
		"recoveryCodes": codes,
	})
}

func (s *appServer) handleTotpVerify(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code string `json:"code"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	me, hasMe := s.currentSessionUser(r)
	email := defaultStr(s.cfgMgr.Get().AdminEmail, "admin@wimotek.dev")
	targetID := "usr_super_admin"
	if hasMe && me.Sub != "" {
		targetID = me.Sub
		if me.Email != "" {
			email = me.Email
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.policy.EnableTotp2fa {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "auth_method_disabled", "message": "TOTP 2FA is globally disabled by administrator Security Policy."})
		return
	}

	if pending, ok := s.totpPending[email]; ok {
		plain, _ := s.keys.DecryptSecret(pending.SecretEnc)
		if !auth.VerifyTOTP(plain, body.Code, time.Now()) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": "Invalid 6-digit TOTP code"})
			return
		}
		s.totpEnrolled[targetID] = pending
		delete(s.totpPending, email)
		recBytes, _ := json.Marshal(pending.RecoveryCodes)
		for i := range s.users {
			if s.users[i].ID == targetID {
				s.users[i].TotpEnabled = true
				s.users[i].TotpSecretEnc = pending.SecretEnc
				s.users[i].RecoveryHashes = string(recBytes)
				s.persistUserLocked(s.users[i])
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "enrolled": true, "message": "TOTP 2FA verified and enabled for account."})
		return
	}

	enrolled, ok := s.totpEnrolled[targetID]
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": "No TOTP secret enrolled yet"})
		return
	}
	plain, _ := s.keys.DecryptSecret(enrolled.SecretEnc)
	if auth.VerifyTOTP(plain, body.Code, time.Now()) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "TOTP 2FA code verified."})
		return
	}
	writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": "Incorrect TOTP code."})
}

func (s *appServer) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	u, _, _ := s.resolveConsoleActorLocked(r)
	q := s.resolveActorQuotaLocked(u)
	u.Quota = &q
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"user": u, "quota": q, "authenticated": true})
}

// ============================================================================
// Admin Console APIs
// ============================================================================

func (s *appServer) handleOverview(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	enabledCount := 0
	for _, c := range s.connectors {
		if c.Enabled {
			enabledCount++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"config":     s.buildConfigPayloadLocked(r),
		"cacheStats": s.cacheStatsLocked(),
		"counts": map[string]int{
			"applications":      len(s.apps),
			"enabledConnectors": enabledCount,
			"totalConnectors":   len(s.connectors),
			"users":             len(s.users),
		},
		"jwksKid":          s.keys.KeyID(),
		"signingKeyStatus": s.keys.Status(),
		"authPolicy":       s.policy,
	})
}

func (s *appServer) handleRotateSigningKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode         string `json:"mode"`
		GraceMinutes int    `json:"graceMinutes"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	emergency := body.Mode == "emergency"
	graceMins := body.GraceMinutes
	if graceMins < 5 {
		graceMins = 120
	}
	if graceMins > 1440 {
		graceMins = 1440
	}

	prevKid, status, err := s.keys.RotateRSA(emergency, time.Duration(graceMins)*time.Minute)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"error":   "rotation_failed",
			"message": err.Error(),
		})
		return
	}

	mode := "graceful"
	if emergency {
		mode = "emergency"
		s.mu.Lock()
		s.refreshToks = make(map[string]authCodeRecord)
		s.mu.Unlock()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"mode":             mode,
		"previousKid":      prevKid,
		"jwksKid":          status.ActiveKid,
		"signingKeyStatus": status,
	})
}

func (s *appServer) handlePurgeRetiringKeys(w http.ResponseWriter, _ *http.Request) {
	purged, status := s.keys.PurgeRetiring()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"purgedCount":      purged,
		"jwksKid":          status.ActiveKid,
		"signingKeyStatus": status,
	})
}

func (s *appServer) handleCacheSim(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SimulatedDown bool `json:"simulatedDown"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	cfg := s.cfgMgr.Get()
	cfg.Redis.SimulatedDown = body.SimulatedDown
	_ = s.cfgMgr.Update(cfg)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.cacheSetLocked("probe:failover", "ok", 30*time.Second)
	writeJSON(w, http.StatusOK, map[string]any{
		"config":     s.buildConfigPayloadLocked(r),
		"cacheStats": s.cacheStatsLocked(),
	})
}

func (s *appServer) handleListApps(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	actor, _, _ := s.resolveConsoleActorLocked(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"applications": s.listAppsForActorLocked(actor),
		"quota":        s.resolveActorQuotaLocked(actor),
	})
}

const (
	defaultGlobalSessionTtlHours = 168
	minSessionTtlHours           = 1
	maxSessionTtlHours           = 2160
)

func sanitizeGlobalSessionTtlHours(raw int) int {
	if raw <= 0 {
		return defaultGlobalSessionTtlHours
	}
	if raw < minSessionTtlHours {
		return minSessionTtlHours
	}
	if raw > maxSessionTtlHours {
		return maxSessionTtlHours
	}
	return raw
}

func sanitizeAppSessionTtlHours(raw *int) *int {
	if raw == nil || *raw <= 0 {
		return nil
	}
	v := *raw
	if v < minSessionTtlHours {
		v = minSessionTtlHours
	}
	if v > maxSessionTtlHours {
		v = maxSessionTtlHours
	}
	return &v
}

func (s *appServer) globalSessionTtlHoursLocked() int {
	return sanitizeGlobalSessionTtlHours(s.policy.SessionTtlHours)
}

func (s *appServer) effectiveAppSessionTtlHoursLocked(app *oauthApplication) int {
	if app != nil {
		if override := sanitizeAppSessionTtlHours(app.SessionTtlHours); override != nil {
			return *override
		}
	}
	return s.globalSessionTtlHoursLocked()
}

func (s *appServer) browserCookieSessionTtlHoursLocked(clientID string) int {
	globalHours := s.globalSessionTtlHoursLocked()
	if clientID == "" {
		return globalHours
	}
	for i := range s.apps {
		if s.apps[i].ClientID == clientID {
			if override := sanitizeAppSessionTtlHours(s.apps[i].SessionTtlHours); override != nil && *override > globalHours {
				return *override
			}
			break
		}
	}
	return globalHours
}

func (s *appServer) sessionCookieMaxAgeSecLocked(tok string) int {
	if u, ok := s.sessions[tok]; ok && u.ExpiresAt > 0 {
		remaining := int(u.ExpiresAt - time.Now().UTC().Unix())
		if remaining < 60 {
			return 60
		}
		return remaining
	}
	return s.globalSessionTtlHoursLocked() * 3600
}

func (s *appServer) isSessionFreshForAppLocked(authTimeUnix int64, app *oauthApplication, maxAgeRaw string) bool {
	if authTimeUnix <= 0 {
		// Legacy sessions created prior to AuthTime tracking remain valid until ExpiresAt unless OIDC max_age is specified.
		if strings.TrimSpace(maxAgeRaw) == "" {
			return true
		}
		return false
	}
	effectiveSec := int64(s.effectiveAppSessionTtlHoursLocked(app)) * 3600
	if trimmed := strings.TrimSpace(maxAgeRaw); trimmed != "" {
		if parsed, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			if parsed <= 0 {
				return false
			}
			if parsed < effectiveSec {
				effectiveSec = parsed
			}
		}
	}
	ageSec := time.Now().UTC().Unix() - authTimeUnix
	return ageSec <= effectiveSec
}

func sanitizeRedirectUriRemarkValue(raw string) string {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return ""
	}
	return truncateRunes(strings.Join(fields, " "), 120)
}

func sanitizeRedirectUriRemarks(uris []string, raw map[string]string) map[string]string {
	if len(uris) == 0 || len(raw) == 0 {
		return nil
	}
	normalized := make(map[string]string, len(raw))
	for k, v := range raw {
		tk := strings.TrimSpace(k)
		tv := sanitizeRedirectUriRemarkValue(v)
		if tk != "" && tv != "" {
			normalized[tk] = tv
		}
	}
	out := make(map[string]string)
	for _, uri := range uris {
		if remark, ok := normalized[uri]; ok && remark != "" {
			out[uri] = remark
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func parseRedirectUrisPayload(raw json.RawMessage) ([]string, string) {
	var candidates []string
	var asStr string
	if err := json.Unmarshal(raw, &asStr); err == nil {
		for _, line := range strings.Split(asStr, "\n") {
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				candidates = append(candidates, trimmed)
			}
		}
	} else {
		var asSlice []string
		if err2 := json.Unmarshal(raw, &asSlice); err2 == nil {
			for _, item := range asSlice {
				if trimmed := strings.TrimSpace(item); trimmed != "" {
					candidates = append(candidates, trimmed)
				}
			}
		}
	}
	seen := make(map[string]bool, len(candidates))
	var uris []string
	for _, candidate := range candidates {
		if seen[candidate] {
			continue
		}
		if u, err := url.Parse(candidate); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, candidate
		}
		seen[candidate] = true
		uris = append(uris, candidate)
	}
	return uris, ""
}

func (s *appServer) handleCreateApp(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name               string            `json:"name"`
		Description        string            `json:"description"`
		RedirectUris       json.RawMessage   `json:"redirectUris"`
		RedirectUriRemarks map[string]string `json:"redirectUriRemarks"`
		SessionTtlHours    *int              `json:"sessionTtlHours"`
		RequirePkce        *bool             `json:"requirePkce"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if strings.TrimSpace(body.Name) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_name", "message": "Application name is required"})
		return
	}
	uris, badURI := parseRedirectUrisPayload(body.RedirectUris)
	if badURI != "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_uri", "message": "Invalid redirect URI: " + badURI})
		return
	}
	if len(uris) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_uris", "message": "At least one http(s) redirect URI is required"})
		return
	}
	remarks := sanitizeRedirectUriRemarks(uris, body.RedirectUriRemarks)

	s.mu.Lock()
	defer s.mu.Unlock()
	actor, _, _ := s.resolveConsoleActorLocked(r)
	quota := s.resolveActorQuotaLocked(actor)
	if !quota.CanCreate {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"error":   "app_quota_exceeded",
			"message": fmt.Sprintf("Application quota reached (%d/%d) for tier %s. Upgrade your tier to create more applications.", quota.Used, quota.Limit, quota.TierName),
			"quota":   quota,
		})
		return
	}

	requirePkce := true
	if body.RequirePkce != nil {
		requirePkce = *body.RequirePkce
	}

	appTheme := defaultLoginTheme(strings.TrimSpace(body.Name))
	created := oauthApplication{
		ID:                 "app_" + randomHex(4),
		Name:               strings.TrimSpace(body.Name),
		Description:        strings.TrimSpace(body.Description),
		ClientID:           "wimotek_" + randomHex(6),
		ClientSecret:       "wms_" + randomHex(14),
		RedirectUris:       uris,
		RedirectUriRemarks: remarks,
		SessionTtlHours:    sanitizeAppSessionTtlHours(body.SessionTtlHours),
		RequirePkce:        requirePkce,
		Scopes:             []string{"openid", "profile", "email", "offline_access"},
		OwnerID:            actor.Sub,
		CreatedAt:          time.Now().UTC().Format(time.RFC3339),
		LoginTheme:         &appTheme,
	}
	s.apps = append([]oauthApplication{created}, s.apps...)
	s.persistAppLocked(created)
	writeJSON(w, http.StatusCreated, map[string]any{
		"application":  s.serializeAppForActorLocked(created, actor),
		"applications": s.listAppsForActorLocked(actor),
		"quota":        s.resolveActorQuotaLocked(actor),
	})
}

func (s *appServer) handleUpdateApp(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		Name                string            `json:"name"`
		Description         string            `json:"description"`
		RedirectUris        json.RawMessage   `json:"redirectUris"`
		RedirectUriRemarks  map[string]string `json:"redirectUriRemarks"`
		HasRemarks          bool              `json:"-"`
		SessionTtlHours     *int              `json:"sessionTtlHours"`
		HasSessionTtl       bool              `json:"-"`
		RequirePkce         *bool             `json:"requirePkce"`
		Scopes              []string          `json:"scopes"`
		CleanCardAuthorized *bool             `json:"cleanCardAuthorized"`
	}
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": "Invalid JSON payload"})
		return
	}
	if err := json.Unmarshal(rawBody, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": "Invalid JSON payload"})
		return
	}
	var rawMap map[string]json.RawMessage
	if json.Unmarshal(rawBody, &rawMap) == nil {
		_, body.HasRemarks = rawMap["redirectUriRemarks"]
		_, body.HasSessionTtl = rawMap["sessionTtlHours"]
	}
	if strings.TrimSpace(body.Name) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_name", "message": "Application name is required"})
		return
	}
	uris, badURI := parseRedirectUrisPayload(body.RedirectUris)
	if badURI != "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_uri", "message": "Invalid redirect URI: " + badURI})
		return
	}
	if len(uris) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_uris", "message": "At least one http(s) redirect URI is required"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	actor, _, _ := s.resolveConsoleActorLocked(r)
	for i := range s.apps {
		if s.apps[i].ID == key || s.apps[i].ClientID == key {
			if !s.canManageAppLocked(actor, s.apps[i]) {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden", "message": "You do not have permission to edit this application."})
				return
			}
			if s.apps[i].Locked {
				writeJSON(w, http.StatusLocked, map[string]any{"error": "application_locked", "message": "This application is locked. Unlock it before editing."})
				return
			}
			s.apps[i].Name = strings.TrimSpace(body.Name)
			s.apps[i].Description = strings.TrimSpace(body.Description)
			s.apps[i].RedirectUris = uris
			if body.HasRemarks {
				s.apps[i].RedirectUriRemarks = sanitizeRedirectUriRemarks(uris, body.RedirectUriRemarks)
			} else {
				s.apps[i].RedirectUriRemarks = sanitizeRedirectUriRemarks(uris, s.apps[i].RedirectUriRemarks)
			}
			if body.HasSessionTtl {
				s.apps[i].SessionTtlHours = sanitizeAppSessionTtlHours(body.SessionTtlHours)
			}
			if body.RequirePkce != nil {
				s.apps[i].RequirePkce = *body.RequirePkce
			}
			if len(body.Scopes) > 0 {
				s.apps[i].Scopes = body.Scopes
			}
			if body.CleanCardAuthorized != nil && actor.Role == "super_admin" {
				s.apps[i].CleanCardAuthorized = *body.CleanCardAuthorized
				if !s.isAppCleanCardEligibleLocked(s.apps[i]) && s.apps[i].LoginTheme != nil && (s.apps[i].LoginTheme.CleanCardMode || s.apps[i].LoginTheme.OAuthIdpOnly) {
					s.apps[i].LoginTheme.CleanCardMode = false
					s.apps[i].LoginTheme.OAuthIdpOnly = false
				}
				s.persistAppCleanCardAuthorizedLocked()
			}
			s.persistAppLocked(s.apps[i])
			writeJSON(w, http.StatusOK, map[string]any{
				"application":  s.serializeAppForActorLocked(s.apps[i], actor),
				"applications": s.listAppsForActorLocked(actor),
			})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found", "message": "Application not found"})
}

func (s *appServer) handleResetAppSecret(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.PathValue("id"))
	s.mu.Lock()
	defer s.mu.Unlock()
	actor, _, _ := s.resolveConsoleActorLocked(r)
	for i := range s.apps {
		if s.apps[i].ID == key || s.apps[i].ClientID == key {
			if !s.canManageAppLocked(actor, s.apps[i]) {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden", "message": "You do not have permission to reset this application secret."})
				return
			}
			if s.apps[i].Locked {
				writeJSON(w, http.StatusLocked, map[string]any{"error": "application_locked", "message": "This application is locked. Unlock it before resetting the client secret."})
				return
			}
			s.apps[i].ClientSecret = "wms_" + randomHex(14)
			s.persistAppLocked(s.apps[i])
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":           true,
				"clientId":     s.apps[i].ClientID,
				"clientSecret": s.apps[i].ClientSecret,
				"application":  s.serializeAppForActorLocked(s.apps[i], actor),
			})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found", "message": "Application not found"})
}

func (s *appServer) handleDeleteApp(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	defer s.mu.Unlock()
	actor, _, _ := s.resolveConsoleActorLocked(r)
	for i, a := range s.apps {
		if a.ID == id {
			if !s.canManageAppLocked(actor, a) {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden", "message": "You do not have permission to delete this application."})
				return
			}
			if a.Locked {
				writeJSON(w, http.StatusLocked, map[string]any{"error": "application_locked", "message": "This application is locked and cannot be deleted. Unlock it first."})
				return
			}
			s.apps = append(s.apps[:i], s.apps[i+1:]...)
			s.persistDeleteAppLocked(id)
			s.persistAppLocksLocked()
			s.persistAppDisabledLocked()
			s.persistAppCleanCardAuthorizedLocked()
			writeJSON(w, http.StatusOK, map[string]any{
				"deleted":      true,
				"applications": s.listAppsForActorLocked(actor),
				"quota":        s.resolveActorQuotaLocked(actor),
			})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found"})
}

var (
	themeHexColorRe  = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)
	cssStyleTagRe    = regexp.MustCompile(`(?i)</?style[^>]*>`)
	cssImportRe      = regexp.MustCompile(`(?i)@import\b[^;]*;?`)
	cssExpressionRe  = regexp.MustCompile(`(?i)expression\s*\([^)]*\)`)
	cssJsSchemeRe    = regexp.MustCompile(`(?i)(?:javascript|vbscript)\s*:`)
	cssBehaviorRe    = regexp.MustCompile(`(?i)behavior\s*:`)
	cssUnsafeUrlRe   = regexp.MustCompile(`(?i)url\s*\(\s*['"]?\s*(?:javascript|data:text/html)`)
)

func defaultLoginTheme(brand string) loginThemeConfig {
	title := strings.TrimSpace(brand)
	if title == "" {
		title = "wimotek/Oauth"
	}
	footer := "wimotek/Oauth"
	if title != "wimotek/Oauth" {
		footer = title + " · wimotek/Oauth"
	}
	return loginThemeConfig{
		Layout:          "centered",
		SurfaceMode:     "auto",
		BrandTitle:      title,
		BrandSubtitle:   "",
		HeroTitle:       "One unified identity for every workspace.",
		HeroSubtitle:    "Sign in once with Passkeys, Social OIDC, or Passwordless Email OTP — secured with RS256 and PKCE S256.",
		LogoURL:         "",
		PrimaryColor:    "#4F46E5",
		BackgroundColor: "#F8FAFC",
		CardColor:       "#FFFFFF",
		TextColor:       "#0F172A",
		BorderRadius:    "rounded",
		FontFamily:      "sans",
		SocialLayout:    "stack",
		FooterText:      footer,
		CustomCSS:       "",
	}
}

func truncateRunes(val string, max int) string {
	r := []rune(strings.TrimSpace(val))
	if len(r) > max {
		return string(r[:max])
	}
	return string(r)
}

func sanitizeLoginLogoURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "/") && !strings.HasPrefix(trimmed, "//") {
		return truncateRunes(trimmed, 400)
	}
	if u, err := url.Parse(trimmed); err == nil && (u.Scheme == "https" || u.Scheme == "http") {
		return truncateRunes(trimmed, 400)
	}
	return ""
}

func sanitizeLoginCustomCSS(raw string) string {
	out := cssStyleTagRe.ReplaceAllString(raw, "")
	out = cssImportRe.ReplaceAllString(out, "")
	out = cssExpressionRe.ReplaceAllString(out, "")
	out = cssJsSchemeRe.ReplaceAllString(out, "")
	out = cssBehaviorRe.ReplaceAllString(out, "")
	out = cssUnsafeUrlRe.ReplaceAllString(out, "url(about:blank")
	return truncateRunes(out, 4000)
}

func normalizeLoginTheme(in loginThemeConfig, fallbackBrand string) loginThemeConfig {
	base := defaultLoginTheme(fallbackBrand)
	switch in.Layout {
	case "centered", "split_left", "split_right", "minimal":
		base.Layout = in.Layout
	}
	switch in.SurfaceMode {
	case "auto", "light", "dark":
		base.SurfaceMode = in.SurfaceMode
	}
	base.CleanCardMode = in.CleanCardMode
	base.OAuthIdpOnly = in.OAuthIdpOnly
	if strings.TrimSpace(in.BrandTitle) != "" {
		base.BrandTitle = truncateRunes(in.BrandTitle, 80)
	}
	base.BrandSubtitle = truncateRunes(in.BrandSubtitle, 160)
	if strings.TrimSpace(in.HeroTitle) != "" {
		base.HeroTitle = truncateRunes(in.HeroTitle, 120)
	}
	if strings.TrimSpace(in.HeroSubtitle) != "" {
		base.HeroSubtitle = truncateRunes(in.HeroSubtitle, 240)
	}
	base.LogoURL = sanitizeLoginLogoURL(in.LogoURL)
	if themeHexColorRe.MatchString(strings.TrimSpace(in.PrimaryColor)) {
		base.PrimaryColor = strings.TrimSpace(in.PrimaryColor)
	}
	if themeHexColorRe.MatchString(strings.TrimSpace(in.BackgroundColor)) {
		base.BackgroundColor = strings.TrimSpace(in.BackgroundColor)
	}
	if themeHexColorRe.MatchString(strings.TrimSpace(in.CardColor)) {
		base.CardColor = strings.TrimSpace(in.CardColor)
	}
	if themeHexColorRe.MatchString(strings.TrimSpace(in.TextColor)) {
		base.TextColor = strings.TrimSpace(in.TextColor)
	}
	switch in.BorderRadius {
	case "sharp", "rounded", "pill":
		base.BorderRadius = in.BorderRadius
	}
	switch in.FontFamily {
	case "sans", "serif", "mono":
		base.FontFamily = in.FontFamily
	}
	if in.SocialLayout == "grid" {
		base.SocialLayout = "grid"
	} else {
		base.SocialLayout = "stack"
	}
	if strings.TrimSpace(in.FooterText) != "" {
		base.FooterText = truncateRunes(in.FooterText, 80)
	}
	base.CustomCSS = sanitizeLoginCustomCSS(in.CustomCSS)
	return base
}

func (s *appServer) handlePublicTheme(w http.ResponseWriter, r *http.Request) {
	clientID := strings.TrimSpace(r.URL.Query().Get("client_id"))
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, a := range s.apps {
		if clientID != "" && (a.ClientID == clientID || a.ID == clientID) {
			theme := s.effectivePublicThemeLocked(a)
			writeJSON(w, http.StatusOK, map[string]any{
				"clientId":          a.ClientID,
				"appName":           a.Name,
				"cleanCardEligible": s.isAppCleanCardEligibleLocked(a),
				"theme":             theme,
			})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"clientId":          "default",
		"appName":           "wimotek/Oauth",
		"cleanCardEligible": false,
		"theme":             defaultLoginTheme("wimotek/Oauth"),
	})
}

func (s *appServer) handleGetAppTheme(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.PathValue("clientId"))
	s.mu.Lock()
	defer s.mu.Unlock()
	actor, _, _ := s.resolveConsoleActorLocked(r)
	for _, a := range s.apps {
		if a.ClientID == key || a.ID == key {
			if !s.canManageAppLocked(actor, a) {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden", "message": "You do not have permission to view this application theme."})
				return
			}
			theme := s.effectivePublicThemeLocked(a)
			writeJSON(w, http.StatusOK, map[string]any{
				"clientId":          a.ClientID,
				"appName":           a.Name,
				"cleanCardEligible": s.isAppCleanCardEligibleLocked(a),
				"theme":             theme,
			})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"error": "application_not_found"})
}

func (s *appServer) handleUpdateAppTheme(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.PathValue("clientId"))
	var payload loginThemeConfig
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": "Invalid theme JSON payload"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	actor, _, _ := s.resolveConsoleActorLocked(r)
	for i := range s.apps {
		if s.apps[i].ClientID == key || s.apps[i].ID == key {
			if !s.canManageAppLocked(actor, s.apps[i]) {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden", "message": "You do not have permission to edit this application theme."})
				return
			}
			if s.apps[i].Locked {
				writeJSON(w, http.StatusLocked, map[string]any{"error": "application_locked", "message": "This application is locked. Unlock it before changing its login theme."})
				return
			}
			normalized := normalizeLoginTheme(payload, s.apps[i].Name)
			if (normalized.CleanCardMode || normalized.OAuthIdpOnly) && !s.isAppCleanCardEligibleLocked(s.apps[i]) {
				if actor.Role == "super_admin" {
					s.apps[i].CleanCardAuthorized = true
					s.persistAppCleanCardAuthorizedLocked()
				} else {
					errCode := "clean_card_requires_upgrade"
					if normalized.OAuthIdpOnly && !normalized.CleanCardMode {
						errCode = "oauth_idp_only_requires_upgrade"
					}
					writeJSON(w, http.StatusForbidden, map[string]any{
						"error":   errCode,
						"message": "纯净卡片页（去掉顶栏）与仅 OAuth IdP 登录模式仅限专业版/高级用户或由管理员特批的应用开启，请升级商业等级或联系管理员授权。",
					})
					return
				}
			}
			s.apps[i].LoginTheme = &normalized
			s.persistAppLocked(s.apps[i])
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":                true,
				"clientId":          s.apps[i].ClientID,
				"appName":           s.apps[i].Name,
				"cleanCardEligible": s.isAppCleanCardEligibleLocked(s.apps[i]),
				"theme":             normalized,
				"application":       s.serializeAppForActorLocked(s.apps[i], actor),
			})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"error": "application_not_found"})
}

func (s *appServer) handlePublicConnectors(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]map[string]any, 0, len(s.connectors))
	for _, c := range s.connectors {
		out = append(out, map[string]any{
			"id":          c.ID,
			"provider":    c.Provider,
			"displayName": c.DisplayName,
			"enabled":     c.Enabled,
			"extra":       map[string]string{"wechat_mode": c.Extra["wechat_mode"]},
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"connectors": out})
}

func (s *appServer) handleListConnectors(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{"connectors": s.serializeConnectorsLocked()})
}

func (s *appServer) handleReorderConnectors(w http.ResponseWriter, r *http.Request) {
	var body struct {
		OrderedIDs []string `json:"orderedIds"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if len(body.OrderedIDs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_order"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	byID := make(map[string]storedConnector, len(s.connectors))
	for _, c := range s.connectors {
		byID[c.ID] = c
	}
	seen := make(map[string]bool)
	next := make([]storedConnector, 0, len(s.connectors))
	for _, id := range body.OrderedIDs {
		if c, ok := byID[id]; ok && !seen[id] {
			next = append(next, c)
			seen[id] = true
		}
	}
	for _, c := range s.connectors {
		if !seen[c.ID] {
			next = append(next, c)
		}
	}
	s.connectors = next
	s.persistConnectorOrderLocked()
	writeJSON(w, http.StatusOK, map[string]any{"connectors": s.serializeConnectorsLocked()})
}

func (s *appServer) handleUpdateConnector(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Enabled      *bool             `json:"enabled"`
		ClientID     *string           `json:"clientId"`
		ClientSecret *string           `json:"clientSecret"`
		DisplayName  *string           `json:"displayName"`
		Extra        map[string]string `json:"extra"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.connectors {
		if s.connectors[i].ID == id {
			if body.Enabled != nil {
				s.connectors[i].Enabled = *body.Enabled
			}
			if body.DisplayName != nil && strings.TrimSpace(*body.DisplayName) != "" {
				s.connectors[i].DisplayName = strings.TrimSpace(*body.DisplayName)
			}
			if body.ClientID != nil {
				s.connectors[i].ClientID = strings.TrimSpace(*body.ClientID)
			}
			if body.ClientSecret != nil && strings.TrimSpace(*body.ClientSecret) != "" {
				sec := strings.TrimSpace(*body.ClientSecret)
				s.connectors[i].EncryptedSecret, _ = s.keys.EncryptSecret(sec)
				s.connectors[i].SecretPreview = maskSecret(sec)
			}
			if body.Extra != nil {
				if s.connectors[i].Extra == nil {
					s.connectors[i].Extra = map[string]string{}
				}
				for k, v := range body.Extra {
					s.connectors[i].Extra[k] = v
				}
			}
			s.connectors[i].UpdatedAt = time.Now().UTC().Format(time.RFC3339)
			s.persistConnectorLocked(s.connectors[i], i)
			writeJSON(w, http.StatusOK, map[string]any{"connectors": s.serializeConnectorsLocked()})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found"})
}

func isPrivateOrReservedNetIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		// Block CGNAT 100.64.0.0/10 and reserved >= 224
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return true
		}
		if v4[0] >= 224 || v4[0] == 0 {
			return true
		}
	}
	return false
}

func (s *appServer) handleDiscoverConnectorOIDC(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IssuerURL string `json:"issuerUrl"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	rawIssuer := strings.TrimSpace(body.IssuerURL)
	parsed, err := url.Parse(rawIssuer)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":   "invalid_issuer_url",
			"message": "OIDC Discovery requires a valid HTTPS issuer URL without credentials.",
		})
		return
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || host == "metadata.google.internal" || net.ParseIP(host) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":   "blocked_host",
			"message": "Local, internal metadata, or direct IP hosts are not allowed for OIDC discovery.",
		})
		return
	}

	normalized := strings.TrimRight(parsed.String(), "/")
	discoveryURL := normalized
	if !strings.HasSuffix(normalized, "/.well-known/openid-configuration") {
		discoveryURL = normalized + "/.well-known/openid-configuration"
	}

	dialer := &net.Dialer{Timeout: 4 * time.Second}
	client := &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return fmt.Errorf("redirects are disabled for OIDC discovery")
		},
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				h, port, splitErr := net.SplitHostPort(addr)
				if splitErr != nil {
					return nil, splitErr
				}
				ips, lookupErr := net.DefaultResolver.LookupIPAddr(ctx, h)
				if lookupErr != nil || len(ips) == 0 {
					return nil, fmt.Errorf("unable to resolve host")
				}
				for _, ipAddr := range ips {
					if isPrivateOrReservedNetIP(ipAddr.IP) {
						return nil, fmt.Errorf("blocked private or reserved IP address")
					}
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
			},
		},
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, discoveryURL, nil)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request", "message": err.Error()})
		return
	}
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "discovery_unreachable", "message": err.Error()})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":   "discovery_failed",
			"message": fmt.Sprintf("Discovery endpoint returned HTTP %d", resp.StatusCode),
		})
		return
	}

	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, 131072))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "discovery_read_failed", "message": err.Error()})
		return
	}

	var doc struct {
		Issuer                string   `json:"issuer"`
		AuthorizationEndpoint string   `json:"authorization_endpoint"`
		TokenEndpoint         string   `json:"token_endpoint"`
		UserinfoEndpoint      string   `json:"userinfo_endpoint"`
		JwksURI               string   `json:"jwks_uri"`
		EndSessionEndpoint    string   `json:"end_session_endpoint"`
		ScopesSupported       []string `json:"scopes_supported"`
	}
	if err := json.Unmarshal(rawBytes, &doc); err != nil || doc.AuthorizationEndpoint == "" || doc.TokenEndpoint == "" {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":   "invalid_discovery_doc",
			"message": "Discovery document is missing authorization_endpoint or token_endpoint.",
		})
		return
	}
	if doc.Issuer == "" {
		doc.Issuer = strings.TrimRight(rawIssuer, "/")
	}
	if len(doc.ScopesSupported) > 20 {
		doc.ScopesSupported = doc.ScopesSupported[:20]
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"discoveryUrl": discoveryURL,
		"discovery": map[string]any{
			"issuer":                 doc.Issuer,
			"authorization_endpoint": doc.AuthorizationEndpoint,
			"token_endpoint":         doc.TokenEndpoint,
			"userinfo_endpoint":      doc.UserinfoEndpoint,
			"jwks_uri":               doc.JwksURI,
			"end_session_endpoint":   doc.EndSessionEndpoint,
			"scopes_supported":       doc.ScopesSupported,
		},
	})
}

func (s *appServer) handleCreateConnector(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DisplayName  string            `json:"displayName"`
		ClientID     string            `json:"clientId"`
		ClientSecret string            `json:"clientSecret"`
		IssuerURL    string            `json:"issuerUrl"`
		Extra        map[string]string `json:"extra"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if strings.TrimSpace(body.DisplayName) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_name"})
		return
	}
	enc := ""
	preview := ""
	if strings.TrimSpace(body.ClientSecret) != "" {
		enc, _ = s.keys.EncryptSecret(strings.TrimSpace(body.ClientSecret))
		preview = maskSecret(strings.TrimSpace(body.ClientSecret))
	}
	extra := map[string]string{}
	for k, v := range body.Extra {
		if strings.TrimSpace(v) != "" {
			extra[k] = strings.TrimSpace(v)
		}
	}
	if strings.TrimSpace(body.IssuerURL) != "" {
		extra["discovery_url"] = strings.TrimSpace(body.IssuerURL)
	}
	created := storedConnector{
		ID:              "conn_custom_" + randomHex(4),
		Provider:        "custom_oidc",
		DisplayName:     strings.TrimSpace(body.DisplayName),
		Enabled:         true,
		ClientID:        defaultStr(strings.TrimSpace(body.ClientID), "oidc_"+randomHex(4)),
		EncryptedSecret: enc,
		SecretPreview:   preview,
		Extra:           extra,
		UpdatedAt:       time.Now().UTC().Format(time.RFC3339),
	}
	s.mu.Lock()
	s.connectors = append(s.connectors, created)
	s.persistConnectorLocked(created, len(s.connectors)-1)
	conns := s.serializeConnectorsLocked()
	s.mu.Unlock()
	writeJSON(w, http.StatusCreated, map[string]any{"id": created.ID, "connectors": conns})
}

func (s *appServer) handleListUsers(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"users":       s.users,
		"passkeys":    s.serializePasskeysLocked(""),
		"webhooks":    s.serializeWebhooksLocked(),
		"webhookLogs": s.webhookLogs,
	})
}

func (s *appServer) handleSimulateJit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email         string `json:"email"`
		DisplayName   string `json:"displayName"`
		Provider      string `json:"provider"`
		EmailVerified bool   `json:"emailVerified"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	labels := map[string]string{
		"apple":     "Apple",
		"google":    "Google",
		"wechat":    "微信 WeChat",
		"github":    "GitHub",
		"microsoft": "Microsoft",
		"passkey":   "Passkey (FIDO2)",
	}
	s.mu.Lock()
	action, usr := s.resolveOrLinkIdentityLocked(body.Provider, defaultStr(labels[body.Provider], body.Provider), body.Provider+"_"+randomHex(4), body.Email, body.DisplayName, body.EmailVerified)
	usersCopy := append([]identityUser(nil), s.users...)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"action": action, "user": usr, "users": usersCopy})
}

func (s *appServer) handleUserStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	me, _ := s.currentSessionUser(r)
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
	if nextStatus == "banned" && me.Sub == id {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "cannot_ban_self", "message": "You cannot suspend the administrator account you are currently signed into."})
		return
	}
	for i := range s.users {
		if s.users[i].ID == id {
			if nextStatus == "banned" && s.users[i].Role == "super_admin" && s.users[i].Status == "active" && s.countActiveAdminsLocked() <= 1 {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "last_admin", "message": "Cannot suspend the last active system administrator."})
				return
			}
			s.users[i].Status = nextStatus
			s.persistUserLocked(s.users[i])
			if nextStatus == "banned" {
				for tok, sess := range s.sessions {
					if sess.Sub == id {
						delete(s.sessions, tok)
						if s.repo != nil {
							_ = s.repo.DeleteSession(context.Background(), tok)
						}
					}
				}
				for _, wh := range s.webhooks {
					if !wh.Enabled {
						continue
					}
					sec, _ := s.keys.DecryptSecret(wh.SecretEnc)
					payloadBytes, _ := json.Marshal(map[string]any{
						"event":     "user.banned",
						"timestamp": time.Now().UTC().Format(time.RFC3339),
						"data": map[string]string{
							"user_id": s.users[i].ID,
							"email":   s.users[i].Email,
							"action":  "revoke_all_sessions",
						},
					})
					sig := risk.SignWebhookPayload(sec, payloadBytes)
					entry := webhookDeliveryLog{
						ID:              "whlog_" + randomHex(4),
						WebhookID:       wh.ID,
						TargetURL:       wh.TargetURL,
						Event:           "user.banned",
						UserEmail:       s.users[i].Email,
						SignatureHeader: sig,
						PayloadPreview:  string(payloadBytes),
						Status:          "signed_dispatched",
						Timestamp:       time.Now().UTC().Format(time.RFC3339),
					}
					s.webhookLogs = append([]webhookDeliveryLog{entry}, s.webhookLogs...)
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"user": s.users[i], "users": s.users, "webhookLogs": s.webhookLogs})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found"})
}

func (s *appServer) handleCreateWebhook(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name          string `json:"name"`
		TargetURL     string `json:"targetUrl"`
		SigningSecret string `json:"signingSecret"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if strings.TrimSpace(body.Name) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_name", "message": "Webhook name is required"})
		return
	}
	u, err := url.Parse(strings.TrimSpace(body.TargetURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_url", "message": "Webhook URL must use http(s)"})
		return
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || host == "169.254.169.254" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_url", "message": "Blocked private or metadata webhook host"})
		return
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_url", "message": "Blocked private or loopback IP address"})
		return
	}

	rawSec := defaultStr(strings.TrimSpace(body.SigningSecret), "whsec_"+randomHex(12))
	enc, _ := s.keys.EncryptSecret(rawSec)
	created := storedWebhook{
		ID:           "wh_" + randomHex(4),
		Name:         strings.TrimSpace(body.Name),
		TargetURL:    strings.TrimSpace(body.TargetURL),
		Events:       []string{"user.banned", "session.revoked"},
		Enabled:      true,
		SecretEnc:    enc,
		SecretMasked: maskSecret(rawSec),
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	s.mu.Lock()
	s.webhooks = append([]storedWebhook{created}, s.webhooks...)
	s.persistWebhookLocked(created)
	whs := s.serializeWebhooksLocked()
	s.mu.Unlock()
	writeJSON(w, http.StatusCreated, map[string]any{"id": created.ID, "webhooks": whs})
}

func (s *appServer) handleDeleteWebhook(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, wh := range s.webhooks {
		if wh.ID == id {
			s.webhooks = append(s.webhooks[:i], s.webhooks[i+1:]...)
			s.persistDeleteWebhookLocked(id)
			writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "webhooks": s.serializeWebhooksLocked()})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found"})
}

func (s *appServer) handleGetPolicy(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	policy := s.policy
	policy.SessionTtlHours = s.globalSessionTtlHoursLocked()
	s.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{"policy": policy})
}

func (s *appServer) handleUpdatePolicy(w http.ResponseWriter, r *http.Request) {
	var next authPolicyConfig
	if err := json.NewDecoder(r.Body).Decode(&next); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
		return
	}
	s.mu.Lock()
	if next.SessionTtlHours <= 0 {
		next.SessionTtlHours = s.globalSessionTtlHoursLocked()
	} else {
		next.SessionTtlHours = sanitizeGlobalSessionTtlHours(next.SessionTtlHours)
	}
	s.policy = next
	s.persistPolicyLocked()
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"policy": next})
}

func (s *appServer) handleTestBruteForce(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email string `json:"email"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	email := strings.ToLower(defaultStr(body.Email, "probe@acme-corp.com"))

	s.mu.Lock()
	defer s.mu.Unlock()
	s.loginFails[email]++
	attempts := s.loginFails[email]
	dur := risk.BackoffDuration(attempts)
	locked := attempts >= s.policy.LockoutThreshold && dur > 0
	if locked {
		s.lockUntil[email] = time.Now().Add(dur)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"email":        email,
		"attempts":     attempts,
		"backoffSec":   int(dur.Seconds()),
		"locked":       locked,
		"cacheBackend": s.activeCacheModeLocked(),
	})
}

// ============================================================================
// Pure Utilities
// ============================================================================

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randomDigits(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	var sb strings.Builder
	for _, v := range b {
		sb.WriteByte('0' + (v % 10))
	}
	return sb.String()
}

func generateUserCode() string {
	const alphabet = "BCDFGHJKLMNPQRSTVWXZ23456789"
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	var sb strings.Builder
	for i, v := range b {
		if i == 4 {
			sb.WriteByte('-')
		}
		sb.WriteByte(alphabet[int(v)%len(alphabet)])
	}
	return sb.String()
}

func maskSecret(s string) string {
	if len(s) <= 8 {
		return "••••••••"
	}
	return s[:4] + "••••••••" + s[len(s)-4:]
}

func defaultStr(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

func isAllowedRedirect(target string, allowlist []string) bool {
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	for _, allowed := range allowlist {
		if allowed == target {
			return true
		}
	}
	return false
}
