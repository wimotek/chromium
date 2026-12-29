# ==============================================================================
# Stage 1: 编译薄入口 Rust 二进制 chromium-kasmvnc (调用共用库 common/edge-node-rust)
# 构建上下文为 chromium/ (docker build -f chromium_kasmvnc/Dockerfile .)
# ==============================================================================
FROM rust:1-slim-bookworm AS rust-builder

WORKDIR /src
COPY common/edge-node-rust/ /src/common/edge-node-rust/
COPY chromium_kasmvnc/node-bin/ /src/chromium_kasmvnc/node-bin/

RUN cd /src/chromium_kasmvnc/node-bin \
    && cargo build --release \
    && cp target/release/chromium-kasmvnc /opt/chromium-kasmvnc \
    && chmod 755 /opt/chromium-kasmvnc \
    && /opt/chromium-kasmvnc --self-test

# ==============================================================================
# Stage 2: 时区两文件提取 + 下载目标架构 KasmVNC Release .deb (amd64/arm64)
# ==============================================================================
FROM debian:bookworm-slim AS assets-builder

ARG KASMVNC_VER=1.3.3
ARG TZ=Asia/Shanghai
ARG TARGETARCH
ARG BROWSER_ENGINE=auto

ENV DEBIAN_FRONTEND=noninteractive

