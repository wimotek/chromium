---
name: chromium-cdp-hub
description: Connect OpenClaw to Chromium Sync Hub (single-user or multi-tenant SaaS) via unified gateway or observable self-pick CDP routing with pre-connect probe, circuit breaker, session stickiness, and AI-accessible API docs.
metadata: {"openclaw":{"requires":{"bins":["python3"],"env":["CHROMIUM_HUB_URL","CHROMIUM_HUB_API_KEY"]},"primaryEnv":"CHROMIUM_HUB_API_KEY"}}
---

# Chromium CDP Hub (Distributed Browser Pool & Cookie Skill)

Use this skill when OpenClaw runs browser automation, scraping, or authenticated collection across distributed Chromium nodes managed by `chromium_sync` or `chromium_sync_saas`.

## Required Environment

- `CHROMIUM_HUB_URL`: Hub base URL, e.g. `https://hub.example.com`
- `CHROMIUM_HUB_API_KEY`: Tenant or admin API-Key (`cdp_...`)
- Optional `CHROMIUM_HUB_SCOPE`: `all` (default), `owned`, or `leased`
- Optional `CHROMIUM_HUB_INSECURE`: set `1` only for self-signed dev certs

## AI-Accessible Documentation Endpoints

Before calling unfamiliar endpoints, agents can fetch machine-readable docs directly:
- `GET /llms.txt` — Concise endpoint index
- `GET /llms-full.txt` — Full Markdown guide (routing, strategies, safeguards, MCP tools)
- `GET /openapi.json` — OpenAPI 3.1 schema
- `GET /.well-known/mcp.json` — MCP Streamable HTTP manifest
- `GET /docs` — Human & AI friendly HTML docs

## Dual-Mode CDP Routing & 3 Mandatory Safeguards

- **Mode 1 — Unified Gateway (`--mode gateway`)**: Connect to a single endpoint (`/cdp/gateway/ws` or `/mcp`). The Hub handles routing, pre-connect probing, circuit breaking, session stickiness, and failover, returning observability headers (`X-CDP-Node-Id`, `X-CDP-Strategy`, `X-CDP-Sticky-Hit`, `X-CDP-Circuit-State`, `X-CDP-Failover-From`, `X-CDP-Session-Reset`).
- **Mode 2 — Client Self-Pick (`--mode self-pick`)**: Observable selection supporting 5 strategies:
  1. `random`
  2. `round_robin`
  3. `weighted_round_robin`
  4. `least_connections`
  5. `health_first` (default)

Both modes enforce the **3 mandatory safeguards**:
1. **Pre-connect probe** (`GET /cdp/{id}/json/version`, 3s timeout)
2. **3-state circuit breaker** (`closed` / `open` / `half_open`, trips after 3 consecutive failures, 30s cooldown)
3. **Session stickiness** (`--session-id` / `Mcp-Session-Id` / `X-Session-Id`, 30m TTL; never switch node mid-task unless failover resets the session)

## Commands (`{baseDir}/scripts/hub_pool.py`)

### 1. Inspect Online Nodes & Health Scores
```bash
python3 {baseDir}/scripts/hub_pool.py list --scope all --online-only
```

### 2. Mode 1 — Unified Gateway (Recommended)
```bash
python3 {baseDir}/scripts/hub_pool.py pick \
  --mode gateway \
  --strategy health_first \
  --session-id task-001 \
  --bind-profile hub-pool
```

### 3. Mode 2 — Client Self-Pick (Observable Strategy + 3 Safeguards)
```bash
python3 {baseDir}/scripts/hub_pool.py pick \
  --mode self-pick \
  --strategy least_connections \
  --session-id task-001 \
  --bind-profile hub-pool
```

### 4. Crawl Tasks (Isolated `browser.new_context()`)
```bash
# Anonymous crawl through unified gateway
python3 {baseDir}/scripts/hub_pool.py crawl \
  --url "https://example.com" \
  --mode anon \
  --router-mode gateway \
  --strategy health_first \
  --session-id task-002

# Cookie-authenticated crawl on leased node (privacy-isolated context)
python3 {baseDir}/scripts/hub_pool.py crawl \
  --url "https://target.example.com/dashboard" \
  --mode cookie \
  --router-mode self-pick \
  --strategy weighted_round_robin \
  --cookie-file /tmp/auth_cookies.json \
  --scope leased \
  --save-state /tmp/refreshed_state.json
```

### 5. Cookies & Sync (Owned Idle Nodes Only)
```bash
python3 {baseDir}/scripts/hub_pool.py cookies export --node-id 1 --out /tmp/auth_cookies.json
python3 {baseDir}/scripts/hub_pool.py cookies import --node-id 2 --in /tmp/auth_cookies.json
python3 {baseDir}/scripts/hub_pool.py sync
```
