package aidocs

import (
	"encoding/json"
	"fmt"
	"html"
	"strings"
)

// Spec describes the Hub instance for generating AI-accessible documentation.
type Spec struct {
	Edition      string           `json:"edition"` // "single" or "saas"
	Title        string           `json:"title"`
	Version      string           `json:"version"`
	BaseURL      string           `json:"base_url"`
	WSBaseURL    string           `json:"ws_base_url"`
	OAuthEnabled bool             `json:"oauth_enabled"`
	OAuthIssuer  string           `json:"oauth_issuer,omitempty"`
	MCPTools     []map[string]any `json:"mcp_tools"`
}

// RenderLLMsTxt generates a concise /llms.txt index following the llms.txt convention.
func RenderLLMsTxt(s Spec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s (%s)\n\n", s.Title, s.Version)
	b.WriteString("> Distributed Chromium CDP Gateway, Cookie Sync Hub, and Native MCP Streamable HTTP Server.\n\n")
	b.WriteString("## AI-Accessible Endpoints\n")
	fmt.Fprintf(&b, "- [Full Markdown API & MCP Guide](%s/llms-full.txt): Complete endpoints, routing strategies, sticky sessions, circuit breakers, OAuth & Redis docs.\n", s.BaseURL)
	fmt.Fprintf(&b, "- [OpenAPI 3.1 Specification](%s/openapi.json): Machine-readable REST & Gateway contract.\n", s.BaseURL)
	fmt.Fprintf(&b, "- [MCP Discovery Manifest](%s/.well-known/mcp.json): Native MCP Streamable HTTP endpoint, auth, tools & resources.\n", s.BaseURL)
	fmt.Fprintf(&b, "- [HTML Docs Portal](%s/docs): Interactive browsable documentation.\n\n", s.BaseURL)

	b.WriteString("## Quick Connection Modes\n")
	fmt.Fprintf(&b, "- **Mode 1 (Unified Gateway, Recommended)**: Connect to `%s/mcp` or `%s/cdp/gateway/ws` with `X-API-Key: <API_KEY>` and optional `X-Session-Id: <TASK_ID>`. Hub handles probing, circuit breaking, routing, and failover internally.\n", s.BaseURL, s.WSBaseURL)
	fmt.Fprintf(&b, "- **Mode 2 (Client Self-Pick)**: Call `GET %s/api/v1/nodes?strategy=health_first` (supports `random`, `round_robin`, `weighted_round_robin`, `least_connections`, `health_first`) and connect to `%s/cdp/{node_id}/ws`.\n\n", s.BaseURL, s.WSBaseURL)

	b.WriteString("## 3 Mandatory Routing Safeguards\n")
	b.WriteString("1. Pre-connect active probe before opening CDP WebSockets.\n")
	b.WriteString("2. Three-state circuit breaker (`closed` / `open` / `half_open`) to avoid hammering bad nodes.\n")
	b.WriteString("3. Sticky session pinning (`Mcp-Session-Id` / `X-Session-Id` / `?session_id=`) — never switch node inside a single CDP task.\n")
	return b.String()
}

