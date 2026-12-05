#!/usr/bin/env python3
"""把 `tools/e2e/boot-trace.sh` 录下的首屏轨迹（trace.ndjson）压成性能基线要的几个数。

    python3 tools/perf/firstscreen.py <trace.ndjson> [-o out.json]

量的是「空 home 首屏」这段时间里浏览器真正发出的东西：

  • HTTP 请求数（按状态码/资源类型分组）与响应体总字节；
  • WebSocket（`/api/remote.mux`）的上/下行帧数与字节数；
  • 时间线：第一条请求、ws 打开、最后一条活动的时刻与跨度。

字节口径：
  • HTTP 用 dshrecord 记的 `resBytes`（服务端实际写出的响应体字节，压缩后如果没有压缩就是原字节）；
  • ws 帧用 `frame` 字段重新紧凑序列化后的长度（录制端把 JSON 帧解析后再落盘，
    重排键序会有几十字节的误差，量级不受影响）。非 JSON 帧（二进制）由录制端写成
    `<n bytes type>`，这里从 `text` 里抠出 n。

输出是给 tools/perf/report.py 汇总用的 JSON，不追求好看。
"""

import json
import sys
from collections import Counter


def frame_bytes(row):
    """一帧 ws 消息的字节数（近似，见模块文档）。"""
    frame = row.get("frame")
    if frame is not None:
        return len(json.dumps(frame, separators=(",", ":"), ensure_ascii=False).encode("utf-8"))
    text = row.get("text") or ""
    # 录制端对二进制/非 JSON 帧写的是 "<123 bytes websocket.MessageBinary>"。
    if text.startswith("<") and " bytes " in text:
        try:
            return int(text[1 : text.index(" bytes ")])
        except ValueError:
            return 0
    return len(text.encode("utf-8"))


def res_kind(row):
    """把一个响应归到大类：html / css / js / wasm / json / font / image / other。"""
    res_type = (row.get("resType") or "").split(";")[0].strip().lower()
    path = (row.get("path") or "").split("?")[0]
    if "text/html" in res_type:
        return "html"
    if "text/css" in res_type:
        return "css"
    if "javascript" in res_type or "ecmascript" in res_type:
        return "js"
    if "wasm" in res_type:
        return "wasm"
    if "json" in res_type:
        return "json"
    if res_type.startswith("font/") or "woff" in res_type:
        return "font"
    if res_type.startswith("image/"):
        return "image"
    suffix = path.rsplit(".", 1)[-1].lower()
    return {
        "js": "js",
        "mjs": "js",
        "css": "css",
        "html": "html",
        "wasm": "wasm",
        "json": "json",
        "woff": "font",
        "woff2": "font",
        "png": "image",
        "svg": "image",
        "ico": "image",
    }.get(suffix, "other")


def main(argv):
    if len(argv) < 2:
        print(__doc__.strip().splitlines()[0], file=sys.stderr)
        print("用法：firstscreen.py <trace.ndjson> [-o out.json]", file=sys.stderr)
        return 2
    source = argv[1]
    out = None
    if "-o" in argv:
        out = argv[argv.index("-o") + 1]

    rows = []
    with open(source, encoding="utf-8") as handle:
        for line in handle:
            line = line.strip()
            if line:
                rows.append(json.loads(line))

    http = [row for row in rows if row.get("kind") == "http"]
    ws_open = [row for row in rows if row.get("kind") == "ws-open"]
    ws_down = [row for row in rows if row.get("kind") == "ws-frame" and row.get("dir") == "down"]
    ws_up = [row for row in rows if row.get("kind") == "ws-frame" and row.get("dir") == "up"]

    by_kind = Counter()
    bytes_by_kind = Counter()
    by_status = Counter()
    per_path = []
    for row in http:
        kind = res_kind(row)
        size = int(row.get("resBytes") or 0)
        by_kind[kind] += 1
        bytes_by_kind[kind] += size
        by_status[str(row.get("status"))] += 1
        per_path.append({"path": (row.get("path") or "").split("?")[0], "status": row.get("status"), "bytes": size, "kind": kind})

    # 时间线：取第一条与最后一条记录的时刻（录制端用 RFC3339 纳秒）。
    times = [row.get("time") for row in rows if row.get("time")]
    first = times[0] if times else None
    last = times[-1] if times else None
    span_ms = None
    if first and last:
        from datetime import datetime

        def parse(value):
            # 兼容 "2026-12-03T16:21:05.373278947Z"（9 位小数）。
            head, _, rest = value.partition(".")
            if not rest:
                return datetime.strptime(head.rstrip("Z"), "%Y-%m-%dT%H:%M:%S")
            fraction, _, zone = rest.partition("Z")
            base = datetime.strptime(head, "%Y-%m-%dT%H:%M:%S")
            return base.replace(microsecond=int((fraction + "000000")[:6]))

        span_ms = round((parse(last) - parse(first)).total_seconds() * 1000, 1)

    def ts(value):
        return value

    first_ws = ws_open[0]["time"] if ws_open else None
    result = {
        "metric": "first-screen",
        "trace": source,
        "requests": {
            "total": len(http),
            "byStatus": dict(by_status),
            "byKind": dict(by_kind),
        },
        "bytes": {
            "total": sum(bytes_by_kind.values()),
            "byKind": dict(bytes_by_kind),
        },
        "websocket": {
            "connections": len(ws_open),
            "framesUp": len(ws_up),
            "bytesUp": sum(frame_bytes(row) for row in ws_up),
            "framesDown": len(ws_down),
            "bytesDown": sum(frame_bytes(row) for row in ws_down),
            "firstOpenAt": first_ws,
        },
        "timeline": {"firstAt": ts(first), "firstWSOpenAt": ts(first_ws), "lastAt": ts(last), "spanMs": span_ms},
        "largest": sorted(per_path, key=lambda item: item["bytes"], reverse=True)[:8],
    }
    text = json.dumps(result, indent=2, ensure_ascii=False)
    if out:
        with open(out, "w", encoding="utf-8") as handle:
            handle.write(text + "\n")
    print(text)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))