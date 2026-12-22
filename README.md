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
| **Windows 桌面客户端** | [`chromium_windows/`](./chromium_windows/) | PySide6 Fluent GUI + 隔离 Profile 复用本机 Edge/Chrome (`9222`) + 本地 Cookie 防火墙 | [查看 Windows 客户端文档](./chromium_windows/README.md) |
| **Android 移动客户端** | [`chromium_android/`](./chromium_android/) | Kotlin Compose + 内置工作浏览器 + 收藏夹支持 + WSS 反向长连（自动禁用第三方 API） | [查看 Android 客户端文档](./chromium_android/README.md) |
| **通用核心模块与桌面配置** | [`common/`](./common/) | 共用 Go 核心模块 (`hubcore/`)、共享 Rust 核心库 (`edge-node-rust/` -> `edge_node_core`) 与定制桌面 (`desktop/`) | [查看 Rust 核心库入口](./common/edge-node-rust/src/lib.rs) |

---

## 🌐 全平台网络接入与安全策略对照

| 平台版本 | CDP 自动化操控 (Playwright / AI Agent) | WSS 接入模式 & 流量统计 | 本地 Cookie 防火墙 (`CookieGuard`) | 收藏夹支持 & 第三方 API 权限 |
| :--- | :--- | :--- | :--- | :--- |
| **Linux Docker (`novnc` / `kasmvnc`)** | ✅ 完整支持 (`/cdp/{id}/ws`) | 进程内 Rust 主控 `/opt/chromium-novnc` / `/opt/chromium-kasmvnc`（链接 `edge_node_core`），智能双模 (`public_wss` / `reverse`) + 每 10s 网卡流量上报 | 依赖 Hub 全局策略（黑白名单二选一） | ⛔ 已移除收藏夹 · API 默认允许 |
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

## 🤖 MCP Server、OpenClaw 与第三方 AI Agent 接入指南（单用户 & SaaS 通用）

两个 Hub 版本（[`chromium_sync`](./chromium_sync/) 与 [`chromium_sync_saas`](./chromium_sync_saas/)）均已同时内置 **原生 MCP Streamable HTTP 服务端点 (`/mcp`)** 与 **标准 CDP 发现/WebSocket 网关端点**，统一支持 **`X-API-Key` 请求头**、**`Authorization: Bearer <API_KEY>`** 以及 **`?api_key=` / `?token=`** 查询参数鉴权：
* **`POST /mcp`**（原生 MCP Streamable HTTP，JSON-RPC 2.0，兼容 Claude Code / Cursor / Windsurf / Cline / Dify 等）：内置 `list_nodes`、`pick_node`、`browse_page`（独立内存 `BrowserContext` 隔离执行，支持匿名与 Cookie 注入）、`capture_screenshot`（返回原生 PNG 图像块）、`get_cookies`、`inject_cookies`、`trigger_sync` 7 个工具及 `chromium://nodes/online` 只读资源；SaaS 版严格继承租户隔离、租约计费、自有空闲 Cookie 红线与审计日志。
* **`GET /cdp/{node_id}/json/version`**：返回浏览器协议版本及带签名的 `webSocketDebuggerUrl`；
* **`GET /cdp/{node_id}/json/list`**（及 `/cdp/{node_id}/json`）：返回节点活动页签列表（SaaS 租用节点自动脱敏隔离，仅返回安全可控目标入口）；
* **`WS /cdp/{node_id}/ws?api_key=<API_KEY>`**：全双工 CDP WebSocket 网关。

我们亦在 [`chromium/openclaw-skill/chromium-cdp-hub/`](./openclaw-skill/chromium-cdp-hub/) 提供开箱即用的 **OpenClaw Skill（`SKILL.md` + `scripts/hub_pool.py` + `openclaw.json.example`）**：
1. **单节点固定直连（只改 `openclaw.json`）**：在 `browser.profiles.<name>.cdpUrl` 中填入 `wss://<Hub>/cdp/{id}/ws?api_key=<Key>` 或 `https://<Hub>/cdp/{id}?api_key=<Key>` 即可。
2. **多节点随机/轮询与采集任务（使用 Skill）**：支持 **无 Cookie 匿名采集（`--mode anon`）** 与 **带 Cookie 登录采集（`--mode cookie`，自有节点直接同步/注入、租用节点通过 `browser.new_context()` 隔离注入防泄密）**。