RUN apt-get update && apt-get install -y --no-install-recommends \
    wget \
    ca-certificates \
    tzdata \
    && cp "/usr/share/zoneinfo/${TZ}" /etc/localtime \
    && echo "${TZ}" > /etc/timezone \
    && mkdir -p /tmp/browser-deb \
    && ARCH="${TARGETARCH:-$(dpkg --print-architecture)}" \
    && wget -q "https://github.com/kasmtech/KasmVNC/releases/download/v${KASMVNC_VER}/kasmvncserver_bookworm_${KASMVNC_VER}_${ARCH}.deb" -O /tmp/kasmvnc.deb \
    && if [ "${ARCH}" = "amd64" ] && [ "${BROWSER_ENGINE}" != "chromium" ]; then \
        wget -q "https://dl.google.com/linux/direct/google-chrome-stable_current_amd64.deb" -O /tmp/browser-deb/google-chrome-stable.deb; \
    fi \
    && rm -rf /var/lib/apt/lists/* /var/cache/apt/*

# ==============================================================================
# Stage 3: 零 Python / 零 entrypoint.sh / 零 dumb-init / 零 gosu / 零 socat 纯 Rust PID 1 轻量生产运行层
# ==============================================================================
FROM debian:bookworm-slim

ARG PUID=1000
ARG PGID=1000
ARG TZ=Asia/Shanghai
ARG ENABLE_IME=true

ENV DEBIAN_FRONTEND=noninteractive \
    TZ=${TZ} \
    LANG=zh_CN.UTF-8 \
    LANGUAGE=zh_CN:zh \
    LC_ALL=zh_CN.UTF-8 \
    DISPLAY=:0 \
    RESOLUTION=1920x1080 \
    VNC_PASSWORD= \
    CHROME_ARGS= \
    REVERSE_TUNNEL= \
    CDP_FORWARD_PORT=0 \
    HOME=/home/kasm-user \
    XDG_CONFIG_HOME=/home/kasm-user/.config \
    XDG_CACHE_HOME=/home/kasm-user/.cache \
    OPENBOX_LANG=zh \
    PANEL_POSITION=bottom

COPY --from=assets-builder /etc/localtime /etc/localtime
COPY --from=assets-builder /etc/timezone /etc/timezone
COPY --from=assets-builder /tmp/kasmvnc.deb /tmp/kasmvnc.deb
COPY --from=assets-builder /tmp/browser-deb /tmp/browser-deb

RUN IME_PKGS=""; \
    if [ "${ENABLE_IME}" = "true" ] || [ "${ENABLE_IME}" = "1" ]; then \
        IME_PKGS="dbus-x11 fcitx5 fcitx5-pinyin fcitx5-frontend-gtk3"; \
    fi; \
    if [ -s /tmp/browser-deb/google-chrome-stable.deb ]; then \
        BROWSER_PKGS="/tmp/browser-deb/google-chrome-stable.deb"; \
    else \
        BROWSER_PKGS="chromium chromium-l10n"; \
    fi; \
    apt-get update && apt-get install -y --no-install-recommends \
    $BROWSER_PKGS \
    openbox \
    tint2 \
    xterm \
    autocutsel \
    xclip \
    librsvg2-common \
    x11-xserver-utils \
    x11-utils \
    $IME_PKGS \
    numlockx \
    locales \
    fonts-wqy-zenhei \
    ca-certificates \
    libxcomposite1 \
    libxfixes3 \
    libxrandr2 \
    libxcursor1 \
    libxi6 \
    libxtst6 \
    libxinerama1 \
    ssl-cert \
    /tmp/kasmvnc.deb \
    && if [ -x /usr/bin/google-chrome-stable ] && [ ! -e /usr/local/bin/chromium ]; then \
        ln -s /usr/bin/google-chrome-stable /usr/local/bin/chromium; \
    fi \
    && rm -rf /tmp/kasmvnc.deb /tmp/browser-deb \
        /etc/apt/sources.list.d/google-chrome.list \
        /etc/cron.daily/google-chrome \
    && echo "zh_CN.UTF-8 UTF-8" > /etc/locale.gen \
    && echo "en_US.UTF-8 UTF-8" >> /etc/locale.gen \
    && locale-gen \
    && (fc-cache -f || true) \
    && rm -rf /var/lib/apt/lists/* \
        /var/cache/apt/* \
        /var/log/apt/* \
        /var/log/dpkg.log \
        /usr/share/doc/* \
        /usr/share/man/* \
        /usr/share/info/* \
        /tmp/*

# 定制化 Openbox (Wimotek-Dark) + tint2 工具栏 + fcitx5 拼音 + 快捷脚本 (直接从 common/desktop 复制)
COPY common/desktop/openbox/ /etc/xdg/openbox/
COPY common/desktop/themes/Wimotek-Dark/ /usr/share/themes/Wimotek-Dark/
COPY common/desktop/tint2/tint2rc /etc/xdg/tint2/tint2rc
COPY common/desktop/fcitx5/ /etc/xdg/fcitx5/
COPY common/desktop/applications/ /usr/share/applications/
COPY common/desktop/icons/ /usr/share/icons/wimotek/
COPY --chmod=755 common/desktop/bin/ /usr/local/bin/

RUN groupadd -g "${PGID}" kasm-user \
    && useradd -m -u "${PUID}" -g "${PGID}" -s /bin/bash kasm-user \
    && usermod -aG ssl-cert kasm-user \
    && mkdir -p /data /downloads /certs /etc/ssl/app /etc/chromium/policies/managed /etc/opt/chrome/policies/managed /tmp/crashpad /tmp/.X11-unix \
        /home/kasm-user/.vnc /home/kasm-user/.config/openbox /home/kasm-user/.config/tint2 /home/kasm-user/.config/fcitx5 \
        /home/kasm-user/.cache/openbox /home/kasm-user/.cache/fontconfig /etc/kasmvnc \
    && cp /etc/xdg/openbox/rc.xml /etc/xdg/openbox/menu.xml /home/kasm-user/.config/openbox/ \
    && cp /etc/xdg/tint2/tint2rc /home/kasm-user/.config/tint2/tint2rc \
    && cp /etc/xdg/fcitx5/profile /etc/xdg/fcitx5/config /home/kasm-user/.config/fcitx5/ \
    && chown -R "${PUID}:${PGID}" /data /downloads /etc/ssl/app /tmp/crashpad /home/kasm-user /etc/kasmvnc \
    && chmod 1777 /tmp /tmp/.X11-unix /tmp/crashpad

COPY --from=rust-builder --chown="${PUID}:${PGID}" /opt/chromium-kasmvnc /opt/chromium-kasmvnc
RUN /opt/chromium-kasmvnc --self-test \
    && test ! -d /opt/venv \
    && test ! -f /entrypoint.sh \
    && test ! -x /usr/bin/dumb-init

WORKDIR /data

ENV EDGE_WSS_PORT=9443

# 暴露端口：6901(KasmVNC Web), 9443(Rust 原生认证加密 WSS 节点直连端口；9222 仅限容器本地 127.0.0.1)
EXPOSE 6901 9443

HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
    CMD ["/opt/chromium-kasmvnc", "--healthcheck"]

# 纯 Rust 原生 PID 1 启动（内置 SIGCHLD 僵尸回收、优雅停机、权限自愈、/certs 扫描与 rcgen 自签 TLS、root 降权、桌面守护与 Edge Agent）
ENTRYPOINT ["/opt/chromium-kasmvnc"]
CMD []