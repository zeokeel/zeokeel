#!/bin/sh
# 测量启动时间（第 1.5 节 "启动时间 ≤ 10 秒（50 个应用）"）：启动 zeokeel serve，轮询 /readyz 直到 200
# （/readyz 要求数据库可连接、全部 active 应用的快照已加载，第 15.9 节）。部署中应已有 datagen 生成的 50 个应用。
# 用法：test/perf/startup.sh <zeokeel 二进制> <配置文件> [就绪地址，默认 http://127.0.0.1:8080/readyz] [上限秒数，默认 10]
# 配置文件由 test/perf/init.sh 按 test/perf/zeokeel.yaml 模板生成；/readyz 轮询见 test/lib/common.sh（wait_ready）。
# 结果写入 RESULT_DIR/startup.json（与 k6 结果相同的格式，可由 perfresult 入库）。
set -eu
here="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=test/lib/common.sh
. "$here/../lib/common.sh"

BIN="$1"; CONFIG="$2"; READY="${3:-http://127.0.0.1:8080/readyz}"; LIMIT="${4:-10}"
RESULT_DIR="${RESULT_DIR:-$(repo_root)/test/perf/results}"
mkdir -p "$RESULT_DIR"
start=$(date +%s%N)
"$BIN" serve --config "$CONFIG" >"$RESULT_DIR/startup.log" 2>&1 &
pid=$!
trap 'kill $pid 2>/dev/null || true' EXIT
rc=0
wait_ready "$READY" 120 0.1 "$pid" || rc=$?
if [ "$rc" -ne 0 ]; then
	if [ "$rc" -eq 2 ]; then
		echo "zeokeel 已退出，见 $RESULT_DIR/startup.log" >&2
	else
		echo "120 秒内未就绪，见 $RESULT_DIR/startup.log" >&2
	fi
	exit 1
fi
ms=$(( ($(date +%s%N) - start) / 1000000 ))
ok=true; [ "$ms" -le $((LIMIT * 1000)) ] || ok=false
cat >"$RESULT_DIR/startup.json" <<JSON
{"scenario":"startup","label":"${RUN_LABEL:-}","finishedAt":"$(date -u +%Y-%m-%dT%H:%M:%SZ)",
 "metrics":{"startup_ready_ms":{"type":"trend","values":{"max":$ms},"thresholds":{"max<$((LIMIT * 1000))":{"ok":$ok}}}}}
JSON
echo "启动到就绪 ${ms} ms（上限 ${LIMIT} 秒）"
[ "$ok" = true ]
