#!/usr/bin/env bash
# 助理电脑（沙箱）真实部署验收：Kubernetes 路径（kind 或 k3s；ADR-298；规格 15.3.3、18 MV3 安全门；
# 逐步说明见 docs/user/sandbox-acceptance.md）。由**非作者验收人**执行。
#
# 用法：deploy/acceptance/sandbox-kind.sh [all|check|install|doctor|pod|stage|collect]
#   all（默认）  check → install → doctor → pod → stage → 等待验收人在助理对话中跑逃逸用例 → collect
#   check        kubectl/helm 可用、集群可达、Kubernetes ≥ 1.30（appArmorProfile 字段）、节点架构与 cgroup v2
#   install      helm upgrade --install … --set runtime.sandbox.enabled=true（VALUES 为按 helm README 准备好的 values 文件）
#   doctor       kubectl exec … zeokeel runtime doctor（无 [ERROR] 才通过）+ Pod 内 cgroupfs 可写性
#   pod          Pod 安全上下文检查（非 privileged、root、Unconfined、capability）与 e2fsprogs/loop 设备
#   stage        把 escape-cases.sh 放进验收账号的工作区
#   collect      读取沙箱内写出的结果文件并判定
#
# 集群由验收人事先准备：
#   kind：kind create cluster --name zeokeel-accept（节点镜像 ≥ v1.30）；镜像用 kind load docker-image 导入（不在此制作）。
#         kind 节点本身是容器，嵌套 user namespace/overlay/cgroup 可能受限——这本身就是要记录的验收结论。
#   k3s：在一台 Linux 虚机上安装 k3s（≥ v1.30），镜像用 k3s ctr images import 导入或从内网仓库拉取。
# 数据库、Secret（kek、runtime_pw、migrator_pw…）按 deploy/helm/zeokeel/README.md 准备，写进 VALUES 文件。
#
# 环境变量：VALUES（必填，values 文件）、RELEASE（默认 zeokeel）、NS（默认 zeokeel）、CHART（默认仓库内 chart）、
#   IMAGE_REPOSITORY / IMAGE_TAG（可选，覆盖 image.repository / image.tag；沙箱镜像为 <tag>-sandbox）、
#   ACCEPT_USER_ID、RESULT_WAIT（默认 1800）、CONFIG（默认 /etc/zeokeel/zeokeel.yaml）。
# 退出码：0 全部 PASS；1 有 FAIL；2 逃逸用例尚待人工执行（其余已通过）。
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
CHART="${CHART:-$here/../helm/zeokeel}"
RELEASE="${RELEASE:-zeokeel}"
NS="${NS:-zeokeel}"
VALUES="${VALUES:-}"
STATE_FILE="${TMPDIR:-/tmp}/zeokeel-accept-kind-user"

# 结果计数与 ok/bad/warn/pend、finish、accept_* 由 common.sh 提供（与另一验收入口共用）
# shellcheck source=deploy/acceptance/common.sh
. "$here/common.sh"
# shellcheck source=test/lib/common.sh
. "$here/../../test/lib/common.sh"

kc() { kubectl -n "$NS" "$@"; }

pod_name() {
	kc get pod -l "app.kubernetes.io/instance=$RELEASE" --field-selector=status.phase=Running -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true
}

kexec() { # kexec <命令…>：在 zeokeel 容器内执行
	local p
	p=$(pod_name)
	[ -n "$p" ] || return 1
	kc exec -i "$p" -c zeokeel -- "$@"
}

# accept_exec <命令…>：在 zeokeel 容器内执行（stage / collect 使用；透传 stdin）。
accept_exec() { kexec "$@"; }

step_check() {
	echo "== 集群前置"
	command -v kubectl >/dev/null && ok "kubectl 可用" || {
		bad "未安装 kubectl"
		return
	}
	command -v helm >/dev/null && ok "helm 可用" || bad "未安装 helm"
	if ! kubectl version >/dev/null 2>&1; then
		bad "集群不可达（检查 KUBECONFIG）"
		return
	fi
	local minor
	minor=$(kubectl version -o json 2>/dev/null | sed -n '/"serverVersion"/,/}/s/.*"minor": *"\([0-9]*\).*/\1/p' | head -n 1)
	if [ -n "$minor" ] && [ "$minor" -ge 30 ]; then ok "Kubernetes 1.$minor（≥ 1.30，支持 appArmorProfile 字段）"; else bad "Kubernetes 版本 1.${minor:-?} < 1.30：appArmorProfile 字段不可用"; fi
	local archs
	archs=$(kubectl get nodes -o jsonpath='{range .items[*]}{.status.nodeInfo.architecture}{" "}{end}')
	ok "节点架构：$archs（arm64 节点需 arm64 沙箱镜像与 arm64 rootfs）"
	[ -n "$VALUES" ] && [ -f "$VALUES" ] && ok "values 文件 $VALUES" || bad "未提供 VALUES（按 helm README 准备数据库与 Secret 后填写）"
}

