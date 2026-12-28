package api

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/websocket"
	"github.com/wimotek/chromium-sync-saas/internal/billing"
	"github.com/wimotek/chromium-sync-saas/internal/config"
	"github.com/wimotek/chromium-sync-saas/internal/geoip"
	"github.com/wimotek/chromium-sync-saas/internal/notify"
	"github.com/wimotek/chromium-sync-saas/internal/store"
	"github.com/wimotek/chromium-sync-saas/internal/syncer"
	"github.com/wimotek/chromium-sync-saas/internal/tunnel"
	"github.com/wimotek/chromium-sync-saas/web"
	"github.com/wimotek/hubcore/pkg/cache"
	"github.com/wimotek/hubcore/pkg/cdprouter"
	"github.com/wimotek/hubcore/pkg/edgeagent"
	"github.com/wimotek/hubcore/pkg/hubnet"
	"github.com/wimotek/hubcore/pkg/oidcauth"
)

type ctxKey string

const userCtxKey ctxKey = "saas_user"

// Server wires all HTTP, WebSocket, CDP Gateway, and MCP routes for the multi-tenant SaaS Hub.
type Server struct {
	cfg      *config.Config
	store    *store.Store
	cache    *cache.Manager
	billing  *billing.Service
	tunnel   *tunnel.Manager
	syncer   *syncer.Service
	notify   *notify.Service
	geoip    *geoip.Service
	tickets  *edgeagent.SessionTicketManager
	oidc     *oidcauth.Client
	router   *cdprouter.Router
	upgrader websocket.Upgrader
	mux      *http.ServeMux
	setupMux atomic.Pointer[http.ServeMux]
}

