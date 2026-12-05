#!/usr/bin/env bash
# 用 WebKitGTK 4.1 加载一个 URL，打印**页面控制台错误**、失败请求与一份 DOM 摘要，
# 并落一张 PNG。桌面壳白屏/花屏时，这是拿到 web 进程侧证据的最短路径：
# WebKitGTK 2.40 之后 `WebKitWebView::console-message` 只对 web extension 开放，
# 宿主进程拿不到，所以这里用「document-start 注入脚本 + 结束后求值」的办法取回。
#
#   bash tools/desktop-probe/webkit-probe.sh <url> <out.png> [wait-seconds]
#
# 需要：gcc、pkg-config、webkit2gtk-4.1、javascriptcoregtk-4.1、gtk+-3.0、xvfb-run。
# 证据口径：
#   · [console:*]                —— 页面控制台原文（JS 异常、CSP 违规、资源失败）
#   · [load-failed]              —— 主文档加载失败
#   · [report] {...}             —— title / elements / bigBoxes / errors / resources
#                                   bigBoxes 为 0 且 elements 很少 = 前端没起来（白屏）
set -eu
cd "$(dirname "$0")/../.."
url=${1:?usage: webkit-probe.sh <url> <out.png> [wait-seconds]}
out=${2:?usage: webkit-probe.sh <url> <out.png> [wait-seconds]}
wait_s=${3:-30}
tmp=${TMPDIR:-/tmp}
bin=$tmp/zeokeel-desktop-probe

gcc -O1 -o "$bin" tools/desktop-probe/probe.c \
  $(pkg-config --cflags --libs webkit2gtk-4.1 javascriptcoregtk-4.1 gtk+-3.0)

mkdir -p "$(dirname "$out")"
out=$(cd "$(dirname "$out")" && pwd)/$(basename "$out")
exec xvfb-run -a -s "-screen 0 1400x900x24" \
  env WEBKIT_DISABLE_COMPOSITING_MODE=1 LIBGL_ALWAYS_SOFTWARE=1 \
  "$bin" "$url" "$wait_s" "$out"