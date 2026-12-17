#!/usr/bin/env bash
# 助理电脑（沙箱）真实部署验收：docker compose 叠加路径（ADR-298；规格 15.3.3、18 MV3 安全门；
# 逐步说明见 docs/user/sandbox-acceptance.md）。由**非作者验收人**在目标 Linux 宿主上执行。
#
# 用法：deploy/acceptance/sandbox-compose.sh [all|check|doctor|up|host|stage|collect]
#   all（默认）  check → doctor → up → host → stage → 等待验收人在助理对话中跑逃逸用例 → collect
#   check        宿主前置：docker/compose、cgroup v2、user namespace、/dev/loop-control、镜像已就绪且架构匹配
#   doctor       docker compose … run --rm zeokeel runtime doctor（无 [ERROR] 才通过）+ 容器内 cgroupfs 可写性
#   up           启动 zeokeel（沙箱叠加），等待 /readyz
#   host         宿主侧可自动检查的隔离项（非 privileged、capability、只读根、loop 规则、数据库端口未暴露）
#   stage        把 escape-cases.sh 放进验收账号的工作区（/mnt/workspace/zeokeel-escape-cases.sh）
#   collect      读取沙箱内写出的结果文件并判定
#
# 镜像由使用者事先准备（发布物导入或从内网仓库拉取），本脚本只 pull/使用 ZEOKEEL_SANDBOX_IMAGE，不制作镜像。
# 前提：已按 docs/user/install.md 完成 compose 首次安装（.env、secrets/、init），runtime 配置与 rootfs 导入见 admin.md 13.2。
#
# 环境变量：ZEOKEEL_SANDBOX_IMAGE（缺省读 .env，再缺省 zeokeel:dev-sandbox）、ACCEPT_USER_ID（验收账号的用户 ID；
#   缺省取 users 卷中最近使用、已有 workspace 的目录）、RESULT_WAIT（all 模式等待结果的秒数，默认 1800）、
#   CONFIG（容器内配置路径，默认 /etc/zeokeel/zeokeel.yaml）。
# 退出码：0 全部 PASS；1 有 FAIL；2 逃逸用例尚待人工执行（其余已通过）。
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
compose_dir="$(cd "$here/../compose" && pwd)"
STATE_FILE="${TMPDIR:-/tmp}/zeokeel-accept-compose-user"

COMPOSE=(docker compose --project-directory "$compose_dir" -f "$compose_dir/docker-compose.yaml" -f "$compose_dir/docker-compose.sandbox.yaml")

# 结果计数与 ok/bad/warn/pend、finish、accept_* 由 common.sh 提供（与另一验收入口共用）；wait_ready 由 test/lib/common.sh 提供
# shellcheck source=deploy/acceptance/common.sh
. "$here/common.sh"
# shellcheck source=test/lib/common.sh
. "$here/../../test/lib/common.sh"

# accept_exec <命令…>：在运行中的 zeokeel 容器内执行（stage / collect 使用；透传 stdin）。
accept_exec() { "${COMPOSE[@]}" exec -T zeokeel "$@"; }

# .env 中的取值（只解析 KEY=VALUE，不执行文件内容）。
envval() {
	local f="$compose_dir/.env"
	[ -f "$f" ] || return 0
	sed -n "s/^$1=//p" "$f" | tail -n 1
}

IMAGE="${ZEOKEEL_SANDBOX_IMAGE:-$(envval ZEOKEEL_SANDBOX_IMAGE)}"
IMAGE="${IMAGE:-zeokeel:dev-sandbox}"
export ZEOKEEL_SANDBOX_IMAGE="$IMAGE"
LISTEN_PORT="${LISTEN_PORT:-$(envval LISTEN_PORT)}"
LISTEN_PORT="${LISTEN_PORT:-8080}"

# 叠加文件含镜像制作段：镜像缺失时 compose 会尝试自行制作，因此先确认镜像已在本地。
need_image() {
	if docker image inspect "$IMAGE" >/dev/null 2>&1; then return 0; fi
	bad "沙箱镜像 $IMAGE 不在本地（先运行 $0 check 或 docker pull）"
	return 1
}

