# ==============================================================================
# Stage 1: 编译薄入口 Rust 二进制 chromium-edge (调用共用库 common/edge-node-rust)
# 构建上下文为 chromium/ (docker build -f chromium_edge/Dockerfile .)
# 注意：微软官方仅发布 Linux amd64 版本 microsoft-edge-stable
# ==============================================================================
FROM rust:1-slim-bookworm AS rust-builder

WORKDIR /src
COPY common/edge-node-rust/ /src/common/edge-node-rust/
COPY chromium_edge/node-bin/ /src/chromium_edge/node-bin/

RUN cd /src/chromium_edge/node-bin \
    && cargo build --release \
    && cp target/release/chromium-edge /opt/chromium-edge \
    && chmod 755 /opt/chromium-edge \
    && /opt/chromium-edge --self-test

# ==============================================================================
# Stage 2: noVNC 静态资源修补、时区提取与 Microsoft APT GPG 密钥预处理
# ==============================================================================
FROM --platform=$BUILDPLATFORM debian:bookworm-slim AS assets-builder

ARG TZ=Asia/Shanghai
ARG NOVNC_VER=1.5.0

ENV DEBIAN_FRONTEND=noninteractive

COPY chromium_novnc/novnc/clipboard-sync.js /tmp/clipboard-sync.js
COPY chromium_novnc/novnc/patch_novnc.py /tmp/patch_novnc.py

