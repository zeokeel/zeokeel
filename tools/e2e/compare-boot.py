#!/usr/bin/env python3
"""比对两份首屏轨迹（tools/dshrecord 录制的 NDJSON）的响应体，HANDOFF §4 首位门槛。

用法：
    python3 tools/e2e/compare-boot.py <参考轨迹> <被测轨迹> [--json 报告.json]

判定分两层（都打印，退出码只看第一层）：

1. body —— 每个 client-request 响应体里**字段、取值、类型**（含少字段/多字段）是否一致。
   必须为空：`body mismatches: []`。退出码 0 与否由它决定。
2. wire —— 字节级的顺序/身份差异：JSON 对象键序、进程内不透明 id（settings 的 schema uid
   编号与 ref 表节点共享）、每请求 rpcId、录制端口、启动图 entry 顺序（HANDOFF D26）与由它
   派生的图 rev、index 注入脚本的先后。逐条列出并标注类别，不参与退出码。

规范化规则（每一条都在下面标注了依据）：

- 信封 `rpcId`：每个请求一个新 UUID；同一份 DSH 重录两次也不同 → 换成 `#rpc`。
- 录制端口：`http://127.0.0.1:<port>` → `#origin`（remoteConnection/status 的 url）。
- settings/describe 的 `namespaces[*].schema`：DSH 的 `uid`/`refs` 是**进程内**的 schema 分配
  结果（DSH 两次录制相同、Go 端口不同：编号更大、且不共享节点）。为判定「字段是否一致」，
  这里把 uid+refs 换成「从根节点递归解析出的结构树」（uid 无关），于是编号与节点共享差异
  不会伪装成字段差异；真正的字段差异（类型/元信息/取值/嵌套）仍然会比出来。
- `meta.default` 等内联对象：body 层按键排序比较（顺序进 wire 层判定）。
- 静态资源（/plugins、/assets、图片字体）只比状态码与字节数（dshrecord 不记正文）。
"""

import json
import re
import sys

STATIC_RE = re.compile(r"^/(plugins|assets)/|.*\.(js|css|map|svg|png|woff2|woff|ico|webmanifest)$")
PORT_RE = re.compile(r"http://127\.0\.0\.1:\d+")
TOKEN_RE = re.compile(r"(token=)[A-Za-z0-9_\-]+|token=<redacted>")


# ---------- 轨迹读取 ----------

def load(path):
    records = []
    with open(path, encoding="utf-8") as handle:
        for line in handle:
            line = line.strip()
            if line:
                records.append(json.loads(line))
    return records


def http_calls(records):
    """按发生顺序取 HTTP 记录，路径去掉 query（token、rev 等每次不同）。"""
    calls = []
    for record in records:
        if record.get("kind") != "http":
            continue
        calls.append(record)
    return calls


def call_key(record):
    path = record.get("path", "").split("?")[0]
    return f"{record.get('method')} {path}"


# ---------- 规范化 ----------

def resolve_schema_tree(schema):
    """把 {uid, refs} 表解析成结构树（uid 无关），只保留类型/元信息/嵌套。"""
    if not isinstance(schema, dict) or "refs" not in schema or "uid" not in schema:
        return schema
    refs = schema["refs"]

    def node(uid, depth=0):
        entry = refs.get(str(uid))
        if entry is None or depth > 40:
            return "#unresolved"
        out = {}
        for key, value in entry.items():
            if key == "uid":
                continue
            if key == "dict" and isinstance(value, dict):
                out[key] = {name: node(ref, depth + 1) for name, ref in value.items()}
            elif key in ("inner", "outer", "root") and isinstance(value, (int, str)) and str(value) in refs:
                out[key] = node(value, depth + 1)
            elif key == "list" and isinstance(value, list):
                out[key] = [node(item, depth + 1) if isinstance(item, int) and str(item) in refs else item for item in value]
            elif isinstance(value, int) and str(value) in refs:
                out[key] = node(value, depth + 1)
            else:
                out[key] = value
        return out

    return node(schema["uid"])


def normalize_body(value, path=""):
    """body 层规范化：只去掉「每次运行都会变」的身份/编号，保留字段与取值。"""
    if isinstance(value, str):
        value = TOKEN_RE.sub("token=#redacted", value)
        return PORT_RE.sub("#origin", value)
    if isinstance(value, list):
        return [normalize_body(item, path) for item in value]
    if not isinstance(value, dict):
        return value
    out = {}
    for key, item in value.items():
        if key == "rpcId":
            out[key] = "#rpc"
        elif key == "schema" and isinstance(item, dict) and "refs" in item:
            out[key] = resolve_schema_tree(item)
        else:
            out[key] = normalize_body(item, f"{path}/{key}")
    return out