// RenderLLMsFullTxt generates a comprehensive Markdown API specification for AI coding agents.
func RenderLLMsFullTxt(s Spec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s — Complete AI Integration Guide\n\n", s.Title)
	fmt.Fprintf(&b, "- Edition: `%s`\n- Version: `%s`\n- Base URL: `%s`\n- WebSocket Base URL: `%s`\n\n", s.Edition, s.Version, s.BaseURL, s.WSBaseURL)

	b.WriteString("## 1. Authentication\n")
	b.WriteString("All Open API v1, CDP Gateway, and MCP endpoints accept any of:\n")
	b.WriteString("- Header: `X-API-Key: <API_KEY>`\n")
	b.WriteString("- Header: `Authorization: Bearer <API_KEY_OR_JWT>`\n")
	b.WriteString("- Query parameter: `?api_key=<API_KEY>`\n\n")

	if s.OAuthEnabled {
		fmt.Fprintf(&b, "### wimotek/Oauth Unified SSO (OIDC 1.0 + PKCE S256)\n")
		fmt.Fprintf(&b, "- Issuer: `%s` (auto-discovers `/.well-known/openid-configuration`)\n", s.OAuthIssuer)
		b.WriteString("- `GET /login?returnTo=/&prompt=login` — starts PKCE S256 authorization flow\n")
		b.WriteString("- `GET /auth/callback` — validates CSRF `state`, nonce cookie, RS256 `id_token`, branches first-time users to Bind/Register\n")
		b.WriteString("- `GET /logout` / `POST /logout` — clears local session and redirects to IdP `end_session_endpoint` (SLO)\n")
		b.WriteString("- `POST /api/auth/oauth/bind` — bind first-time OIDC profile to existing local account\n")
		b.WriteString("- `POST /api/auth/oauth/register` — register new local account from OIDC profile (returns `403 registration_disabled` when admin switch is OFF)\n\n")
	}

	b.WriteString("## 2. Dual-Mode MCP & CDP Access\n\n")
	b.WriteString("### Mode 1: Unified Gateway Entry (Zero Node Management)\n")
	fmt.Fprintf(&b, "- `POST %s/mcp` (MCP Streamable HTTP, JSON-RPC 2.0) — omit `node_id` to let Hub pick a healthy node automatically.\n", s.BaseURL)
	fmt.Fprintf(&b, "- `GET %s/cdp/gateway/json/version?strategy=health_first&session_id=<TASK_ID>`\n", s.BaseURL)
	fmt.Fprintf(&b, "- `GET %s/cdp/gateway/json/list?strategy=health_first&session_id=<TASK_ID>`\n", s.BaseURL)
	fmt.Fprintf(&b, "- `WS %s/cdp/gateway/ws?api_key=<KEY>&strategy=health_first&session_id=<TASK_ID>&group=<GROUP>`\n", s.WSBaseURL)
	b.WriteString("- Response headers expose routing observability: `X-CDP-Node-Id`, `X-CDP-Strategy`, `X-CDP-Sticky-Hit`, `X-CDP-Circuit-State`, `X-CDP-Failover-From`, `X-CDP-Session-Reset`.\n\n")

	b.WriteString("### Mode 2: Client Self-Pick (Observable Strategies)\n")
	fmt.Fprintf(&b, "- `GET %s/api/v1/nodes?strategy=<STRATEGY>&group=<GROUP>&session_id=<TASK_ID>` — returns nodes with `health_score`, `circuit_state`, `avg_latency_ms`, `active_conns`, `weight`.\n", s.BaseURL)
	fmt.Fprintf(&b, "- `POST %s/api/v1/router/pick` — body: `{\"strategy\":\"health_first\",\"session_id\":\"task-1\",\"group_name\":\"\",\"preferred_node_id\":0,\"allow_failover\":true}`.\n", s.BaseURL)
	fmt.Fprintf(&b, "- `GET %s/api/v1/router/status` — live health snapshot of all nodes and circuit breaker states.\n", s.BaseURL)
	fmt.Fprintf(&b, "- `WS %s/cdp/{node_id}/ws?api_key=<KEY>&session_id=<TASK_ID>`\n\n", s.WSBaseURL)

	b.WriteString("### Supported Observable Selection Strategies\n")
	b.WriteString("1. `random` — Random among healthy nodes.\n")
	b.WriteString("2. `round_robin` — Uniform round-robin rotation.\n")
	b.WriteString("3. `weighted_round_robin` — Smooth weighted round-robin (by node performance weight).\n")
	b.WriteString("4. `least_connections` — Fewest active CDP streams.\n")
	b.WriteString("5. `health_first` (default) — Composite 0–100 score from success rate, EWMA latency, active connections, and weight.\n\n")

	b.WriteString("### 3 Mandatory Safeguards\n")
	b.WriteString("- **Pre-connect Probe**: Active short-timeout probe prior to routing; unreachable nodes are skipped immediately.\n")
	b.WriteString("- **Circuit Breaker**: 3 states (`closed` -> `open` -> `half_open`); configurable threshold (default 3) & cooldown (default 30s).\n")
	b.WriteString("- **Session Stickiness**: Bound via `Mcp-Session-Id`, `X-Session-Id`, or `?session_id=` (persisted in Redis with SQLite WAL fallback, default 30m TTL). Never changes node within a task unless the pinned node fails.\n\n")

	b.WriteString("## 3. MCP Tools\n")
	for _, t := range s.MCPTools {
		name, _ := t["name"].(string)
		desc, _ := t["description"].(string)
		fmt.Fprintf(&b, "- **`%s`**: %s\n", name, desc)
	}
	b.WriteString("\n")

	b.WriteString("## 4. Admin Redis Cache API\n")
	b.WriteString("- `GET /api/system/cache/status` — backend (`redis` / `sqlite`), degraded flag, masked URL, Redis INFO/DBSIZE, hit rate, active WS conns.\n")
	b.WriteString("- `POST /api/system/cache/test` — ping candidate Redis params or `redis_url`.\n")
	b.WriteString("- `POST /api/system/cache/reload` — persist & hot-reload Redis connection + key prefix without restart.\n")
	b.WriteString("- `POST /api/system/cache/reconnect` — force immediate recovery probe.\n")
	b.WriteString("- `POST /api/system/cache/flush` — flush keys under configured prefix.\n")
	return b.String()
}

