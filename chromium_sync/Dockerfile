# ================= 阶段 1：编译 Vue 3 前端 =================
# 构建上下文为 chromium/ (docker-compose.yml: context: .., dockerfile: chromium_sync/Dockerfile)
FROM --platform=$BUILDPLATFORM node:20-slim AS frontend-builder
WORKDIR /build

COPY chromium_sync/web/package*.json ./
RUN npm install --registry=https://registry.npmmirror.com

COPY chromium_sync/web/ ./
RUN npm run build

# ================= 阶段 2：前后端合一纯 Go 静态编译 (//go:embed all:dist + CGO_ENABLED=0) =================
FROM --platform=$BUILDPLATFORM golang:1.23-bookworm AS go-builder

ARG TZ=Asia/Shanghai
ARG TARGETOS=linux
ARG TARGETARCH=amd64

ENV DEBIAN_FRONTEND=noninteractive \
    CGO_ENABLED=0 \
    GOPROXY=https://proxy.golang.org,direct

RUN apt-get update && apt-get install -y --no-install-recommends tzdata ca-certificates \
    && cp "/usr/share/zoneinfo/${TZ}" /etc/localtime \
    && echo "${TZ}" > /etc/timezone \
    && rm -rf /var/lib/apt/lists/* /var/cache/apt/*

# 保持目录层级与 go.mod 中 `replace github.com/wimotek/hubcore => ../common/hubcore` 一致
WORKDIR /src
COPY common/hubcore/ /src/common/hubcore/
COPY chromium_sync/go.mod chromium_sync/go.sum* /src/chromium_sync/
COPY chromium_sync/cmd/ /src/chromium_sync/cmd/
COPY chromium_sync/internal/ /src/chromium_sync/internal/
COPY chromium_sync/web/embed.go /src/chromium_sync/web/embed.go
# 将阶段 1 构建出的 Vue 3 静态产物注入 web/dist/，直接内嵌进单一 Go 二进制包
COPY --from=frontend-builder /build/dist /src/chromium_sync/web/dist

# 先对共享 Go Module (github.com/wimotek/hubcore) 执行单元测试，再静态交叉编译单文件 All-in-One Hub
RUN cd /src/common/hubcore && go mod tidy && go test ./... -v \
    && cd /src/chromium_sync && go mod tidy \
    && GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
        -trimpath \
        -ldflags="-s -w" \
        -o /out/chromium-sync \
        ./cmd/chromium-sync \
    && chmod 755 /out/chromium-sync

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
    DATA_DIR=/data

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
    && mkdir -p /data/keys /data/certs /certs /etc/ssl/app /app \
    && chown -R "${PUID}:${PGID}" /data /etc/ssl/app /app

COPY --from=go-builder --chown="${PUID}:${PGID}" /out/chromium-sync /app/chromium-sync

WORKDIR /app

EXPOSE ${HUB_PORT}
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/app/chromium-sync", "--healthcheck"]

# 纯 Go 原生启动（内置权限修正、/certs 扫描与 ECDSA 自签 TLS、root 自动降权及内嵌 Vue 3 SPA）
# 支持直接通过 docker run ... --api-only / --export-frontend /out 等参数控制前后端分离
ENTRYPOINT ["/usr/bin/dumb-init", "--", "/app/chromium-sync"]
CMD []