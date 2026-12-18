#!/usr/bin/env bash
# 供 CMake target test-sandbox-container 调用（ADR-461，规格第 17 章）：
# 用本地构建的本体镜像、与 deploy/compose/docker-compose.yaml 中 zeokeel 服务完全相同的安全选项启动容器，
# 执行镜像入口同样的 cgroup 委派与 sandbox-mount，再在容器内以真实 sandbox.img 跑 internal/sandbox 全部真实集成用例。
# 安全选项从 compose 文件读取（docker compose config），不手抄；关键用例被跳过即失败。
#
# 环境变量：
#   IMAGE      本体镜像（默认 zeokeel:dev）
#   GO         宿主 Go 工具链（挂进容器构建测试与 helper；默认 go）
#   TEST_RUN   可选，传给 -test.run
set -euo pipefail

repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
image=${IMAGE:-zeokeel:dev}
GO=${GO:-go}
goroot="$("$GO" env GOROOT)"
gomod="$("$GO" env GOMODCACHE)"
compose="$repo/deploy/compose/docker-compose.yaml"
work="$(mktemp -d /var/tmp/zeokeel-sbxc.XXXXXX)"
chmod 0755 "$work"
log="$repo/sandbox-container.log"
trap 'rm -rf "$work"' EXIT

svc="$(docker compose -f "$compose" config --format json | jq -c '.services.zeokeel')"
args=(--rm)
args+=(--user "$(jq -r '.user' <<<"$svc")")
while IFS= read -r c; do args+=(--cap-add "$c"); done < <(jq -r '.cap_add[]' <<<"$svc")
while IFS= read -r o; do args+=(--security-opt "$o"); done < <(jq -r '.security_opt[]' <<<"$svc")
while IFS= read -r r; do args+=(--device-cgroup-rule "$r"); done < <(jq -r '.device_cgroup_rules[]' <<<"$svc")
args+=(--cgroupns "$(jq -r '.cgroup' <<<"$svc")")
[ "$(jq -r '.read_only' <<<"$svc")" = true ] && args+=(--read-only)
[ "$(jq -r '.privileged // false' <<<"$svc")" = true ] && { echo "compose 不得 privileged" >&2; exit 1; }
# compose 的 tmpfs（/tmp、/run）照搬；/tmp 额外允许 exec 以便 go test 运行编译产物。
while IFS= read -r t; do
  if [ "$t" = /tmp ]; then args+=(--tmpfs /tmp:exec); else args+=(--tmpfs "$t"); fi
done < <(jq -r '.tmpfs[]' <<<"$svc")
if jq -e '[.volumes[]? | .target] | any(. == "/sys/fs/cgroup" or startswith("/host-cgroup"))' <<<"$svc" >/dev/null; then
  echo "compose 不得挂载宿主 cgroup（ADR-457）" >&2
  exit 1
fi
# 测试专用卷：源码（只读）、Go 工具链与模块缓存（只读）、可执行的 0755 工作目录（模拟 ./data/users 卷）。
args+=(-v "$repo:/src:ro" -v "$goroot:/usr/local/go:ro" -v "$gomod:/gomod:ro" -v "$work:/var/lib/zeokeel/users")
args+=(-e GOTOOLCHAIN=local -e GOMODCACHE=/gomod -e GOFLAGS=-mod=mod -e GOPROXY=off -e GOCACHE=/var/lib/zeokeel/users/.gocache)
args+=(-e "TEST_RUN=${TEST_RUN:-}")

docker run "${args[@]}" --entrypoint bash "$image" -c '
set -euo pipefail
export PATH=/usr/local/go/bin:$PATH
umask 027   # 与镜像入口一致，验证挂载目录不受 umask 影响（ADR-461）
/app/zeokeel runtime cgroup-setup --target /sys/fs/cgroup
/app/zeokeel runtime sandbox-mount --image /app/sandbox.img --mount-dir /run/zeokeel/sandbox
umask 022
grep -qx "0::/init" /proc/self/cgroup || { echo "容器进程未迁入 /init：$(cat /proc/self/cgroup)"; exit 1; }
t=/var/lib/zeokeel/users/t; install -d -m 0755 "$t"
cd /src/internal/sandbox
go test -c -tags ne -o "$t/sandbox.test" .
run=(); [ -n "$TEST_RUN" ] && run=(-test.run "$TEST_RUN")
TMPDIR=$t GOTMPDIR=$t ZEOKEEL_SANDBOX_TESTDIR=$t ZEOKEEL_TEST_REAL_ROOTFS=/run/zeokeel/sandbox \
  "$t/sandbox.test" -test.count=1 -test.timeout 30m -test.v "${run[@]}"
' 2>&1 | tee "$log"
status=${PIPESTATUS[0]}
if [ "$status" -ne 0 ]; then
  exit "$status"
fi
# 容器里具备全部前置条件，真实用例一律不得跳过。
if [ -z "${TEST_RUN:-}" ] && grep -E -- '^--- SKIP: TestIntegration' "$log"; then
  echo "容器内真实沙箱用例被跳过（见上方 SKIP），视为失败" >&2
  exit 1
fi
