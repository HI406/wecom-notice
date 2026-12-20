# 多阶段构建：golang 编译 → alpine 运行（目标平台 Debian 宿主机上的 Docker）
ARG BASE_REGISTRY=docker.io/library

FROM ${BASE_REGISTRY}/golang:1.22-alpine AS builder

# 国内服务器可切换为 https://goproxy.cn,direct
ARG GOPROXY=https://goproxy.cn,direct
ENV GOPROXY=${GOPROXY} CGO_ENABLED=0 GOOS=linux GOFLAGS=-mod=mod

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -trimpath -ldflags="-s -w" -o /out/wecom-notice .

FROM ${BASE_REGISTRY}/alpine:3.20

# 安装证书与时区，并以非 root 用户运行
RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S app \
    && adduser -S -G app app

ENV TZ=Asia/Shanghai \
    DATA_DIR=/app/data \
    LISTEN_ADDR=0.0.0.0:8080

WORKDIR /app
# 复制时直接设置属主；避免 COPY 后再 chown -R 生成重复二进制层。
# 数据目录独立创建，仅修改目录归属和权限。
COPY --from=builder --chown=app:app /out/wecom-notice /app/wecom-notice
RUN install -d -o app -g app -m 0750 /app/data

USER app
EXPOSE 8080
VOLUME ["/app/data"]

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD wget -q -O - http://127.0.0.1:8080/healthz >/dev/null 2>&1 || exit 1

ENTRYPOINT ["/app/wecom-notice"]
