package api

import (
	"compress/gzip"
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/websocket"
	"github.com/wimotek/chromium-sync-hub/internal/config"
	"github.com/wimotek/chromium-sync-hub/internal/notify"
	"github.com/wimotek/chromium-sync-hub/internal/store"
	"github.com/wimotek/chromium-sync-hub/internal/syncer"
	"github.com/wimotek/chromium-sync-hub/internal/traffic"
	"github.com/wimotek/chromium-sync-hub/internal/tunnel"
	"github.com/wimotek/chromium-sync-hub/webui"
	"github.com/wimotek/hubcore/pkg/cache"
	"github.com/wimotek/hubcore/pkg/cdprouter"
	"github.com/wimotek/hubcore/pkg/chromiumsync"
	"github.com/wimotek/hubcore/pkg/edgeagent"
	"github.com/wimotek/hubcore/pkg/hubnet"
	"github.com/wimotek/hubcore/pkg/oidcauth"
)

// Server wires all Hub HTTP, WebSocket, CDP Gateway, MCP, and SPA routes.
type Server struct {
	cfg     *config.Config
	store   *store.Store
	cache   *cache.Manager
	traffic *traffic.Service
	tunnel  *tunnel.Manager
	syncer  *syncer.Service
	notify  *notify.Service
	audit    *chromiumsync.AuditLogger
	tickets  *edgeagent.SessionTicketManager
	oidc     *oidcauth.Client
	router   *cdprouter.Router
	upgrader websocket.Upgrader
	mux      *http.ServeMux
	setupMux atomic.Pointer[http.ServeMux]
}

// NewServer builds the HTTP handler tree for chromium-sync Hub.
func NewServer(
	cfg *config.Config,
	st *store.Store,
	cm *cache.Manager,
	tr *traffic.Service,
	tm *tunnel.Manager,
	sy *syncer.Service,
	nf *notify.Service,
	audit *chromiumsync.AuditLogger,
) *Server {
	s := &Server{
		cfg:     cfg,
		store:   st,
		cache:   cm,
		traffic: tr,
		tunnel:  tm,
		syncer:  sy,
		notify:  nf,
		audit:   audit,
		tickets: edgeagent.NewSessionTicketManager(cfg.JWTSecret),
		upgrader: websocket.Upgrader{
			ReadBufferSize:  32 * 1024,
			WriteBufferSize: 32 * 1024,
			CheckOrigin:     func(r *http.Request) bool { return true },
		},
		mux: http.NewServeMux(),
	}
	s.oidc = oidcauth.NewClient(s.buildOIDCConfigFromStore())
	s.router = cdprouter.NewRouter(s.buildRouterConfigFromStore(), cm)
	s.registerRoutes()
	return s
}

