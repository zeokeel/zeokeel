#!/usr/bin/env bash
# 桌面冒烟门槛：在 Xvfb 里真跑桌面壳（`make build-desktop` 产物），用探针把
# 「首屏有没有真渲染出来」变成可重复的断言，并证明这套断言在缺陷存在时一定会红。
#
#   make e2e-desktop                       # 门槛：真跑壳 → 断言 → 归档
#   bash tools/desktop-probe/smoke.sh --self-check       # 只跑自检（不启壳，约 20 秒）
#   bash tools/desktop-probe/smoke.sh --break-gzip       # 正向对照：给壳插一层
#                                                        # 丢 content-encoding 的代理，
#                                                        # 门槛必须 FAIL（脚本退出 0 = 对照成立）
#   bash tools/desktop-probe/smoke.sh --no-selfcheck      # 跳过自检，只跑门槛
#
# 断言（thresholds 可用环境变量覆盖）：
#   ① dom-size        首屏 elements > 500            ZEOKEEL_SMOKE_MIN_ELEMENTS
#   ② layout-boxes    首屏 bigBoxes > 10             ZEOKEEL_SMOKE_MIN_BIGBOXES
#   ③ console-clean   WebKit console errors == []
#   ④ websocket       /api/remote.mux 拿到 101，且一帧进、一帧回
#   ⑤ window-painted  真窗口截图不是纯白              ZEOKEEL_SMOKE_MIN_VARIANCE
#   截图与证据归档到 .local/desktop-probe/<tag>/
#
# 为什么要有自检：白屏缺陷（7c938a74）在每一层都是绿的——文档 200、boot 对象在、
# socket 通着——只有页面控制台不同意。一个没被验证过会失败的门槛，绿了也不说明问题。
# 所以默认每次运行先跑自检：对同一套断言喂「正确编码」与「丢 content-encoding」
# 两个对照源，必须一个 PASS 一个 FAIL；再喂「101 正常」与「101 被吃掉」两种升级。
#
# 没有 X / 没有 GTK 开发包的环境：打印原因并 **exit 0**（不假过，也不阻塞）。
# 想在 CI 里把 skip 当失败：--require（或 ZEOKEEL_SMOKE_REQUIRE=1）。
set -uo pipefail
# Pure-shell path resolution: this script must be able to say "skip" on a box
# with almost nothing installed, so it cannot depend on dirname/pwd binaries.
cd "${BASH_SOURCE[0]%/*}/../.." || exit 2

ROOT=$(pwd)
SHELL_BIN=$ROOT/bin/zeokeel-desktop
PROBE_C=$ROOT/tools/desktop-probe/probe.c
PROBE_WS=$ROOT/tools/desktop-probe/wscheck.py
PROBE_ASSERT=$ROOT/tools/desktop-probe/assert-report.py
PROBE_FAULT=$ROOT/tools/desktop-probe/break-gzip.py

MODE=gate
SELFCHECK=1
BREAK_GZIP=0
REQUIRE=0
ALLOW_BLANK=0
TAG=""

while [ $# -gt 0 ]; do
  case $1 in
    --self-check|--selfcheck) MODE=selfcheck ;;
    --break-gzip) BREAK_GZIP=1 ;;
    --no-selfcheck) SELFCHECK=0 ;;
    --require) REQUIRE=1 ;;
    --allow-blank-window) ALLOW_BLANK=1 ;;
    --tag) TAG=${2:?--tag needs a value}; shift ;;
    -h|--help) sed -n '2,32p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "smoke.sh: unknown argument $1 (see --help)" >&2; exit 2 ;;
  esac
  shift
done

