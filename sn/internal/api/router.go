package api

import (
	"context"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sn-platform/sn/internal/auth"
	"github.com/sn-platform/sn/internal/cache"
	"github.com/sn-platform/sn/internal/config"
	sncrypto "github.com/sn-platform/sn/internal/crypto"
	"github.com/sn-platform/sn/internal/db"
)

type Server struct {
	cfgMgr  *config.Manager
	mu      sync.RWMutex
	store   *db.Store
	cache   *cache.Cache
	spa     http.Handler
	commit  string
}

func NewServer(cfgMgr *config.Manager, spa http.Handler, commit string) (*Server, error) {
	s := &Server{
		cfgMgr: cfgMgr,
		spa:    spa,
		commit: commit,
	}
	if cfgMgr.IsInitialized() {
		if err := s.initStorage(cfgMgr.Get()); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Server) initStorage(cfg config.Config) error {
	store, err := db.Open(cfg.DBDriver, cfg.DBDSN)
	if err != nil {
		return err
	}
	c := cache.New(cfg.RedisURL, store.DB)
	s.mu.Lock()
	if s.cache != nil {
		_ = s.cache.Close()
	}
	if s.store != nil {
		_ = s.store.Close()
	}
	s.store = store
	s.cache = c
	s.mu.Unlock()
	return nil
}

func (s *Server) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cache != nil {
		_ = s.cache.Close()
	}
	if s.store != nil {
		_ = s.store.Close()
	}
}

// StartScheduler runs automated production background jobs:
// - Periodic DB backup with retention pruning
// - Rolling audit log retention pruning
func (s *Server) StartScheduler(ctx context.Context) {
	ticker := time.NewTicker(1 * time.Hour)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !s.cfgMgr.IsInitialized() {
				continue
			}
			cfg := s.cfgMgr.Get()
			s.mu.RLock()
			store := s.store
			s.mu.RUnlock()
			if store == nil {
				continue
			}
			backupDir := filepath.Join(s.cfgMgr.DataDir(), "backups")
			if file, size, pruned, err := store.RunBackup(backupDir, cfg.DBBackupRetentionDays); err == nil {
				log.Printf("[sn] scheduled backup completed: %s (%d bytes, pruned=%d)", file, size, pruned)
			}
			cutoff := time.Now().UTC().Add(-time.Duration(cfg.AuditMaxDays) * 24 * time.Hour).Format(time.RFC3339)
			_, _ = store.DB.ExecContext(ctx, `DELETE FROM audit_logs WHERE created_at < ?`, cutoff)
		}
	}
}

func (s *Server) Router() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":      "ok",
			"initialized": s.cfgMgr.IsInitialized(),
			"commit":      s.commit,
		})
	})

	// Built-in OIDC Provider Discovery
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, auth.DiscoveryDocument(s.cfgMgr.Get().IssuerURL))
	})

	// Setup Wizard endpoints (locked once initialized)
	mux.HandleFunc("GET /api/setup/status", s.handleSetupStatus)
	mux.HandleFunc("POST /api/setup/test-db", s.handleTestDB)
	mux.HandleFunc("POST /api/setup/test-redis", s.handleTestRedis)
	mux.HandleFunc("POST /api/setup/complete", s.handleCompleteSetup)

	// Public verification, GS1 Digital Link Resolver & MCP JSON-RPC 2.0
	mux.HandleFunc("POST /api/verify", s.handleVerify)
	mux.HandleFunc("GET /01/{gtin}/21/{serial}", s.handleGS1Resolver)
	mux.HandleFunc("POST /api/mcp", s.handleMCP)

	// Embedded React SPA
	mux.Handle("/", s.spa)
	return mux
}

func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	cfg := s.cfgMgr.Get()
	writeJSON(w, http.StatusOK, map[string]any{
		"initialized": s.cfgMgr.IsInitialized(),
		"siteName":    cfg.SiteName,
		"issuerUrl":   cfg.IssuerURL,
		"dbDriver":    cfg.DBDriver,
		"cacheMode":   cfg.CacheMode,
	})
}

