# Minimal Chromium Node (noVNC & KasmVNC + CDP + Edge Agent)

轻量、安全加固且深度调优的 Dockerized Chromium 远程节点容器方案，专为 **AI Agent、自动化测试（Playwright / Puppeteer）以及分布式 CDP 集群** 打造。

提供 **noVNC 版 (`chromium_novnc`)** 与 **KasmVNC 流媒体版 (`chromium_kasmvnc`)** 双引擎，采用与服务端 Go `common/hubcore` 完全对称的 **Rust 共享核心库 (`common/edge-node-rust` -> `edge_node_core`) + 极薄引擎入口二进制 (`/opt/chromium-novnc` / `/opt/chromium-kasmvnc`)** 架构，彻底移除 `entrypoint.sh`、`dumb-init`、`gosu`、`openssl` 与 `socat`。

---

## 🌟 核心特性与容器优化

* **纯 Rust PID 1 单二进制零 Shell 引导 (`/opt/chromium-novnc` | `/opt/chromium-kasmvnc` -> `UID/GID 1000`)**：
  * **阶段 1（瞬态单线程 Root 初始化）**：容器直接以纯 Rust 二进制作为 PID 1 启动，在启动 Tokio 多线程运行时之前，先以单线程完成 `/data` 权限自愈、将宿主机 `/certs` 中宝塔/Certbot 的 `0600 root` 私钥只读复制至容器内 `/etc/ssl/app/`（**绝不修改宿主机 `/certs` 属主与权限**），并使用纯 Rust `rcgen` 在无自定义证书时生成含 SAN 扩展的自签 TLS 证书；
  * **阶段 2（内核原生非 root 降权运行）**：直接通过 `libc::initgroups` + `setgid` + `setuid` 永久降权至非特权用户（noVNC 为 `appuser:1000`，KasmVNC 为 `kasm-user:1000`），随后启动 Tokio 异步监督器拉起 `Xvnc`、`openbox`、VNC 代理、进程内 Hub 边缘代理与 `Chromium`，容器内无任何 `entrypoint.sh`、`dumb-init`、`gosu` 或常驻 root 进程。
* **共享 Rust 核心库 + 极薄业务入口 + 极致瘦身**：
  * `common/edge-node-rust` 编译为共享库 `edge_node_core`（同时保留独立 CLI `edge-node-client`），封装了 `nodeboot` 桌面/权限/证书/CDP 转发/PID 1 回收监督器与 `agent`（9443 加密 WSS 服务端 + NAT4 反向隧道 + 流量上报）；
  * `chromium_novnc/node-bin` 与 `chromium_kasmvnc/node-bin` 各自仅百余行 Rust 引擎驱动代码，编译为 LTO 压缩单文件二进制，彻底移除 `/opt/venv`、`dumb-init`、`gosu`、`openssl`、`socat`、`curl`、`wget`、`procps` 等冗余工具；
  * **KasmVNC 版实现 100% 零 Python 运行时**，**noVNC 版不安装 `fcitx5`**（仅保留 `websockify` 所需的最小 `python3-minimal`）；
  * 分阶段提取 `tzdata` 的 `/etc/localtime` 与 `/etc/timezone`，免除整包 `/usr/share/zoneinfo` 体积。
* **Rust 原生 PID 1 (`SIGCHLD` + `waitpid`) 僵尸回收与零依赖 `HEALTHCHECK`**：
  * `ENTRYPOINT ["/opt/chromium-novnc"]`（KasmVNC 版为 `/opt/chromium-kasmvnc`）直接作为容器 PID 1 运行，通过无竞态的 `SIGCHLD + waitpid(-1, WNOHANG)` 事件循环实时回收 Chromium 渲染/GPU 孤儿僵尸进程，并在收到 `SIGTERM`/`SIGINT` 时执行「全进程组 `SIGTERM` -> 等待最多 3 秒刷盘退尽 -> `SIGKILL` 兜底」优雅停机；
  * 无需依赖 `curl` 或 Python 脚本，容器每 30 秒直接执行 `--healthcheck` 校验 `http://127.0.0.1:9222/json/version`（CDP）与 VNC 端口可用性（`6080` / `6901`）。
