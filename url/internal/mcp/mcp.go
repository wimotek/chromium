package mcp

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/wimotek/url/internal/audit"
	"github.com/wimotek/url/internal/cache"
	"github.com/wimotek/url/internal/config"
	"github.com/wimotek/url/internal/db"
)

// Principal represents the authenticated owner behind an MCP request (API Key or dashboard session).
type Principal struct {
	UserID    string
	Email     string
	Role      string
	Tier      string
	Actor     string
	IsAdmin   bool
	ViaApiKey bool
	Scopes    map[string]bool
}

func (p *Principal) HasScope(scope string) bool {
	if !p.ViaApiKey {
		return true
	}
	return p.Scopes[scope]
}

type Server struct {
	store *db.Store
	cache cache.Store
	audit *audit.Logger
	cfg   *config.Manager
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcResponse struct {
	JSONRPC string `json:"jsonrpc"`
	ID      any    `json:"id"`
	Result  any    `json:"result,omitempty"`
	Error   any    `json:"error,omitempty"`
}

func NewServer(store *db.Store, cacheLayer cache.Store, auditLogger *audit.Logger, cfgManager *config.Manager) *Server {
	return &Server{store: store, cache: cacheLayer, audit: auditLogger, cfg: cfgManager}
}

func (s *Server) authenticateRequest(r *http.Request) (*Principal, int, string) {
	conn := s.store.DB()
	if conn == nil {
		return nil, http.StatusServiceUnavailable, "Database not initialized"
	}
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		return nil, http.StatusUnauthorized, "Valid Bearer API Key (wmk_live_...) is required"
	}
	rawKey := strings.TrimSpace(authz[7:])
	if rawKey == "" {
		return nil, http.StatusUnauthorized, "Valid Bearer API Key (wmk_live_...) is required"
	}

	sum := sha256.Sum256([]byte(rawKey))
	keyHash := hex.EncodeToString(sum[:])

	var keyID, keyName, scopesCSV string
	var userID, email, role, tier, status, apiMcpAccess string
	var expiresAt sql.NullTime
	err := conn.QueryRow(`
		SELECT k.id, k.name, k.scopes, k.expires_at,
		       u.id, u.email, u.role, u.tier, u.status, COALESCE(u.api_mcp_access, 'inherit')
		FROM api_keys k
		JOIN users u ON u.id = k.user_id
		WHERE k.key_hash = ? AND k.revoked = FALSE
		LIMIT 1`,
		keyHash,
	).Scan(&keyID, &keyName, &scopesCSV, &expiresAt, &userID, &email, &role, &tier, &status, &apiMcpAccess)
	if err != nil {
		return nil, http.StatusUnauthorized, "Invalid or revoked Bearer API Key"
	}
	if expiresAt.Valid && time.Now().UTC().After(expiresAt.Time.UTC()) {
		return nil, http.StatusUnauthorized, "API Key has expired"
	}
	if status != "active" {
		return nil, http.StatusForbidden, "Account disabled"
	}
	if s.cfg != nil && !s.cfg.Get().CanUserUseApiMcp(role, tier, apiMcpAccess) {
		return nil, http.StatusForbidden, "当前账号或会员等级未启用 API 与 MCP 功能，请联系管理员开通或升级套餐"
	}

	scopes := make(map[string]bool)
	for _, sc := range strings.Split(scopesCSV, ",") {
		if trimmed := strings.TrimSpace(sc); trimmed != "" {
			scopes[trimmed] = true
		}
	}
	if !scopes["mcp:invoke"] {
		return nil, http.StatusForbidden, "API Key lacks required scope: mcp:invoke"
	}

	go func(id string) {
		_ = s.store.WithWriteLock(func(c *sql.DB) error {
			_, e := c.Exec(`UPDATE api_keys SET last_used_at = CURRENT_TIMESTAMP WHERE id = ?`, id)
			return e
		})
	}(keyID)

	return &Principal{
		UserID:    userID,
		Email:     email,
		Role:      role,
		Tier:      tier,
		Actor:     "api_key:" + keyName + " (" + email + ")",
		IsAdmin:   role == "super_admin" || role == "admin",
		ViaApiKey: true,
		Scopes:    scopes,
	}, http.StatusOK, ""
}