func (s *Server) handleTestDB(w http.ResponseWriter, r *http.Request) {
	if s.cfgMgr.IsInitialized() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "already initialized"})
		return
	}
	var req struct {
		Driver string `json:"driver"`
		DSN    string `json:"dsn"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}
	if req.Driver == "sqlite3" && req.DSN == "" {
		req.DSN = filepath.Join(s.cfgMgr.DataDir(), "sn.db")
	}
	testStore, err := db.Open(req.Driver, req.DSN)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	_ = testStore.Close()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "driver": req.Driver})
}

func (s *Server) handleTestRedis(w http.ResponseWriter, r *http.Request) {
	if s.cfgMgr.IsInitialized() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "already initialized"})
		return
	}
	var req struct {
		RedisURL string `json:"redisUrl"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}
	c := cache.New(req.RedisURL, nil)
	defer c.Close()
	if c.IsFallbackActive() {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "fallback": "sql_cache"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "redis"})
}

func (s *Server) handleCompleteSetup(w http.ResponseWriter, r *http.Request) {
	if s.cfgMgr.IsInitialized() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "system is already initialized and locked"})
		return
	}
	var req struct {
		SiteName      string `json:"siteName"`
		IssuerURL     string `json:"issuerUrl"`
		DBDriver      string `json:"dbDriver"`
		DBDSN         string `json:"dbDsn"`
		CacheMode     string `json:"cacheMode"`
		RedisURL      string `json:"redisUrl"`
		AdminUsername string `json:"adminUsername"`
		AdminEmail    string `json:"adminEmail"`
		AdminPassword string `json:"adminPassword"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}
	if strings.TrimSpace(req.AdminUsername) == "" || len(req.AdminPassword) < 8 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "admin username required and password must be >= 8 characters"})
		return
	}
	next := s.cfgMgr.Get()
	if req.SiteName != "" {
		next.SiteName = req.SiteName
	}
	if req.IssuerURL != "" {
		next.IssuerURL = strings.TrimRight(req.IssuerURL, "/")
	}
	next.DBDriver = req.DBDriver
	if req.DBDriver == "sqlite3" && req.DBDSN == "" {
		next.DBDSN = filepath.Join(s.cfgMgr.DataDir(), "sn.db")
	} else if req.DBDSN != "" {
		next.DBDSN = req.DBDSN
	}
	next.CacheMode = req.CacheMode
	next.RedisURL = req.RedisURL

	if err := s.initStorage(next); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "database initialization failed: " + err.Error()})
		return
	}
	hash, err := auth.HashPassword(req.AdminPassword)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to hash password"})
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err = s.store.DB.ExecContext(r.Context(),
		`INSERT INTO users (id, username, email, display_name, password_hash, role, permissions_json, status, provider, created_at)
		 VALUES (?, ?, ?, ?, ?, 'super_admin', '["*"]', 'active', 'local', ?)`,
		"usr-super-admin", req.AdminUsername, req.AdminEmail, "Super Admin", hash, now)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create super admin"})
		return
	}
	if err := s.cfgMgr.CompleteSetup(next); err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"initialized": true, "locked": true})
}

func (s *Server) handleVerify(w http.ResponseWriter, r *http.Request) {
	if !s.cfgMgr.IsInitialized() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "system not initialized"})
		return
	}
	var req struct {
		Code       string `json:"code"`
		DeviceHash string `json:"deviceHash"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}

	cfg := s.cfgMgr.Get()
	ip := extractClientIP(r)
	allowed, remaining := s.cache.AllowRate(r.Context(), ip, cfg.RateLimitMaxReq, cfg.RateLimitWindowSec)
	extracted, _ := sncrypto.ExtractFromInput(req.Code)
	validChecksum, formatted := sncrypto.VerifyCodeChecksum(extracted, cfg.CodeHMACKey)

	if !allowed {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"outcome":            "RATE_LIMITED",
			"code":               formatted,
			"validChecksum":      validChecksum,
			"rateLimitRemaining": 0,
		})
		return
	}
	if !validChecksum {
		writeJSON(w, http.StatusOK, map[string]any{
			"outcome":            "FORGED",
			"code":               formatted,
			"validChecksum":      false,
			"rateLimitRemaining": remaining,
		})
		return
	}

	var status string
	var scanCount int
	var firstScanAt, firstScanRegion string
	err := s.store.DB.QueryRowContext(r.Context(),
		`SELECT status, scan_count, COALESCE(first_scan_at,''), COALESCE(first_scan_region,'') FROM serial_codes WHERE code = ?`,
		formatted).Scan(&status, &scanCount, &firstScanAt, &firstScanRegion)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"outcome":            "FORGED",
			"code":               formatted,
			"validChecksum":      true,
			"rateLimitRemaining": remaining,
		})
		return
	}

	outcome := "FIRST_GENUINE"
	switch status {
	case "revoked":
		outcome = "REVOKED"
	case "unactivated":
		outcome = "UNACTIVATED"
	default:
		if scanCount > 0 {
			outcome = "REPEAT_SCAN"
		}
		now := time.Now().UTC().Format(time.RFC3339)
		if scanCount == 0 {
			firstScanAt = now
			firstScanRegion = "GeoIP Resolved"
		}
		scanCount++
		_, _ = s.store.DB.ExecContext(r.Context(),
			`UPDATE serial_codes SET scan_count = ?, first_scan_at = ?, first_scan_region = ?, last_scan_at = ? WHERE code = ?`,
			scanCount, firstScanAt, firstScanRegion, now, formatted)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"outcome":            outcome,
		"code":               formatted,
		"validChecksum":      true,
		"scanCount":          scanCount,
		"firstScanAt":        firstScanAt,
		"firstScanRegion":    firstScanRegion,
		"rateLimitRemaining": remaining,
	})
}

