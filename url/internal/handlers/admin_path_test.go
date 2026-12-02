package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/wimotek/url/internal/auth"
	"github.com/wimotek/url/internal/config"
	"github.com/wimotek/url/internal/db"
)

func TestNormalizeAdminPath(t *testing.T) {
	validCases := []struct {
		in       string
		wantPath string
		wantSlug string
	}{
		{"/admin", "/admin", "admin"},
		{"portal-88", "/portal-88", "portal-88"},
		{" /ops_console/ ", "/ops_console", "ops_console"},
		{"/a1", "/a1", "a1"},
	}
	for _, tc := range validCases {
		gotPath, gotSlug, errMsg := normalizeAdminPath(tc.in)
		if errMsg != "" {
			t.Fatalf("normalizeAdminPath(%q) unexpected error: %s", tc.in, errMsg)
		}
		if gotPath != tc.wantPath || gotSlug != tc.wantSlug {
			t.Fatalf("normalizeAdminPath(%q) = (%q, %q), want (%q, %q)", tc.in, gotPath, gotSlug, tc.wantPath, tc.wantSlug)
		}
	}

	invalidCases := []string{
		"",
		"/",
		"/admin/sub",
		"/api",
		"/login",
		"/oauth",
		"/setup",
		"/assets",
		"/r",
		"/-leading-dash",
		"/has space",
		"/has?query",
		"/123456789012345678901234567890123", // 33 chars
	}
	for _, in := range invalidCases {
		if gotPath, _, errMsg := normalizeAdminPath(in); errMsg == "" {
			t.Fatalf("normalizeAdminPath(%q) = %q, expected validation error", in, gotPath)
		}
	}
}

func TestCustomAdminPathEnforcementAndStatusPrivacy(t *testing.T) {
	tmpDir := t.TempDir()
	cfgMgr := config.NewManager(filepath.Join(tmpDir, "config.json"), filepath.Join(tmpDir, ".setup.lock"))
	cfg, err := cfgMgr.Load()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	cfg.Initialized = true
	cfg.AdminPath = "/secret-ops"
	cfg.IssuerURL = "https://u.example.com"
	if err := cfgMgr.Save(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	staticFS := fstest.MapFS{
		"index.html": &fstest.MapFile{
			Data: []byte("<!doctype html><html><body>WIMOTEK_SPA_SHELL</body></html>"),
		},
	}

	store := db.NewStore(tmpDir)
	authSvc := auth.NewService(cfgMgr, store)
	router := NewRouter(Deps{
		Config:   cfgMgr,
		Store:    store,
		Auth:     authSvc,
		StaticFS: staticFS,
		DataDir:  tmpDir,
	})

	// 1. Custom admin path returns SPA (200)
	for _, path := range []string{"/secret-ops", "/secret-ops/"} {
		req := httptest.NewRequest(http.MethodGet, "http://u.example.com"+path, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "WIMOTEK_SPA_SHELL") {
			t.Fatalf("GET %s did not return SPA shell", path)
		}
	}

	// 2. Old /admin path and arbitrary unknown paths must strictly return 404 (not SPA)
	for _, path := range []string{"/admin", "/admin/", "/unknown-entry"} {
		req := httptest.NewRequest(http.MethodGet, "http://u.example.com"+path, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s status = %d, want 404", path, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "WIMOTEK_SPA_SHELL") {
			t.Fatalf("GET %s leaked SPA shell instead of 404 page", path)
		}
	}

	// 3. Anonymous /api/setup/status must NOT disclose custom admin_path once initialized
	statusReq := httptest.NewRequest(http.MethodGet, "http://u.example.com/api/setup/status", nil)
	statusRec := httptest.NewRecorder()
	router.ServeHTTP(statusRec, statusReq)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("GET /api/setup/status status = %d, want 200", statusRec.Code)
	}
	var payload map[string]any
	if err := json.Unmarshal(statusRec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode setup status: %v", err)
	}
	if v, _ := payload["admin_path"].(string); v != "" {
		t.Fatalf("anonymous /api/setup/status unexpectedly leaked admin_path: %q", v)
	}

	// 4. Authenticated /api/setup/status includes admin_path
	now := time.Now().Unix()
	tok, err := authSvc.SignToken(auth.SessionClaims{
		UserID:   "usr_admin",
		Email:    "admin@example.com",
		Role:     "super_admin",
		IssuedAt: now,
		Expires:  now + 3600,
		Provider: "local",
	})
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	authReq := httptest.NewRequest(http.MethodGet, "http://u.example.com/api/setup/status", nil)
	authReq.Header.Set("Authorization", "Bearer "+tok)
	authRec := httptest.NewRecorder()
	router.ServeHTTP(authRec, authReq)
	var authPayload map[string]any
	if err := json.Unmarshal(authRec.Body.Bytes(), &authPayload); err != nil {
		t.Fatalf("decode auth setup status: %v", err)
	}
	if authPayload["admin_path"] != "/secret-ops" {
		t.Fatalf("authenticated /api/setup/status admin_path = %v, want /secret-ops", authPayload["admin_path"])
	}
}