// ServeWithPrincipal serves MCP JSON-RPC with an optional pre-authenticated dashboard user principal.
func (s *Server) ServeWithPrincipal(w http.ResponseWriter, r *http.Request, preAuth *Principal) {
	if r.Method != http.MethodPost {
		http.Error(w, "MCP endpoint expects JSON-RPC POST", http.StatusMethodNotAllowed)
		return
	}

	principal := preAuth
	if principal == nil {
		var status int
		var errMsg string
		principal, status, errMsg = s.authenticateRequest(r)
		if principal == nil {
			writeJSON(w, status, rpcResponse{
				JSONRPC: "2.0",
				Error:   map[string]any{"code": -32001, "message": errMsg},
			})
			return
		}
	}

	var req rpcRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			Error:   map[string]any{"code": -32700, "message": "Invalid JSON-RPC payload"},
		})
		return
	}

	switch req.Method {
	case "initialize":
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": "2024-11-05",
				"serverInfo":      map[string]string{"name": "wimotek-url-mcp", "version": "1.2.0"},
				"capabilities":    map[string]any{"tools": map[string]any{}},
			},
		})
	case "tools/list":
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": []map[string]any{
					{
						"name":        "create_short_url",
						"description": "Create a new short link owned by the authenticated user",
						"inputSchema": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"target_url": map[string]string{"type": "string"},
								"slug":       map[string]string{"type": "string"},
								"domain":     map[string]string{"type": "string"},
								"title":      map[string]string{"type": "string"},
							},
							"required": []string{"target_url"},
						},
					},
					{
						"name":        "list_urls",
						"description": "List short links strictly scoped to the authenticated user (admins see all)",
						"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
					},
					{
						"name":        "get_url_stats",
						"description": "Fetch click analytics for a slug owned by the authenticated user",
						"inputSchema": map[string]any{
							"type":       "object",
							"properties": map[string]any{"slug": map[string]string{"type": "string"}},
							"required":   []string{"slug"},
						},
					},
				},
			},
		})
	case "tools/call":
		s.handleToolCall(w, r, req, principal)
	default:
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   map[string]any{"code": -32601, "message": "Method not found"},
		})
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.ServeWithPrincipal(w, r, nil)
}

func (s *Server) checkUserQuota(conn *sql.DB, p *Principal) error {
	if p.IsAdmin || p.Tier == "unlimited" {
		return nil
	}
	var used int
	_ = conn.QueryRow(`SELECT COUNT(1) FROM short_links WHERE owner_id = ? AND is_system_protected = FALSE`, p.UserID).Scan(&used)
	policies := config.DefaultTierPolicies()
	if s.cfg != nil && len(s.cfg.Get().TierPolicies) > 0 {
		policies = s.cfg.Get().TierPolicies
	}
	for _, pol := range policies {
		if pol.Tier == p.Tier && pol.MaxLinks != nil && used >= *pol.MaxLinks {
			return fmt.Errorf("当前级别 (%s) 短链配额已达上限 (%d/%d)", pol.Label, used, *pol.MaxLinks)
		}
	}
	return nil
}

