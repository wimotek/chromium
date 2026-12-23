# ================= 阶段 1：编译 Vue 3 SaaS 前端 =================
# 构建上下文为 chromium/ (docker-compose.yml: context: .., dockerfile: chromium_sync_saas/Dockerfile)
FROM --platform=$BUILDPLATFORM node:20-slim AS frontend-builder
WORKDIR /build

COPY chromium_sync_saas/web/package*.json ./
RUN npm install --no-audit --no-fund

COPY chromium_sync_saas/web/ ./
RUN npm run build

# ================= 阶段 2：前后端合一纯 Go 静态编译 (//go:embed all:dist + CGO_ENABLED=0) =================
FROM --platform=$BUILDPLATFORM golang:1.23-bookworm AS go-builder

ARG TZ=Asia/Shanghai
ARG TARGETOS=linux
ARG TARGETARCH=amd64

ENV DEBIAN_FRONTEND=noninteractive \
    CGO_ENABLED=0 \
    GOPROXY=https://proxy.golang.org,direct

RUN apt-get update && apt-get install -y --no-install-recommends tzdata ca-certificates curl \
    && cp "/usr/share/zoneinfo/${TZ}" /etc/localtime \
    && echo "${TZ}" > /etc/timezone \
    && rm -rf /var/lib/apt/lists/* /var/cache/apt/*

# 保持目录层级与 go.mod 中 `replace github.com/wimotek/hubcore => ../common/hubcore` 一致
WORKDIR /src
COPY common/hubcore/ /src/common/hubcore/
COPY chromium_sync_saas/go.mod chromium_sync_saas/go.sum* /src/chromium_sync_saas/
COPY chromium_sync_saas/cmd/ /src/chromium_sync_saas/cmd/
COPY chromium_sync_saas/internal/ /src/chromium_sync_saas/internal/
COPY chromium_sync_saas/web/embed.go /src/chromium_sync_saas/web/embed.go
# 将阶段 1 构建出的 Vue 3 SaaS 静态产物注入 web/dist/，直接内嵌进单一 Go 二进制包
COPY --from=frontend-builder /build/dist /src/chromium_sync_saas/web/dist

# 1. 运行共享核心 Go Module (hubcore) 单元测试
# 2. 静态交叉编译前后端合一的纯 Go SaaS Hub 单二进制
# 3. 预下载 GeoIP 数据库（失败时不阻断镜像构建，运行时可随时在线更新）
RUN cd /src/common/hubcore && go mod tidy && go test ./... -v \
    && cd /src/chromium_sync_saas && go mod tidy \
    && GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
        -trimpath \
        -ldflags="-s -w" \
        -o /out/chromium-sync-saas \
        ./cmd/chromium-sync-saas \
    && chmod 755 /out/chromium-sync-saas \
    && (curl -fsSL --retry 2 --max-time 25 \
          https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/geoip.dat \
          -o /out/geoip.dat \
        || curl -fsSL --retry 2 --max-time 25 \
          https://cdn.jsdelivr.net/gh/Loyalsoldier/v2ray-rules-dat@release/geoip.dat \
          -o /out/geoip.dat \
        || touch /out/geoip.dat)

# ================= 阶段 3：极简生产运行镜像 (零 Shell 脚本 / 零 gosu / 零 openssl / 前后端单二进制) =================
FROM debian:bookworm-slim

ARG PUID=1000
ARG PGID=1000
ARG TZ=Asia/Shanghai

WORKDIR /app

ENV TZ=${TZ} \
    HUB_HOST=:: \
    HUB_PORT=8443 \
    HUB_SERVE_FRONTEND=true \
    DATA_DIR=/data \
    GEOIP_DAT_PATH=/app/geoip.dat

COPY --from=go-builder /etc/localtime /etc/localtime
COPY --from=go-builder /etc/timezone /etc/timezone

RUN apt-get update && apt-get install -y --no-install-recommends \
    dumb-init \
    ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
        /var/cache/apt/* \
        /var/log/apt/* \
        /var/log/dpkg.log \
        /usr/share/doc/* \
        /usr/share/man/* \
        /usr/share/info/* \
        /tmp/* \
    && groupadd -g "${PGID}" hubuser \
    && useradd -m -u "${PUID}" -g "${PGID}" -s /usr/sbin/nologin hubuser \
    && mkdir -p /data/certs /certs /etc/ssl/app /app \
    && chown -R "${PUID}:${PGID}" /data /etc/ssl/app /app

COPY --from=go-builder --chown="${PUID}:${PGID}" /out/chromium-sync-saas /app/chromium-sync-saas
COPY --from=go-builder --chown="${PUID}:${PGID}" /out/geoip.dat /app/geoip.dat

WORKDIR /app

EXPOSE ${HUB_PORT}
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/app/chromium-sync-saas", "--healthcheck"]

# 纯 Go 原生启动（内置权限修正、/certs 扫描与 ECDSA 自签 TLS、root 自动降权及内嵌 Vue 3 SPA）
# 支持直接通过 docker run ... --api-only / --export-frontend /out 等参数控制前后端分离
ENTRYPOINT ["/usr/bin/dumb-init", "--", "/app/chromium-sync-saas"]
CMD []
