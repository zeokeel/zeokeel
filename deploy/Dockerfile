# syntax=docker/dockerfile:1
# ZeoKeel 容器镜像（规格第 2.1 节、第 15.3 节、第 17.5 节）。在仓库根目录构建：
#
#   docker buildx build -f deploy/Dockerfile \
#     --platform linux/amd64,linux/arm64 \
#     --build-arg VERSION=v1.2.3 --build-arg COMMIT=$(git rev-parse --short HEAD) \
#     --build-arg SOURCE_DATE_EPOCH=$(git log -1 --format=%ct) -t zeokeel:v1.2.3 .
#
# 可复现：-trimpath、-buildvcs=false（构建上下文不含 .git，版本信息由 ldflags 注入）、
# 构建时间取自 SOURCE_DATE_EPOCH；BuildKit 以 SOURCE_DATE_EPOCH 设置镜像层时间戳。
# 前端与 Go 编译都在构建机架构上执行（--platform=$BUILDPLATFORM），Go 交叉编译到目标架构。

ARG SOURCE_DATE_EPOCH=0

# ---- 品牌生成：Go 工具从 brands/<brand>/ 生成 Go/前端品牌数据与派生图形 ----
FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie AS brand
ENV GOFLAGS=-mod=readonly GOTOOLCHAIN=local
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY tools/ ./tools/
COPY brands/ ./brands/
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go run ./tools/brandgen -brands-dir brands -brand official \
      -go-out /out/internal/brand/branddata.gen.go \
      -web-out /out/web/packages/brand/src/brand.gen.json && \
    go run ./tools/brandassets -brand-dir brands/official -out-dir /out/build/brand/official && \
    mkdir -p /out/browser-extension && \
    cp -r /out/build/brand/official/extension-icons /out/browser-extension/icons

# ---- 前端：Node 26.15.0 + pnpm 12.28.0 ----
FROM --platform=$BUILDPLATFORM node:26.15.0-trixie-slim AS web
ARG SOURCE_DATE_EPOCH
ENV CI=true PNPM_HOME=/pnpm PATH=/pnpm:$PATH
# Node 25 起不再附带 corepack，直接安装第 2 章固定的 pnpm 版本
RUN npm install -g pnpm@12.28.0
WORKDIR /src/web
# 先只复制清单与锁文件，依赖层可缓存
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
COPY web/apps/console/package.json apps/console/
COPY web/apps/mobile/package.json apps/mobile/
COPY web/packages/api-client/package.json packages/api-client/
COPY web/packages/assistant/package.json packages/assistant/
COPY web/packages/brand/package.json packages/brand/
COPY web/packages/cel/package.json packages/cel/
COPY web/packages/charts/package.json packages/charts/
COPY web/packages/designer/package.json packages/designer/
COPY web/packages/dsl-editor/package.json packages/dsl-editor/
COPY web/packages/i18n/package.json packages/i18n/
COPY web/packages/jsonforms-antd/package.json packages/jsonforms-antd/
COPY web/packages/renderer/package.json packages/renderer/
COPY web/packages/schema-types/package.json packages/schema-types/
COPY web/packages/ui/package.json packages/ui/
COPY web/scripts/license-check/package.json scripts/license-check/
COPY web/scripts/build/package.json scripts/build/
RUN --mount=type=cache,id=pnpm-store,target=/pnpm/store \
    pnpm config set store-dir /pnpm/store && pnpm install --frozen-lockfile
COPY web/ ./
# 少数 web 测试在 tsc 构建时会读取仓库根 test/fixtures（api-client 的通知链接契约），
# 构建上下文里有，但 web stage 只复制了 web/，不复制会让镜像内的前端构建缺文件。
COPY test/fixtures/ /src/test/fixtures/
# 品牌源与 CMake/品牌生成器生成的品牌数据（Vite 品牌插件与 @zeokeel/brand 构建时读取）
COPY brands/ /src/brands/
COPY --from=brand /out/web/packages/brand/src/brand.gen.json /src/web/packages/brand/src/brand.gen.json
COPY --from=brand /out/build/brand/official/ /src/build/brand/official/
# vite 输出到 ../internal/web/dist（Go embed 目录）：桌面端与移动端（dist/m，turbo 保证在桌面端之后构建），
# 以及 MCP Apps 独立页面 ../internal/web/mcpapp（mcpapp.js）；与 web-build 相同，缺少任一产物时构建失败
# （否则镜像中 /m 路由一律 503、MCP Apps 静默不可用）。
RUN mkdir -p /src/internal/web/dist && \
    pnpm exec turbo run build --filter='@zeokeel/console...' --filter='@zeokeel/mobile...' && \
    test -s /src/internal/web/dist/index.html && test -s /src/internal/web/dist/m/index.html && \
    test -s /src/internal/web/mcpapp/mcpapp.js