export ZEOKEEL_SMOKE_MIN_ELEMENTS=${ZEOKEEL_SMOKE_MIN_ELEMENTS:-500}
export ZEOKEEL_SMOKE_MIN_BIGBOXES=${ZEOKEEL_SMOKE_MIN_BIGBOXES:-10}
# Two thresholds, because they answer different questions.
# `MIN_VARIANCE` is the verdict's "the window is not blank" (measured: blank 0,
# the boot screen 0.027, the lightest real first screen 0.060, the typical one
# with a first-run dialog 0.14).
# `FIRST_SCREEN_VARIANCE` is only the *wait* target: settle until the window is
# past its boot screen, because probing the document origin while the Host is
# still loading plugins leaves it answering the pairing page for good.
export ZEOKEEL_SMOKE_MIN_VARIANCE=${ZEOKEEL_SMOKE_MIN_VARIANCE:-0.005}
export ZEOKEEL_SMOKE_FIRST_SCREEN_VARIANCE=${ZEOKEEL_SMOKE_FIRST_SCREEN_VARIANCE:-0.045}
export ZEOKEEL_SMOKE_PAINT_DEADLINE=${ZEOKEEL_SMOKE_PAINT_DEADLINE:-180}
export ZEOKEEL_SMOKE_READY_DEADLINE=${ZEOKEEL_SMOKE_READY_DEADLINE:-60}
export ZEOKEEL_SMOKE_BOOT_DEADLINE=${ZEOKEEL_SMOKE_BOOT_DEADLINE:-120}
ZEOKEEL_SMOKE_REQUIRE=${ZEOKEEL_SMOKE_REQUIRE:-0}
[ "$ZEOKEEL_SMOKE_REQUIRE" = 1 ] && REQUIRE=1

say() { printf '%s\n' "$*"; }
step() { printf '\n== %s\n' "$*"; }

skipped() {
  say "SKIP e2e-desktop: $*"
  say "      (no X / no GTK: the gate cannot run here; exit 0 without claiming a pass)"
  [ "$REQUIRE" = 1 ] && { say "FAIL e2e-desktop: skip is not acceptable here (--require)"; exit 1; }
  exit 0
}

# preflight ----------------------------------------------------------------
step "preflight"
missing=""
for tool in xvfb-run python3 curl ss gcc pkg-config; do
  command -v "$tool" >/dev/null 2>&1 || missing="$missing $tool"
done
[ -n "$missing" ] && skipped "missing tools:$missing"
pkg-config --exists gtk+-3.0 || skipped "missing gtk+-3.0 development files (libgtk-3-dev)"
pkg-config --exists webkit2gtk-4.1 || skipped "missing webkit2gtk-4.1 development files (libwebkit2gtk-4.1-dev)"
pkg-config --exists javascriptcoregtk-4.1 || skipped "missing javascriptcoregtk-4.1 development files"
say "toolchain: gtk3 + webkit2gtk-4.1 + xvfb-run + python3 present"

if [ -z "$TAG" ]; then
  TAG=$(date +%Y%m%d-%H%M%S)
  [ "$MODE" = selfcheck ] && TAG="$TAG-selfcheck"
  [ "$BREAK_GZIP" = 1 ] && TAG="$TAG-breakgzip"
fi
export ZEOKEEL_SMOKE_OUT=$ROOT/.local/desktop-probe/$TAG
mkdir -p "$ZEOKEEL_SMOKE_OUT"
say "artifacts: ${ZEOKEEL_SMOKE_OUT#$ROOT/}"

# the probe binary (GTK client) is built once, outside the X session --------
step "build probe"
export ZEOKEEL_SMOKE_PROBE_BIN=$ZEOKEEL_SMOKE_OUT/desktop-probe
if ! gcc -O1 -o "$ZEOKEEL_SMOKE_PROBE_BIN" "$PROBE_C" \
  $(pkg-config --cflags --libs webkit2gtk-4.1 javascriptcoregtk-4.1 gtk+-3.0) \
  >"$ZEOKEEL_SMOKE_OUT/build-probe.log" 2>&1; then
  say "FAIL e2e-desktop: probe build failed"
  tail -5 "$ZEOKEEL_SMOKE_OUT/build-probe.log"
  exit 1
fi
say "probe: ${ZEOKEEL_SMOKE_PROBE_BIN#$ROOT/}"

# the desktop shell itself -------------------------------------------------
if [ "$MODE" != selfcheck ]; then
  step "build desktop shell"
  if [ "${ZEOKEEL_SMOKE_SKIP_BUILD:-0}" = 1 ]; then
    say "skipped (ZEOKEEL_SMOKE_SKIP_BUILD=1)"
  else
    if ! make build-desktop >"$ZEOKEEL_SMOKE_OUT/build-desktop.log" 2>&1; then
      say "FAIL e2e-desktop: make build-desktop failed"
      tail -20 "$ZEOKEEL_SMOKE_OUT/build-desktop.log"
      exit 1
    fi
  fi
  [ -x "$SHELL_BIN" ] || { say "FAIL e2e-desktop: $SHELL_BIN is missing"; exit 1; }
  say "shell: ${SHELL_BIN#$ROOT/}"