func (s *Server) registerRoutes() {
	m := s.mux

	// Healthcheck
	m.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":  "ok",
			"engine":  "go-native",
			"version": s.cfg.Version,
		})
	})

	// Auth & wimotek/Oauth Unified SSO (OIDC 1.0 + PKCE S256)
	m.HandleFunc("GET /api/auth/status", s.handleAuthStatus)
	m.HandleFunc("GET /api/auth/oauth/status", s.handleOAuthPublicStatus)
	m.HandleFunc("GET /api/auth/oauth/pending", s.handleOIDCPending)
	m.HandleFunc("POST /api/auth/oauth/bind", s.handleOIDCBind)
	m.HandleFunc("GET /login", s.handleOIDCLogin)
	m.HandleFunc("GET /auth/callback", s.handleOIDCCallback)
	m.HandleFunc("GET /auth/callback/", s.handleOIDCCallback)
	m.HandleFunc("GET /logout", s.handleOIDCLogout)
	m.HandleFunc("POST /logout", s.handleOIDCLogout)
	m.HandleFunc("GET /api/captcha", s.handleCaptcha)
	m.HandleFunc("POST /api/login", s.handleLogin)
	m.HandleFunc("GET /api/profile", s.requireAdmin(s.handleGetProfile))
	m.HandleFunc("POST /api/profile", s.requireAdmin(s.handleUpdateProfile))
	m.HandleFunc("GET /api/admin/oauth/settings", s.requireAdmin(s.handleAdminGetOAuthSettings))
	m.HandleFunc("POST /api/admin/oauth/settings", s.requireAdmin(s.handleAdminUpdateOAuthSettings))
	m.HandleFunc("POST /api/admin/oauth/test", s.requireAdmin(s.handleAdminTestOAuth))
	m.HandleFunc("DELETE /api/admin/oauth/identities/{provider}/{sub}", s.requireAdmin(s.handleAdminUnlinkOAuth))

	// Setup routes are mounted conditionally via s.setupMux and removed after completion.
	s.registerSetupRoutes()
	// System & Cache & Traffic
	m.HandleFunc("GET /api/system/runtime-info", s.requireAdmin(s.handleRuntimeInfo))
	m.HandleFunc("GET /api/system/cache/status", s.requireAdmin(s.handleCacheStatus))
	m.HandleFunc("POST /api/system/cache/test", s.requireAdmin(s.handleCacheTest))
	m.HandleFunc("POST /api/system/cache/reload", s.requireAdmin(s.handleCacheReload))
	m.HandleFunc("POST /api/system/cache/reconnect", s.requireAdmin(s.handleCacheReconnect))
	m.HandleFunc("POST /api/system/cache/flush", s.requireAdmin(s.handleCacheFlush))
	m.HandleFunc("GET /api/traffic/summary", s.requireAdmin(s.handleTrafficSummary))
	m.HandleFunc("GET /api/nodes/{id}/traffic", s.requireAdmin(s.handleNodeTraffic))
	m.HandleFunc("POST /api/nodes/{id}/traffic/reset", s.requireAdmin(s.handleNodeTrafficReset))

	// Nodes & TOFU & Reverse Tunnel & Edge Discovery
	m.HandleFunc("GET /api/nodes/tofu-settings", s.requireAdmin(s.handleGetTOFUSettings))
	m.HandleFunc("POST /api/nodes/tofu-settings", s.requireAdmin(s.handleUpdateTOFUSettings))
	m.HandleFunc("GET /api/node-groups", s.requireAdmin(s.handleListNodeGroups))
	m.HandleFunc("GET /api/nodes", s.requireAdmin(s.handleListNodes))
	m.HandleFunc("POST /api/nodes", s.requireAdmin(s.handleCreateNode))
	m.HandleFunc("PUT /api/nodes/{id}", s.requireAdmin(s.handleUpdateNode))
	m.HandleFunc("DELETE /api/nodes/{id}", s.requireAdmin(s.handleDeleteNode))
	m.HandleFunc("POST /api/nodes/{id}/approve", s.requireAdmin(s.handleApproveNode))
	m.HandleFunc("POST /api/nodes/{id}/reject", s.requireAdmin(s.handleRejectNode))
	m.HandleFunc("POST /api/nodes/reset-join-token", s.requireAdmin(s.handleResetJoinToken))
	m.HandleFunc("GET /api/nodes/detect-mode", s.handleDetectMode)
	m.HandleFunc("POST /api/nodes/detect-mode", s.handleDetectMode)
	m.HandleFunc("POST /api/nodes/{id}/detect-network", s.requireAdmin(s.handleDetectNodeNetwork))
	m.HandleFunc("POST /api/nodes/auto-register", s.handleAutoRegister)
	m.HandleFunc("GET /api/nodes/audit-logs", s.requireAdmin(s.handleGetAuditLogs))
	m.HandleFunc("DELETE /api/nodes/audit-logs", s.requireAdmin(s.handleClearAuditLogs))
	m.HandleFunc("GET /api/nodes/reverse-tunnel", s.handleReverseTunnelWS)
	m.HandleFunc("GET /api/nodes/{id}/cookie-details", s.requireAdmin(s.handleNodeCookieDetails))
	m.HandleFunc("POST /api/nodes/{id}/probe", s.requireAdmin(s.handleProbeNode))
	m.HandleFunc("POST /api/nodes/{id}/toggle-tunnel", s.requireAdmin(s.handleToggleTunnel))
	m.HandleFunc("POST /api/nodes/{id}/toggle-source", s.requireAdmin(s.handleToggleSource))
	m.HandleFunc("POST /api/nodes/{id}/set-source", s.requireAdmin(s.handleSetSource))
	m.HandleFunc("POST /api/nodes/{id}/toggle-enabled", s.requireAdmin(s.handleToggleEnabled))
	m.HandleFunc("POST /api/nodes/{id}/toggle-api", s.requireAdmin(s.handleToggleAPI))

	// Sync Policies & Cookie Policy & Logs
	m.HandleFunc("GET /api/sync/policies", s.requireAdmin(s.handleListPolicies))
	m.HandleFunc("POST /api/sync/policies", s.requireAdmin(s.handleCreatePolicy))
	m.HandleFunc("PUT /api/sync/policies/{id}", s.requireAdmin(s.handleUpdatePolicy))
	m.HandleFunc("DELETE /api/sync/policies/{id}", s.requireAdmin(s.handleDeletePolicy))
	m.HandleFunc("POST /api/sync/policies/{id}/toggle", s.requireAdmin(s.handleTogglePolicy))
	m.HandleFunc("POST /api/sync/policies/{id}/run", s.requireAdmin(s.handleRunPolicy))
	m.HandleFunc("GET /api/cookie-policy", s.requireAdmin(s.handleGetCookiePolicy))
	m.HandleFunc("POST /api/cookie-policy", s.requireAdmin(s.handleUpdateCookiePolicy))
	m.HandleFunc("POST /api/cookie-policy/cleanup-now", s.requireAdmin(s.handleCleanupNow))
	m.HandleFunc("GET /api/sync/logs", s.requireAdmin(s.handleListSyncLogs))
	m.HandleFunc("DELETE /api/sync/logs", s.requireAdmin(s.handleClearSyncLogs))

	// SSH Keys & Notifications
	m.HandleFunc("GET /api/ssh-keys", s.requireAdmin(s.handleListSSHKeys))
	m.HandleFunc("POST /api/ssh-keys", s.requireAdmin(s.handleUploadSSHKey))
	m.HandleFunc("PUT /api/ssh-keys/{filename}", s.requireAdmin(s.handleUpdateSSHKey))
	m.HandleFunc("DELETE /api/ssh-keys/{filename}", s.requireAdmin(s.handleDeleteSSHKey))
	m.HandleFunc("GET /api/notifications/settings", s.requireAdmin(s.handleGetNotifySettings))
	m.HandleFunc("POST /api/notifications/settings", s.requireAdmin(s.handleUpdateNotifySettings))
	m.HandleFunc("POST /api/notifications/test-email", s.requireAdmin(s.handleTestEmail))
	m.HandleFunc("POST /api/notifications/test-serverchan", s.requireAdmin(s.handleTestServerChan))

	// Open API v1
	m.HandleFunc("GET /api/remote-access", s.requireAdmin(s.handleGetRemoteAccess))
	m.HandleFunc("POST /api/remote-access", s.requireAdmin(s.handleUpdateRemoteAccess))
	m.HandleFunc("GET /api/v1/nodes", s.requireAPIKey(s.handleV1ListNodes))
	m.HandleFunc("GET /api/v1/nodes/{id}/cookies", s.requireAPIKey(s.handleV1GetCookies))
	m.HandleFunc("POST /api/v1/nodes/{id}/cookies", s.requireAPIKey(s.handleV1InjectCookies))
	m.HandleFunc("POST /api/v1/sync", s.requireAPIKey(s.handleV1Sync))

	m.HandleFunc("GET /api/v1/router/status", s.requireAPIKey(s.handleRouterStatus))
	m.HandleFunc("POST /api/v1/router/pick", s.requireAPIKey(s.handleRouterPick))
	m.HandleFunc("GET /api/admin/router/settings", s.requireAdmin(s.handleRouterStatus))
	m.HandleFunc("POST /api/admin/router/settings", s.requireAdmin(s.handleAdminUpdateRouterSettings))
	m.HandleFunc("POST /api/admin/router/reset-circuit", s.requireAdmin(s.handleAdminResetCircuit))

	// CDP Gateway — Mode 1 (Unified Entry with auto-routing, probe, circuit breaker, sticky session & failover)
	m.HandleFunc("GET /cdp/gateway/json/version", s.requireAPIKey(s.handleCDPGatewayVersion))
	m.HandleFunc("GET /cdp/gateway/json/list", s.requireAPIKey(s.handleCDPGatewayList))
	m.HandleFunc("GET /cdp/gateway/json", s.requireAPIKey(s.handleCDPGatewayList))
	m.HandleFunc("GET /cdp/gateway/ws", s.requireAPIKey(s.handleCDPGatewayWS))
	m.HandleFunc("GET /cdp/gateway", s.requireAPIKey(s.handleCDPGatewayVersion))

	// CDP Gateway — Mode 2 (Client Self-Pick Node with pre-probe & circuit breaker protection)
	m.HandleFunc("GET /cdp/{id}/json/version", s.requireAPIKey(s.handleCDPVersion))
	m.HandleFunc("GET /cdp/{id}/json/list", s.requireAPIKey(s.handleCDPList))
	m.HandleFunc("GET /cdp/{id}/json", s.requireAPIKey(s.handleCDPList))
	m.HandleFunc("GET /cdp/{id}/ws", s.requireAPIKey(s.handleCDPWS))
	m.HandleFunc("GET /cdp/{id}", s.requireAPIKey(s.handleCDPVersion))

	// MCP Streamable HTTP
	m.HandleFunc("/mcp", s.requireAPIKey(s.handleMCP))
	m.HandleFunc("/mcp/", s.requireAPIKey(s.handleMCP))

	// Public AI-Accessible API Documentation
	m.HandleFunc("GET /llms.txt", s.handleLLMsTxt)
	m.HandleFunc("GET /llms-full.txt", s.handleLLMsFullTxt)
	m.HandleFunc("GET /openapi.json", s.handleOpenAPI)
	m.HandleFunc("GET /.well-known/mcp.json", s.handleMCPManifest)
	m.HandleFunc("GET /api/docs/ai", s.handleAIDocsJSON)
	m.HandleFunc("GET /docs", s.handleDocsHTML)

	// Frontend SPA static files fallback
	m.HandleFunc("/", s.handleSPA)
}

