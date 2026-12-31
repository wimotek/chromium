# Chromium 分布式边缘节点与 Cookie 同步集群总览

本目录汇集了 **Wimotek Chromium 分布式 CDP 网关与 Cookie 同步集群** 的全部服务端与多平台边缘客户端实现，支持 **Docker (Linux 服务器)**、**Windows 桌面端** 与 **Android 移动端** 统一安全接入主控 Hub。

---

## 📦 各版本目录与文档导航

| 组件 / 平台 | 目录位置 | 接入与运行方式 | 说明文档 |
| :--- | :--- | :--- | :--- |
| **Go 原生 Hub 核心模块** | [`common/hubcore/`](./common/hubcore/) | `github.com/wimotek/hubcore` 纯 Go Module（`edgeagent` / `chromiumsync` / `sshtunnel` / `cache` / `hubnet`） | [查看 hubcore 模块文档](./common/hubcore/README.md) |
| **主控中心 Hub（单用户 Go 原生版）** | [`chromium_sync/`](./chromium_sync/) | 前后端合一纯 Go (`CGO_ENABLED=0` + `//go:embed`) 单二进制 (默认端口 `8443`)，零 `entrypoint.sh` / 零 Python | [查看单用户 Hub 文档](./chromium_sync/README.md) |
| **主控中心 Hub（多租户 SaaS Go 原生版）** | [`chromium_sync_saas/`](./chromium_sync_saas/) | 前后端合一纯 Go (`CGO_ENABLED=0` + `//go:embed`) + `hubcore`，支持多租户 RBAC、纯 WSS 市场、租约计费、充值与 MCP | [查看 SaaS 版文档](./chromium_sync_saas/README.md) |
| **Docker 节点 (noVNC 版)** | [`chromium_novnc/`](./chromium_novnc/) | Docker + TigerVNC (`6080`/`6443`) + 极薄 Rust 主控 **`/opt/chromium-novnc`**（零 `entrypoint.sh` / `gosu` / `openssl` / `socat` / `fcitx5`） | [查看 Docker 节点文档](./chromium_novnc/README.md) |
| **Docker 节点 (KasmVNC 版)** | [`chromium_kasmvnc/`](./chromium_kasmvnc/) | Docker + KasmVNC 流媒体 (`6901`) + 极薄 Rust 主控 **`/opt/chromium-kasmvnc`**（零 `entrypoint.sh` / 零 Python 运行时） | [查看 Docker 节点文档（含 KasmVNC）](./chromium_novnc/README.md) |
| **Docker 节点 (Microsoft Edge 独立版)** | [`chromium_edge/`](./chromium_edge/) | Docker (`amd64`) + Microsoft Edge Stable（国内直连微软内置翻译）+ noVNC (`6080`/`6443`) + Rust 主控 **`/opt/chromium-edge`** | [查看 Edge 独立版文档](./chromium_edge/README.md) |
| **Windows 桌面客户端** | [`chromium_windows/`](./chromium_windows/) | PySide6 Fluent GUI + 隔离 Profile 复用本机 Edge/Chrome (`9222`) + 本地 Cookie 防火墙 | [查看 Windows 客户端文档](./chromium_windows/README.md) |
| **Android 移动客户端** | [`chromium_android/`](./chromium_android/) | Kotlin Compose + 内置工作浏览器 + 收藏夹支持 + WSS 反向长连（自动禁用第三方 API） | [查看 Android 客户端文档](./chromium_android/README.md) |
| **通用核心模块与桌面配置** | [`common/`](./common/) | 共用 Go 核心模块 (`hubcore/`)、共享 Rust 核心库 (`edge-node-rust/` -> `edge_node_core`) 与定制桌面 (`desktop/`) | [查看 Rust 核心库入口](./common/edge-node-rust/src/lib.rs) |

---

## 🌐 全平台网络接入与安全策略对照

| 平台版本 | CDP 自动化操控 (Playwright / AI Agent) | WSS 接入模式 & 流量统计 | 本地 Cookie 防火墙 (`CookieGuard`) | 收藏夹支持 & 第三方 API 权限 |
| :--- | :--- | :--- | :--- | :--- |
| **Linux Docker (`novnc` / `kasmvnc` / `edge`)** | ✅ 完整支持 (`/cdp/{id}/ws`) | 进程内 Rust 主控 `/opt/chromium-novnc` / `/opt/chromium-kasmvnc` / `/opt/chromium-edge`（链接 `edge_node_core`），智能双模 (`public_wss` / `reverse`) + 每 10s 网卡流量上报 | 依赖 Hub 全局策略（黑白名单二选一） | ⛔ 已移除收藏夹 · API 默认允许 |
| **Windows 桌面 (`chromium_windows`)** | ✅ 完整支持（隔离 Profile / 主机白名单双方案） | 智能双模（IP / DDNS 探测与 `9443` 入站，不通转 `reverse`）+ 每 10s 隧道/CDP 真实流量上报 | ✅ 本地内存拦截（白名单 / 黑名单 / 全量 / 禁导出） | ⛔ 已移除收藏夹 · API 默认允许 |
| **Android 手机 (`chromium_android`)** | ❌ **不支持 / 默认禁用**（方案 A 无移动 CDP 服务） | **仅出站 WSS 反向长连**（适配蜂窝 CGNAT / 动态 IP / 省电保活） | ✅ 本地内存拦截（白名单 / 黑名单 / 全量 / 禁导出） | ✅ **仅本地独立收藏夹（不同步 Hub）** · 🔒 **API 锁定禁用** |