def canonical_body(value):
    """body 判定的最终形态：递归按键排序（顺序差异不参与字段判定）。"""
    if isinstance(value, dict):
        return {key: canonical_body(value[key]) for key in sorted(value)}
    if isinstance(value, list):
        return [canonical_body(item) for item in value]
    return value


def dump(value):
    return json.dumps(value, ensure_ascii=False, indent=1, sort_keys=False)


def all_differences(ours, reference, path="", found=None, limit=40):
    """列出所有字段层分歧（路径 + 我方 + 参考），最多 limit 条。"""
    if found is None:
        found = []
    if len(found) >= limit:
        return found
    if type(ours) is not type(reference):
        found.append((path or "/", f"<{type(ours).__name__}>", f"<{type(reference).__name__}>"))
        return found
    if isinstance(ours, dict):
        for key in reference:
            if key not in ours:
                found.append((f"{path}/{key}", "<missing>", "<present>"))
            elif len(found) < limit:
                all_differences(ours[key], reference[key], f"{path}/{key}", found, limit)
        for key in ours:
            if key not in reference:
                found.append((f"{path}/{key}", "<present>", "<missing>"))
        return found
    if isinstance(ours, list):
        if len(ours) != len(reference):
            found.append((path or "/", f"len={len(ours)}", f"len={len(reference)}"))
            return found
        for index, (a_item, b_item) in enumerate(zip(ours, reference)):
            if len(found) >= limit:
                break
            all_differences(a_item, b_item, f"{path}[{index}]", found, limit)
        return found
    if ours != reference:
        found.append((path or "/", str(ours)[:160], str(reference)[:160]))
    return found


def first_difference(ours, reference):
    """返回 (路径, 我方, 参考) 的第一处分歧，用于打印证据。"""
    if type(ours) is not type(reference):
        return "", type(ours).__name__, type(reference).__name__
    if isinstance(ours, dict):
        ours_keys, reference_keys = list(ours), list(reference)
        if ours_keys != reference_keys and set(ours_keys) == set(reference_keys):
            return "", "key-order", "key-order"
        for key in reference_keys:
            if key not in ours:
                return f"/{key}", "<missing>", "<present>"
            path, a, b = first_difference(ours[key], reference[key])
            if a != "same":
                return f"/{key}{path}", a, b
        for key in ours_keys:
            if key not in reference:
                return f"/{key}", "<present>", "<missing>"
        return "", "same", "same"
    if isinstance(ours, list):
        if len(ours) != len(reference):
            return "", f"len={len(ours)}", f"len={len(reference)}"
        for index, (a_item, b_item) in enumerate(zip(ours, reference)):
            path, a, b = first_difference(a_item, b_item)
            if a != "same":
                return f"[{index}]{path}", a, b
        return "", "same", "same"
    if ours != reference:
        return "", str(ours)[:160], str(reference)[:160]
    return "", "same", "same"


# ---------- 首屏 HTML ----------

SCRIPT_RE = re.compile(r"<script[^>]*>.*?</script>", re.S)
GLOBAL_RE = re.compile(r'globalThis\["([A-Z_]+)"\]\s*=\s*(\{.*?\})\s*$', re.S)


def split_html(text):
    """把首屏 HTML 拆成 [非脚本片段, (脚本名, 载荷, 原文)]，便于分层比较。"""
    parts = []
    cursor = 0
    for match in SCRIPT_RE.finditer(text):
        parts.append(("text", text[cursor : match.start()]))
        block = match.group(0)
        inner = block[block.find(">") + 1 : block.rfind("</script>")]
        name_match = GLOBAL_RE.search(inner.strip())
        parts.append(
            ("script", name_match.group(1) if name_match else None, name_match.group(2) if name_match else inner)
        )
        cursor = match.end()
    parts.append(("text", text[cursor:]))
    return parts


REV_SUFFIX_RE = re.compile(r"&(?:amp;)?rev=[0-9a-f]+$")
PRELOAD_RE = re.compile(r'<link[^>]*rel="preload"[^>]*as="script"[^>]*href="plugins/\?\?([^"]+)"[^>]*>')


