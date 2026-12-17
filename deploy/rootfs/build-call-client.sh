#!/usr/bin/env bash
# 构建 zeokeel-call 静态客户端（20.3.11）并放入沙箱 rootfs staging 目录的 /usr/local/bin/zeokeel-call。
#
# 用法：deploy/rootfs/build-call-client.sh <rootfs-staging-dir> [GOOS] [GOARCH]
# 例：  deploy/rootfs/build-call-client.sh /tmp/rootfs-staging linux amd64
#
# 说明：build-rootfs.sh 在打包 rootfs 发布物时调用本脚本（ADR-225）；也可单独使用。
# 文件权限 0755，属主 root:root（沙箱内以 uid 0 执行，lower 只读可执行）。
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
out="${1:?用法: build-call-client.sh <rootfs-staging-dir> [GOOS] [GOARCH]}"
goos="${2:-linux}"
goarch="${3:-amd64}"

mkdir -p "$out/usr/local/bin"
CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
  go build -trimpath -buildvcs=false -ldflags "-s -w" \
    -o "$out/usr/local/bin/zeokeel-call" "$root/internal/sandbox/zeokeel-call"
chmod 0755 "$out/usr/local/bin/zeokeel-call"
echo "已生成 $out/usr/local/bin/zeokeel-call（$goos/$goarch，静态；无第三方依赖）"