fi

# inner session ------------------------------------------------------------
# One X session per run. Everything that needs a display (the shell, the GTK
# probe) runs under this single Xvfb; the fault origin and the WebSocket check
# are plain sockets and ride along.
inner() {
  cat <<'INNER'
set -u
mode=$1
out=$ZEOKEEL_SMOKE_OUT

say() { printf '%s\n' "$*"; }
step() { printf '\n== %s\n' "$*"; }

measure() { python3 "$ZEOKEEL_SMOKE_ASSERT" --measure-screenshot "$1" 2>/dev/null; }

probe_and_check() { # <origin> <prefix> <require-window:0|1>
  origin=$1 prefix=$2 want_window=$3
  shot=""
  if [ "$want_window" = 1 ] && ! command -v import >/dev/null 2>&1; then
    # Without ImageMagick there is no window signal, but the ordering still
    # matters: the app's own window load must be the first client (see below),
    # so wait a fixed settle instead of probing the origin immediately.
    say "ImageMagick (import) is missing: window screenshot skipped, waiting 20s for the app instead"
    sleep 20
    want_window=0
  fi
  # The window goes first, and for two reasons.
  #
  # 1. It is the application's own first client. A document request that lands
  #    while the Host is still booting makes the Host answer later requests
  #    with its device-pairing page ("Connect to this Host") instead of the
  #    application index; a probe that fires at second 3 measures that page,
  #    not the first screen. Waiting for the window means the product itself
  #    says "the application is up" before the gate touches the origin.
  # 2. `window-painted` is a real check, not a by-product: the boot screen is a
  #    spinner over ~2.7% content variance, the first screen is ~14%. A blank
  #    window is 0%.
  if [ "$want_window" = 1 ]; then
    step "wait for the window to paint the first screen (deadline ${ZEOKEEL_SMOKE_PAINT_DEADLINE}s)"
    start=$(date +%s)
    while :; do
      import -window root "$out/$prefix-window.png" 2>/dev/null || true
      variance=$(measure "$out/$prefix-window.png")
      elapsed=$(( $(date +%s) - start ))
      if [ -n "$variance" ] && [ "$(python3 -c "print(1 if float('$variance') > $ZEOKEEL_SMOKE_FIRST_SCREEN_VARIANCE else 0)")" = 1 ]; then
        say "window shows the first screen after ${elapsed}s (variance $variance)"
        break
      fi
      if [ "$elapsed" -ge "$ZEOKEEL_SMOKE_PAINT_DEADLINE" ]; then
        say "window still shows only the boot/blank screen after ${elapsed}s (variance ${variance:-?})"
        break
      fi
      sleep 5
    done
    shot=$out/$prefix-window.png
  fi

  # One retry window: a slow cold start can still be booting. The threshold is
  # the same one the verdict uses, so this loop cannot hide a failure — it only
  # decides *when* to stop waiting.
  step "assert the document origin (deadline ${ZEOKEEL_SMOKE_READY_DEADLINE}s)"
  start=$(date +%s)
  attempt=0
  while :; do
    attempt=$((attempt + 1))
    "$ZEOKEEL_SMOKE_PROBE_BIN" "$origin/" 40 "$out/$prefix-dom.png" > "$out/$prefix-probe.log" 2>&1
    elements=$(python3 "$ZEOKEEL_SMOKE_ASSERT" --elements-only "$out/$prefix-probe.log" 2>/dev/null)
    elapsed=$(( $(date +%s) - start ))
    if [ -n "$elements" ] && [ "$elements" -gt "$ZEOKEEL_SMOKE_MIN_ELEMENTS" ] 2>/dev/null; then
      say "document origin serves the first screen (attempt ${attempt}: ${elements} elements)"
      break
    fi
    if [ "$elapsed" -ge "$ZEOKEEL_SMOKE_READY_DEADLINE" ]; then
      say "gave up after ${elapsed}s/${attempt} attempts (last: ${elements:-no report} elements)"
      break
    fi
    say "attempt ${attempt} at ${elapsed}s: ${elements:-no report} elements; waiting"
    sleep 3
  done
  python3 "$ZEOKEEL_SMOKE_WS" --origin "$origin" --timeout 25 > "$out/$prefix-ws.json" 2>"$out/$prefix-ws.err"

  python3 "$ZEOKEEL_SMOKE_ASSERT" --probe "$out/$prefix-probe.log" \
    --ws "$out/$prefix-ws.json" ${shot:+--screenshot "$shot"} \
    --min-elements "$ZEOKEEL_SMOKE_MIN_ELEMENTS" --min-bigboxes "$ZEOKEEL_SMOKE_MIN_BIGBOXES" \
    --min-variance "$ZEOKEEL_SMOKE_MIN_VARIANCE" --label "$prefix" > "$out/$prefix-verdict.json" 2>"$out/$prefix-assert.err"
  code=$?
  show_verdict "$out/$prefix-verdict.json"
  return $code
}

show_verdict() {
  python3 - "$1" <<'PY'
import json, sys
payload = json.load(open(sys.argv[1]))
mark = "PASS" if payload.get("ok") else "FAIL"
print("%s %s  elements=%s bigBoxes=%s errors=%s" % (
    mark, payload.get("label", ""), payload.get("elements"), payload.get("bigBoxes"),
    len(payload.get("errors") or [])))
for check in payload.get("checks") or []:
    print("   %-16s %s  %s" % (check["name"], "ok  " if check["ok"] else "FAIL", check["detail"]))
PY
}

start_fault_origin() { # <out-file> <args...>; echoes the port, writes <out>.pid
  out_file=$1; shift
  python3 "$ZEOKEEL_SMOKE_FAULT" "$@" > "$out_file" 2>"$out_file.err" &
  echo $! > "$out_file.pid"
  port=""
  for _ in $(seq 1 50); do
    port=$(awk 'NR==1{print $2}' "$out_file" 2>/dev/null)
    [ -n "$port" ] && break
    sleep 0.2
  done
  echo "$port"
}

if [ "$mode" = selfcheck ]; then
  # Both sides of every assertion, against the real probe and the real
  # WebSocket checker. A gate that cannot fail here cannot fail anywhere.
  #
  # The controls are local servers that answer instantly, so the retry budget
  # that the real cold start needs would only delay the expected failure.
  ZEOKEEL_SMOKE_READY_DEADLINE=${ZEOKEEL_SMOKE_SELFCHECK_READY_DEADLINE:-12}
  step "self-check: sound origin (correct content-encoding, working 101)"
  sound_port=$(start_fault_origin "$out/sound.out" --app --defect none --ws ok)
  sound_pid=$(cat "$out/sound.out.pid" 2>/dev/null || true)
  [ -n "$sound_port" ] || { say "FAIL self-check: sound origin did not start"; exit 1; }
  probe_and_check "http://127.0.0.1:$sound_port" sound 0
  sound_code=$?

  step "self-check: defective origin (compressed body, content-encoding withheld, 101 withheld)"
  broken_port=$(start_fault_origin "$out/broken.out" --app --defect withhold --ws broken)
  broken_pid=$(cat "$out/broken.out.pid" 2>/dev/null || true)
  [ -n "$broken_port" ] || { say "FAIL self-check: defective origin did not start"; exit 1; }
  probe_and_check "http://127.0.0.1:$broken_port" broken 0
  broken_code=$?

  [ -n "${sound_pid:-}" ] && kill "$sound_pid" 2>/dev/null
  [ -n "${broken_pid:-}" ] && kill "$broken_pid" 2>/dev/null
  true

  status=0
  if [ "$sound_code" = 0 ]; then
    say "self-check: the sound origin PASSes, as it must"
  else
    say "FAIL self-check: the sound origin did NOT pass — the gate rejects correct pages"
    status=1
  fi
  if [ "$broken_code" != 0 ]; then
    say "self-check: the defective origin FAILs, as it must"
    python3 - "$out/broken-verdict.json" <<'PY'
import json, sys
payload = json.load(open(sys.argv[1]))
fired = [c["name"] for c in payload.get("checks") or [] if not c["ok"]]
print("   caught by: %s" % ", ".join(fired))
PY
  else
    say "FAIL self-check: the defective origin passed — the gate is toothless"
    status=1
  fi
  exit "$status"
fi

step "start the desktop shell under Xvfb"
export HOME=${HOME:-/data/zeokeel/.local/home}
export ZEOKEEL_HOME=$out/home
export XDG_CONFIG_HOME=$out/home/.config XDG_DATA_HOME=$out/home/.local/share
export XDG_CACHE_HOME=$out/home/.cache TMPDIR=$out/tmp
mkdir -p "$ZEOKEEL_HOME" "$TMPDIR" "$XDG_CONFIG_HOME"
export LIBGL_ALWAYS_SOFTWARE=1
# A window manager gives the screenshot the title bar and menu the user sees;
# without one the webview still renders.
command -v openbox >/dev/null && { openbox --sm-disable >/dev/null 2>&1 & sleep 1; }
# A private session bus, for one reason: Wails' single-instance lock is a
# D-Bus *name* (pkg/application/single_instance_linux.go), not a file, so a
# shell running anywhere else in this login would own the name and this launch
# would exit right after bootstrap — no window, no error, and any port-based
# port discovery would happily validate the *other* process. The gate must
# measure the binary it just built.
if command -v dbus-run-session >/dev/null 2>&1; then
  setsid dbus-run-session -- "$ZEOKEEL_SMOKE_SHELL_BIN" > "$out/app.log" 2>&1 &
  launcher=$!
  shell_wrapper="dbus-run-session"
else
  setsid "$ZEOKEEL_SMOKE_SHELL_BIN" > "$out/app.log" 2>&1 &
  launcher=$!
  shell_wrapper=""
fi

# Every pid that belongs to this run: the launcher plus its whole descendant
# tree. Depth matters — `dbus-run-session` spawns a session daemon, the shell
# may re-execute itself through a sandbox launcher, and WebKit adds network and
# web processes; the listener is on one of them and only this run's tree may be
# trusted to answer it.
run_pids() {
  level="$launcher"
  echo "$level"
  for _ in 1 2 3 4 5; do
    next=""
    for pid in $level; do
      for child in $(pgrep -P "$pid" 2>/dev/null); do next="$next $child"; done
    done
    [ -z "$next" ] && break
    echo $next
    level=$next
  done
}

cleanup() {
  kill -TERM -"$launcher" 2>/dev/null || true
  sleep 1
  kill -KILL -"$launcher" 2>/dev/null || true
  for pidfile in "$out"/*.pid; do
    [ -f "$pidfile" ] && kill "$(cat "$pidfile")" 2>/dev/null
  done
  return 0
}
trap cleanup EXIT

port=""
start=$(date +%s)
while [ $(( $(date +%s) - start )) -lt "$ZEOKEEL_SMOKE_BOOT_DEADLINE" ]; do
  if ! kill -0 "$launcher" 2>/dev/null; then
    say "FAIL e2e-desktop: the shell exited before it served a document (app.log below)"
    tail -20 "$out/app.log"
    exit 1
  fi
  # Only this run's own processes: a port found by matching the binary name
  # could belong to a shell started by someone else, which would make every
  # assertion below a report about the wrong process.
  #
  # The same process also owns the Host's listener (the Host boots in-process
  # with `--port 0`), so "the first loopback port of this run" is not the shell:
  # each candidate is asked for the shell's *own* mark. `/zeokeel-favicon.svg`
  # is served by the shell itself, never forwarded, which is also why the boot
  # wait must not touch `/`: a document request that lands while the Host is
  # still booting makes the Host answer every later document request with its
  # device-pairing page (the window keeps working; a probe afterwards does not).
  port=""
  for pid in $(run_pids); do
    for candidate in $(ss -tlnp 2>/dev/null | grep "pid=$pid," | grep -o '127\.0\.0\.1:[0-9]*' | cut -d: -f2); do
      if curl -s -m 3 "http://127.0.0.1:$candidate/zeokeel-favicon.svg" | grep -q '<svg'; then
        port=$candidate
        break 2
      fi
    done
  done
  [ -n "$port" ] && break
  sleep 1
done
if [ -z "$port" ]; then
  say "FAIL e2e-desktop: the shell never answered on a loopback port (see app.log)"
  say "process tree of this run (every pid was searched for a listener):"
  for pid in $(run_pids); do ps -o pid=,ppid=,comm= -p "$pid" 2>/dev/null; done | sed 's/^/   /'
  say "loopback listeners visible right now:"
  ss -tlnp 2>/dev/null | grep -E '127\.0\.0\.1' | sed 's/^/   /'
  tail -20 "$out/app.log"
  exit 1
fi
say "shell document origin: http://127.0.0.1:$port/ (after $(( $(date +%s) - start ))s, ${shell_wrapper:-direct launch})"
echo "$port" > "$out/shell-port.txt"
origin="http://127.0.0.1:$port"

if [ "$ZEOKEEL_SMOKE_BREAK" = 1 ]; then
  step "positive control: proxy the shell's document and withhold content-encoding"
  fault_port=$(start_fault_origin "$out/fault.out" --upstream "$origin" --defect withhold --ws ok --listen 127.0.0.1:0)
  [ -n "$fault_port" ] || { say "FAIL e2e-desktop: the fault origin did not start"; exit 1; }
  say "fault origin: http://127.0.0.1:$fault_port/ → $origin"
  probe_and_check "http://127.0.0.1:$fault_port" breakgzip 0
  code=$?
  if [ "$code" = 0 ]; then
    say "FAIL e2e-desktop: the gate stayed GREEN with content-encoding withheld — it cannot catch the white-screen defect"
    exit 1
  fi
  say "control holds: the gate turned red on the injected defect (expected)"
  say "artifacts: ${out#$ZEOKEEL_SMOKE_ROOT/}"
  exit 0
fi

step "assert the first screen"
probe_and_check "$origin" gate 1
code=$?
say ""
if [ "$code" = 0 ]; then
  say "PASS e2e-desktop"
else
  only_blank=0
  if [ "${ZEOKEEL_SMOKE_ALLOW_BLANK:-0}" = 1 ]; then
    only_blank=$(python3 -c 'import json,sys; p=json.load(open(sys.argv[1])); print(1 if {c["name"] for c in p["checks"] if not c["ok"]} <= {"window-painted"} else 0)' "$out/gate-verdict.json")
  fi
  if [ "$only_blank" = 1 ]; then
    say "PASS e2e-desktop (only the window screenshot was blank; tolerated by --allow-blank-window)"
    code=0
  else
    say "FAIL e2e-desktop"
  fi
fi
say "artifacts: ${out#$ZEOKEEL_SMOKE_ROOT/}"
ls -la "$out" | sed 's/^/   /'
exit "$code"
INNER
}

export ZEOKEEL_SMOKE_WS=$PROBE_WS
export ZEOKEEL_SMOKE_ASSERT=$PROBE_ASSERT
export ZEOKEEL_SMOKE_FAULT=$PROBE_FAULT
export ZEOKEEL_SMOKE_SHELL_BIN=$SHELL_BIN
export ZEOKEEL_SMOKE_BREAK=$BREAK_GZIP
export ZEOKEEL_SMOKE_ALLOW_BLANK=$ALLOW_BLANK
export ZEOKEEL_SMOKE_ROOT=$ROOT

run_inner() { # <mode> <artifact dir>; the inner script reads both from env
  ZEOKEEL_SMOKE_OUT=$2 xvfb-run -a -s "-screen 0 1400x900x24" bash -s "$1" <<<"$(inner)"
}

# The self-check runs first and by default: a gate nobody has watched fail is a
# gate nobody can trust, and it costs ~20 seconds.
if [ "$MODE" = gate ] && [ "$SELFCHECK" = 1 ]; then
  step "self-check: the gate must be able to go red"
  mkdir -p "$ZEOKEEL_SMOKE_OUT/self-check"
  run_inner selfcheck "$ZEOKEEL_SMOKE_OUT/self-check"
  if [ $? != 0 ]; then
    say ""
    say "FAIL e2e-desktop: the self-check did not hold (details above)"
    exit 1
  fi
  say "self-check: both controls behaved (sound → PASS, defective → FAIL)"
fi

step "run the gate inside Xvfb"
run_inner "$MODE" "$ZEOKEEL_SMOKE_OUT"
code=$?
if [ "$code" != 0 ]; then
  say ""
  say "results: ${ZEOKEEL_SMOKE_OUT#$ROOT/}"
fi
exit "$code"