#!/usr/bin/env bash
# ZeoKeel 性能基线：一把跑完 8 组指标，落 JSON + 人类可读表。
#
#   bash tools/perf/baseline.sh                    # 默认 10 次冷启动、1000 条事件的会话
#   bash tools/perf/baseline.sh --runs 5 --out /tmp/perf-baseline
#   bash tools/perf/baseline.sh --skip-build --skip-dsh --skip-browser   # 改脚本时快速回归
#   bash tools/perf/baseline.sh --repo <干净的 git 工作树>                # 对某个确定的 rev 测（不在脏工作树上测）
#
# 产出（默认 <repo>/.local/perf/<UTC 时间戳>/）：
#   facts.json        环境事实（CPU/内存/OS/go/node/git/负载）
#   build.json        二进制大小与 make build 耗时
#   cold-zk.json      ZeoKeel 冷启动 ×N（空 HOME，每次全新）
#   cold-dsh.json     已发布 DSH（node）同样的冷启动 ×N
#   session.json      1000 条事件的会话 + 单轮对话延迟 + 打开会话前后的 RSS
#   rpc.json          session/list、session/events、session/search 的冷/暖延迟
#   probe.json        默认 profile 下 session/search 的回答（内容搜索默认关闭的证据）
#   query.json        进程内 sessionQuery 引擎耗时（tools/perf/querybench）
#   firstscreen.json  首屏请求数/字节（复用 tools/e2e/boot-trace.sh 的真实 Chromium 轨迹）
#   results.json      以上全部合并
#
# 可重复性：假模型是进程内固定 SSE（零 chunk 延迟、固定文本），端口一律 0（系统分配），
# 每个宿主都有独立 HOME/TMPDIR，不读也不写开发者自己的 profile。唯一不可控的是机器负载：
# 本脚本会记录测量期间的 loadavg，并把这一条写进 facts.json。
#
# 不改产品代码：本脚本只 build、只起进程、只调公开 RPC。
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$REPO_ROOT"

RUNS=10
EVENTS=1000
TURNS=10
OUT=""
SKIP_BUILD=0
SKIP_DSH=0
SKIP_BROWSER=0
SKIP_QUERYBENCH=0
ZEOKEEL_BIN=""
BUILD_ROOT=""

while [ $# -gt 0 ]; do
  case "$1" in
    --runs) RUNS=$2; shift 2 ;;
    --events) EVENTS=$2; shift 2 ;;
    --turns) TURNS=$2; shift 2 ;;
    --out) OUT=$2; shift 2 ;;
    --bin) ZEOKEEL_BIN=$2; shift 2 ;;
    --repo) BUILD_ROOT=$2; shift 2 ;;
    --skip-build) SKIP_BUILD=1; shift ;;
    --skip-dsh) SKIP_DSH=1; shift ;;
    --skip-browser) SKIP_BROWSER=1; shift ;;
    --skip-querybench) SKIP_QUERYBENCH=1; shift ;;
    -h|--help) sed -n '2,30p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "baseline: 未知参数 $1" >&2; exit 2 ;;
  esac
done

# ---- 环境（与任务给定的测量环境一致；调用方显式设过的值优先） ----
export HOME="${HOME:-/data/zeokeel/.local/home}"
export GOTMPDIR="${GOTMPDIR:-/root/.cache/zeokeel-tmp}"
export TMPDIR="${TMPDIR:-/root/.cache/zeokeel-tmp}"
export GOCACHE="${GOCACHE:-/data/zeokeel/.gocache}"
export CGO_ENABLED=0
mkdir -p "$GOTMPDIR"
mkdir -p "$HOME"

STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
OUT="${OUT:-$REPO_ROOT/.local/perf/$STAMP}"
OUT="$(mkdir -p "$OUT" && cd "$OUT" && pwd)"
mkdir -p "$OUT/tmp"