// BuildMCPManifest produces /.well-known/mcp.json.
func BuildMCPManifest(s Spec) map[string]any {
	return map[string]any{
		"schema_version": "2025-03-26",
		"name":           fmt.Sprintf("wimotek-chromium-sync-%s", s.Edition),
		"title":          s.Title,
		"version":        s.Version,
		"transport":      "streamable-http",
		"endpoint":       s.BaseURL + "/mcp",
		"docs": map[string]string{
			"llms_txt":      s.BaseURL + "/llms.txt",
			"llms_full_txt": s.BaseURL + "/llms-full.txt",
			"openapi":       s.BaseURL + "/openapi.json",
			"html":          s.BaseURL + "/docs",
		},
		"authentication": map[string]any{
			"type":    "api_key_or_bearer",
			"headers": []string{"X-API-Key", "Authorization: Bearer <token>"},
			"query":   []string{"api_key"},
		},
		"gateway": map[string]any{
			"mode_1_unified": map[string]string{
				"mcp_endpoint":     s.BaseURL + "/mcp",
				"cdp_version_url":  s.BaseURL + "/cdp/gateway/json/version",
				"cdp_list_url":     s.BaseURL + "/cdp/gateway/json/list",
				"cdp_ws_url":       s.WSBaseURL + "/cdp/gateway/ws",
			},
			"mode_2_self_pick": map[string]string{
				"list_nodes_url": s.BaseURL + "/api/v1/nodes",
				"pick_node_url":  s.BaseURL + "/api/v1/router/pick",
				"router_status":  s.BaseURL + "/api/v1/router/status",
				"cdp_ws_tpl":     s.WSBaseURL + "/cdp/{node_id}/ws",
			},
			"strategies":       []string{"random", "round_robin", "weighted_round_robin", "least_connections", "health_first"},
			"sticky_headers":   []string{"Mcp-Session-Id", "X-Session-Id"},
			"sticky_query":     "session_id",
			"mandatory_checks": []string{"pre_connect_probe", "circuit_breaker", "session_stickiness"},
		},
		"tools": s.MCPTools,
	}
}