// Handler wraps the router with CORS, security headers, rate limiting, and optional gzip compression.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")

		// Restrict CORS to same-origin or explicitly configured public URL (no wildcard on authenticated routes)
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
			if strings.Contains(origin, r.Host) || (s.cfg.PublicURL != "" && strings.HasPrefix(s.cfg.PublicURL, origin)) {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-API-Key, X-Join-Token, X-Session-Ticket, Mcp-Session-Id, X-Session-Id")
				w.Header().Set("Access-Control-Expose-Headers", "Mcp-Session-Id, X-CDP-Node-Id, X-CDP-Strategy, X-CDP-Sticky-Hit, X-CDP-Circuit-State, X-CDP-Failover-From, X-CDP-Session-Reset")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			}
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		// Skip rate-limit & gzip for WebSocket upgrades
		isWS := strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
		if !isWS && strings.HasPrefix(r.URL.Path, "/api/") {
			ip := hubnet.GetClientIP(r)
			cnt, _ := s.cache.IncrWindow(r.Context(), "http:"+ip, time.Minute)
			if int(cnt) > s.cfg.RateLimitPerMin {
				writeError(w, http.StatusTooManyRequests, "Rate limit exceeded, please retry later")
				return
			}
		}

		// Setup Wizard dynamic route gate: completely unmounted (404) once installation finishes.
		if strings.HasPrefix(r.URL.Path, "/api/setup/") || r.URL.Path == "/api/setup" {
			sm := s.setupMux.Load()
			if sm == nil || !s.store.IsSetupRequired(s.cfg) {
				s.setupMux.Store(nil)
				writeError(w, http.StatusNotFound, "Not found")
				return
			}
			sm.ServeHTTP(w, r)
			return
		}

		// GZip compression for non-WS JSON/HTML/JS/CSS responses
		if !isWS && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") && !strings.HasPrefix(r.URL.Path, "/mcp") {
			gz := gzip.NewWriter(w)
			defer gz.Close()
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Add("Vary", "Accept-Encoding")
			grw := &gzipResponseWriter{ResponseWriter: w, writer: gz}
			s.mux.ServeHTTP(grw, r)
			return
		}

		s.mux.ServeHTTP(w, r)
	})
}