# --repo：make build 与 bin/zeokeel 所在目录。工作树里有别人未提交的改动时，用
# `git worktree add <dir> HEAD` 造一份干净树，再 `--repo <dir>`，量到的才是那个 rev。
BUILD_ROOT="${BUILD_ROOT:-$REPO_ROOT}"
BUILD_ROOT="$(cd "$BUILD_ROOT" && pwd)"
ZEOKEEL_BIN="${ZEOKEEL_BIN:-$BUILD_ROOT/bin/zeokeel}"
DSH_BIN_DEFAULT="$REPO_ROOT/frontend/node_modules/@deepseek-ai/dsh/lib/bin.js"
DSH_BIN="${DSH_BIN:-$DSH_BIN_DEFAULT}"
NODE_BIN="${NODE_BIN:-$(command -v node || true)}"

step() { printf '\n=== %s\n' "$*"; }
note() { printf '    %s\n' "$*"; }
fail() { printf 'FAIL: %s\n' "$*" >&2; }

NOW_MS() { date +%s%3N; }

# ---- 0. 环境事实 ----
step "0/8 环境"
GO_VERSION="$(go version 2>/dev/null | awk '{print $3}')"
NODE_VERSION="$("$NODE_BIN" -v 2>/dev/null || echo none)"
CPU_MODEL="$(awk -F: '/model name/{print $2; exit}' /proc/cpuinfo | sed 's/^ *//')"
CPU_COUNT="$(nproc)"
MEM_KB="$(awk '/MemTotal/{print $2}' /proc/meminfo)"
KERNEL="$(uname -sr)"
GIT_REV="$(git -C "$BUILD_ROOT" rev-parse --short HEAD 2>/dev/null || echo none)"
GIT_DIRTY=0
[ -n "$(git -C "$BUILD_ROOT" status --porcelain 2>/dev/null)" ] && GIT_DIRTY=1
python3 - "$OUT/facts.json" <<PY
import json, sys, subprocess, datetime
facts = {
    "measuredAt": datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds"),
    "cpuModel": """$CPU_MODEL""",
    "cpuCount": int("""$CPU_COUNT"""),
    "totalMemKb": int("""$MEM_KB"""),
    "os": "$(uname -s)",
    "kernel": """$KERNEL""",
    "go": """$GO_VERSION""",
    "node": """$NODE_VERSION""",
    "gitRev": "$GIT_REV",
    "gitDirty": bool("$GIT_DIRTY" == "1"),
    "buildRoot": "$BUILD_ROOT",
    "buildFlags": "CGO_ENABLED=0 go build -tags purego -trimpath -buildvcs=false -ldflags \"-s -w -buildid=\"",
    "env": {"HOME": "$HOME", "GOCACHE": "$GOCACHE", "TMPDIR": "$TMPDIR"},
    "loadavg": open("/proc/loadavg").read().split()[:3],
    "notes": [],
}
json.dump(facts, open(sys.argv[1], "w"), indent=2, ensure_ascii=False)
open(sys.argv[1], "a").write("\n")
PY
note "CPU $CPU_MODEL ×$CPU_COUNT / 内存 $((MEM_KB / 1024 / 1024)) GiB / $KERNEL"
note "go $GO_VERSION / node $NODE_VERSION / git $GIT_REV$([ "$GIT_DIRTY" = 1 ] && echo ' (dirty)') @ $BUILD_ROOT"
note "输出目录 $OUT"

# ---- 1. 构建与二进制大小 ----
BUILD_MS=0
BUILD_SKIPPED=0
if [ "$SKIP_BUILD" = 1 ]; then
  step "1/8 构建（跳过）"
  BUILD_SKIPPED=1
else
  step "1/8 make build（删掉旧产物后重跑，GOCACHE 已热）"
  rm -f "$ZEOKEEL_BIN"
  START=$(NOW_MS)
  if make -C "$BUILD_ROOT" build >"$OUT/build.log" 2>&1; then
    BUILD_MS=$(( $(NOW_MS) - START ))
    note "make build $((BUILD_MS / 1000)).$((BUILD_MS % 1000 / 100))s"
  else
    fail "make build 失败，见 $OUT/build.log"
    tail -20 "$OUT/build.log" >&2
    exit 1
  fi
fi
if [ ! -x "$ZEOKEEL_BIN" ]; then
  fail "找不到 $ZEOKEEL_BIN；先 make build（或去掉 --skip-build）"
  exit 1