func (s *Server) handleToolCall(w http.ResponseWriter, r *http.Request, req rpcRequest, principal *Principal) {
	var call struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &call); err != nil {
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   map[string]any{"code": -32602, "message": "Invalid tool parameters"},
		})
		return
	}

	conn := s.store.DB()
	if conn == nil {
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   map[string]any{"code": -32000, "message": "Database not initialized"},
		})
		return
	}

	switch call.Name {
	case "create_short_url":
		if !principal.HasScope("links:write") {
			writeJSON(w, http.StatusOK, rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   map[string]any{"code": -32003, "message": "API Key lacks required scope: links:write"},
			})
			return
		}
		if err := s.checkUserQuota(conn, principal); err != nil {
			writeJSON(w, http.StatusOK, rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   map[string]any{"code": -32003, "message": err.Error()},
			})
			return
		}
		target, _ := call.Arguments["target_url"].(string)
		u, err := url.Parse(strings.TrimSpace(target))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			writeJSON(w, http.StatusOK, rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   map[string]any{"code": -32602, "message": "Valid http/https target_url is required"},
			})
			return
		}
		slug, _ := call.Arguments["slug"].(string)
		slug = strings.Trim(strings.TrimSpace(slug), "/")
		if slug == "" {
			b := make([]byte, 3)
			_, _ = rand.Read(b)
			slug = hex.EncodeToString(b)
		}
		dom, _ := call.Arguments["domain"].(string)
		dom = strings.TrimSpace(dom)
		if dom == "" {
			_ = conn.QueryRow(`SELECT host FROM domains WHERE is_default = TRUE LIMIT 1`).Scan(&dom)
		}
		if dom == "" {
			dom = r.Host
		}
		// Enforce domain tier restrictions for non-admin users
		if !principal.IsAdmin {
			var allowedTiers string
			if err := conn.QueryRow(`SELECT COALESCE(allowed_tiers,'') FROM domains WHERE host = ? LIMIT 1`, dom).Scan(&allowedTiers); err == nil && strings.TrimSpace(allowedTiers) != "" {
				permitted := false
				for _, t := range strings.Split(allowedTiers, ",") {
					if strings.TrimSpace(t) == principal.Tier {
						permitted = true
						break
					}
				}
				if !permitted {
					writeJSON(w, http.StatusOK, rpcResponse{
						JSONRPC: "2.0",
						ID:      req.ID,
						Error:   map[string]any{"code": -32003, "message": "当前账号级别无权使用该短链域名"},
					})
					return
				}
			}
		}

		title, _ := call.Arguments["title"].(string)
		idBytes := make([]byte, 8)
		_, _ = rand.Read(idBytes)
		id := "lnk_" + hex.EncodeToString(idBytes)

		err = s.store.WithWriteLock(func(c *sql.DB) error {
			_, err := c.Exec(
				`INSERT INTO short_links (id, slug, domain, target_url, title, seo_description, redirect_code, owner_id) VALUES (?, ?, ?, ?, ?, '', 302, ?)`,
				id, slug, dom, u.String(), title, principal.UserID,
			)
			return err
		})
		if err != nil {
			writeJSON(w, http.StatusOK, rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   map[string]any{"code": -32000, "message": err.Error()},
			})
			return
		}
		s.audit.Record(principal.Actor, "mcp.create_short_url", "/"+slug, r.RemoteAddr, "API", "success", u.String())
		resJSON, _ := json.Marshal(map[string]any{
			"id":         id,
			"owner_id":   principal.UserID,
			"domain":     dom,
			"slug":       slug,
			"short_url":  "https://" + dom + "/" + slug,
			"target_url": u.String(),
		})
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]string{{"type": "text", "text": string(resJSON)}},
			},
		})

	case "list_urls":
		if !principal.HasScope("links:read") {
			writeJSON(w, http.StatusOK, rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   map[string]any{"code": -32003, "message": "API Key lacks required scope: links:read"},
			})
			return
		}
		var rows *sql.Rows
		var err error
		if principal.IsAdmin {
			rows, err = conn.Query(`SELECT id, slug, domain, target_url, title, redirect_code, clicks, unique_clicks, enabled FROM short_links ORDER BY created_at DESC LIMIT 50`)
		} else {
			rows, err = conn.Query(`SELECT id, slug, domain, target_url, title, redirect_code, clicks, unique_clicks, enabled FROM short_links WHERE owner_id = ? ORDER BY created_at DESC LIMIT 50`, principal.UserID)
		}
		if err != nil {
			writeJSON(w, http.StatusOK, rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   map[string]any{"code": -32000, "message": err.Error()},
			})
			return
		}
		defer rows.Close()
		items := make([]map[string]any, 0)
		for rows.Next() {
			var id, slug, dom, target, title string
			var redir int
			var clicks, uv int64
			var enabled bool
			if rows.Scan(&id, &slug, &dom, &target, &title, &redir, &clicks, &uv, &enabled) == nil {
				items = append(items, map[string]any{
					"id":           id,
					"slug":         slug,
					"domain":       dom,
					"target_url":   target,
					"title":        title,
					"redirectCode": redir,
					"clicks":       clicks,
					"uniqueClicks": uv,
					"enabled":      enabled,
				})
			}
		}
		resJSON, _ := json.Marshal(map[string]any{"count": len(items), "scope": map[string]any{"owner_id": principal.UserID, "admin_all": principal.IsAdmin}, "links": items})
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]string{{"type": "text", "text": string(resJSON)}},
			},
		})

	case "get_url_stats":
		if !principal.HasScope("analytics:read") && !principal.HasScope("links:read") {
			writeJSON(w, http.StatusOK, rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   map[string]any{"code": -32003, "message": "API Key lacks required scope: analytics:read"},
			})
			return
		}
		slug, _ := call.Arguments["slug"].(string)
		slug = strings.Trim(strings.TrimSpace(slug), "/")
		if slug == "" {
			writeJSON(w, http.StatusOK, rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   map[string]any{"code": -32602, "message": "slug is required"},
			})
			return
		}
		var id, dom, target, title string
		var redir int
		var clicks, uv int64
		var err error
		if principal.IsAdmin {
			err = conn.QueryRow(
				`SELECT id, domain, target_url, title, redirect_code, clicks, unique_clicks FROM short_links WHERE slug = ? LIMIT 1`,
				slug,
			).Scan(&id, &dom, &target, &title, &redir, &clicks, &uv)
		} else {
			err = conn.QueryRow(
				`SELECT id, domain, target_url, title, redirect_code, clicks, unique_clicks FROM short_links WHERE slug = ? AND owner_id = ? LIMIT 1`,
				slug, principal.UserID,
			).Scan(&id, &dom, &target, &title, &redir, &clicks, &uv)
		}
		if err != nil {
			writeJSON(w, http.StatusOK, rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   map[string]any{"code": -32004, "message": "short link not found or not owned by key owner"},
			})
			return
		}
		resJSON, _ := json.Marshal(map[string]any{
			"id":           id,
			"slug":         slug,
			"domain":       dom,
			"target_url":   target,
			"title":        title,
			"redirectCode": redir,
			"clicks":       clicks,
			"uniqueClicks": uv,
		})
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]string{{"type": "text", "text": string(resJSON)}},
			},
		})

	default:
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   map[string]any{"code": -32601, "message": "Unknown MCP tool: " + call.Name},
		})
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
