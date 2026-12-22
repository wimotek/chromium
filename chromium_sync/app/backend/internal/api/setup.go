package api

import (
	"net/http"
	"runtime"
	"strings"

	"github.com/wimotek/chromium-sync-hub/internal/config"
	"github.com/wimotek/chromium-sync-hub/internal/store"
	"github.com/wimotek/hubcore/pkg/hubnet"
)

func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"setup_required": s.store.IsSetupRequired(s.cfg),
		"db_type":        s.store.DBType(),
		"cache_status":   s.cache.Status(),
		"engine":         "go-native",
		"version":        s.cfg.Version,
	})
}

func (s *Server) handleSetupTestDB(w http.ResponseWriter, r *http.Request) {
	var req config.BootstrapConfig
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid DB configuration payload")
		return
	}
	if req.SQLitePath == "" {
		req.SQLitePath = s.cfg.Bootstrap.SQLitePath
	}
	ok, msg := store.TestDBConnection(req)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      ok,
		"success": ok,
		"message": msg,
	})
}

func (s *Server) handleSetupTestRedis(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RedisURL string `json:"redis_url"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid Redis payload")
		return
	}
	ok, msg, latencyMs := s.cache.TestTarget(req.RedisURL)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         ok,
		"success":    ok,
		"message":    msg,
		"latency_ms": latencyMs,
	})
}

func (s *Server) handleSetupComplete(w http.ResponseWriter, r *http.Request) {
	if !s.store.IsSetupRequired(s.cfg) {
		writeError(w, http.StatusForbidden, "Setup already completed")
		return
	}

	var req struct {
		DBType        string `json:"db_type"`
		SQLitePath    string `json:"sqlite_path"`
		MySQLHost     string `json:"mysql_host"`
		MySQLPort     int    `json:"mysql_port"`
		MySQLUser     string `json:"mysql_user"`
		MySQLPassword string `json:"mysql_password"`
		MySQLDatabase string `json:"mysql_database"`
		RedisURL      string `json:"redis_url"`
		AdminUsername string `json:"admin_username"`
		AdminPassword string `json:"admin_password"`
		HubPublicURL  string `json:"hub_public_url"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid setup payload")
		return
	}
	if strings.TrimSpace(req.AdminPassword) == "" {
		writeError(w, http.StatusBadRequest, "Admin password is required")
		return
	}

	if req.DBType != "" {
		s.cfg.Bootstrap.DBType = req.DBType
	}
	if req.SQLitePath != "" {
		s.cfg.Bootstrap.SQLitePath = req.SQLitePath
	}
	if req.MySQLHost != "" {
		s.cfg.Bootstrap.MySQLHost = req.MySQLHost
	}
	if req.MySQLPort > 0 {
		s.cfg.Bootstrap.MySQLPort = req.MySQLPort
	}
	if req.MySQLUser != "" {
		s.cfg.Bootstrap.MySQLUser = req.MySQLUser
	}
	s.cfg.Bootstrap.MySQLPassword = req.MySQLPassword
	if req.MySQLDatabase != "" {
		s.cfg.Bootstrap.MySQLDatabase = req.MySQLDatabase
	}
	s.cfg.Bootstrap.RedisURL = strings.TrimSpace(req.RedisURL)
	if strings.TrimSpace(req.HubPublicURL) != "" {
		s.cfg.PublicURL = strings.TrimSpace(req.HubPublicURL)
		s.cfg.Bootstrap.HubPublicURL = s.cfg.PublicURL
	}

	if err := s.store.Connect(s.cfg.Bootstrap); err != nil {
		writeError(w, http.StatusBadRequest, "Database initialization failed: "+err.Error())
		return
	}

	adminUser := strings.TrimSpace(req.AdminUsername)
	if adminUser == "" {
		adminUser = "admin"
	}
	if err := s.store.SetAdminCredentials(adminUser, req.AdminPassword); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.cache.Reload(s.cfg.Bootstrap.RedisURL)
	s.cfg.Bootstrap.SetupCompleted = true
	_ = s.cfg.SaveBootstrap()
	s.syncer.RescheduleAllPolicies()

	token, _ := s.issueAdminJWT(adminUser)
	writeJSON(w, http.StatusOK, map[string]any{
		"success":      true,
		"access_token": token,
		"token":        token,
		"username":     adminUser,
	})
}

func (s *Server) handleRuntimeInfo(w http.ResponseWriter, r *http.Request) {
	access := hubnet.ResolveHubAccessInfo(r, s.cfg.PublicURL, s.cfg.SSLEnabled, s.cfg.Port)
	writeJSON(w, http.StatusOK, map[string]any{
		"engine":        "go-native",
		"go_version":    runtime.Version(),
		"arch":          runtime.GOARCH,
		"goroutines":    runtime.NumGoroutine(),
		"version":       s.cfg.Version,
		"db_type":       s.store.DBType(),
		"cache":         s.cache.Status(),
		"ssl_enabled":   s.cfg.SSLEnabled,
		"hub_access":    access,
		"hub_url":       access.BaseURL,
		"ws_url":        access.WSBaseURL,
		"serve_frontend": s.cfg.ServeFrontend,
	})
}

func (s *Server) handleCacheStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.cache.Status())
}

func (s *Server) handleCacheTest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RedisURL string `json:"redis_url"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	ok, msg, ms := s.cache.TestTarget(req.RedisURL)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         ok,
		"success":    ok,
		"message":    msg,
		"latency_ms": ms,
	})
}

func (s *Server) handleCacheReload(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RedisURL string `json:"redis_url"`
	}
	_ = decodeJSON(r, &req)
	s.cfg.Bootstrap.RedisURL = strings.TrimSpace(req.RedisURL)
	_ = s.cfg.SaveBootstrap()
	st := s.cache.Reload(s.cfg.Bootstrap.RedisURL)
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"status":  st,
	})
}

func (s *Server) handleTrafficSummary(w http.ResponseWriter, r *http.Request) {
	hours := queryInt(r, "hours", 24)
	res, err := s.traffic.Summary(hours)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleNodeTraffic(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid node ID")
		return
	}
	hours := queryInt(r, "hours", 24)
	res, err := s.traffic.NodeDetail(id, hours)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleNodeTrafficReset(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid node ID")
		return
	}
	if err := s.traffic.ResetNode(id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}