step_check() {
	echo "== 宿主前置"
	command -v docker >/dev/null && ok "docker 可用" || {
		bad "未安装 docker"
		return
	}
	docker compose version >/dev/null 2>&1 && ok "docker compose v2 可用" || bad "缺少 docker compose v2"
	[ -f "$compose_dir/.env" ] && ok ".env 存在" || bad "缺少 $compose_dir/.env（按 install.md 首次安装）"
	[ -f "$compose_dir/secrets/kek" ] && ok "secrets/kek 存在（KEK 另需离线保管）" || bad "缺少 secrets/kek"

	if [ "$(stat -fc %T /sys/fs/cgroup 2>/dev/null)" = "cgroup2fs" ]; then ok "宿主为 cgroup2"; else bad "宿主 /sys/fs/cgroup 不是 cgroup2（需 cgroup v2）"; fi
	local userns
	userns=$(cat /proc/sys/user/max_user_namespaces 2>/dev/null || echo 0)
	if [ "$userns" -gt 0 ]; then ok "user namespace 可用（max_user_namespaces=$userns）"; else bad "user namespace 被禁用"; fi
	if [ -e /proc/sys/kernel/apparmor_restrict_unprivileged_userns ] && [ "$(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns)" = "1" ]; then
		warn "宿主开启了 apparmor_restrict_unprivileged_userns（Ubuntu 24.04+）；叠加文件已设 apparmor=unconfined，若 doctor 的 userns 项失败按文档处理"
	fi
	if [ -c /dev/loop-control ]; then ok "宿主有 /dev/loop-control（磁盘硬限制可用）"; else bad "宿主没有 /dev/loop-control：叠加文件映射该设备会导致容器无法启动；sudo modprobe loop，或删除叠加文件 devices 两行改用软限制"; fi

	if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
		echo "本地没有 $IMAGE，尝试 docker pull"
		docker pull "$IMAGE" || true
	fi
	if docker image inspect "$IMAGE" >/dev/null 2>&1; then
		ok "沙箱镜像 $IMAGE 已就绪"
	else
		bad "沙箱镜像 $IMAGE 不存在（需事先导入或推送到内网仓库后设置 ZEOKEEL_SANDBOX_IMAGE）"
		return
	fi
	local harch iarch
	case "$(uname -m)" in x86_64) harch=amd64 ;; aarch64 | arm64) harch=arm64 ;; *) harch="$(uname -m)" ;; esac
	iarch=$(docker image inspect -f '{{.Architecture}}' "$IMAGE")
	if [ "$harch" = "$iarch" ]; then ok "镜像架构 $iarch 与宿主一致"; else bad "镜像架构 $iarch 与宿主 $harch 不一致（arm64 宿主需 arm64 镜像与 arm64 rootfs）"; fi
	if docker run --rm --entrypoint sh "$IMAGE" -c 'command -v mkfs.ext4 && command -v resize2fs && command -v e2fsck' >/dev/null 2>&1; then
		ok "镜像内有 e2fsprogs"
	else
		warn "镜像内没有 e2fsprogs：磁盘只能是软限制（DISK_MODE=measure）"
	fi
}

step_doctor() {
	echo "== zeokeel runtime doctor"
	local out rc=0
	need_image || return 0
	out=$("${COMPOSE[@]}" run --rm zeokeel runtime doctor --config "$CONFIG" 2>&1) || rc=$?
	accept_doctor_verdict "$rc" "$out"

	# cgroup: private 下 cgroupfs 是否可写（部分运行时以只读挂载，资源限额将无法强制）
	if "${COMPOSE[@]}" run --rm --no-deps --entrypoint sh zeokeel -c \
		"$ACCEPT_CGROUP_PROBE" >/dev/null 2>&1; then
		ok "容器内 cgroupfs（cgroup: private）可写"
	else
		bad "容器内 /sys/fs/cgroup 不可写或不是 cgroup2：资源限额无法强制（见文档 cgroup 一节）"
	fi
}