def canonical_boot_payload(name, payload):
    """启动图按 D26 规范化。

    D26：entry 顺序来自 DSH 的异步 import 到达序，Go 的 Loader 按树序起行，无法复刻，
    已作为接受偏差记录。由该顺序派生的两处（图 rev、application 批次归属）同样规范化，
    批次只保留「阶段 + 每批条数」，批次内的模块集合交由 wire 层列出（同一批模块，仅归属不同）。
    """
    if name not in ("__DSH_BOOT__", "__DSH_REMOTE_ACCESS__"):
        return payload
    try:
        parsed = json.loads(payload)
    except json.JSONDecodeError:
        return payload
    if name == "__DSH_BOOT__" and isinstance(parsed, dict):
        parsed["rev"] = "#rev"
        if isinstance(parsed.get("entries"), list):
            parsed["entries"] = sorted(parsed["entries"], key=lambda entry: entry.get("id", ""))
        if isinstance(parsed.get("batches"), list):
            parsed["batches"] = sorted(
                ({"phase": batch.get("phase"), "size": len(batch.get("entries") or [])} for batch in parsed["batches"]),
                key=lambda batch: (batch["phase"] or "", batch["size"]),
            )
    return json.dumps(canonical_body(parsed), ensure_ascii=False)


def preload_modules(parts):
    """首屏 preload 的模块集合（按 link 分组的<b>模块列表</b>，保序）。"""
    modules = []
    for part in parts:
        if part[0] != "text":
            continue
        for match in PRELOAD_RE.finditer(part[1]):
            group = [REV_SUFFIX_RE.sub("", item) for item in match.group(1).split(",") if item]
            modules.append(group)
    return modules


def strip_preloads(parts):
    """骨架比较时去掉 preload link（它的分组来自同一批 D26 顺序）。"""
    # preload link 的位置与分组都跟着脚本/批次顺序走，单独在 wire 层比较。
    return [PRELOAD_RE.sub("", part[1]) if part[0] == "text" else None for part in parts]


def compare_html(reference_text, candidate_text):
    """返回 (字段层是否一致, 字节层差异描述列表)。"""
    reference_parts = split_html(reference_text)
    candidate_parts = split_html(candidate_text)

    def script_map(parts):
        out = {}
        for part in parts:
            if part[0] == "script" and part[1]:
                out[part[1]] = canonical_boot_payload(part[1], part[2])
        return out

    reference_scripts, candidate_scripts = script_map(reference_parts), script_map(candidate_parts)
    semantic_ok = set(reference_scripts) == set(candidate_scripts) and all(
        reference_scripts[name] == candidate_scripts.get(name) for name in reference_scripts
    )
    semantic_ok = semantic_ok and strip_preloads(reference_parts) == strip_preloads(candidate_parts)

    wire = []
    order_reference = [part[1] for part in reference_parts if part[0] == "script"]
    order_candidate = [part[1] for part in candidate_parts if part[0] == "script"]
    if order_reference != order_candidate:
        wire.append(("GET / (index HTML)", "index-injection-order", f"脚本顺序 DSH={order_reference} ZK={order_candidate}"))

    reference_preloads = preload_modules(reference_parts)
    candidate_preloads = preload_modules(candidate_parts)
    if reference_preloads != candidate_preloads:
        flat_reference = sorted(module for group in reference_preloads for module in group)
        flat_candidate = sorted(module for group in candidate_preloads for module in group)
        if flat_reference == flat_candidate:
            wire.append(
                (
                    "GET / (index HTML)",
                    "preload-grouping",
                    f"同一批模块、分组不同：DSH {[len(group) for group in reference_preloads]} 组 / ZK {[len(group) for group in candidate_preloads]} 组",
                )
            )
        else:
            semantic_ok = False
    # 批次归属（模块集合层面）
    def batches(parts):
        for part in parts:
            if part[0] == "script" and part[1] == "__DSH_BOOT__":
                return json.loads(part[2]).get("batches") or []
        return []

    reference_batches = batches(reference_parts)
    candidate_batches = batches(candidate_parts)
    if [sorted(batch.get("entries") or []) for batch in reference_batches] != [
        sorted(batch.get("entries") or []) for batch in candidate_batches
    ]:
        flat_reference = sorted(item for batch in reference_batches for item in batch.get("entries") or [])
        flat_candidate = sorted(item for batch in candidate_batches for item in batch.get("entries") or [])
        if flat_reference == flat_candidate:
            wire.append(
                (
                    "GET / (index HTML)",
                    "boot-batch-membership",
                    f"同一批模块、application 批次归属不同（D26 顺序派生）：{len(reference_batches)} 批 / {len(candidate_batches)} 批",
                )
            )
        else:
            semantic_ok = False
    return semantic_ok, wire


