#!/bin/sh
# 依次运行全部 k6 场景并把结果入库对比（规格第 17.1 节 "每个里程碑运行，结果入库对比"、第 17.4 节夜间流水线）。
#
# 前置：真实部署（单实例 8 vCPU / 16 GB，PG 同规格独立部署，第 1.5 节）；已用 datagen 造数据并得到清单：
#   ZEOKEEL_PERF_ADMIN_PASSWORD=… go run ./test/perf/datagen -base "$BASE_URL" -apps 50 -users 5000 -rows 20000 \
#       -mcp -ratelimit-read 100000 -ratelimit-write 100000 -out test/perf/results/manifest.json
# 环境变量：
#   MANIFEST（默认 test/perf/results/manifest.json）、RESULT_DIR（默认 test/perf/results/<时间>）、RUN_LABEL（默认 nightly）、
#   ZEOKEEL_PERF_RESULTS_DSN（结果库；为空时只检查阈值不入库）、BASELINE（基线标签，默认上一次运行）、
#   SCENARIOS（默认 "read write mcp concurrent snapshot"）、ADMIN_PASSWORD（snapshot 场景的发布部分）、XFF（见 k6/lib.js）。
set -eu
here="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=test/lib/common.sh
. "$here/../lib/common.sh"
cd "$(repo_root)"
# 没有 k6 时改用 Go 压测驱动 test/perf/loadgen（同一套场景、标签与阈值，ADR-099）；LOADGEN_ARGS 传给每个场景（如 "-xff -prelogin"）。
DRIVER=k6
command -v k6 >/dev/null || { echo "没有 k6，改用 test/perf/loadgen" >&2; DRIVER=loadgen; }
MANIFEST="${MANIFEST:-test/perf/results/manifest.json}"
RESULT_DIR="${RESULT_DIR:-test/perf/results/$(date -u +%Y%m%dT%H%M%SZ)}"
RUN_LABEL="${RUN_LABEL:-nightly}"
SCENARIOS="${SCENARIOS:-read write mcp concurrent snapshot}"
mkdir -p "$RESULT_DIR"
status=0
for s in $SCENARIOS; do
	echo "== k6 场景 $s"
	# 阈值未通过时 k6 退出码为 99；继续运行其余场景，最后统一判定。
	if [ "$DRIVER" = k6 ]; then
		k6 run --quiet -e MANIFEST="$(realpath "$MANIFEST")" -e RESULT_DIR="$RESULT_DIR" -e RUN_LABEL="$RUN_LABEL" \
			"test/perf/k6/$s.js" || status=1
	else
		ADMIN_PASSWORD="${ADMIN_PASSWORD:-}" $GO run ./test/perf/loadgen -scenario "$s" -manifest "$MANIFEST" -result-dir "$RESULT_DIR" \
			-label "$RUN_LABEL" ${LOADGEN_ARGS:-} || status=1
	fi
done
REV="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
if [ -n "${ZEOKEEL_PERF_RESULTS_DSN:-}" ]; then
	$GO run ./test/perf/perfresult ingest -label "$RUN_LABEL" -revision "$REV" ${BASELINE:+-baseline "$BASELINE"} "$RESULT_DIR"/*.json || status=1
else
	$GO run ./test/perf/perfresult check "$RESULT_DIR"/*.json || status=1
fi
exit $status