// BuildOpenAPI produces an OpenAPI 3.1.0 specification JSON object.
func BuildOpenAPI(s Spec) map[string]any {
	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":       s.Title + " API",
			"version":     s.Version,
			"description": "AI-accessible REST, MCP Streamable HTTP, Dual-Mode CDP Gateway, Redis Admin & wimotek/Oauth OIDC specification.",
		},
		"servers": []map[string]string{
			{"url": s.BaseURL, "description": "Active Hub URL"},
		},
		"components": map[string]any{
			"securitySchemes": map[string]any{
				"ApiKeyAuth": map[string]any{"type": "apiKey", "in": "header", "name": "X-API-Key"},
				"BearerAuth": map[string]any{"type": "http", "scheme": "bearer"},
			},
		},
		"paths": map[string]any{
			"/mcp": map[string]any{
				"post": map[string]any{
					"summary":     "MCP Streamable HTTP (JSON-RPC 2.0)",
					"description": "Unified MCP gateway supporting initialize, tools/list, tools/call, resources/list, resources/read. Omit node_id for gateway routing + failover; pass Mcp-Session-Id for sticky sessions.",
					"security":    []map[string]any{{"ApiKeyAuth": []string{}}, {"BearerAuth": []string{}}},
					"responses":   map[string]any{"200": map[string]any{"description": "JSON-RPC 2.0 response"}},
				},
			},
			"/api/v1/nodes": map[string]any{
				"get": map[string]any{
					"summary":    "List eligible CDP nodes with health & circuit-breaker telemetry",
					"parameters": []map[string]any{{"name": "strategy", "in": "query", "schema": map[string]any{"type": "string", "enum": []string{"random", "round_robin", "weighted_round_robin", "least_connections", "health_first"}}}, {"name": "group", "in": "query", "schema": map[string]any{"type": "string"}}, {"name": "session_id", "in": "query", "schema": map[string]any{"type": "string"}}},
					"security":   []map[string]any{{"ApiKeyAuth": []string{}}, {"BearerAuth": []string{}}},
					"responses":  map[string]any{"200": map[string]any{"description": "Nodes list with observable routing metadata"}},
				},
			},
			"/api/v1/router/pick": map[string]any{
				"post": map[string]any{
					"summary":   "Pick a healthy node using an observable strategy with pre-probe, circuit breaker & session stickiness",
					"security":  []map[string]any{{"ApiKeyAuth": []string{}}, {"BearerAuth": []string{}}},
					"responses": map[string]any{"200": map[string]any{"description": "Selected node and observability metadata"}},
				},
			},
			"/api/v1/router/status": map[string]any{
				"get": map[string]any{
					"summary":   "Inspect router config, strategies & per-node circuit breaker health snapshot",
					"security":  []map[string]any{{"ApiKeyAuth": []string{}}, {"BearerAuth": []string{}}},
					"responses": map[string]any{"200": map[string]any{"description": "Router health snapshot"}},
				},
			},
			"/cdp/gateway/json/version": map[string]any{
				"get": map[string]any{
					"summary":   "Mode 1 unified CDP discovery endpoint with automatic routing & failover",
					"security":  []map[string]any{{"ApiKeyAuth": []string{}}, {"BearerAuth": []string{}}},
					"responses": map[string]any{"200": map[string]any{"description": "CDP version payload with webSocketDebuggerUrl"}},
				},
			},
			"/cdp/gateway/ws": map[string]any{
				"get": map[string]any{
					"summary":   "Mode 1 unified CDP WebSocket gateway (supports strategy, group, session_id query params)",
					"security":  []map[string]any{{"ApiKeyAuth": []string{}}, {"BearerAuth": []string{}}},
					"responses": map[string]any{"101": map[string]any{"description": "WebSocket upgraded"}},
				},
			},
			"/cdp/{id}/ws": map[string]any{
				"get": map[string]any{
					"summary":    "Mode 2 direct node CDP WebSocket (with pre-probe & circuit breaker protection)",
					"parameters": []map[string]any{{"name": "id", "in": "path", "required": true, "schema": map[string]any{"type": "integer"}}},
					"security":   []map[string]any{{"ApiKeyAuth": []string{}}, {"BearerAuth": []string{}}},
					"responses":  map[string]any{"101": map[string]any{"description": "WebSocket upgraded"}},
				},
			},
			"/api/system/cache/status": map[string]any{
				"get": map[string]any{
					"summary":   "Redis / SQLite WAL cache runtime status & metrics (admin)",
					"security":  []map[string]any{{"BearerAuth": []string{}}},
					"responses": map[string]any{"200": map[string]any{"description": "Cache diagnostics"}},
				},
			},
			"/api/system/cache/test": map[string]any{
				"post": map[string]any{
					"summary":   "Test connectivity to candidate Redis config or URL (admin)",
					"security":  []map[string]any{{"BearerAuth": []string{}}},
					"responses": map[string]any{"200": map[string]any{"description": "Ping & INFO result"}},
				},
			},
			"/api/system/cache/reload": map[string]any{
				"post": map[string]any{
					"summary":   "Hot-reload Redis configuration and key prefix (admin)",
					"security":  []map[string]any{{"BearerAuth": []string{}}},
					"responses": map[string]any{"200": map[string]any{"description": "Updated cache status"}},
				},
			},
			"/api/system/cache/flush": map[string]any{
				"post": map[string]any{
					"summary":   "Flush keys under the active Redis/SQLite prefix (admin)",
					"security":  []map[string]any{{"BearerAuth": []string{}}},
					"responses": map[string]any{"200": map[string]any{"description": "Deleted key count"}},
				},
			},
			"/login": map[string]any{
				"get": map[string]any{
					"summary":   "Initiate wimotek/Oauth OIDC 1.0 + PKCE S256 SSO redirect (supports returnTo & prompt=login)",
					"responses": map[string]any{"302": map[string]any{"description": "Redirect to IdP authorization_endpoint"}},
				},
			},
			"/auth/callback": map[string]any{
				"get": map[string]any{
					"summary":   "OIDC callback handler verifying state, nonce cookie, PKCE verifier & RS256 id_token",
					"responses": map[string]any{"302": map[string]any{"description": "Redirect with authenticated session or first-time bind/register flow"}},
				},
			},
			"/logout": map[string]any{
				"get": map[string]any{
					"summary":   "Single Logout (SLO): clears local session and redirects to IdP end_session_endpoint",
					"responses": map[string]any{"302": map[string]any{"description": "Redirect to IdP SLO"}},
				},
			},
		},
	}
}

