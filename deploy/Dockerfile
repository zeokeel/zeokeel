# syntax=docker/dockerfile:1
# ZeoKeel 容器镜像（规格第 2.1 节、第 15.3 节、第 17.5 节）。在仓库根目录构建：
#
#   sudo cmake --build build --target sandbox-image   # 生成 sandbox-img/sandbox.img（SquashFS + zstd 单层只读镜像）
#   deploy/connectors/build-connectors.sh --arch amd64 --out connectors/connectors.tar
#   docker buildx build -f deploy/Dockerfile \
#     --platform linux/amd64 \
#     --build-context sandbox-img=sandbox-img \
#     --build-context connectors=connectors \
#     --build-arg VERSION=v1.0.0 --build-arg COMMIT=$(git rev-parse --short HEAD) \
#     --build-arg SOURCE_DATE_EPOCH=$(git log -1 --format=%ct) -t zeokeel:v1.0.1 .
#
# 可复现：-trimpath、-buildvcs=false（构建上下文不含 .git，版本信息由 ldflags 注入）、
# 构建时间取自 SOURCE_DATE_EPOCH；BuildKit 以 SOURCE_DATE_EPOCH 设置镜像层时间戳。
# 前端与 Go 编译都在构建机架构上执行（--platform=$BUILDPLATFORM），Go 交叉编译到目标架构。

ARG SOURCE_DATE_EPOCH=0
ARG GOPROXY=https://proxy.golang.org,direct

# ---- 品牌生成：Go 工具从 brands/<brand>/ 生成 Go/前端品牌数据与派生图形 ----
FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie AS brand
ARG GOPROXY
ENV GOFLAGS=-mod=readonly GOTOOLCHAIN=local GOPROXY=${GOPROXY}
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
ARG GOPROXY
ENV CGO_ENABLED=0 GOFLAGS=-mod=readonly GOTOOLCHAIN=local GOPROXY=${GOPROXY}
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

# ---- 唯一运行时镜像：Debian + 本体二进制 + 启动代码 + sandbox.img（沙箱全功能）----
# 构建前先产出 sandbox.img（SquashFS + zstd 单层只读镜像）与连接器包：
#   sudo cmake --build build --target sandbox-image
#   deploy/connectors/build-connectors.sh --arch amd64 --out connectors/connectors.tar
#   docker buildx build --build-context sandbox-img=sandbox-img --build-context connectors=connectors -f deploy/Dockerfile -t zeokeel:v1.2.3 .
# sandbox.img 通过 named build context 注入，不进入主构建上下文（避免 COPY . . 重复拷贝与缓存失效）。
# rootfs 不在构建期解压，也不落宿主机；启动代码只读 loop 挂载 /app/sandbox.img 到 /run/zeokeel/sandbox/<sha>。
# 沙箱需要 root + 最小 capability（compose 授予），镜像默认 root；禁止 privileged；根文件系统由 compose 置 read_only。
FROM debian:trixie-slim AS runtime
ARG VERSION=dev COMMIT=unknown
LABEL org.opencontainers.image.title="zeokeel" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}"
# ip/nft 用于每会话 veth + 透明出网；e2fsprogs 用于每用户磁盘镜像；curl 用于健康检查；openssl 用于生成 KEK/初始密码。
RUN apt-get update && apt-get install -y --no-install-recommends \
      iproute2 nftables e2fsprogs ca-certificates tzdata curl openssl bash tar coreutils procps && \
    rm -rf /var/lib/apt/lists/* && \
    printf 'root:100000:2147383648\n' > /etc/subuid && printf 'root:100000:2147383648\n' > /etc/subgid
COPY --from=go /out/app/ /app/
COPY --from=go /out/var/lib/zeokeel/ /var/lib/zeokeel/
COPY --from=sandbox-img sandbox.img /app/sandbox.img
# 内置连接器包（飞书、钉钉、企业微信，ADR-492）：serve 启动时导入 /var/lib/zeokeel/connectors；不进 sandbox.img，
# 连接器程序只在 connector_run 与平台内授权时只读挂载进沙箱（ADR-403）。
COPY --from=connectors connectors.tar /app/connectors.tar
COPY deploy/entrypoint.sh /app/zeokeel-entrypoint
RUN chmod 0755 /app/zeokeel-entrypoint && \
    mkdir -p /var/lib/zeokeel/files /var/lib/zeokeel/users /var/lib/zeokeel/connectors /var/lib/zeokeel/secrets && \
    mkdir -p /etc/zeokeel && ln -s /run/zeokeel/zeokeel.yaml /etc/zeokeel/zeokeel.yaml && \
    ln -s /app/zeokeel /usr/local/bin/zeokeel && \
    chmod 0755 /var/lib/zeokeel /var/lib/zeokeel/files /var/lib/zeokeel/users /var/lib/zeokeel/connectors
WORKDIR /app
USER 0
EXPOSE 8080
ENTRYPOINT ["/app/zeokeel-entrypoint"]
CMD ["serve"]