* **严格隔离 9222 + 鉴权加密 WSS (`9443`) 对称选路（协议对齐 Hub 端 `hubcore/pkg/edgeagent`）**：
  * Chromium CDP `9222` 严格仅监听容器内部 `127.0.0.1:9222`（绝不直接暴露到公网）；`CDP_FORWARD_PORT` 默认 `0`（禁用），显式设置为端口号（或 `true` 默认 `9223`）时才由 Rust 进程内 Tokio TCP 转发器转发至 `127.0.0.1:9222`；
  * 节点进程内集成双栈 TLS + `subtle` 恒定时间 `X-Edge-Auth` 密钥鉴权 WSS 服务端（默认 `EDGE_WSS_PORT=9443`），启动后上报公网 IPv4 / IPv6 与 `9443` 端口给 Hub (`POST /api/nodes/detect-mode`)，由 Hub 并发执行 TCP 三次握手（完全兼容 Oracle / 云主机的 1:1 NAT 内网网卡）；
  * 握手可达走 `public_wss`（Hub 主动入站 `wss://<节点IP>:9443/ws`），不可达则自动关闭入站监听并回落为 `reverse`（节点出站连 `wss://<Hub>/api/nodes/reverse-tunnel`）。
* **HTTPS 无感双向剪贴板 & UTF-8 支持**：
  * **noVNC 节点**升级至 **noVNC v1.5.0**（支持 RFB `ExtendedClipboard` UTF-8 中文传输），内置 `clipboard-sync.js` 自动桥接浏览器 `navigator.clipboard`（HTTPS 下窗口聚焦、点击画布或 `Ctrl+V` / macOS `Cmd+V` 自动将本地剪贴板推送到远程；远程 `Ctrl+C` 复制自动回写本地剪贴板），后端配合 `vncconfig -nowin` + `autocutsel` 及 `-SendPrimary=0` 防止鼠标划选误覆盖本地剪贴板；
  * **KasmVNC 节点**采用标准 `data_loss_prevention.clipboard` 配置（禁用 `primary_clipboard_enabled` 防误触）+ `autocutsel` 同步；若处于纯 HTTP 非安全上下文，可通过底部工具栏「剪贴板助手」或 noVNC 侧边栏手动同步。
* **定制化 Openbox (`Wimotek-Dark`) + `tint2` 快捷工具栏**：
  * **36px 工具栏 (`tint2`)**：默认位于底部（可通过右键菜单或 `PANEL_POSITION=top` 切换至顶部）；左侧一键快捷按钮（新建 Chromium 窗口、无痕窗口、UTF-8 终端、剪贴板助手、安全重启 Chromium），中部实时任务栏，右侧托盘与时钟；
  * **中英文支持**：① **输入法**：**noVNC 版不安装 `fcitx5`（保持极简，中文可通过浏览器剪贴板直接输入）**，仅 KasmVNC 版内置 `fcitx5` + `fcitx5-pinyin`（按 `Ctrl+Space` 或点击托盘图标切换中英文）；② **Openbox 菜单语言切换**：右键桌面菜单支持一键在中/英文之间切换（或通过 `OPENBOX_LANG=en` 指定）；
  * **Openbox 增强交互**：`Wimotek-Dark` 为深色窗口标题栏与右键菜单主题；支持 `Win+← / Win+→` 左右半屏分屏、`Win+D` 显示桌面、`Alt+F11` 全屏、`Ctrl+Alt+T` 终端、`Ctrl+Alt+N` 新窗口与 `Alt+左/右键拖拽` 移动缩放。

---

## 📊 双引擎版本对比

| 特性维度 | noVNC 极简版 (`chromium_novnc`) | KasmVNC 流媒体版 (`chromium_kasmvnc`) |
| :--- | :--- | :--- |
| **底层渲染引擎** | TigerVNC Standalone (Xvnc) | KasmVNC Server v1.3.3 |
| **节点主控二进制** | `/opt/chromium-novnc`（链接 `edge_node_core`） | `/opt/chromium-kasmvnc`（链接 `edge_node_core`） |
| **Web 访问端口** | **HTTP: 6080** / **HTTPS: 6443** | **HTTPS: 6901** |
| **加密 WSS 服务端口** | 双栈鉴权 WSS **`9443`**（内部桥接 `127.0.0.1:9222`） | 双栈鉴权 WSS **`9443`**（内部桥接 `127.0.0.1:9222`） |
| **Init 与零 Shell 运行** | Rust 原生 PID 1 (`SIGCHLD` 回收) · 零 `entrypoint.sh` / `dumb-init` / `gosu` / `openssl` / `socat` | Rust 原生 PID 1 (`SIGCHLD` 回收) · 零 `entrypoint.sh` / `dumb-init` / `gosu` / `openssl` / `socat` / Python |
| **安全运行模型** | Rust 单线程 Root-Init-Drop (`appuser`, UID `1000`) | Rust 单线程 Root-Init-Drop (`kasm-user`, UID `1000`) |
| **VNC 登录账号** | VNC 密码认证 (`VNC_PASSWORD`) | `VNC_USER` (默认 `kasm-user`) + `VNC_PASSWORD` |

---

## 🔨 镜像构建方式

统一使用 `chromium/` 作为 Docker 构建上下文（无需手动复制 `common/` 目录），与 `chromium_sync` / `chromium_sync_saas` 保持完全一致：