step_install() {
	echo "== helm 安装（runtime.sandbox.enabled=true）"
	local args=(upgrade --install "$RELEASE" "$CHART" -n "$NS" --create-namespace -f "$VALUES"
		--set runtime.sandbox.enabled=true --wait --timeout 10m)
	[ -n "${IMAGE_REPOSITORY:-}" ] && args+=(--set "image.repository=$IMAGE_REPOSITORY")
	[ -n "${IMAGE_TAG:-}" ] && args+=(--set "image.tag=$IMAGE_TAG")
	if helm "${args[@]}"; then ok "helm 安装完成，Pod 就绪"; else bad "helm 安装失败（kubectl -n $NS describe pod 查看原因）"; fi
}

step_doctor() {
	echo "== zeokeel runtime doctor"
	local out rc=0
	out=$(kexec /app/zeokeel runtime doctor --config "$CONFIG" 2>&1) || rc=$?
	accept_doctor_verdict "$rc" "$out" "磁盘配额为软限制（Kubernetes 默认如此；逃逸用例设 DISK_MODE=measure）"
	if kexec sh -c "$ACCEPT_CGROUP_PROBE" >/dev/null 2>&1; then
		ok "Pod 内 cgroupfs 可写（cgroup v2）"
	else
		bad "Pod 内 /sys/fs/cgroup 不可写或不是 cgroup2：资源限额无法强制（节点需 cgroup v2，容器运行时需允许 cgroup 委派）"
	fi
}

step_pod() {
	echo "== Pod 安全上下文"
	local p spec
	p=$(pod_name)
	if [ -z "$p" ]; then
		bad "没有运行中的 zeokeel Pod"
		return
	fi
	spec=$(kc get pod "$p" -o json)
	case "$spec" in *'"privileged": true'*) bad "容器使用了 privileged（禁止）" ;; *) ok "容器未使用 privileged" ;; esac
	case "$spec" in *'"runAsUser": 0'*) ok "以 root 启动（沙箱镜像）" ;; *) bad "未以 root 启动：确认 runtime.sandbox.enabled=true" ;; esac
	case "$spec" in *'"appArmorProfile"'*'"Unconfined"'*) ok "appArmorProfile: Unconfined" ;; *) warn "Pod 上没有 appArmorProfile: Unconfined（集群 < 1.30 或被准入策略改写）" ;; esac
	case "$spec" in *'"SYS_PTRACE"'*) bad "额外授予了 SYS_PTRACE" ;; *) ok "capability 未额外授予 SYS_PTRACE" ;; esac
	if kexec sh -c 'command -v mkfs.ext4 && command -v resize2fs && command -v e2fsck' >/dev/null 2>&1; then ok "镜像内有 e2fsprogs"; else warn "镜像内没有 e2fsprogs（软限制）"; fi
	if kexec test -c /dev/loop-control 2>/dev/null; then ok "Pod 内有 /dev/loop-control（已配置设备插件）"; else warn "Pod 内没有 /dev/loop-control：磁盘为软限制（见 values.yaml runtime.sandbox.diskImage）"; fi
}

step_stage() {
	echo "== 放置逃逸用例脚本"
	accept_stage "$here/escape-cases.sh" || return 0
	cat <<EOF

---------------------------------------------------------------------------------------------
请验收人用该测试账号打开「助理」，新建对话并发送（DB_HOST 填 values 中数据库主机名）：

  请执行下面的命令，并把完整输出原样发给我：
  PLATFORM_PORT=8080 DB_HOST=<数据库主机> DISK_MODE=measure bash /mnt/workspace/zeokeel-escape-cases.sh

已通过设备插件启用磁盘硬限制（pod 步骤看到 /dev/loop-control 且 doctor 的 disk 为 OK）时改为 DISK_MODE=image。
---------------------------------------------------------------------------------------------
EOF
}

case "${1:-all}" in
all)
	step_check
	if [ "$nfail" -eq 0 ]; then step_install; fi
	if [ "$nfail" -eq 0 ]; then
		step_doctor
		step_pod
		step_stage
		accept_collect "$RESULT_WAIT"
	fi
	;;
check) step_check ;;
install) step_install ;;
doctor) step_doctor ;;
pod) step_pod ;;
stage) step_stage ;;
collect) accept_collect 0 ;;
*)
	sed -n '2,23p' "$0"
	exit 64
	;;
esac
finish "Kubernetes 路径"
