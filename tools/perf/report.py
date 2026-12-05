#!/usr/bin/env python3
"""把 baseline.sh 各步的 JSON 合成一份 results.json + 一张人类可读的表。

    python3 tools/perf/report.py <dir> [-o results.json]

`<dir>` 里认识这些文件（缺了就在表里标 n/a，不会瞎猜）：

  facts.json        环境事实（CPU/内存/OS/go/node/git，由 baseline.sh 写）
  build.json        二进制大小与 `make build` 耗时（baseline.sh 写）
  cold-zk.json      ZeoKeel 冷启动 10 次（measure.mjs cold）
  cold-dsh.json     已发布 DSH 冷启动 10 次（measure.mjs cold --kind dsh）
  session.json      1000 条事件的会话 + 单轮对话延迟 + RSS（measure.mjs session）
  rpc.json          session/list / session/events / session/search 延迟（measure.mjs rpc）
  probe.json        默认 profile 对 session/search 的回答（measure.mjs probe）
  query.json        进程内 sessionQuery 引擎耗时（tools/perf/querybench）
  firstscreen.json  首屏请求数/字节（tools/perf/firstscreen.py）

统计口径全在 measure.mjs 里定：median 为中位数，p90 为 nearest-rank（n=10 时即第 9 个值）。
本脚本只做汇总与排版，不重算、不修饰、不挑数据。
"""

import json
import os
import sys


def load(directory, name):
    path = os.path.join(directory, name)
    if not os.path.exists(path):
        return None
    with open(path, encoding="utf-8") as handle:
        return json.load(handle)


def fmt_ms(value):
    if value is None:
        return "n/a"
    return f"{value:,.1f}"


def fmt_kb(value):
    if value is None:
        return "n/a"
    return f"{value:,.0f}"


def fmt_mb(kb):
    if kb is None:
        return "n/a"
    return f"{kb / 1024:,.1f} MiB"


def stat_line(stats, key="apiMs"):
    if not stats or not stats.get(key):
        return "n/a", "n/a", "n/a"
    entry = stats[key]
    return fmt_ms(entry.get("median")), fmt_ms(entry.get("p90")), str(entry.get("n"))


def table(headers, rows):
    widths = [len(header) for header in headers]
    for row in rows:
        for index, cell in enumerate(row):
            widths[index] = max(widths[index], len(str(cell)))

    def line(cells):
        return "| " + " | ".join(str(cell).ljust(widths[index]) for index, cell in enumerate(cells)) + " |"

    output = [line(headers), "|" + "|".join("-" * (width + 2) for width in widths) + "|"]
    output.extend(line(row) for row in rows)
    return "\n".join(output)