// RenderDocsHTML returns a clean, self-contained HTML documentation page accessible to humans and AI fetchers.
func RenderDocsHTML(s Spec) string {
	manifestJSON, _ := json.MarshalIndent(BuildMCPManifest(s), "", "  ")
	return fmt.Sprintf(`<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1" />
<title>%s · AI 接口文档</title>
<style>
  body{font-family:system-ui,-apple-system,sans-serif;background:#f8fafc;color:#0f172a;margin:0;padding:32px 20px;line-height:1.6}
  .wrap{max-width:960px;margin:0 auto}
  h1{font-size:24px;margin:0 0 8px}
  .sub{color:#475569;font-size:14px;margin-bottom:24px}
  .links{display:flex;flex-wrap:wrap;gap:10px;margin-bottom:24px}
  .links a{display:inline-block;padding:8px 14px;background:#fff;border:1px solid #cbd5e1;border-radius:8px;color:#0f172a;text-decoration:none;font-size:13px;font-weight:600}
  .links a:hover{background:#0f172a;color:#fff;border-color:#0f172a}
  .card{background:#fff;border:1px solid #e2e8f0;border-radius:10px;padding:18px 20px;margin-bottom:16px}
  h2{font-size:16px;margin:0 0 10px}
  pre{background:#0f172a;color:#e2e8f0;padding:14px;border-radius:8px;overflow:auto;font-size:12px;margin:8px 0 0}
  code{font-family:ui-monospace,SFMono-Regular,monospace;font-size:12.5px}
</style>
</head>
<body>
<div class="wrap">
  <h1>%s</h1>
  <p class="sub">面向 AI Agent 与开发者的机器可读接口文档 · %s · %s</p>
  <div class="links">
    <a href="/llms.txt">/llms.txt</a>
    <a href="/llms-full.txt">/llms-full.txt</a>
    <a href="/openapi.json">/openapi.json</a>
    <a href="/.well-known/mcp.json">/.well-known/mcp.json</a>
    <a href="/api/docs/ai">/api/docs/ai</a>
  </div>
  <div class="card">
    <h2>MCP 与 CDP 双模式接入</h2>
    <p><strong>方式一（网关统一入口，推荐）</strong>：连接 <code>%s/mcp</code> 或 <code>%s/cdp/gateway/ws</code>，网关内部完成连接前探活、失败熔断、会话粘滞与故障转移。</p>
    <p><strong>方式二（客户自选节点）</strong>：先调 <code>GET %s/api/v1/nodes?strategy=health_first</code>（支持 <code>random</code> / <code>round_robin</code> / <code>weighted_round_robin</code> / <code>least_connections</code> / <code>health_first</code>），再直连 <code>%s/cdp/{node_id}/ws</code>。</p>
  </div>
  <div class="card">
    <h2>/.well-known/mcp.json 实时清单</h2>
    <pre>%s</pre>
  </div>
</div>
</body>
</html>`,
		html.EscapeString(s.Title),
		html.EscapeString(s.Title),
		html.EscapeString(s.Edition),
		html.EscapeString(s.Version),
		html.EscapeString(s.BaseURL),
		html.EscapeString(s.WSBaseURL),
		html.EscapeString(s.BaseURL),
		html.EscapeString(s.WSBaseURL),
		html.EscapeString(string(manifestJSON)),
	)
}