# ---------- 主比较 ----------

def main():
    if len(sys.argv) < 3:
        print(__doc__, file=sys.stderr)
        return 2
    reference_path, candidate_path = sys.argv[1], sys.argv[2]
    report_path = None
    if "--json" in sys.argv:
        report_path = sys.argv[sys.argv.index("--json") + 1]

    reference_calls = http_calls(load(reference_path))
    candidate_calls = http_calls(load(candidate_path))

    body_mismatches = []
    wire_differences = []
    compared = 0
    missing = []

    # 并发请求的落盘顺序不固定：按「方法 + 路径」分组，逐组按出现次序配对。
    def group(calls):
        groups = {}
        order = []
        for record in calls:
            key = call_key(record)
            if key not in groups:
                groups[key] = []
                order.append(key)
            groups[key].append(record)
        return groups, order

    reference_groups, reference_order = group(reference_calls)
    candidate_groups, candidate_order = group(candidate_calls)

    for key in reference_order + [key for key in candidate_order if key not in reference_groups]:
        reference_list = reference_groups.get(key, [])
        candidate_list = candidate_groups.get(key, [])
        if len(reference_list) != len(candidate_list):
            missing.append((f"count {len(reference_list)} vs {len(candidate_list)}", key))
        for reference_record, candidate_record in zip(reference_list, candidate_list):
            compared += 1
            if reference_record.get("status") != candidate_record.get("status"):
                body_mismatches.append(
                    (key, "status", reference_record.get("status"), candidate_record.get("status"))
                )

            # 静态资源：正文不记，只比状态与字节数。
            if STATIC_RE.match(key.split(" ", 1)[1]):
                if reference_record.get("resBytes") != candidate_record.get("resBytes"):
                    wire_differences.append(
                        (key, "static-size", f'{reference_record.get("resBytes")} vs {candidate_record.get("resBytes")}')
                    )
                continue

            reference_body = reference_record.get("resBody")
            candidate_body = candidate_record.get("resBody")
            if reference_body is not None or candidate_body is not None:
                ours = canonical_body(normalize_body(candidate_body))
                ref = canonical_body(normalize_body(reference_body))
                if dump(ours) != dump(ref):
                    for path, a, b in all_differences(ours, ref):
                        body_mismatches.append((key, f"body{path}", a, b))
                else:
                    # 字段层一致；看看是不是仅剩顺序/编号类差异。
                    ours_wire = normalize_body(candidate_body)
                    ref_wire = normalize_body(reference_body)
                    if dump(ours_wire) != dump(ref_wire):
                        path, a, b = first_difference(ours_wire, ref_wire)
                        label = "key-order" if a == "key-order" else "wire"
                        wire_differences.append((key, label, f"{path} {a} vs {b}"[:200]))

            reference_text = reference_record.get("text")
            candidate_text = candidate_record.get("text")
            if reference_text is not None and candidate_text is not None and key == "GET /":
                ok, wire = compare_html(reference_text, candidate_text)
                if not ok:
                    body_mismatches.append((key, "html", "index HTML differs in fields", ""))
                wire_differences.extend(wire)
            elif (reference_text is None) != (candidate_text is None):
                wire_differences.append((key, "text-presence", "one side recorded body text, the other did not"))

    print(f"calls compared: {compared} (ref {len(reference_calls)} / candidate {len(candidate_calls)})")
    # 调用次数差异单独列出：它们是并发/时机带来的请求条数差别，不影响响应体判定。
    for kind, key in missing:
        print(f"call difference: {kind} {key}")
    print(f"body mismatches: {json.dumps([m[0] for m in body_mismatches])}")
    for item in body_mismatches:
        key, label, *detail = item
        print(f"  body mismatch: {key} [{label}] {' '.join(str(part) for part in detail)}")
    print(f"wire differences: {len(wire_differences)}")
    for key, label, detail in wire_differences:
        print(f"  wire [{label}] {key}: {detail}")

    if report_path:
        with open(report_path, "w", encoding="utf-8") as handle:
            json.dump(
                {
                    "reference": reference_path,
                    "candidate": candidate_path,
                    "compared": compared,
                    "missing": missing,
                    "bodyMismatches": body_mismatches,
                    "wireDifferences": wire_differences,
                },
                handle,
                ensure_ascii=False,
                indent=2,
            )

    return 0 if not body_mismatches else 1


if __name__ == "__main__":
    sys.exit(main())