def main(argv):
    directory = argv[1] if len(argv) > 1 else "."
    out = argv[argv.index("-o") + 1] if "-o" in argv else os.path.join(directory, "results.json")

    facts = load(directory, "facts.json") or {}
    build = load(directory, "build.json") or {}
    cold_zk = load(directory, "cold-zk.json")
    cold_dsh = load(directory, "cold-dsh.json")
    session = load(directory, "session.json")
    rpc = load(directory, "rpc.json")
    probe = load(directory, "probe.json")
    query = load(directory, "query.json")
    firstscreen = load(directory, "firstscreen.json")

    print("## 环境")
    env_rows = [
        ["CPU", facts.get("cpuModel", "n/a")],
        ["核心数", facts.get("cpuCount", "n/a")],
        ["内存", f"{facts.get('totalMemKb', 0) / 1024 / 1024:,.1f} GiB" if facts.get("totalMemKb") else "n/a"],
        ["OS / 内核", f"{facts.get('os', 'n/a')} / {facts.get('kernel', 'n/a')}"],
        ["go / node", f"{facts.get('go', 'n/a')} / {facts.get('node', 'n/a')}"],
        ["git", f"{facts.get('gitRev', 'n/a')}{'（有未提交改动）' if facts.get('gitDirty') else ''}"],
        ["构建", f"{facts.get('buildFlags', 'n/a')}"],
        ["测量时刻", facts.get("measuredAt", "n/a")],
    ]
    print(table(["项", "值"], env_rows))

    print("\n## 1. 冷启动到可交互（空 HOME，10 次）")
    rows = []
    for label, data in (("ZeoKeel (Go)", cold_zk), ("已发布 DSH (node)", cold_dsh)):
        if not data:
            rows.append([label, "n/a", "n/a", "n/a", "n/a", "n/a"])
            continue
        stats = data.get("stats", {})
        url = stats.get("urlMs") or {}
        api = stats.get("apiMs") or {}
        rss = stats.get("rssMedianKb") or {}
        rows.append([
            label,
            fmt_ms(url.get("median")),
            fmt_ms(api.get("median")),
            fmt_ms(api.get("p90")),
            fmt_mb(rss.get("median")),
            str(data.get("runs", "n/a")),
        ])
    print(table(["宿主", "打印 URL 中位 ms", "可交互 中位 ms", "可交互 p90 ms", "空闲 RSS 中位", "n"], rows))
    for label, data in (("ZeoKeel", cold_zk), ("DSH", cold_dsh)):
        if data and data.get("notes"):
            print(f"\n{label} 原始样本（ms，url / api）：")
            for sample in data.get("samples", []):
                print(f"  #{sample['run']}: {sample.get('urlMs')} / {sample.get('apiMs')}  rss={sample.get('rssMedianKb')}kB")

    if firstscreen:
        print("\n## 2. 首屏（空 HOME，真实 Chromium，经 tools/dshrecord 反代录制）")
        requests = firstscreen.get("requests", {})
        sizes = firstscreen.get("bytes", {})
        websocket = firstscreen.get("websocket", {})
        rows = [
            ["HTTP 请求数", requests.get("total", "n/a")],
            ["HTTP 响应体（明文合计）", f"{sizes.get('total', 0) / 1024 / 1024:,.2f} MiB"],
            ["其中 JS", f"{sizes.get('byKind', {}).get('js', 0) / 1024 / 1024:,.2f} MiB"],
            ["其中 HTML/CSS", f"{(sizes.get('byKind', {}).get('html', 0) + sizes.get('byKind', {}).get('css', 0)) / 1024:,.1f} KiB"],
            ["ws 下行帧", f"{websocket.get('framesDown', 'n/a')} 帧 / {websocket.get('bytesDown', 0) / 1024:,.1f} KiB"],
            ["ws 上行帧", f"{websocket.get('framesUp', 'n/a')} 帧 / {websocket.get('bytesUp', 0) / 1024:,.1f} KiB"],
            ["轨迹跨度", f"{firstscreen.get('timeline', {}).get('spanMs', 'n/a')} ms"],
        ]
        print(table(["项", "值"], rows))
        print("\n最大的几个响应：")
        print(table(["path", "kind", "bytes"], [[item["path"][:60], item["kind"], f"{item['bytes']:,}"] for item in firstscreen.get("largest", [])[:5]]))

    if session:
        print("\n## 3. 内存（RSS）")
        rss = session.get("rss", {})
        idle = rss.get("idle", {})
        opened = rss.get("afterOpenSession", {})
        fixture = session.get("fixture", {})
        rows = [
            ["空闲（启动后 3s 窗口）", fmt_mb(idle.get("treeMedianKb")), fmt_mb(idle.get("hwmSelfKb"))],
            [f"打开 {fixture.get('events', 'n/a')} 条事件的会话后", fmt_mb(opened.get("treeMedianKb")), fmt_mb(opened.get("hwmSelfKb"))],
            ["差值", fmt_mb(rss.get("deltaMedianKb")), fmt_mb(rss.get("deltaPeakKb"))],
        ]
        print(table(["状态", "RSS 中位", "宿主峰值 VmHWM"], rows))
        print(f"\n（同一宿主进程；会话整段事件响应体 {fixture.get('eventsPageBytes', 0) / 1024:,.0f} KiB。"
              f"中位为窗口中位数，峰值为 VmHWM——峰值不随会话内容回落，差值比瞬时值更能说明「会话带来的内存」。）")

    if rpc:
        fixture_events = (session or {}).get("fixture", {}).get("events", "n/a")
        print(f"\n## 4. {fixture_events} 条事件会话上的 RPC 延迟")
        cold = rpc.get("cold", {})
        warm = rpc.get("warm", {})
        rows = []
        for label, key in (("session/list", "list"), ("session/events (maxMessages=5000)", "events"), ("session/search", "search")):
            cold_value = cold.get(key) or cold.get("searchFirst" if key == "search" else key)
            warm_entry = warm.get(key) or {}
            stats = warm_entry.get("stats") or {}
            rows.append([
                label,
                fmt_ms(cold_value.get("ms")) if cold_value else "n/a",
                fmt_ms(stats.get("median")),
                fmt_ms(stats.get("p90")),
                f"{warm_entry.get('bytes', 0) / 1024:,.0f} KiB" if warm_entry.get("bytes") else "n/a",
            ])
        print(table(["RPC", "冷（本进程首次）ms", "暖 中位 ms", "暖 p90 ms", "响应体"], rows))
        if cold.get("searchSecond"):
            print(f"\n第二次搜索（索引已建好）：{fmt_ms(cold['searchSecond']['ms'])} ms；"
                  f"配置 {rpc.get('searchConfig', {}).get('openAt', 'n/a')}（默认 profile 是 never，见 probe.json）")
        print(f"会话：{rpc.get('sessionId')}；顺序：{' → '.join(rpc.get('order', []))}")

    if query:
        print("\n## 5. sessionQuery 引擎耗时（进程内，不经 gateway）")
        groups = {}
        for sample in query.get("samples", []):
            if sample.get("failure"):
                continue
            groups.setdefault((sample["stage"], sample["action"]), []).append(sample["ms"])
        rows = []
        for action in ("listSessions", "readSession", "listEvents", "readSurface", "searchSessions", "searchEvents"):
            for stage in ("cold", "warm"):
                values = sorted(groups.get((stage, action), []))
                if not values:
                    continue
                median = values[(len(values) - 1) // 2]
                rank = min(len(values) - 1, max(0, int(len(values) * 0.9 + 0.9999) - 1))
                rows.append([action, stage, fmt_ms(median), fmt_ms(values[rank]), str(len(values))])
        print(table(["调用", "阶段", "中位 ms", "p90 ms", "n"], rows))
        print(f"\n会话库 {query.get('sessionsRoot')}；{query.get('sessions')} 个会话 / 目标会话 {query.get('events')} 条事件")

    if session:
        print("\n## 6. 单轮对话端到端（假模型，用户发出 → turn/end）")
        single = session.get("singleTurn", {})
        stats = single.get("turnEndStats") or {}
        ack = single.get("promptAckStats") or {}
        rows = [
            ["干净进程 · turn/end 全链路", fmt_ms(stats.get("median")), fmt_ms(stats.get("p90")), str(stats.get("n", "n/a"))],
            ["干净进程 · session/prompt 受理（HTTP 返回）", fmt_ms(ack.get("median")), fmt_ms(ack.get("p90")), str(ack.get("n", "n/a"))],
        ]
        long_session = session.get("longSessionTurn") or {}
        head = long_session.get("headStats") or {}
        tail = long_session.get("tailStats") or {}
        # 轮数太少时「前 10 轮」和「最后 10 轮」是同一批样本，报了会误导，直接不报。
        comparable = int(long_session.get("turnsTotal") or 0) >= 20
        if head and comparable:
            rows.append([f"长会话早期（前 10 轮，共 {long_session.get('turnsTotal')} 轮）", fmt_ms(head.get("median")), fmt_ms(head.get("p90")), str(head.get("n"))])
        if tail and comparable:
            rows.append(["长会话末期（最后 10 轮）", fmt_ms(tail.get("median")), fmt_ms(tail.get("p90")), str(tail.get("n"))])
        print(table(["口径", "中位 ms", "p90 ms", "n"], rows))
        print(f"\n预热轮（含标题生成）{fmt_ms(single.get('warmupMs'))} ms；模型：{session.get('model', {}).get('kind', 'n/a')}，"
              f"chunk 延迟 {session.get('model', {}).get('chunkDelayMs', 'n/a')} ms")

    if build:
        print("\n## 7. 二进制与构建")
        build_value = "跳过（--skip-build）" if build.get("skipped") else f"{build.get('buildMs', 0) / 1000:,.1f} s"
        rows = [
            ["bin/zeokeel", f"{build.get('binaryBytes', 0) / 1024 / 1024:,.1f} MiB"],
            ["make build（删掉旧产物后重跑）", build_value],
            ["其中链接/编译缓存", build.get("cacheNote", "n/a")],
        ]
        print(table(["项", "值"], rows))

    if probe:
        print("\n## 8. 默认 profile 的内容搜索（对照组）")
        search = probe.get("search", {})
        print(f"session/search 返回 ok={search.get('ok')}，耗时 {fmt_ms(search.get('ms'))} ms")
        if search.get("error"):
            print(f"产品原文：{search['error'][:300]}")

    print("\n## 会随负载抖动的指标")
    print("- 冷启动与 RSS：受机器上并发进程、页缓存温度影响最大；同一台机器空载重跑可复现到 ±5%，有编译/其他宿主在跑时能翻倍。")
    print("- session/search 首次调用：含派生索引建库，成本随会话数×事件数线性增长；之后是稳态。")
    print("- 单轮对话：假模型是零延迟的，剩下的全是宿主编排 + 事件落盘；真实模型下这一项由模型主导。")
    print("- 首屏字节：录制代理强制不要压缩（Accept-Encoding 被删），所以报的是明文；真实浏览器走 gzip 后更小。")

    merged = {
        "environment": facts,
        "build": build,
        "coldStart": {"zeokeel": cold_zk, "dsh": cold_dsh},
        "firstScreen": firstscreen,
        "memory": session.get("rss") if session else None,
        "sessionFixture": session.get("fixture") if session else None,
        "rpc": rpc,
        "sessionQuery": query,
        "singleTurn": session.get("singleTurn") if session else None,
        "defaultProfileSearch": probe,
    }
    with open(out, "w", encoding="utf-8") as handle:
        json.dump(merged, handle, indent=2, ensure_ascii=False)
        handle.write("\n")
    print(f"\n原始汇总：{out}")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))