---

## 🔨 自动化构建与 Release 工作流

* **Windows 安装包 / 绿色压缩包 / 单文件 EXE**：[`.github/workflows/build-windows-node.yml`](../.github/workflows/build-windows-node.yml)（推送 `win-v*` 标签或手动运行发布 Release）
* **Android APK 安装包**：[`.github/workflows/build-android-node.yml`](../.github/workflows/build-android-node.yml)（推送 `android-v*` 标签或手动运行发布 Release）

---

## 🛡️ 全局 Cookie 同步规则提醒

在 Hub 端（[`chromium_sync`](./chromium_sync/README.md)）的 **全局 Cookie 过滤策略** 中，**「域名黑名单」与「域名白名单」采用互斥二选一规则**：
* 当 **黑名单（Exclude Domains）** 填有内容时，系统自动禁用白名单，仅按黑名单剔除敏感/广告域名；
* 当需要开启 **白名单（Include Domains）** 仅同步指定域名时，请先清空黑名单。

---

## 🔐 wimotek/Oauth 统一登录 (OIDC 1.0 + PKCE S256)

单用户版与 SaaS 版均接入 `hubcore/pkg/oidcauth`，管理台与 `.env.example` 仅暴露 **4 个标准参数**：
* `OAUTH_ISSUER`（默认 `https://auth.wimotek.com`，自动发现 `${OAUTH_ISSUER}/.well-known/openid-configuration`，15 分钟缓存）
* `OAUTH_CLIENT_ID`
* `OAUTH_CLIENT_SECRET`（仅服务端环境变量或数据库保存，绝不回传前端）
* `OAUTH_REDIRECT_URI`（例如 `https://app.example.com/auth/callback`）

核心安全特性：保留现有本地登录表单，新增统一 SSO 按钮（`/login?returnTo=...` 相对路径校验）、`prompt=login` & `max_age=0`、`/login` `/auth/callback` `/logout` 返回 `Cache-Control: no-store`、单点登出（`/logout` 联动 `end_session_endpoint`）、`user_oauth_identities` 唯一绑定、解绑唯一登录方式锁定保护；SaaS 版额外提供 `allow_new_user_registration` 开关（默认开启，关闭时后端硬拦截 `403 registration_disabled`）。

---

## ⚡ Redis 后台配置与用途

后台支持 **分项参数 / URL 连接串** 双模配置、`rediss://` TLS、`keep_password` 掩码保留、热重载免重启、在线 `PING` / `INFO` / `DBSIZE` 诊断、前缀清理及 SQLite WAL 自动降级兜底。Redis 支撑以下子系统：
`rate_limiting`、`auth_bruteforce_guard`、`captcha_challenge`、`oidc_pkce_state_and_pending_profile`、`mcp_sticky_sessions`、`cdp_circuit_breaker_state`、`traffic_micro_batching`。

---

## 🤖 MCP 服务、双模 CDP 路由与 AI 可访问接口文档（单用户 & SaaS 通用）

两个 Hub 版本（[`chromium_sync`](./chromium_sync/) 与 [`chromium_sync_saas`](./chromium_sync_saas/)）均已升级为 **v2.1**，内置双模 CDP 路由与三大必做保障：

### 方式一：统一网关入口（推荐）
客户端仅连接单一入口，网关内部完成选路、探活、熔断、粘滞与故障转移：
* **`POST /mcp`**（原生 MCP Streamable HTTP，JSON-RPC 2.0，省略 `node_id` 自动走网关路由）
* **`GET /cdp/gateway/json/version`**、**`GET /cdp/gateway/json/list`**、**`WS /cdp/gateway/ws`**
* 响应头实时输出可观测指标：`X-CDP-Node-Id`、`X-CDP-Strategy`、`X-CDP-Sticky-Hit`、`X-CDP-Circuit-State`、`X-CDP-Failover-From`、`X-CDP-Session-Reset`

### 方式二：客户自选节点（5 种可观测策略）
替代简单 `random.shuffle`，通过 `GET /api/v1/nodes?strategy=...`、`POST /api/v1/router/pick` 及 OpenClaw `hub_pool.py` 支持：
`random`、`round_robin`、`weighted_round_robin`、`least_connections`、`health_first`（默认）。

### 三大通用必做保障
1. **连接前探活**：默认 3 秒 `GET /json/version` 主动探测。
2. **失败熔断**：三态熔断器（`closed` / `open` / `half_open`），连续失败 3 次熔断 30 秒。
3. **会话粘滞**：基于 `Mcp-Session-Id` / `X-Session-Id` / `?session_id=`（Redis/SQLite TTL 30 分钟），任务内不随意换节点；故障转移时显式标记 `session_reset: true`。

### AI 可访问的公开接口文档
* **`GET /llms.txt`**：精简端点索引
* **`GET /llms-full.txt`**：完整 Markdown 接入规范
* **`GET /openapi.json`**：OpenAPI 3.1 规范
* **`GET /.well-known/mcp.json`**：MCP 工具与能力清单
* **`GET /api/docs/ai`**、**`GET /docs`**：结构化 JSON 与人类/AI 友好 HTML 文档

OpenClaw Skill（[`chromium/openclaw-skill/chromium-cdp-hub/`](./openclaw-skill/chromium-cdp-hub/)）已同步支持 `--mode gateway` / `--mode self-pick`、5 种策略与三大保障。
