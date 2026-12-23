# `github.com/wimotek/hubcore` — Wimotek Native Go Hub Core Module

Native pure-Go (`CGO_ENABLED=0`) reusable package module for Wimotek Chromium Distributed CDP Cluster Hubs (`chromium_sync` and `chromium_sync_saas`).

## Packages

| Package | Replaces Legacy Python Module | Capabilities |
| :--- | :--- | :--- |
| `pkg/edgeagent` | `wimotek-edge-agent` | Concurrent IPv4/IPv6 NAT reachability probing (`DetectNetworkMode`), SSRF-safe public IP validation (`IsPublicIP`), RFC 2732 endpoint formatting, HMAC-SHA256 stateless `SessionTicketManager` (supports optional `OwnerID` for SaaS), constant-time join token verification |
| `pkg/chromiumsync` | `wimotek-chromium-sync` | 4-tuple Chromium Cookie deduplication, CDP normalization, mutually exclusive domain blacklist/whitelist filtering, `SmartMergeCookies`, `ComputeCookieDiff`, stale cookie cleanup engine, native Go CDP HTTP/WS client + `TunnelCommander` abstraction, rotating JSONL `AuditLogger` |
| `pkg/sshtunnel` | `wimotek-ssh-tunnel` | Pure-Go `golang.org/x/crypto/ssh` local port-forwarding session with keepalive & clean teardown (zero external `openssh-client` dependency) |
| `pkg/cache` | `core/cache.py` | Dual-backend `Redis` (`redis://` / `rediss://`) + pure-Go SQLite WAL (`/data/cache.db`) automatic circuit-breaker failover, structured `RedisParams` / `MaskRedisURL`, hot-reload (`ReloadConfig`), `INFO`/`DBSIZE` diagnostics, prefix flush, `GetAndDeleteJSON` (single-use OIDC state/pending profile), sliding window rate limiter, IP brute-force blocking, atomic hash batching, WebSocket concurrency guard |
| `pkg/hubnet` | `config.py` / `security.py` / `entrypoint.sh` | Cloudflare/Proxy-aware `GetClientIP`, `ResolveHubAccessInfo`, dual-stack IPv4/IPv6 `ListenDualStack`, pure-Go ECDSA P-256 SAN self-signed TLS generator, anti-OCR SVG CAPTCHA, zero-shell `BootstrapRuntime` (`/certs` copy + Linux `Setgid`/`Setuid` root privilege drop), and `ServeEmbeddedSPA` / `ExportEmbeddedFrontend` for single-binary Vue 3 embedding |
| `pkg/oidcauth` | *New (OIDC 1.0)* | Pure-Go wimotek/Oauth OIDC 1.0 + PKCE S256 client with strictly 4 configurable parameters (`OAUTH_ISSUER`, `OAUTH_CLIENT_ID`, `OAUTH_CLIENT_SECRET`, `OAUTH_REDIRECT_URI`), auto-discovery caching, RS256 JWKS ID token verification, `prompt=login`/`max_age=0` forwarding, same-origin Single Logout (SLO), `SanitizeReturnTo`, and `SetNoStoreHeaders` |
| `pkg/cdprouter` | *New (MCP/CDP)* | Dual-mode CDP & MCP router with 5 observable selection strategies (`random`, `round_robin`, `weighted_round_robin`, `least_connections`, `health_first`) and 3 mandatory safeguards: pre-connect active probe, 3-state circuit breaker (`closed`/`open`/`half_open`), and Redis/SQLite-backed sticky sessions |
| `pkg/aidocs` | *New (AI Docs)* | Machine-readable API documentation generators for `/llms.txt`, `/llms-full.txt`, `/openapi.json` (OpenAPI 3.1), `/.well-known/mcp.json`, and self-contained `/docs` HTML portal |

## Testing

```bash
cd chromium/common/hubcore
go test ./... -v
```