func (s *Server) registerSetupRoutes() {
	if !s.store.IsSetupRequired(s.cfg) {
		s.setupMux.Store(nil)
		return
	}
	sm := http.NewServeMux()
	sm.HandleFunc("GET /api/setup/status", s.handleSetupStatus)
	sm.HandleFunc("POST /api/setup/test-db", s.handleSetupTestDB)
	sm.HandleFunc("POST /api/setup/test-redis", s.handleSetupTestRedis)
	sm.HandleFunc("POST /api/setup/complete", s.handleSetupComplete)
	s.setupMux.Store(sm)
}

func (s *Server) disableSetupRoutes() {
	s.setupMux.Store(nil)
}

type gzipResponseWriter struct {
	http.ResponseWriter
	writer io.Writer
}

func (g *gzipResponseWriter) Write(b []byte) (int, error) {
	return g.writer.Write(b)
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimRight(r.URL.Path, "/")
	if (p == "/setup" || p == "/install") && !s.store.IsSetupRequired(s.cfg) {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	hubnet.ServeEmbeddedSPA(w, r, webui.DistFS(), s.cfg.FrontendDistDir, s.cfg.ServeFrontend, map[string]any{
		"service": "Wimotek Chromium Sync Hub (Go Native API Mode)",
		"version": s.cfg.Version,
		"mode":    "api-only",
	})
}

// --- Auth Middlewares ---

func (s *Server) issueAdminJWT(username string) (string, error) {
	claims := jwt.MapClaims{
		"sub": username,
		"exp": time.Now().Add(7 * 24 * time.Hour).Unix(),
		"iat": time.Now().Unix(),
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return tok.SignedString([]byte(s.cfg.JWTSecret))
}

func (s *Server) verifyAdminJWT(tokenStr string) (string, bool) {
	tokenStr = strings.TrimSpace(strings.TrimPrefix(tokenStr, "Bearer "))
	if tokenStr == "" {
		return "", false
	}
	tok, err := jwt.Parse(tokenStr, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, jwt.ErrSignatureInvalid
		}
		return []byte(s.cfg.JWTSecret), nil
	})
	if err != nil || !tok.Valid {
		return "", false
	}
	if claims, ok := tok.Claims.(jwt.MapClaims); ok {
		if sub, ok := claims["sub"].(string); ok && sub != "" {
			return sub, true
		}
	}
	return "", false
}