fi
BIN_BYTES=$(stat -c %s "$ZEOKEEL_BIN")
python3 - "$OUT/build.json" "$BUILD_MS" "$BIN_BYTES" "$BUILD_SKIPPED" <<PY
import json, sys
json.dump({
    "metric": "build",
    "buildMs": int(sys.argv[2]),
    "skipped": sys.argv[4] == "1",
    "binaryBytes": int(sys.argv[3]),
    "cacheNote": "GOCACHE=$GOCACHE（热）；不清 GOCACHE，量的是增量重链 + 重新编译改动包",
}, open(sys.argv[1], "w"), indent=2, ensure_ascii=False)
open(sys.argv[1], "a").write("\n")
PY
note "bin/zeokeel $((BIN_BYTES / 1024 / 1024)) MiB"

# ---- 2. 冷启动（ZeoKeel） ----
step "2/8 冷启动 ZeoKeel ×$RUNS（每次全新空 HOME）"
node tools/perf/measure.mjs cold --kind zk --runs "$RUNS" --bin "$ZEOKEEL_BIN" \
  --root "$OUT/cold-zk" --out "$OUT/cold-zk.json" >"$OUT/cold-zk.log" 2>&1 || {
  fail "冷启动测量失败，见 $OUT/cold-zk.log"; tail -20 "$OUT/cold-zk.log" >&2; }

# ---- 3. 冷启动（已发布 DSH，node） ----
DSH_NOTE=""
if [ "$SKIP_DSH" = 1 ]; then
  DSH_NOTE="--skip-dsh"
elif [ ! -f "$DSH_BIN" ] && [ ! -x "$DSH_BIN" ]; then
  DSH_NOTE="找不到已发布 DSH（$DSH_BIN）"
elif [ -z "$NODE_BIN" ]; then
  DSH_NOTE="没有 node"
else
  NODE_MAJOR="$("$NODE_BIN" -p 'process.versions.node.split(".")[0]' 2>/dev/null || echo 0)"
  if [ "${NODE_MAJOR:-0}" -lt 22 ]; then
    DSH_NOTE="node ${NODE_VERSION} 低于已发布 DSH 要求的 22"
  fi
fi
if [ -n "$DSH_NOTE" ]; then
  step "3/8 冷启动 已发布 DSH（跳过：$DSH_NOTE）"
  python3 - "$OUT/facts.json" "$DSH_NOTE" <<'PY'
import json, sys
path, note = sys.argv[1], sys.argv[2]
facts = json.load(open(path))
facts["notes"].append("DSH 对比跳过：" + note)
json.dump(facts, open(path, "w"), indent=2, ensure_ascii=False)
open(path, "a").write("\n")
PY
else
  step "3/8 冷启动 已发布 DSH（node）×$RUNS"
  node tools/perf/measure.mjs cold --kind dsh --runs "$RUNS" --bin "$DSH_BIN" \
    --root "$OUT/cold-dsh" --out "$OUT/cold-dsh.json" >"$OUT/cold-dsh.log" 2>&1 || {
    fail "DSH 冷启动测量失败，见 $OUT/cold-dsh.log"; tail -20 "$OUT/cold-dsh.log" >&2; }
fi

# ---- 4. 1000 条事件的会话 + 单轮对话 + RSS ----
step "4/8 会话 $EVENTS 条事件 / 单轮对话 ×$TURNS / RSS（假模型）"
if ! node tools/perf/measure.mjs session --events "$EVENTS" --turns "$TURNS" --bin "$ZEOKEEL_BIN" \
  --root "$OUT/session" --out "$OUT/session.json" >"$OUT/session.log" 2>&1; then
  fail "会话测量失败，见 $OUT/session.log"
  tail -20 "$OUT/session.log" >&2
  exit 1
fi
SESSION_ID=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["fixture"]["sessionId"])' "$OUT/session.json")
note "会话 $SESSION_ID"
grep -E '^    ' "$OUT/session.log" | head -0 || true