func NewServer(
	cfg *config.Config,
	st *store.Store,
	cm *cache.Manager,
	bs *billing.Service,
	tm *tunnel.Manager,
	ss *syncer.Service,
	ns *notify.Service,
	gs *geoip.Service,
) *Server {
	s := &Server{
		cfg:     cfg,
		store:   st,
		cache:   cm,
		billing: bs,
		tunnel:  tm,
		syncer:  ss,
		notify:  ns,
		geoip:   gs,
		tickets: edgeagent.NewSessionTicketManager(cfg.JWTSecret),
		upgrader: websocket.Upgrader{
			ReadBufferSize:  64 * 1024,
			WriteBufferSize: 64 * 1024,
			CheckOrigin: func(r *http.Request) bool {
				origin := strings.TrimSpace(r.Header.Get("Origin"))
				if origin == "" {
					return true
				}
				return strings.Contains(origin, r.Host) || (cfg.PublicURL != "" && strings.HasPrefix(cfg.PublicURL, origin))
			},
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

	// Health
	m.HandleFunc("GET /health", s.handleHealth)

	// Setup Wizard routes are mounted conditionally via s.setupMux and removed after completion.
	s.registerSetupRoutes()

	// Auth, Users, Profile, Referrals
	m.HandleFunc("GET /api/auth/status", s.handleAuthStatus)
	m.HandleFunc("GET /api/captcha", s.handleCaptcha)
	m.HandleFunc("POST /api/auth/send-email-code", s.handleSendEmailCode)
	m.HandleFunc("POST /api/register", s.handleRegister)
	m.HandleFunc("POST /api/login", s.handleLogin)
	m.HandleFunc("GET /api/profile", s.requireUser(s.handleGetProfile))
	m.HandleFunc("GET /api/referrals/overview", s.requireUser(s.handleReferralOverview))
	m.HandleFunc("POST /api/profile/rotate-credentials", s.requireUser(s.handleRotateCredentials))
	m.HandleFunc("POST /api/user/password", s.requireUser(s.handleChangePassword))

	// wimotek/Oauth Unified SSO (OIDC 1.0 + PKCE S256)
	m.HandleFunc("GET /login", s.handleOIDCLogin)
	m.HandleFunc("GET /auth/callback", s.handleOIDCCallback)
	m.HandleFunc("GET /auth/callback/", s.handleOIDCCallback)
	m.HandleFunc("GET /logout", s.handleOIDCLogout)
	m.HandleFunc("POST /logout", s.handleOIDCLogout)
	m.HandleFunc("GET /api/auth/oauth/pending", s.handleOIDCPending)
	m.HandleFunc("POST /api/auth/oauth/bind", s.handleOIDCBind)
	m.HandleFunc("POST /api/auth/oauth/register", s.handleOIDCRegister)

	// Announcements
	m.HandleFunc("GET /api/announcements/public", s.handlePublicAnnouncements)
	m.HandleFunc("GET /api/announcements", s.requireUser(s.handleUserAnnouncements))
	m.HandleFunc("GET /api/admin/announcements", s.requireAdmin(s.handleAdminListAnnouncements))
	m.HandleFunc("POST /api/admin/announcements", s.requireAdmin(s.handleAdminCreateAnnouncement))
	m.HandleFunc("PUT /api/admin/announcements/{id}", s.requireAdmin(s.handleAdminUpdateAnnouncement))
	m.HandleFunc("DELETE /api/admin/announcements/{id}", s.requireAdmin(s.handleAdminDeleteAnnouncement))

	// Audit Logs
	m.HandleFunc("GET /api/audit/logs", s.requireUser(s.handleAuditLogs))
	m.HandleFunc("GET /api/audit/export", s.requireUser(s.handleAuditExport))

	// Plans, Billing, Promos & Recharges
	m.HandleFunc("GET /api/plans", s.handleListPlans)
	m.HandleFunc("POST /api/plans/subscribe", s.requireUser(s.handleSubscribePlan))
	m.HandleFunc("GET /api/billing/overview", s.requireUser(s.handleBillingOverview))
	m.HandleFunc("POST /api/billing/promo/monthly-claim", s.requireUser(s.handleMonthlyClaim))
	m.HandleFunc("POST /api/billing/promo/daily-checkin", s.requireUser(s.handleDailyCheckin))
	m.HandleFunc("POST /api/billing/recharge/create", s.requireUser(s.handleCreateRechargeOrder))
	m.HandleFunc("GET /api/billing/recharge/orders", s.requireUser(s.handleListMyRechargeOrders))
	m.HandleFunc("GET /api/billing/recharge/orders/{order_no}", s.requireUser(s.handleGetMyRechargeOrder))
	m.HandleFunc("POST /api/billing/recharge/orders/{order_no}/cancel", s.requireUser(s.handleCancelMyRechargeOrder))
	// Dispatched in one route to avoid Go 1.22+ ServeMux conflict between
	// /api/billing/recharge/{order_no}/sandbox-pay and /api/billing/recharge/notify/{channel}.
	m.HandleFunc("POST /api/billing/recharge/{seg1}/{seg2}", s.handleRechargeTwoSegmentPOST)
	m.HandleFunc("POST /api/billing/recharge", s.requireUser(s.handleQuickRecharge))

	// Shared Node Market, Leases & Traffic
	m.HandleFunc("GET /api/market/nodes", s.requireUser(s.handleListMarketNodes))
	m.HandleFunc("POST /api/market/nodes/{id}/lease", s.requireUser(s.handleLeaseMarketNode))
	m.HandleFunc("POST /api/market/lease/batch-random", s.requireUser(s.handleBatchRandomLease))
	m.HandleFunc("GET /api/leases", s.requireUser(s.handleListMyLeases))
	m.HandleFunc("POST /api/leases/{id}/stop", s.requireUser(s.handleStopLease))
	m.HandleFunc("GET /api/traffic/summary", s.requireUser(s.handleTrafficSummary))

	// Tenant Nodes & Edge Agent Reverse Tunnel
	m.HandleFunc("GET /api/node-groups", s.requireUser(s.handleNodeGroups))
	m.HandleFunc("GET /api/nodes", s.requireUser(s.handleListNodes))
	m.HandleFunc("PUT /api/nodes/{id}", s.requireUser(s.handleUpdateNode))
	m.HandleFunc("POST /api/nodes/{id}/share", s.requireUser(s.handleUpdateNodeShare))
	m.HandleFunc("DELETE /api/nodes/{id}", s.requireUser(s.handleDeleteNode))
	m.HandleFunc("GET /api/nodes/detect-mode", s.handleDetectMode)
	m.HandleFunc("POST /api/nodes/detect-mode", s.handleDetectMode)
	m.HandleFunc("POST /api/nodes/auto-register", s.handleAutoRegister)
	m.HandleFunc("GET /api/nodes/reverse-tunnel", s.handleReverseTunnelWS)
	m.HandleFunc("GET /api/nodes/{id}/cookie-details", s.requireUser(s.handleNodeCookieDetails))
	m.HandleFunc("POST /api/cookies/delete-global", s.requireUser(s.handleDeleteCookiesGlobal))
	m.HandleFunc("POST /api/nodes/{id}/probe", s.requireUser(s.handleNodeProbe))
	m.HandleFunc("POST /api/nodes/{id}/toggle-tunnel", s.requireUser(s.handleNodeToggleTunnel))
	m.HandleFunc("POST /api/nodes/{id}/toggle-source", s.requireUser(s.handleNodeToggleSource))
	m.HandleFunc("POST /api/nodes/{id}/toggle-enabled", s.requireUser(s.handleNodeToggleEnabled))
	m.HandleFunc("POST /api/nodes/{id}/detect-region", s.requireUser(s.handleNodeDetectRegion))
	m.HandleFunc("POST /api/nodes/{id}/toggle-api", s.requireUser(s.handleNodeToggleAPI))

	// Sync Policies & Cookie Policy & Logs
	m.HandleFunc("GET /api/sync/policies", s.requireUser(s.handleListSyncPolicies))
	m.HandleFunc("POST /api/sync/policies", s.requireUser(s.handleCreateSyncPolicy))
	m.HandleFunc("PUT /api/sync/policies/{id}", s.requireUser(s.handleUpdateSyncPolicy))
	m.HandleFunc("DELETE /api/sync/policies/{id}", s.requireUser(s.handleDeleteSyncPolicy))
	m.HandleFunc("POST /api/sync/policies/{id}/toggle", s.requireUser(s.handleToggleSyncPolicy))
	m.HandleFunc("POST /api/sync/policies/{id}/run", s.requireUser(s.handleRunSyncPolicy))
	m.HandleFunc("GET /api/cookie-policy", s.requireUser(s.handleGetCookiePolicy))
	m.HandleFunc("POST /api/cookie-policy", s.requireUser(s.handleSaveCookiePolicy))
	m.HandleFunc("POST /api/cookie-policy/cleanup-now", s.requireUser(s.handleCleanupNow))
	m.HandleFunc("GET /api/sync/logs", s.requireUser(s.handleListSyncLogs))
	m.HandleFunc("DELETE /api/sync/logs", s.requireUser(s.handleClearSyncLogs))

	// Notifications
	m.HandleFunc("GET /api/notifications/channels", s.requireAdmin(s.handleListNotifyChannels))
	m.HandleFunc("POST /api/notifications/channels/{channel_id}", s.requireAdmin(s.handleSaveNotifyChannel))
	m.HandleFunc("POST /api/notifications/channels/{channel_id}/test", s.requireAdmin(s.handleTestNotifyChannel))
	m.HandleFunc("GET /api/notifications/routing", s.requireAdmin(s.handleGetNotifyRouting))
	m.HandleFunc("POST /api/notifications/routing", s.requireAdmin(s.handleSaveNotifyRouting))
	m.HandleFunc("GET /api/notifications/logs", s.requireAdmin(s.handleListNotifyLogs))
	m.HandleFunc("GET /api/notifications/settings", s.requireAdmin(s.handleGetNotifySettings))
	m.HandleFunc("POST /api/notifications/settings", s.requireAdmin(s.handleSaveNotifySettings))
	m.HandleFunc("POST /api/notifications/test-email", s.requireAdmin(s.handleTestNotifyEmail))

	// Admin & System
	m.HandleFunc("GET /api/admin/settings", s.requireAdmin(s.handleAdminGetSettings))
	m.HandleFunc("POST /api/admin/settings", s.requireAdmin(s.handleAdminSaveSettings))
	m.HandleFunc("GET /api/admin/overview", s.requireAdmin(s.handleAdminOverview))
	m.HandleFunc("GET /api/admin/db/backups", s.requireAdmin(s.handleAdminListBackups))
	m.HandleFunc("POST /api/admin/db/backup-now", s.requireAdmin(s.handleAdminBackupNow))
	m.HandleFunc("PUT /api/admin/db/backup-config", s.requireAdmin(s.handleAdminSaveBackupConfig))
	m.HandleFunc("GET /api/admin/db/backups/{filename}", s.requireAdmin(s.handleAdminDownloadBackup))
	m.HandleFunc("DELETE /api/admin/db/backups/{filename}", s.requireAdmin(s.handleAdminDeleteBackup))
	m.HandleFunc("GET /api/admin/users", s.requireAdmin(s.handleAdminListUsers))
	m.HandleFunc("POST /api/admin/users", s.requireAdmin(s.handleAdminCreateUser))
	m.HandleFunc("PUT /api/admin/users/{uid}", s.requireAdmin(s.handleAdminUpdateUser))
	m.HandleFunc("DELETE /api/admin/users/{uid}", s.requireAdmin(s.handleAdminDeleteUser))
	m.HandleFunc("GET /api/admin/referrals", s.requireAdmin(s.handleAdminListReferrals))
	m.HandleFunc("GET /api/admin/levels", s.requireAdmin(s.handleAdminListLevels))
	m.HandleFunc("PUT /api/admin/levels/{id}", s.requireAdmin(s.handleAdminUpdateLevel))
	m.HandleFunc("POST /api/admin/levels/evaluate", s.requireAdmin(s.handleAdminEvaluateLevels))
	m.HandleFunc("PUT /api/admin/plans/{pid}", s.requireAdmin(s.handleAdminUpdatePlan))
	m.HandleFunc("POST /api/admin/leases/{id}/revoke", s.requireAdmin(s.handleAdminRevokeLease))
	m.HandleFunc("GET /api/admin/recharges", s.requireAdmin(s.handleAdminListRecharges))
	m.HandleFunc("POST /api/admin/recharges/{id}/confirm", s.requireAdmin(s.handleAdminConfirmRecharge))
	m.HandleFunc("POST /api/admin/recharges/{id}/query", s.requireAdmin(s.handleAdminQueryRecharge))
	m.HandleFunc("POST /api/admin/recharges/{id}/cancel", s.requireAdmin(s.handleAdminCancelRecharge))
	m.HandleFunc("POST /api/admin/recharges/{id}/refund", s.requireAdmin(s.handleAdminRefundRecharge))
	m.HandleFunc("DELETE /api/admin/recharges/{id}", s.requireAdmin(s.handleAdminDeleteRecharge))
	m.HandleFunc("GET /api/system/cache/status", s.requireAdmin(s.handleCacheStatus))
	m.HandleFunc("POST /api/system/cache/test", s.requireAdmin(s.handleCacheTest))
	m.HandleFunc("POST /api/system/cache/reload", s.requireAdmin(s.handleCacheReload))
	m.HandleFunc("POST /api/system/cache/reconnect", s.requireAdmin(s.handleCacheReconnect))
	m.HandleFunc("POST /api/system/cache/flush", s.requireAdmin(s.handleCacheFlush))
	m.HandleFunc("GET /api/admin/oauth/settings", s.requireAdmin(s.handleAdminGetOAuthSettings))
	m.HandleFunc("POST /api/admin/oauth/settings", s.requireAdmin(s.handleAdminUpdateOAuthSettings))
	m.HandleFunc("POST /api/admin/oauth/test", s.requireAdmin(s.handleAdminTestOAuth))
	m.HandleFunc("DELETE /api/admin/users/{uid}/oauth/{provider}/{sub}", s.requireAdmin(s.handleAdminUnlinkUserOAuth))
	m.HandleFunc("POST /api/admin/router/settings", s.requireAdmin(s.handleAdminUpdateRouterSettings))
	m.HandleFunc("POST /api/admin/router/reset-circuit", s.requireAdmin(s.handleAdminResetCircuit))
	m.HandleFunc("GET /api/admin/geoip/status", s.requireAdmin(s.handleGeoIPStatus))
	m.HandleFunc("POST /api/admin/geoip/update", s.requireAdmin(s.handleGeoIPUpdate))

	// Open API v1, CDP Gateway (Mode 1 Unified + Mode 2 Self-Pick) & Native MCP Streamable HTTP
	m.HandleFunc("GET /api/v1/nodes", s.requireAPIUser(s.handleV1Nodes))
	m.HandleFunc("GET /api/v1/nodes/{id}/cookies", s.requireAPIUser(s.handleV1GetCookies))
	m.HandleFunc("POST /api/v1/nodes/{id}/cookies", s.requireAPIUser(s.handleV1SetCookies))
	m.HandleFunc("POST /api/v1/sync", s.requireAPIUser(s.handleV1Sync))
	m.HandleFunc("GET /api/v1/router/status", s.requireAPIUser(s.handleRouterStatus))
	m.HandleFunc("POST /api/v1/router/pick", s.requireAPIUser(s.handleRouterPick))

	// Mode 1: Unified CDP Gateway
	m.HandleFunc("GET /cdp/gateway/json/version", s.requireAPIUser(s.handleCDPGatewayVersion))
	m.HandleFunc("GET /cdp/gateway/json/list", s.requireAPIUser(s.handleCDPGatewayList))
	m.HandleFunc("GET /cdp/gateway/json", s.requireAPIUser(s.handleCDPGatewayList))
	m.HandleFunc("GET /cdp/gateway/ws", s.requireAPIUser(s.handleCDPGatewayWS))

	// Mode 2: Direct node selection
	m.HandleFunc("GET /cdp/{id}/json/version", s.requireAPIUser(s.handleCDPVersion))
	m.HandleFunc("GET /cdp/{id}/json/list", s.requireAPIUser(s.handleCDPList))
	m.HandleFunc("GET /cdp/{id}/json", s.requireAPIUser(s.handleCDPList))
	m.HandleFunc("GET /cdp/{id}/ws", s.requireAPIUser(s.handleCDPWebSocket))

	m.HandleFunc("POST /mcp", s.requireAPIUser(s.handleMCP))
	m.HandleFunc("GET /mcp", s.requireAPIUser(s.handleMCP))
	m.HandleFunc("DELETE /mcp", s.requireAPIUser(s.handleMCP))
	m.HandleFunc("POST /mcp/", s.requireAPIUser(s.handleMCP))
	m.HandleFunc("GET /mcp/", s.requireAPIUser(s.handleMCP))
	m.HandleFunc("DELETE /mcp/", s.requireAPIUser(s.handleMCP))

	// Public AI-Accessible API Documentation
	m.HandleFunc("GET /llms.txt", s.handleLLMsTxt)
	m.HandleFunc("GET /llms-full.txt", s.handleLLMsFullTxt)
	m.HandleFunc("GET /openapi.json", s.handleOpenAPI)
	m.HandleFunc("GET /.well-known/mcp.json", s.handleMCPManifest)
	m.HandleFunc("GET /api/docs/ai", s.handleAIDocsJSON)
	m.HandleFunc("GET /docs", s.handleDocsHTML)

	// Frontend SPA
	m.HandleFunc("/", s.handleSPA)
}

func (s *Server) Handler() http.Handler {
	return s.securityAndRateLimitMiddleware(s.gzipMiddleware(s.mux))
}

func (s *Server) securityAndRateLimitMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")

		// Reflect only same-origin or explicitly configured public URL (never wildcard on authenticated routes)
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
			if strings.Contains(origin, r.Host) || (s.cfg.PublicURL != "" && strings.HasPrefix(s.cfg.PublicURL, origin)) {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-API-Key, Mcp-Session-Id, X-Session-Id")
				w.Header().Set("Access-Control-Expose-Headers", "Mcp-Session-Id, X-CDP-Node-Id, X-CDP-Strategy, X-CDP-Sticky-Hit, X-CDP-Circuit-State, X-CDP-Failover-From, X-CDP-Session-Reset")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			}
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		// Rate limit API endpoints (skip WebSocket upgrades & health)
		if strings.HasPrefix(r.URL.Path, "/api/") && !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			ip := hubnet.GetClientIP(r)
			cnt, rem := s.cache.IncrWindow(r.Context(), "saas_ip:"+ip, time.Minute)
			if cnt > int64(s.cfg.RateLimitPerMin) {
				w.Header().Set("Retry-After", strconv.FormatInt(rem, 10))
				writeError(w, http.StatusTooManyRequests, "请求过于频繁，请稍后重试")
				return
			}
		}

		// Setup Wizard dynamic route gate: completely unmounted (404) once installation finishes.
		if strings.HasPrefix(r.URL.Path, "/api/setup/") || r.URL.Path == "/api/setup" {
			sm := s.setupMux.Load()
			if sm == nil || !s.store.IsSetupRequired(s.cfg) {
				s.setupMux.Store(nil)
				writeError(w, http.StatusNotFound, "接口不存在")
				return
			}
			sm.ServeHTTP(w, r)
			return
		}

		next.ServeHTTP(w, r)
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
	sm.HandleFunc("POST /api/setup/test-smtp", s.handleSetupTestSMTP)
	sm.HandleFunc("POST /api/setup/complete", s.handleSetupComplete)
	s.setupMux.Store(sm)
}