func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if auth == "" {
			auth = r.URL.Query().Get("token")
		}
		if _, ok := s.verifyAdminJWT(auth); !ok {
			writeError(w, http.StatusUnauthorized, "Unauthorized: valid admin Bearer token required")
			return
		}
		next(w, r)
	}
}

func (s *Server) extractAPIKey(r *http.Request) string {
	if k := strings.TrimSpace(r.Header.Get("X-API-Key")); k != "" {
		return k
	}
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return strings.TrimSpace(r.URL.Query().Get("api_key"))
}

func (s *Server) requireAPIKey(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.store.GetSettingDefault("remote_api_enabled", "1") != "1" {
			writeError(w, http.StatusForbidden, "Remote API / CDP Gateway / MCP is disabled")
			return
		}
		provided := s.extractAPIKey(r)
		expected := s.store.GetSettingDefault("api_key", "")
		// Also accept valid admin JWT for convenience from Web UI
		if _, isAdmin := s.verifyAdminJWT(provided); isAdmin {
			next(w, r)
			return
		}
		if provided == "" || expected == "" || subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
			writeError(w, http.StatusUnauthorized, "Invalid or missing API Key")
			return
		}
		next(w, r)
	}
}

// --- JSON & Path Helpers ---

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{
		"detail":  msg,
		"error":   msg,
		"success": false,
	})
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024))
	return dec.Decode(dst)
}

func pathID(r *http.Request) (int64, error) {
	return strconv.ParseInt(r.PathValue("id"), 10, 64)
}

func queryInt(r *http.Request, key string, def int) int {
	if v := strings.TrimSpace(r.URL.Query().Get(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func (s *Server) withTimeout(r *http.Request, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), d)
}
