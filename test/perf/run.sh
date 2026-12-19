#!/bin/sh
# 依次运行全部 k6 场景并把结果入库对比（规格第 17.1 节 "每个里程碑运行，结果入库对比"、第 17.4 节夜间流水线）。
#
# 前置：真实部署（单实例 8 vCPU / 16 GB，PG 同规格独立部署，第 1.5 节）；已用 datagen 造数据并得到清单：
#   ZEOKEEL_PERF_ADMIN_PASSWORD=… go run ./test/perf/datagen -base "$BASE_URL" -apps 50 -users 5000 -rows 20000 \
#       -mcp -ratelimit-read 100000 -ratelimit-write 100000 -out test/perf/results/manifest.json
# 环境变量：
#   MANIFEST（默认 test/perf/results/manifest.json）、RESULT_DIR（默认 test/perf/results/<时间>）、RUN_LABEL（默认 nightly）、
#   PERF_RESULTS_DSN（结果库；为空时只检查阈值不入库）、BASELINE（基线标签，默认上一次运行）、
#   SCENARIOS（默认 "snapshot mcp read write concurrent"：snapshot 测 serve 刚启动后的冷启动，且与 mcp 都依赖 datagen
#   签发的 10 分钟 MCP 令牌，排在最前）、ADMIN_PASSWORD（snapshot 场景的发布部分）、XFF（见 k6/lib.js）、
#   PERF_PROFILE（空 = 第 1.5 节目标速率；ci = GitHub 托管 runner 的缩小档，结果是 "本机基线"，ADR-483）。
#   各场景的速率与时长可用 READ_RPS / WRITE_RPS / MCP_RPS / ONLINE / RAMP / DURATION / VUS / MAX_VUS 覆盖（优先于档位）。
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
SCENARIOS="${SCENARIOS:-snapshot mcp read write concurrent}"
mkdir -p "$RESULT_DIR"
# XFF=1：登录带每个 VU 不同的 X-Forwarded-For（/auth/* 按客户端 IP 限流，需要 server.trusted_proxies 包含压测机）
xff=""
[ "${XFF:-}" = 1 ] && xff="-xff"
# loadgen 的 read / write 与 k6 脚本的 setup() 一致：计时前为预分配的 VU 登录
prelogin() { case "$1" in read | write) echo "-prelogin" ;; esac; }
# profile 场景：按 PERF_PROFILE 给出该场景的速率 / 时长默认值（环境变量优先），写入 rate dur vus online ramp。
# ci 档（4 vCPU runner，zeokeel、PG、压测驱动同机）约为开发机本机基线可达速率的一半，见 docs/perf/2026-12-local-baseline.md。
profile() {
	rate="" dur="${DURATION:-}" vus="${VUS:-}" online="" ramp="${RAMP:-}"
	case "$1" in
	read) rate="${READ_RPS:-}" ;;
	write) rate="${WRITE_RPS:-}" ;;
	mcp) rate="${MCP_RPS:-}" ;;
	concurrent) online="${ONLINE:-}" ;;
	esac
	[ "${PERF_PROFILE:-}" = ci ] || return 0
	case "$1" in
	read) : "${rate:=300}" "${dur:=2m}" "${vus:=100}" ;;
	write) : "${rate:=60}" "${dur:=2m}" "${vus:=60}" ;;
	mcp) : "${rate:=150}" "${dur:=1m}" "${vus:=50}" ;;
	concurrent) : "${online:=150}" "${ramp:=1m}" "${dur:=3m}" ;;
	esac
}
status=0
for s in $SCENARIOS; do
	echo "== k6 场景 $s${PERF_PROFILE:+（档位 $PERF_PROFILE）}"
	profile "$s"
	# 阈值未通过时 k6 退出码为 99；继续运行其余场景，最后统一判定。
	if [ "$DRIVER" = k6 ]; then
		# 预分配 VU = 最大 VU，避免压测中途扩容引发登录风暴（本机基线第 4.1 节）
		k6 run --quiet -e MANIFEST="$(realpath "$MANIFEST")" -e RESULT_DIR="$RESULT_DIR" -e RUN_LABEL="$RUN_LABEL" -e XFF="${XFF:-}" \
			-e READ_RPS="$rate" -e WRITE_RPS="$rate" -e MCP_RPS="$rate" -e ONLINE="$online" -e RAMP="$ramp" -e DURATION="$dur" \
			-e VUS="$vus" -e MAX_VUS="${MAX_VUS:-$vus}" "test/perf/k6/$s.js" || status=1
	else
		set -- ${rate:+-rate "$rate"} ${dur:+-duration "$dur"} ${vus:+-vus "$vus" -max-vus "${MAX_VUS:-$vus}"} \
			${online:+-online "$online"} ${ramp:+-ramp "$ramp"}
		ADMIN_PASSWORD="${ADMIN_PASSWORD:-}" $GO run ./test/perf/loadgen -scenario "$s" -manifest "$MANIFEST" -result-dir "$RESULT_DIR" \
			-label "$RUN_LABEL" $xff $(prelogin "$s") "$@" ${LOADGEN_ARGS:-} || status=1
	fi
done
REV="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
# 只判定本次各场景的结果 JSON（RESULT_DIR 下可能还有 datagen 清单）
set --
for s in $SCENARIOS; do
	[ -f "$RESULT_DIR/$s.json" ] && set -- "$@" "$RESULT_DIR/$s.json"
done
[ $# -gt 0 ] || { echo "没有场景结果 JSON（$RESULT_DIR）" >&2; exit 1; }
if [ -n "${PERF_RESULTS_DSN:-}" ]; then
	$GO run ./test/perf/perfresult ingest -label "$RUN_LABEL" -revision "$REV" ${BASELINE:+-baseline "$BASELINE"} "$@" || status=1
else
	$GO run ./test/perf/perfresult check "$@" || status=1
fi
exit $status