func (s *Server) disableSetupRoutes() {
	s.setupMux.Store(nil)
}

func addVaryHeader(h http.Header, value string) {
	for _, existing := range h.Values("Vary") {
		for _, part := range strings.Split(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(part), value) {
				return
			}
		}
	}
	h.Add("Vary", value)
}

func isPrecompressedAssetPath(p string) bool {
	lp := strings.ToLower(p)
	for _, ext := range []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif", ".woff2", ".woff", ".ico", ".zip", ".gz", ".br", ".mp4", ".webm", ".mp3"} {
		if strings.HasSuffix(lp, ext) {
			return true
		}
	}
	return false
}

func shouldSkipGzipContentType(ct string) bool {
	lct := strings.ToLower(strings.TrimSpace(ct))
	if lct == "" {
		return false
	}
	for _, prefix := range []string{"text/event-stream", "image/", "audio/", "video/", "font/", "application/octet-stream", "application/zip", "application/gzip"} {
		if strings.HasPrefix(lct, prefix) {
			return true
		}
	}
	return false
}

type gzipResponseWriter struct {
	http.ResponseWriter
	gz          *gzip.Writer
	wroteHeader bool
	useGzip     bool
	statusCode  int
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	g.statusCode = code
	h := g.ResponseWriter.Header()
	if code < 200 ||
		code == http.StatusNoContent ||
		code == http.StatusNotModified ||
		code == http.StatusPartialContent ||
		h.Get("Content-Encoding") != "" ||
		shouldSkipGzipContentType(h.Get("Content-Type")) {
		g.ResponseWriter.WriteHeader(code)
		return
	}
	g.useGzip = true
	h.Del("Content-Length")
	h.Set("Content-Encoding", "gzip")
	addVaryHeader(h, "Accept-Encoding")
	g.gz = gzip.NewWriter(g.ResponseWriter)
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipResponseWriter) Write(b []byte) (int, error) {
	if !g.wroteHeader {
		if g.ResponseWriter.Header().Get("Content-Type") == "" && len(b) > 0 {
			g.ResponseWriter.Header().Set("Content-Type", http.DetectContentType(b))
		}
		g.WriteHeader(http.StatusOK)
	}
	if g.useGzip && g.gz != nil {
		return g.gz.Write(b)
	}
	return g.ResponseWriter.Write(b)
}

