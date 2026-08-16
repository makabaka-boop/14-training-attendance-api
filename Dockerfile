# syntax=docker/dockerfile:1.6
# 生产用多阶段 Dockerfile —— 支持多架构（linux/amd64, linux/arm64），无 CGO。
# 使用现代 buildkit 的 --platform 与 TARGETARCH 自动选择目标平台。

# ===== Stage 1: build (golang 官方多架构镜像，保留编译能力) =====
FROM --platform=$BUILDPLATFORM golang:1.22 AS builder
WORKDIR /src

# 预下载依赖（利用缓存，离线可编译）
COPY go.mod go.sum ./
RUN go mod download

# 复制源码
COPY . .

# 设置目标平台与无 CGO 编译，输出静态二进制 app
ARG TARGETOS TARGETARCH
ENV CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH
RUN go build -trimpath -ldflags="-s -w" -o /out/app ./cmd/app

# ===== Stage 2: runtime (distroless / alpine 精简运行镜像) =====
FROM --platform=$TARGETPLATFORM alpine:3.20
# ca-certificates 用于 HTTPS；tzdata 用于时区；mkdir 数据目录
RUN apk add --no-cache ca-certificates tzdata && mkdir -p /data
ENV TZ=Asia/Shanghai

COPY --from=builder /out/app /app/app

# 暴露服务端口；数据库文件存放在可挂载的 /data 目录
EXPOSE 8119
VOLUME ["/data"]

ENTRYPOINT ["/app/app"]
