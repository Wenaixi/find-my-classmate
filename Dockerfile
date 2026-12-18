# syntax=docker/dockerfile:1
# 多阶段构建：前端产物嵌入 Go 二进制，单一端口 3078 暴露。
#
# 多架构设计（linux/amd64 + linux/arm64）：构建阶段全部固定在构建机架构
# （$BUILDPLATFORM）上原生运行，Go 侧按 TARGETARCH 交叉编译（CGO 关闭，
# 交叉编译是 Go 的原生能力）；最终阶段只做 COPY、不执行任何 RUN，
# 因此不需要 QEMU 模拟目标架构。

# ---- 阶段 1：构建前端 ----
# Node 26 LTS（与 CI node-version 对齐）。以 26 打头的镜像标签跟随最新 LTS 安全补丁。
FROM --platform=$BUILDPLATFORM node:26-alpine AS frontend
WORKDIR /build
COPY package.json package-lock.json ./
RUN npm ci
COPY . .
RUN npm run build
# 产物位于 /build/dist（vite outDir）

# ---- 阶段 2：构建后端（按目标架构交叉编译）----
# Go 1.27 系列（当前稳定版，含 2026-11 的安全修复）。以 1.27 打头的镜像标签跟随补丁。
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS backend
ARG VERSION=dev
# TARGETARCH 由 buildx 为每个目标平台注入（amd64 / arm64）。
ARG TARGETARCH
WORKDIR /build
COPY server/ ./server/
# 将前端产物拷入 Go 构建上下文（web.go 通过 //go:embed all:web 读取）
COPY --from=frontend /build/dist ./server/web
WORKDIR /build/server
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/findmyclassmate .
# 目录与属主在构建阶段准备好（构建阶段是原生架构，可任意执行命令），
# 最终阶段因此只需 COPY --chown，无需在目标架构下 RUN。
RUN mkdir -p /out/rootfs/app/data && chown -R 10001:10001 /out/rootfs

# ---- 阶段 3：运行 ----
# Alpine 3.24（当前稳定版，2026-11 安全修复）。精确 pin 补丁版本保证可复现构建。
# 本阶段不执行任何 RUN：多架构构建时它是目标架构，无法在无模拟的环境里执行。
FROM alpine:3.24.4
WORKDIR /app
COPY --from=backend /out/findmyclassmate /app/findmyclassmate
COPY --from=backend --chown=10001:10001 /out/rootfs/app/data /app/data
# 数值用户：无需 /etc/passwd 条目，也避免了在目标架构下 adduser。
USER 10001:10001
ENV PORT=3078
ENV FMC_DATA_DIR=/app/data
ENV FMC_LOG_DIR=/tmp/fmc
EXPOSE 3078
VOLUME ["/app/data"]
ENTRYPOINT ["/app/findmyclassmate"]