func (g *gzipResponseWriter) Flush() {
	if g.gz != nil {
		_ = g.gz.Flush()
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (g *gzipResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := g.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, errors.New("hijack not supported")
}

func (g *gzipResponseWriter) Unwrap() http.ResponseWriter {
	return g.ResponseWriter
}

func (g *gzipResponseWriter) Close() {
	if g.gz != nil {
		_ = g.gz.Close()
	}
}

func (s *Server) gzipMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if r.Method == http.MethodHead ||
			r.Method == http.MethodOptions ||
			strings.EqualFold(r.Header.Get("Upgrade"), "websocket") ||
			r.Header.Get("Range") != "" ||
			strings.HasPrefix(p, "/mcp") ||
			(strings.HasPrefix(p, "/cdp/") && strings.HasSuffix(p, "/ws")) ||
			isPrecompressedAssetPath(p) {
			next.ServeHTTP(w, r)
			return
		}
		addVaryHeader(w.Header(), "Accept-Encoding")
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipResponseWriter{ResponseWriter: w}
		defer gw.Close()
		next.ServeHTTP(gw, r)
	})
}

// --- JWT & Auth Middlewares ---

func (s *Server) issueJWT(u *store.User) (string, error) {
	claims := jwt.MapClaims{
		"sub":  u.ID,
		"user": u.Username,
		"role": u.Role,
		"exp":  time.Now().Add(7 * 24 * time.Hour).Unix(),
		"iat":  time.Now().Unix(),
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return tok.SignedString([]byte(s.cfg.JWTSecret))
}

func (s *Server) parseJWTUser(tokenStr string) *store.User {
	tok, err := jwt.Parse(tokenStr, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, jwt.ErrSignatureInvalid
		}
		return []byte(s.cfg.JWTSecret), nil
	})
	if err != nil || !tok.Valid {
		return nil
	}
	claims, ok := tok.Claims.(jwt.MapClaims)
	if !ok {
		return nil
	}
	subF, ok := claims["sub"].(float64)
	if !ok || subF <= 0 {
		return nil
	}
	u, err := s.store.GetUserByID(int64(subF))
	if err != nil || u == nil || u.Status != "active" {
		return nil
	}
	return u
}

