#!/usr/bin/env bash
# 录制一份「空 home 首屏」轨迹（HANDOFF §4 的首屏轨迹比对流程）。
#
#   bash tools/e2e/boot-trace.sh zk  <输出目录>   # 录 ZeoKeel（bin/zeokeel）
#   bash tools/e2e/boot-trace.sh dsh <输出目录>   # 录 DSH 参考实现（已发布的 npm 包）
#
# 做法：空 HOME（ZEOKEEL_HOME/DSH_HOME 指向本次目录）起宿主 → tools/dshrecord 挡在前面当
# 录制代理 → tools/e2e/drive.mjs 用真实 Chromium 打开并等界面稳定 → 落盘 <输出目录>/trace.ndjson。
# 之后用 tools/e2e/compare-boot.py 与 testdata/dsh/boot-empty-home.ndjson 比对。
#
# 环境变量：WAIT（drive.mjs 等待秒数，默认 12）、PLAYWRIGHT、PLAYWRIGHT_BROWSERS_PATH、
#           ZEOKEEL_BIN（zk 用，默认 bin/zeokeel）、DSH_BIN（dsh 用，默认已发布的 npm bin.js）。
set -eu
cd "$(dirname "$0")/../.."

kind=${1:?usage: boot-trace.sh <zk|dsh> <out-dir>}
out=${2:?usage: boot-trace.sh <zk|dsh> <out-dir>}
wait_s=${WAIT:-12}
mkdir -p "$out/home" "$out/tmp"
out=$(cd "$out" && pwd)
export TMPDIR="$out/tmp" XDG_CACHE_HOME="$out/home/.cache"
case "$kind" in
  zk)  bin=${ZEOKEEL_BIN:-bin/zeokeel}; home_var=ZEOKEEL_HOME ;;
  dsh) bin=${DSH_BIN:-frontend/node_modules/@deepseek-ai/dsh/lib/bin.js}; home_var=DSH_HOME ;;
  *)   echo "boot-trace: unknown host '$kind' (want zk|dsh)" >&2; exit 2 ;;
esac

free_port() { python3 -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1]);s.close()'; }
host_port=$(free_port)
record_port=$(free_port)

if [ "$kind" = dsh ]; then
  env HOME="$out/home" "$home_var=$out/home" node "$bin" web --no-open --host 127.0.0.1 --port "$host_port" \
    > "$out/host.log" 2>&1 &
else
  env HOME="$out/home" "$home_var=$out/home" "$bin" web --no-open --port "$host_port" \
    > "$out/host.log" 2>&1 &
fi
host_pid=$!
record_pid=
cleanup() {
  [ -n "$record_pid" ] && kill "$record_pid" 2>/dev/null || true
  kill "$host_pid" 2>/dev/null || true
  wait 2>/dev/null || true
}
trap cleanup EXIT

url=
for _ in $(seq 1 1200); do
  url=$(grep -o "http://127.0.0.1:[0-9]*/?token=[A-Za-z0-9_-]*" "$out/host.log" | head -1 || true)
  [ -n "$url" ] && break
  if ! kill -0 "$host_pid" 2>/dev/null; then echo "boot-trace: host exited during boot" >&2; tail -40 "$out/host.log" >&2; exit 1; fi
  sleep 0.1
done
if [ -z "$url" ]; then echo "boot-trace: host never printed a login URL" >&2; tail -40 "$out/host.log" >&2; exit 1; fi
token=${url#*token=}

# 先编译再直接起：`go run … &` 的 $! 是 go 命令本身，kill 它不会杀掉真正监听端口的子进程，
# 每跑一次就泄漏一个 dshrecord（曾累计上百个）。
env GOTMPDIR=${GOTMPDIR:-/root/.cache/zeokeel-tmp} TMPDIR=${GOTMPDIR:-/root/.cache/zeokeel-tmp} \
  go build -o "$out/dshrecord" ./tools/dshrecord
"$out/dshrecord" -upstream "http://127.0.0.1:$host_port" -listen "127.0.0.1:$record_port" \
  -out "$out/trace.ndjson" > "$out/record.log" 2>&1 &
record_pid=$!
for _ in $(seq 1 600); do
  grep -q "writing" "$out/record.log" 2>/dev/null && break
  sleep 0.1
done

PLAYWRIGHT=${PLAYWRIGHT:-/root/.cache/zeokeel-scratch/pw/node_modules/playwright} \
PLAYWRIGHT_BROWSERS_PATH=${PLAYWRIGHT_BROWSERS_PATH:-/root/.cache/zeokeel-scratch/pw/browsers} \
  node tools/e2e/drive.mjs "http://127.0.0.1:$record_port/?token=$token" "$out/boot.png" "$wait_s" \
  > "$out/drive.log" 2>&1 || { echo "boot-trace: drive.mjs failed" >&2; tail -20 "$out/drive.log" >&2; exit 1; }

sleep 1
echo "boot-trace: $kind → $out/trace.ndjson ($(wc -l < "$out/trace.ndjson") 行)"