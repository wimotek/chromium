# Microsoft Edge Node (noVNC + Domestic Built-in Translate + CDP + Edge Agent)

独立发行的 **Microsoft Edge Stable** 远程浏览器节点镜像（`wimotek/chromium:edge`），基于与 `chromium_novnc` 同源的 **Rust 共享核心库 (`common/edge-node-rust` -> `edge_node_core`) + 极薄 PID 1 主控 (`/opt/chromium-edge`) + noVNC v1.5.0** 架构。

专为 **国内直连环境需要开箱即用原生网页翻译（如 Ozon 俄语后台、海外电商与外文文档）** 打造，同时 100% 兼容 `chromium_sync` / `chromium_sync_saas` Hub、CDP (`127.0.0.1:9222`) 与 Playwright / Puppeteer / AI Agent。

> **架构说明**：微软官方仅提供 Linux `amd64` 架构的 `microsoft-edge-stable` 安装包，因此本独立版本仅支持 **`linux/amd64`** 宿主机。

---

## 🌟 核心特性

* **原生微软整页翻译（国内直连可用，零代理 / 零插件 / 零 API Key）**：
  * 安装官方 `microsoft-edge-stable` 并默认启用 `CHROME_LANG=zh-CN` 与 `TranslateEnabled: true` 托管策略；
  * 打开俄语、英语、日语等外文页面时，直接点击地址栏翻译图标或右键「翻译为中文」即可通过微软翻译服务直连完成整页翻译。
* **深度净化托管策略（开箱清爽无打扰）**：
  * Rust 启动阶段自动向 `/etc/opt/edge/policies/managed/` 写入 `edge-clean.json`、`translate.json`、`downloads.json`；
  * 默认跳过首次欢迎引导（`HideFirstRunExperience`）、关闭右侧侧边栏（`HubsSidebarEnabled`）、关闭新标签页资讯流、关闭购物助手与账号强制登录提示，并注入 `--disable-features=msEdgeStartupBoost,msImplicitSignin,msEdgeAccountConsistency`。
* **与 `chromium_novnc` 完全一致的安全与接入体系**：
  * 纯 Rust PID 1 单二进制 `/opt/chromium-edge`（零 `entrypoint.sh` / `dumb-init` / `gosu` / `openssl` / `socat` / `fcitx5`）；
  * 支持 noVNC HTTP `6080` + HTTPS `6443`（HTTPS 下支持 UTF-8 自动双向剪贴板）；
  * 本地 CDP `127.0.0.1:9222` 隔离监听，支持进程内双栈鉴权加密 WSS `9443` 与 NAT4 反向隧道无缝接入 Hub。

---

## 🔨 镜像构建方式

统一使用 `chromium/` 作为 Docker 构建上下文：

```bash
cd chromium
docker build --platform linux/amd64 -f chromium_edge/Dockerfile -t wimotek/chromium:edge .
```

---

## 🚀 快速启动示例

```bash
docker run -d \
  --name chromium-edge \
  -p 6080:6080 \
  -p 6443:6443 \
  -p 9443:9443 \
  -e VNC_PASSWORD="MySecurePassword123" \
  -e RESOLUTION=1920x1080 \
  -e CHROME_LANG=zh-CN \
  -e HUB_URL="https://hub.yourdomain.com:8443" \
  -e JOIN_TOKEN="hub_join_xxxxxxxxxxxxxxxxxxxx" \
  -v /home/docker/chromium_edge/data:/data \
  -v /home/docker/chromium_edge/downloads:/downloads \
  -v /www/server/panel/vhost/cert/yourdomain.com:/certs:ro \
  --shm-size="2gb" \
  --restart unless-stopped \
  wimotek/chromium:edge \
  https://seller.ozon.ru
```

或使用 Compose 启动：

```bash
cd chromium/chromium_edge
docker compose up -d
```

---

## ⚙️ 核心环境变量

| 变量 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `RESOLUTION` | `1920x1080` | 桌面与 Edge 视口分辨率 |
| `VNC_PASSWORD` | *(空)* | noVNC 访问密码（留空则免密） |
| `CHROME_LANG` | `zh-CN` | 浏览器界面语言与微软内置翻译默认目标语言 |
| `CHROME_TRANSLATE_ENABLED` | `true` | 是否通过 `/etc/opt/edge/policies/managed/translate.json` 启用微软内置翻译 |
| `CHROME_DISABLE_EXTENSIONS` | `false` | 默认允许自由安装扩展；设为 `true` 时追加 `--disable-extensions` |
| `CHROME_GPU_MODE` | `auto` | GPU/WebGL 模式（`auto` / `hardware` / `swiftshader` / `disable`） |
| `CHROME_AGENT_MODE` | `true` | AI Agent / CDP 稳定性优化（关闭后台降频、遮挡休眠与 IPC 限流） |
| `CHROME_ARGS` | *(空)* | 追加到 `microsoft-edge-stable` 的额外命令行参数 |
| `HUB_URL` / `JOIN_TOKEN` | *(空)* | 接入 `chromium_sync` / `chromium_sync_saas` Hub 所需的地址与入网通行码 |
| `CDP_FORWARD_PORT` | `0`（禁用） | 填 `true`（默认 `9223`）或自定义端口号启用纯 Rust 明文 CDP 转发 |
