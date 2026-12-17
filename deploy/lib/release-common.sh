#!/usr/bin/env bash
# 发布产物构建脚本共用部分（deploy/rootfs/build-rootfs.sh 与 deploy/connectors/build-connectors.sh）。
# 只放与具体产物无关的通用函数：错误退出、依赖命令检查、参数个数校验、epoch/日期推导、
# 工作目录清理（含挂载点保护）与 .sha256 旁写文件；具体产物的 usage、fetch、可复现 tar 参数语义不同，留在各自脚本。
# 使用方在 source 前设置好自己的目录/缓存变量。

die() {
	echo "错误: $*" >&2
	exit 1
}

# require_cmds <命令…>：逐个检查 PATH 中可用，缺失即 die。
require_cmds() {
	local tool
	for tool in "$@"; do
		command -v "$tool" >/dev/null 2>&1 || die "缺少命令 $tool"
	done
}

# require_arg <选项> <当前剩余参数个数> <需要读取的参数个数> [错误说明]：参数不足即 die（避免 set -u 下 $2 未绑定）。
require_arg() {
	local opt="$1" have="$2" want="$3" msg="${4:-$1 需要参数}"
	[[ "$have" -gt "$want" ]] || die "$msg"
}

# usage_env_source_date_epoch <说明>：打印两脚本 --help 共有的 SOURCE_DATE_EPOCH 环境变量说明行。
usage_env_source_date_epoch() {
	printf '  SOURCE_DATE_EPOCH      %s\n' "${1:-打包使用的固定 mtime（可复现构建）}"
}

# release_epoch <day|now>：SOURCE_DATE_EPOCH 优先；缺省 day=当日 00:00 UTC（rootfs），now=当前时刻（连接器）。
release_epoch() {
	local mode="${1:-now}"
	if [[ -n "${SOURCE_DATE_EPOCH:-}" ]]; then
		printf '%s\n' "$SOURCE_DATE_EPOCH"
		return
	fi
	case "$mode" in
		day) date -u -d "$(date -u +%Y-%m-%d)" +%s ;;
		now) date +%s ;;
		*) die "release_epoch: 未知模式 $mode" ;;
	esac
}

# release_date_tag <epoch>：epoch → YYYYMMDD（UTC）。
release_date_tag() {
	date -u -d "@$1" +%Y%m%d
}

# release_cleanup_workdir <工作目录> [挂载点…]：逆序卸载挂载点（-l 容错）；确认目录下已无挂载才删除，
# 否则保留目录并告警（避免误删宿主 /dev、/proc 内容）。
release_cleanup_workdir() {
	local dir="$1"
	shift
	local i m
	for ((i = $#; i >= 1; i--)); do
		m="${!i}"
		umount -l "$m" >/dev/null 2>&1 || true
	done
	if ! grep -q " $dir/" /proc/mounts; then
		rm -rf "$dir"
	else
		echo "警告: $dir 下仍有挂载，保留目录请手工检查" >&2
	fi
}

# write_sha256_sidecar <文件>：旁写 <文件>.sha256（`<sha256>  <basename>`，与 sha256sum 输出一致，权限 0644），
# 并把 sha256 打印到 stdout。
write_sha256_sidecar() {
	local file="$1" dir base sum
	dir="$(cd "$(dirname "$file")" && pwd)"
	base="$(basename "$file")"
	sum="$(sha256sum "$file" | cut -d' ' -f1)"
	printf '%s  %s\n' "$sum" "$base" >"$dir/$base.sha256"
	chmod 0644 "$dir/$base.sha256"
	printf '%s\n' "$sum"
}
