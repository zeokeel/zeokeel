#!/usr/bin/env bash
# 在 Xvfb 里真跑桌面壳（`bin/zeokeel-desktop`），截图 X root，并打印壳文档源地址，
# 以便再把**同一个文档**交给 tools/desktop-probe/webkit-probe.sh 或 Chromium 复看。
#
#   bash tools/desktop-probe/shell-under-xvfb.sh <tag> [wait-seconds] [hold-seconds]
#
# 产物在 .local/desktop-probe/<tag>/：app.log、root.png、shell-port.txt、home/。
# 脚本截完图后**保持壳运行** hold-seconds 秒（默认 600），期间可以用另一个终端
# `bash tools/desktop-probe/webkit-probe.sh http://127.0.0.1:<port>/ out.png` 复看同一份文档。
# 有 openbox 时装上窗口管理器：不带 WM 也能渲染，但截图里没有标题栏与菜单栏，
# 与用户看到的窗口不一致。
set -eu
cd "$(dirname "$0")/../.."
tag=${1:?usage: shell-under-xvfb.sh <tag> [wait-seconds] [hold-seconds]}
wait_s=${2:-45}
hold_s=${3:-600}
out=.local/desktop-probe/$tag
rm -rf "$out"; mkdir -p "$out/home" "$out/tmp"

exec xvfb-run -a -s "-screen 0 1400x900x24" bash -s "$wait_s" "$hold_s" "$(cd "$out" && pwd)" <<'INNER'
set -u
wait_s=$1; hold_s=$2; out=$3
export HOME=/data/zeokeel/.local/home
export ZEOKEEL_HOME=$out/home XDG_CACHE_HOME=$out/home/.cache TMPDIR=$out/tmp
export LIBGL_ALWAYS_SOFTWARE=1
command -v openbox >/dev/null && { openbox --sm-disable & sleep 1; }
/data/zeokeel/bin/zeokeel-desktop > "$out/app.log" 2>&1 &
sleep "$wait_s"
import -window root "$out/root.png" && echo "screenshot: $out/root.png"
for port in $(ss -tlnp 2>/dev/null | grep '[z]eokeel-desktop' | grep -o '127\.0\.0\.1:[0-9]*' | cut -d: -f2); do
  if curl -s -m 5 "http://127.0.0.1:$port/" | grep -q "<title>ZeoKeel</title>"; then
    echo "$port" > "$out/shell-port.txt"
    echo "shell document origin: http://127.0.0.1:$port/"
  fi
done
echo "app log: $out/app.log"
echo "holding the shell for ${hold_s}s (kill this job to stop it)"
sleep "$hold_s"
INNER