#!/bin/sh
# 测试/运维脚本共用部分（POSIX sh，可由 sh 与 bash source）。
# 使用方：test/perf/startup.sh、test/perf/run.sh、test/fuzz/run.sh、deploy/acceptance/sandbox-compose.sh
# 与 .github/workflows/nightly.yml 中 nightly-perf 的内联步骤。
# 不修改调用方的 shell 选项（set -e/-u 由调用方自己设置）；只使用 POSIX sh 语法。

# GO：Go 命令（可用 GO=… 覆盖，例如 GOTOOLCHAIN=local go）。
GO="${GO:-go}"

# repo_root：输出仓库根目录。调用脚本位于 <root>/<一级目录>/<二级目录>/xxx.sh 时由脚本位置推出
# （test/perf/*.sh、test/fuzz/run.sh、deploy/acceptance/*.sh 都满足）；否则（如在 CI 里直接 source 本文件）用当前目录。
repo_root() {
	_rr="$(cd "$(dirname "$0")/../.." 2>/dev/null && pwd || true)"
	if [ -n "$_rr" ] && [ -f "$_rr/go.mod" ]; then
		printf '%s\n' "$_rr"
	else
		pwd
	fi
}

# wait_ready <url> <timeout秒> [轮询间隔秒，默认 1] [进程PID]：
# 轮询 url（通常为 /readyz）直到 HTTP 200 或超时。成功返回 0；超时把最后状态（HTTP 状态码；000 表示连接失败）
# 打印到 stderr 并返回 1；给出进程 PID 且该进程在等待期间已退出时立即返回 2（同样打印最后状态）。
wait_ready() {
	w_url="$1"
	w_timeout="${2:-60}"
	w_interval="${3:-1}"
	w_pid="${4:-}"
	w_start="$(date +%s)"
	w_code="000"
	while :; do
		w_code="$(curl -sS -o /dev/null -w '%{http_code}' --max-time 2 "$w_url" 2>/dev/null)" || w_code="000"
		if [ "$w_code" = "200" ]; then
			return 0
		fi
		if [ -n "$w_pid" ] && ! kill -0 "$w_pid" 2>/dev/null; then
			printf 'wait_ready: 等待 %s 期间进程 %s 已退出（最后状态 HTTP %s）\n' "$w_url" "$w_pid" "$w_code" >&2
			return 2
		fi
		if [ "$(date +%s)" -ge $((w_start + w_timeout)) ]; then
			break
		fi
		sleep "$w_interval"
	done
	printf 'wait_ready: %s 在 %s 秒内未就绪（最后状态 HTTP %s）\n' "$w_url" "$w_timeout" "$w_code" >&2
	return 1
}