```bash
cd chromium

# 构建 noVNC 节点镜像 (自动链接 common/edge-node-rust 与 common/desktop)
docker build -f chromium_novnc/Dockerfile -t wimotek/chromium:novnc .

# 构建 KasmVNC 节点镜像 (支持 amd64 / arm64)
docker build -f chromium_kasmvnc/Dockerfile -t wimotek/chromium:kasmvnc .
```

如需自定义宿主机 UID/GID：
```bash
cd chromium
docker build -f chromium_novnc/Dockerfile \
  --build-arg PUID=$(id -u) --build-arg PGID=$(id -g) \
  -t wimotek/chromium:novnc .
```

---

## 🔐 宿主机映射目录权限与宝塔证书说明

### 1. 默认模式（推荐，自动权限自愈 + 无感挂载宝塔证书）

默认启动容器时，Rust 监督器阶段 1 会自动：
1. 将容器内映射的 `/data` 目录修正为 `1000:1000`，解决宿主机事先用 `root` 创建目录导致 Chromium 无法写入 `SingletonLock` 的问题；
2. 以只读方式读取宿主机 `/certs`（包括宝塔面板 `/www/server/panel/vhost/cert/<域名>` 或 Certbot `/etc/letsencrypt/live/<域名>` 下权限为 `0600 root:root` 的私钥），复制到容器内部 `/etc/ssl/app` 并设为 `600` 归属 `UID 1000`，**不会对宿主机 `/certs` 执行任何写或 `chown` 操作**；
3. 随后通过 `libc::setgid/setuid` 彻底降权至 `UID 1000` 再初始化 Tokio 多线程运行时并启动服务。

因此标准 Linux 宿主机通常只需挂载**专属子目录**即可（切勿直接将共享父目录 `/home/docker` 整目录映射给 `/data`，否则自愈阶段递归 `lchown` 会改写同级其他项目文件属主）：
```bash
# 推荐：为每个节点分配独立子目录
-v /home/docker/chromium_novnc:/data \
-v /www/server/panel/vhost/cert/yourdomain.com:/certs:ro
```
> * **宿主机 `/home/docker` 父目录权限要求**：标准 Docker 绑定挂载子目录（`/home/docker/chromium_novnc:/data`）时，`/home/docker` 本身保持常见 `755`（或 `711` / `750`）即可，只要宿主机子目录所在文件系统支持 `chown`（本地 ext4/xfs 均支持，NFS 需开启 `no_root_squash`），容器阶段 1 会自动将 `/data` 自愈为 `1000:1000`（`rwx`）。
> * 若宿主机目录已存放大量历史数据，建议提前手动授权以加快首次启动：`chown -R 1000:1000 /home/docker/chromium_novnc && chmod -R 750 /home/docker/chromium_novnc`。

### 2. 若强制使用 `--user 1000:1000` / Rootless / SELinux / 磁盘满排查

* **显式指定 `--user 1000:1000` 跳过阶段 1 时**：需提前在宿主机执行 `chown -R 1000:1000 /home/docker/chromium_novnc`；若同时需要读取 `0600 root` 证书，需在宿主机使用 `setfacl -m u:1000:r ...` 或导出 `1000:1000` 属主副本后再挂载，否则将自动回退至 `rcgen` 自签证书。
* **SELinux 开启环境 (CentOS / RHEL / Fedora)**：在挂载卷参数末尾追加 `:Z`（如 `-v /home/docker/chromium_novnc:/data:Z -v /path/to/certs:/certs:ro,Z`）。
* **Rootless Docker 环境**：由于存在 User Namespace UID 偏移，需在宿主机执行 `docker unshare chown -R 1000:1000 /home/docker/chromium_novnc`。
* **出现 `No space left on device` / `Fontconfig error` / Chromium 无限重启**：此报错是宿主机磁盘或 inode 耗尽（`df -h` / `df -i`），或未配置 `--shm-size="2gb"` 导致 `/dev/shm`（默认 64MB）写满。清理磁盘（`docker system prune -af` / 清理旧容器与日志）后，容器监督器已内置 `/dev/shm < 512MB`（通过 `statvfs` 检测）自动兜底 `--disable-dev-shm-usage`。

---

## 🚀 快速启动示例

### 方案 1：noVNC 版本（HTTP 6080 + HTTPS 6443）

```bash
docker run -d \
  --name chromium-novnc \
  -p 6080:6080 \
  -p 6443:6443 \
  -p 9443:9443 \
  -e VNC_PASSWORD="MySecurePassword123" \
  -e RESOLUTION=1920x1080 \
  -e HUB_URL="https://hub.yourdomain.com:8443" \
  -e JOIN_TOKEN="hub_join_xxxxxxxxxxxxxxxxxxxx" \
  -v /home/docker/chromium_novnc:/data \
  -v /www/server/panel/vhost/cert/yourdomain.com:/certs:ro \
  --shm-size="2gb" \
  --restart unless-stopped \
  wimotek/chromium:novnc \
  https://www.google.com
```

