#!/usr/bin/env python3
"""check 3c (interop.sh): both hosts refuse a mismatched session root like DSH.

usage: interop_refusal.py <expected fragment> <dsh log> <zk log> <dsh list.json> <zk list.json>

Asserted (exit 1 on any):
  - both hosts log DSH's `encodingMismatch` text, byte for byte equal;
  - both hosts print the same `pending (waiting for service: …)` startup
    diagnostics (DSH: workspace fails → session-controller & co. stay pending);
  - neither host serves `session/list` (ok=false / no success envelope).

The `session/list` envelope must now match too: ZeoKeel's Remote descriptors are
declared at package load (`packages/api/gateway/static.go`), so a pending
controller is still a known endpoint and both hosts answer
`gateway/service-unavailable` (docs/INTEROP.md §7.1). A difference is still
reported as KNOWN DEVIATION rather than failing while the recorded DSH host is
the older release.
"""
import json
import re
import sys

fragment, dsh_log, zk_log, dsh_list, zk_list = sys.argv[1:]


def mismatch(path):
    text = open(path, encoding="utf-8", errors="replace").read()
    match = re.search(r"session artifact .*", text)
    return match.group(0).strip() if match else ""


def pending(path):
    text = open(path, encoding="utf-8", errors="replace").read()
    return sorted(set(re.findall(r"^\S+ \(@deepseek-ai/[^)]+\): pending \(waiting for service: \w+\)", text, re.M)))


def envelope(path):
    raw = open(path, encoding="utf-8", errors="replace").read()
    try:
        result = json.loads(raw).get("result", {})
    except ValueError:
        return None, raw.strip()[:80]
    return result, (result.get("error") or {}).get("code")


problems = []
dsh_text, zk_text = mismatch(dsh_log), mismatch(zk_log)
print(f"     dsh:      {dsh_text or '<no message>'}")
print(f"     zeokeel:  {zk_text or '<no message>'}")
if not dsh_text or not zk_text:
    problems.append("a host did not report an encodingMismatch")
if dsh_text != zk_text:
    problems.append("the two hosts disagree about the refusal message")
if fragment not in dsh_text:
    problems.append("the refusal is not DSH's encodingMismatch text for this pair")

dsh_pending, zk_pending = pending(dsh_log), pending(zk_log)
for line in dsh_pending:
    print(f"     dsh pending:     {line}")
if dsh_pending != zk_pending:
    problems.append(f"pending diagnostics differ: dsh={dsh_pending} zeokeel={zk_pending}")
elif not dsh_pending:
    problems.append("no pending diagnostics on either host (expected the session controller to wait)")

envelopes = {}
for name, path in (("dsh", dsh_list), ("zeokeel", zk_list)):
    result, code = envelope(path)
    envelopes[name] = code
    print(f"     {name} session/list ok={None if result is None else result.get('ok')} code={code}")
    if result is not None and result.get("ok"):
        problems.append(f"{name}: served the mismatched root instead of refusing")
if envelopes["dsh"] != envelopes["zeokeel"]:
    print(f"     KNOWN DEVIATION (docs/INTEROP.md §7.1): session/list envelope dsh={envelopes['dsh']} zeokeel={envelopes['zeokeel']}")

if problems:
    print("     FAIL:")
    for problem in problems:
        print("       -", problem)
    sys.exit(1)