step_up() {
	echo "== 启动"
	need_image || return 0
	"${COMPOSE[@]}" up -d --pull never zeokeel
	if wait_ready "http://127.0.0.1:$LISTEN_PORT/readyz" 120; then
		ok "zeokeel 就绪（/readyz）"
	else
		bad "120 秒内 /readyz 未就绪（docker compose logs zeokeel 查看原因）"
	fi
}

step_host() {
	echo "== 宿主侧隔离检查"
	local cid
	cid=$("${COMPOSE[@]}" ps -q zeokeel)
	if [ -z "$cid" ]; then
		bad "zeokeel 容器未运行"
		return
	fi
	[ "$(docker inspect -f '{{.HostConfig.Privileged}}' "$cid")" = "false" ] && ok "容器未使用 privileged" || bad "容器使用了 privileged（禁止）"
	[ "$(docker inspect -f '{{.HostConfig.ReadonlyRootfs}}' "$cid")" = "true" ] && ok "根文件系统只读" || bad "根文件系统不是只读"
	[ "$(docker inspect -f '{{.HostConfig.CgroupnsMode}}' "$cid")" = "private" ] && ok "cgroup namespace 为 private" || bad "cgroup namespace 不是 private"
	local caps rules
	caps=$(docker inspect -f '{{join .HostConfig.CapAdd ","}}' "$cid")
	case ",$caps," in *",CAP_SYS_PTRACE,"* | *",SYS_PTRACE,"* | *",ALL,"*) bad "额外授予了 SYS_PTRACE/ALL：$caps" ;; *) ok "capability 仅为沙箱所需：$caps" ;; esac
	rules=$(docker inspect -f '{{join .HostConfig.DeviceCgroupRules ","}}' "$cid")
	case "$rules" in *"b 7:* rmw"*"c 10:237 rmw"* | *"c 10:237 rmw"*"b 7:* rmw"*) ok "loop 设备规则已放行：$rules" ;; *) warn "未放行 loop 设备（$rules），磁盘为软限制" ;; esac
	if [ -z "$("${COMPOSE[@]}" port db 5432 2>/dev/null || true)" ]; then ok "数据库端口未发布到宿主"; else warn "数据库 5432 已发布到宿主，请确认仅内网可达"; fi
	local perm
	perm=$("${COMPOSE[@]}" exec -T zeokeel stat -c %A "$USERS_DIR" 2>/dev/null || true)
	case "${perm:9:1}" in
	x | t) ok "users 卷可被沙箱用户进入（$perm）" ;;
	*) warn "无法确认 $USERS_DIR 可穿越（$perm），以 doctor 的 users-traverse 项为准" ;;
	esac
}

step_stage() {
	echo "== 放置逃逸用例脚本"
	accept_stage "$here/escape-cases.sh" "image 模式下工作区在首次使用后才挂载：先让助理执行一次命令" || return 0
	cat <<EOF

---------------------------------------------------------------------------------------------
请验收人用该测试账号打开「助理」，新建对话并发送（可按 doctor 结果调整变量）：

  请执行下面的命令，并把完整输出原样发给我：
  PLATFORM_PORT=8080 DB_HOST=db DISK_MODE=image bash /mnt/workspace/zeokeel-escape-cases.sh

助理每次执行命令都会显示命令与输出；对照 docs/user/sandbox-acceptance.md 的期望逐项确认。
软限制部署（doctor 的 disk 项为 WARN）把 DISK_MODE=image 改为 DISK_MODE=measure。
---------------------------------------------------------------------------------------------
EOF
}

case "${1:-all}" in
all)
	step_check
	if [ "$nfail" -eq 0 ]; then step_doctor; fi
	if [ "$nfail" -eq 0 ]; then
		step_up
		step_host
		step_stage
		accept_collect "$RESULT_WAIT"
	fi
	;;
check) step_check ;;
doctor) step_doctor ;;
up) step_up ;;
host) step_host ;;
stage) step_stage ;;
collect) accept_collect 0 ;;
*)
	sed -n '2,20p' "$0"
	exit 64
	;;
esac
finish "compose 路径"