func (s *Server) handleGS1Resolver(w http.ResponseWriter, r *http.Request) {
	gtin := r.PathValue("gtin")
	serial := r.PathValue("serial")
	code := sncrypto.FormatSerialCode("SN" + serial)
	valid, formatted := sncrypto.VerifyCodeChecksum(code, s.cfgMgr.Get().CodeHMACKey)
	writeJSON(w, http.StatusOK, map[string]any{
		"gs1:gtin":      gtin,
		"gs1:serial":    serial,
		"sn:code":       formatted,
		"validChecksum": valid,
		"linkset": []map[string]string{
			{"rel": "gs1:certificationInfo", "href": s.cfgMgr.Get().IssuerURL + "/api/verify"},
			{"rel": "gs1:traceability", "href": s.cfgMgr.Get().IssuerURL + "/api/epcis/" + formatted},
		},
	})
}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	var rpc struct {
		JSONRPC string         `json:"jsonrpc"`
		ID      any            `json:"id"`
		Method  string         `json:"method"`
		Params  map[string]any `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&rpc); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"jsonrpc": "2.0", "error": map[string]any{"code": -32700, "message": "Parse error"}})
		return
	}
	switch rpc.Method {
	case "tools/list":
		writeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      rpc.ID,
			"result": map[string]any{
				"tools": []map[string]any{
					{"name": "verify_sn_code", "description": "Verify an anti-counterfeit SN serial code or GS1 Digital Link URI"},
					{"name": "query_epcis_events", "description": "Fetch OpenEPCIS 2.0 traceability timeline for a serial code"},
				},
			},
		})
	default:
		writeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      rpc.ID,
			"result":  map[string]any{"status": "ok", "method": rpc.Method},
		})
	}
}

func extractClientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
