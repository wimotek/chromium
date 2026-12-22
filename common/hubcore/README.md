# `github.com/wimotek/hubcore` — Wimotek Native Go Hub Core Module

Native pure-Go (`CGO_ENABLED=0`) reusable package module for Wimotek Chromium Distributed CDP Cluster Hubs (`chromium_sync` and `chromium_sync_saas`).

## Packages

| Package | Replaces Legacy Python Module | Capabilities |
| :--- | :--- | :--- |
| `pkg/edgeagent` | `wimotek-edge-agent` | Concurrent IPv4/IPv6 NAT reachability probing (`DetectNetworkMode`), SSRF-safe public IP validation (`IsPublicIP`), RFC 2732 endpoint formatting, HMAC-SHA256 stateless `SessionTicketManager` (supports optional `OwnerID` for SaaS), constant-time join token verification |
| `pkg/chromiumsync` | `wimotek-chromium-sync` | 4-tuple Chromium Cookie deduplication, CDP normalization, mutually exclusive domain blacklist/whitelist filtering, `SmartMergeCookies`, `ComputeCookieDiff`, stale cookie cleanup engine, native Go CDP HTTP/WS client + `TunnelCommander` abstraction, rotating JSONL `AuditLogger` |
| `pkg/sshtunnel` | `wimotek-ssh-tunnel` | Pure-Go `golang.org/x/crypto/ssh` local port-forwarding session with keepalive & clean teardown (zero external `openssh-client` dependency) |
| `pkg/cache` | `core/cache.py` | Dual-backend `Redis` + pure-Go SQLite WAL (`/data/cache.db`) automatic circuit-breaker failover, sliding window rate limiter, IP brute-force blocking, atomic hash batching (`HIncrByBatch` / `HPopAllInt`), WebSocket concurrency guard |
| `pkg/hubnet` | `config.py` / `security.py` / `entrypoint.sh` | Cloudflare/Proxy-aware `GetClientIP`, `ResolveHubAccessInfo`, dual-stack IPv4/IPv6 `ListenDualStack`, pure-Go ECDSA P-256 SAN self-signed TLS generator, anti-OCR SVG CAPTCHA, zero-shell `BootstrapRuntime` (`/certs` copy + Linux `Setgid`/`Setuid` root privilege drop), and `ServeEmbeddedSPA` / `ExportEmbeddedFrontend` for single-binary Vue 3 embedding |

## Testing

```bash
cd chromium/common/hubcore
go test ./... -v
```