func extractBearer(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	if q := strings.TrimSpace(r.URL.Query().Get("token")); q != "" {
		return q
	}
	return ""
}

func (s *Server) requireUser(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok := extractBearer(r)
		if tok == "" {
			writeError(w, http.StatusUnauthorized, "未提供登录凭证")
			return
		}
		u := s.parseJWTUser(tok)
		if u == nil {
			writeError(w, http.StatusUnauthorized, "登录凭证无效或账户已被禁用")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), userCtxKey, u)))
	}
}

func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return s.requireUser(func(w http.ResponseWriter, r *http.Request) {
		u := currentUser(r)
		if u == nil || u.Role != "admin" {
			writeError(w, http.StatusForbidden, "需要平台管理员权限")
			return
		}
		next(w, r)
	})
}

func (s *Server) requireAPIUser(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimSpace(r.Header.Get("X-API-Key"))
		if key == "" {
			key = strings.TrimSpace(r.URL.Query().Get("api_key"))
		}
		if key == "" {
			key = extractBearer(r)
		}
		if key == "" {
			writeError(w, http.StatusUnauthorized, "缺少 API Key 或 Bearer Token")
			return
		}
		if u, err := s.store.GetUserByAPIKey(key); err == nil && u != nil && u.Status == "active" {
			next(w, r.WithContext(context.WithValue(r.Context(), userCtxKey, u)))
			return
		}
		if u := s.parseJWTUser(key); u != nil {
			next(w, r.WithContext(context.WithValue(r.Context(), userCtxKey, u)))
			return
		}
		writeError(w, http.StatusUnauthorized, "API Key 或 Token 无效")
	}
}