# ---- 5. RPC 延迟（冷/暖） ----
step "5/8 session/list、session/events、session/search 冷/暖延迟"
node tools/perf/measure.mjs rpc --home "$OUT/session/home" --session "$SESSION_ID" --runs "$RUNS" \
  --root "$OUT/session" --out "$OUT/rpc.json" >"$OUT/rpc.log" 2>&1 || {
  fail "RPC 延迟测量失败，见 $OUT/rpc.log"; tail -20 "$OUT/rpc.log" >&2; }

# ---- 6. 默认 profile 的搜索行为 + 进程内 sessionQuery ----
step "6/8 默认 profile 搜索探针 + sessionQuery 引擎"
if ! node tools/perf/measure.mjs probe --home "$OUT/session/home" --root "$OUT/session" \
  --out "$OUT/probe.json" >"$OUT/probe.log" 2>&1; then
  fail "默认 profile 探针失败，见 $OUT/probe.log"; tail -10 "$OUT/probe.log" >&2
fi
if [ "$SKIP_QUERYBENCH" = 1 ]; then
  note "sessionQuery 引擎测量跳过（--skip-querybench）"
else
  # 宿主已在上一步退出；querybench 自己 mount 一份只读的库（派生索引写到 scratch）。
  rm -f "$OUT/session/home/perf-query-index.db"*
  if go run ./tools/perf/querybench -home "$OUT/session/home" -session "$SESSION_ID" -runs "$RUNS" \
    -out "$OUT/query.json" >"$OUT/query.log" 2>&1; then
    note "sessionQuery 引擎：$(python3 -c 'import json,sys;d=json.load(open(sys.argv[1]));print(d["sessions"],"个会话,",d["events"],"条事件")' "$OUT/query.json")"
  else
    fail "querybench 失败，见 $OUT/query.log"; tail -20 "$OUT/query.log" >&2
  fi
fi

# ---- 7. 首屏轨迹 ----
if [ "$SKIP_BROWSER" = 1 ]; then
  step "7/8 首屏（跳过：--skip-browser）"
else
  PLAYWRIGHT_DIR="${PLAYWRIGHT:-/root/.cache/zeokeel-scratch/pw/node_modules/playwright}"
  BROWSERS_DIR="${PLAYWRIGHT_BROWSERS_PATH:-/root/.cache/zeokeel-scratch/pw/browsers}"
  if [ ! -d "$PLAYWRIGHT_DIR" ] || [ ! -d "$BROWSERS_DIR" ]; then
    step "7/8 首屏（跳过：没有 playwright/浏览器）"
    note "需要 PLAYWRIGHT=$PLAYWRIGHT_DIR 与 PLAYWRIGHT_BROWSERS_PATH=$BROWSERS_DIR"
  else
    step "7/8 首屏轨迹（真实 Chromium + dshrecord 反代）"
    # boot-trace.sh 自己起一个空 HOME 的宿主并录 trace.ndjson；我们只解析它的产物。
    if ZEOKEEL_BIN="$ZEOKEEL_BIN" TMPDIR="$OUT/tmp" GOTMPDIR="$GOTMPDIR" \
      PLAYWRIGHT="$PLAYWRIGHT_DIR" PLAYWRIGHT_BROWSERS_PATH="$BROWSERS_DIR" \
      bash tools/e2e/boot-trace.sh zk "$OUT/boot-trace" >"$OUT/boot-trace.log" 2>&1; then
      python3 tools/perf/firstscreen.py "$OUT/boot-trace/trace.ndjson" -o "$OUT/firstscreen.json" \
        >"$OUT/firstscreen.log" 2>&1 || fail "firstscreen.py 失败，见 $OUT/firstscreen.log"
    else
      fail "boot-trace 失败，见 $OUT/boot-trace.log"; tail -10 "$OUT/boot-trace.log" >&2
    fi
  fi
fi

# ---- 8. 汇总 ----
step "8/8 汇总"
python3 - "$OUT/facts.json" <<'PY'
import json, sys
path = sys.argv[1]
facts = json.load(open(path))
facts["loadavgAfter"] = open("/proc/loadavg").read().split()[:3]
json.dump(facts, open(path, "w"), indent=2, ensure_ascii=False)
open(path, "a").write("\n")
PY
python3 tools/perf/report.py "$OUT" -o "$OUT/results.json"
echo
echo "== 完成：$OUT"