### 方案 2：KasmVNC 版本（HTTPS 6901，高帧率流媒体）

```bash
docker run -d \
  --name chromium-kasm \
  -p 6901:6901 \
  -p 9443:9443 \
  -e VNC_PASSWORD="MySecurePassword123" \
  -e RESOLUTION=1920x1080 \
  -e HUB_URL="https://hub.yourdomain.com:8443" \
  -e JOIN_TOKEN="hub_join_xxxxxxxxxxxxxxxxxxxx" \
  -v /home/docker/chromium_kasmvnc:/data \
  -v /www/server/panel/vhost/cert/yourdomain.com:/certs:ro \
  --shm-size="2gb" \
  --restart unless-stopped \
  wimotek/chromium:kasmvnc \
  https://www.google.com
```

---

## ⚙️ 核心环境变量

| 变量 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `RESOLUTION` | `1920x1080` | 桌面与 Chromium 视口分辨率 |
| `VNC_PASSWORD` | *(空)* | VNC 访问密码（留空则免密） |
| `VNC_USER` | `kasm-user` | KasmVNC 登录用户名 |
| `CHROME_ARGS` | *(空)* | 追加到浏览器启动命令的额外 Flag |
| `CHROME_LANG` | 跟随 `LANG` (`zh-CN`) | 浏览器界面与默认翻译目标语言（自动转换为 `--lang=...`） |
| `CHROME_TRANSLATE_ENABLED` | `true` | 是否写入 `TranslateEnabled` 托管策略启用内置 Google 翻译（`amd64` 镜像默认安装官方 Google Chrome 开箱即用；`arm64` 开源 Chromium 可配合翻译扩展或传入 `GOOGLE_API_KEY`） |
| `CHROME_DISABLE_EXTENSIONS` | `false` | 默认允许安装浏览器扩展（如沉浸式翻译等）；设为 `true` 时追加 `--disable-extensions` |
| `CHROME_GPU_MODE` | `auto` | GPU/WebGL 模式（`auto` / `hardware` / `swiftshader` / `disable`）；`auto` 检测到可读写 `/dev/dri/renderD*` 自动走硬件加速，否则启用内置 SwiftShader WebGL |
| `CHROME_AGENT_MODE` | `true` | AI Agent / CDP 稳定性优化；默认开启后台标签不降频、不休眠遮挡窗口、关闭 IPC 限流与无响应阻塞弹窗（低配虚机纯人工浏览可设为 `false` 省 CPU） |
| `CHROME_IGNORE_CERT_ERRORS` | `false` | 设为 `true` 时才追加 `--ignore-certificate-errors` 与 `--allow-running-insecure-content`（默认关闭以保持正常 HTTPS/Turnstile 校验） |
| `HUB_URL` | *(空)* | `chromium_sync` Hub 地址，配置后自动激活进程内 `edge_node_core` 边缘代理 |
| `JOIN_TOKEN` | *(空)* | 集群入网通行码（留空走 Hub TOFU 待审流程） |
| `REVERSE_TUNNEL` | *(auto)* | 留空自动对 WSS `9443` 端口 TCP 探测；`true` 强制反向隧道；`false` 强制公网 WSS 直连 |
| `PUBLIC_IPV4` / `PUBLIC_IPV6` | 自动嗅探 | 手动指定节点上报给 Hub 探测的公网 IPv4 / IPv6 |
| `EDGE_WSS_PORT` | `9443` | 节点容器内部监听的双栈鉴权加密 WSS 服务端口 |
| `EDGE_WSS_EXTERNAL_PORT` | `EDGE_WSS_PORT` | 宿主机映射到公网的 WSS 端口（如 `-p 19443:9443` 时填 `19443`） |
| `CDP_FORWARD_PORT` | `0`（禁用） | 纯 Rust Tokio 明文 CDP 转发端口（转发至 `127.0.0.1:9222`）；填 `true` 默认 `9223` 或填自定义端口启用，设为 `0` / `false` / `off` / `none` / `disabled` 禁用 |
| `OPENBOX_LANG` | `zh` | Openbox 桌面右键菜单默认语言（`zh` 中文 / `en` 英文，支持右键一键切换） |
| `PANEL_POSITION` | `bottom` | `tint2` 快捷工具栏默认停靠位置（`bottom` 底部 / `top` 顶部，支持右键一键切换） |
| `TZ` | `Asia/Shanghai` | 构建期 `--build-arg TZ=...` 与运行时默认时区（分阶段仅提取 `/etc/localtime` 与 `/etc/timezone`） |