func currentUser(r *http.Request) *store.User {
	if u, ok := r.Context().Value(userCtxKey).(*store.User); ok {
		return u
	}
	return nil
}

// --- Shared JSON & Path Helpers ---

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"detail": msg, "error": msg})
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	return json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024)).Decode(dst)
}

func pathID(r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue(name)), 10, 64)
	return id, err == nil && id > 0
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "ok",
		"edition":        "saas-go",
		"version":        s.cfg.Version,
		"db_type":        s.store.DBType(),
		"cache_backend":  s.cache.Status().Backend,
		"setup_required": s.store.IsSetupRequired(s.cfg),
	})
}

func (s *Server) handleRechargeTwoSegmentPOST(w http.ResponseWriter, r *http.Request) {
	seg1 := strings.TrimSpace(r.PathValue("seg1"))
	seg2 := strings.TrimSpace(r.PathValue("seg2"))
	if seg1 == "notify" && seg2 != "" {
		r.SetPathValue("channel", seg2)
		s.handlePaymentWebhook(w, r)
		return
	}
	if seg2 == "sandbox-pay" && seg1 != "" {
		r.SetPathValue("order_no", seg1)
		s.requireUser(s.handleSandboxPay)(w, r)
		return
	}
	writeError(w, http.StatusNotFound, "接口不存在")
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimRight(r.URL.Path, "/")
	if (p == "/setup" || p == "/install") && !s.store.IsSetupRequired(s.cfg) {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	hubnet.ServeEmbeddedSPA(w, r, web.DistFS(), s.cfg.FrontendDistDir, s.cfg.ServeFrontend, map[string]any{
		"service": "Wimotek Chromium Sync SaaS Hub (Go Native API Mode)",
		"version": s.cfg.Version,
		"mode":    "api-only",
	})
}