# ---- 后端：Go 1.27.5，CGO_ENABLED=0 -tags ne -trimpath ----
FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie AS go
ARG TARGETOS TARGETARCH
ARG VERSION=dev COMMIT=unknown SOURCE_DATE_EPOCH
ENV CGO_ENABLED=0 GOFLAGS=-mod=readonly GOTOOLCHAIN=local
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
COPY --from=brand /out/internal/brand/branddata.gen.go internal/brand/branddata.gen.go
COPY --from=brand /out/browser-extension/icons/ browser-extension/icons/
COPY --from=web /src/internal/web/dist/ internal/web/dist/
# MCP Apps 页面（mcpapp.js/css）也是 web-build 生成物且不入库，必须从 web 阶段复制进 Go embed 目录
COPY --from=web /src/internal/web/mcpapp/ internal/web/mcpapp/
# THIRD_PARTY_NOTICES 需要前端依赖的许可证文件
COPY --from=web /src/web/node_modules/.pnpm/ web/node_modules/.pnpm/
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    BUILD_TIME=$(date -u -d "@${SOURCE_DATE_EPOCH}" +%Y-%m-%dT%H:%M:%SZ) && \
    GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -tags ne -buildvcs=false \
      -ldflags "-s -w -buildid= -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.buildTime=${BUILD_TIME}" \
      -o /out/app/zeokeel ./cmd/zeokeel && \
    go run ./tools/notices -o /out/app/THIRD_PARTY_NOTICES && \
    mkdir -p /out/app/dict /out/var/lib/zeokeel/files /out/var/lib/zeokeel/secrets && \
    cp dict/dict.txt dict/LICENSE /out/app/dict/ && cp LICENSE /out/app/LICENSE

# ---- 可选：sandbox 变体（助理运行环境，ADR-189；规格 15.3.3）----
# 默认构建目标仍是文件末尾的 distroless nonroot 镜像（沙箱不可用）。需要助理在隔离环境执行命令时显式构建本阶段：
#
#   deploy/rootfs/build-rootfs.sh --out deploy/rootfs/rootfs.tar      # 先产出 rootfs 发布物（无 docker，ADR-225）
#   docker buildx build -f deploy/Dockerfile --target sandbox \
#     --build-arg ROOTFS_TAR=deploy/rootfs/rootfs.tar -t zeokeel:v1.2.3-sandbox .
#
# 说明（ADR-225）：运行时自研、不依赖 docker；rootfs 是平台发布物，推荐不打进镜像，而是挂持久卷后由管理员
# `zeokeel runtime rootfs import zeokeel-rootfs-<日期>.tar` 导入（升级 rootfs 不必重建镜像）。下面的构建期解压只是便利选项。
#
# 以 root 启动（创建 user namespace、挂 overlay、配置 veth/nft 需要），能力由编排授予而非 --privileged：
# compose 叠加 deploy/compose/docker-compose.sandbox.yaml，Helm 设置 runtime.sandbox.enabled=true。
# rootfs 在构建期解压到 /var/lib/zeokeel/rootfs/<sha256>/（runtime.base_image 留空时自动识别唯一目录），/app/rootfs.tar 不保留。
FROM debian:trixie-slim AS sandbox
ARG VERSION=dev COMMIT=unknown
ARG ROOTFS_TAR=deploy/rootfs/rootfs.tar
LABEL org.opencontainers.image.title="zeokeel-sandbox" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}"
# ip 与 nft 用于每会话 veth + 透明出网重定向（缺失时运行期回退环回代理模式并告警）；
# e2fsprogs（mkfs.ext4/resize2fs/e2fsck）用于每用户磁盘镜像硬限制（ADR-269/298），另需编排放行 loop 设备
# （compose 叠加的 device_cgroup_rules/devices；缺任一项时 runtime.disk.mode=auto 退回软限制，doctor 的 disk 项报告原因）
RUN apt-get update && apt-get install -y --no-install-recommends iproute2 nftables e2fsprogs ca-certificates tzdata && \
    rm -rf /var/lib/apt/lists/* && \
    printf 'root:100000:65536\n' > /etc/subuid && printf 'root:100000:65536\n' > /etc/subgid
COPY --from=go /out/app/ /app/
COPY --from=go /out/var/lib/zeokeel/ /var/lib/zeokeel/
COPY ${ROOTFS_TAR} /app/rootfs.tar
RUN sha=$(sha256sum /app/rootfs.tar | cut -c1-64) && \
    mkdir -p /var/lib/zeokeel/rootfs/$sha /var/lib/zeokeel/users && \
    tar -xf /app/rootfs.tar -C /var/lib/zeokeel/rootfs/$sha && rm /app/rootfs.tar && \
    chmod 0755 /var/lib/zeokeel /var/lib/zeokeel/rootfs /var/lib/zeokeel/rootfs/$sha /var/lib/zeokeel/users
WORKDIR /app
USER 0
EXPOSE 8080
ENTRYPOINT ["/app/zeokeel"]
CMD ["serve", "--config", "/etc/zeokeel/zeokeel.yaml"]

# ---- 运行时：distroless static（只含 CA 证书与时区数据），uid 65532 ----
FROM gcr.io/distroless/static-debian13:nonroot
ARG VERSION=dev COMMIT=unknown
LABEL org.opencontainers.image.title="zeokeel" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}"
COPY --from=go /out/app/ /app/
# 卷挂载点预先归属 nonroot：Docker 命名卷首次挂载时继承属主
COPY --from=go --chown=65532:65532 /out/var/lib/zeokeel/ /var/lib/zeokeel/
# 词典按工作目录下 dict/dict.txt 查找（/app/dict/）
WORKDIR /app
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/app/zeokeel"]
CMD ["serve", "--config", "/etc/zeokeel/zeokeel.yaml"]