RUN apt-get update && apt-get install -y --no-install-recommends \
    python3 \
    ca-certificates \
    tzdata \
    gnupg \
    && cp "/usr/share/zoneinfo/${TZ}" /etc/localtime \
    && echo "${TZ}" > /etc/timezone \
    && python3 -c "import urllib.request; urllib.request.urlretrieve('https://packages.microsoft.com/keys/microsoft.asc', '/tmp/microsoft.asc')" \
    && gpg --dearmor -o /tmp/microsoft.gpg /tmp/microsoft.asc \
    && rm -f /tmp/microsoft.asc \
    && python3 -c "import os, shutil, tarfile, urllib.request; \
        url = 'https://github.com/novnc/noVNC/archive/refs/tags/v${NOVNC_VER}.tar.gz'; \
        urllib.request.urlretrieve(url, '/tmp/novnc.tar.gz'); \
        tar = tarfile.open('/tmp/novnc.tar.gz', 'r:gz'); \
        tar.extractall('/tmp'); \
        tar.close(); \
        shutil.move('/tmp/noVNC-${NOVNC_VER}', '/opt/novnc'); \
        [shutil.rmtree('/opt/novnc/' + d, ignore_errors=True) for d in ('docs', 'tests', 'snap', '.github')]; \
        os.remove('/tmp/novnc.tar.gz')" \
    && cp /tmp/clipboard-sync.js /opt/novnc/app/clipboard-sync.js \
    && NOVNC_VER="${NOVNC_VER}" python3 /tmp/patch_novnc.py \
    && rm -rf /tmp/clipboard-sync.js /tmp/patch_novnc.py /var/lib/apt/lists/* /var/cache/apt/*

# ==============================================================================
# Stage 3: 极简生产运行层 (Microsoft Edge Stable + noVNC + 纯 Rust PID 1 单二进制)
# 内置微软翻译（国内直连可用），零 entrypoint.sh / dumb-init / gosu / openssl / socat
# ==============================================================================
FROM debian:bookworm-slim

ARG PUID=1000
ARG PGID=1000
ARG TZ=Asia/Shanghai

ENV DEBIAN_FRONTEND=noninteractive \
    TZ=${TZ} \
    LANG=zh_CN.UTF-8 \
    LANGUAGE=zh_CN:zh \
    LC_ALL=zh_CN.UTF-8 \
    DISPLAY=:0 \
    RESOLUTION=1920x1080 \
    VNC_PASSWORD= \
    CHROME_ARGS= \
    CHROME_LANG=zh-CN \
    CHROME_TRANSLATE_ENABLED=true \
    REVERSE_TUNNEL= \
    CDP_FORWARD_PORT=0 \
    HOME=/home/appuser \
    XDG_CONFIG_HOME=/home/appuser/.config \
    XDG_CACHE_HOME=/home/appuser/.cache \
    OPENBOX_LANG=zh \
    PANEL_POSITION=bottom

COPY --from=assets-builder /etc/localtime /etc/localtime
COPY --from=assets-builder /etc/timezone /etc/timezone
COPY --from=assets-builder /tmp/microsoft.gpg /etc/apt/keyrings/microsoft.gpg

RUN ARCH="$(dpkg --print-architecture)"; \
    if [ "${ARCH}" != "amd64" ]; then \
        echo "ERROR: microsoft-edge-stable only supports linux/amd64 (detected: ${ARCH})" >&2; \
        exit 1; \
    fi \
    && apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates \
    && chmod 755 /etc/apt/keyrings \
    && chmod 644 /etc/apt/keyrings/microsoft.gpg \
    && echo "deb [arch=amd64 signed-by=/etc/apt/keyrings/microsoft.gpg] https://packages.microsoft.com/repos/edge stable main" \
        > /etc/apt/sources.list.d/microsoft-edge.list \
    && apt-get update && apt-get install -y --no-install-recommends \
    microsoft-edge-stable \
    tigervnc-standalone-server \
    tigervnc-common \
    tigervnc-tools \
    autocutsel \
    xclip \
    openbox \
    tint2 \
    xterm \
    librsvg2-common \
    x11-xserver-utils \
    x11-utils \
    websockify \
    numlockx \
    locales \
    fonts-wqy-zenhei \
    && if [ -x /usr/bin/microsoft-edge-stable ] && [ ! -e /usr/local/bin/chromium ]; then \
        ln -s /usr/bin/microsoft-edge-stable /usr/local/bin/chromium; \
    fi \
    && echo "zh_CN.UTF-8 UTF-8" > /etc/locale.gen \
    && echo "en_US.UTF-8 UTF-8" >> /etc/locale.gen \
    && locale-gen \
    && (fc-cache -f || true) \
    && rm -rf /etc/apt/sources.list.d/microsoft-edge*.list \
        /etc/cron.daily/microsoft-edge \
        /var/lib/apt/lists/* \
        /var/cache/apt/* \
        /var/log/apt/* \
        /var/log/dpkg.log \
        /usr/share/doc/* \
        /usr/share/man/* \
        /usr/share/info/* \
        /tmp/*

COPY --from=assets-builder /opt/novnc /usr/share/novnc
RUN ln -f /usr/share/novnc/vnc.html /usr/share/novnc/index.html \
    && chmod 755 /usr/share/novnc/utils/novnc_proxy

# 定制化 Openbox (Wimotek-Dark) + tint2 工具栏 + 快捷脚本 (直接从 common/desktop 复制)
COPY common/desktop/openbox/ /etc/xdg/openbox/
COPY common/desktop/themes/Wimotek-Dark/ /usr/share/themes/Wimotek-Dark/
COPY common/desktop/tint2/tint2rc /etc/xdg/tint2/tint2rc
COPY common/desktop/applications/ /usr/share/applications/
COPY common/desktop/icons/ /usr/share/icons/wimotek/
COPY --chmod=755 common/desktop/bin/ /usr/local/bin/

RUN groupadd -g "${PGID}" appuser \
    && useradd -m -u "${PUID}" -g "${PGID}" -s /bin/bash appuser \
    && mkdir -p /data /downloads /certs /etc/ssl/app \
        /etc/opt/edge/policies/managed /etc/chromium/policies/managed /etc/opt/chrome/policies/managed \
        /tmp/crashpad /tmp/.X11-unix \
        /home/appuser/.vnc /home/appuser/.config/openbox /home/appuser/.config/tint2 \
        /home/appuser/.cache/openbox /home/appuser/.cache/fontconfig \
    && cp /etc/xdg/openbox/rc.xml /etc/xdg/openbox/menu.xml /home/appuser/.config/openbox/ \
    && cp /etc/xdg/tint2/tint2rc /home/appuser/.config/tint2/tint2rc \
    && chown -R "${PUID}:${PGID}" /data /downloads /etc/ssl/app /tmp/crashpad /home/appuser \
    && chmod 1777 /tmp /tmp/.X11-unix /tmp/crashpad

COPY --from=rust-builder --chown="${PUID}:${PGID}" /opt/chromium-edge /opt/chromium-edge
RUN /opt/chromium-edge --self-test \
    && microsoft-edge-stable --version \
    && test ! -d /opt/venv \
    && test ! -f /entrypoint.sh \
    && test ! -x /usr/bin/dumb-init

WORKDIR /data

ENV EDGE_WSS_PORT=9443

# 暴露端口：6080(noVNC HTTP), 6443(noVNC HTTPS), 9443(Rust 原生认证加密 WSS 节点直连端口；9222 仅限容器本地 127.0.0.1)
EXPOSE 6080 6443 9443

HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
    CMD ["/opt/chromium-edge", "--healthcheck"]

# 纯 Rust 原生 PID 1 启动（内置 SIGCHLD 僵尸回收、优雅停机、权限自愈、/certs 扫描与 rcgen 自签 TLS、root 降权、桌面守护与 Edge Agent）
ENTRYPOINT ["/opt/chromium-edge"]
CMD []
