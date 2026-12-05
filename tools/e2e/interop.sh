#!/usr/bin/env bash
# Interop acceptance: the PUBLISHED DeepSeek Harness and ZeoKeel share one data
# directory (PORTING.md §6 — same layout, same bytes), in both directions and
# for every artifact encoding either side can be configured with.
#
#	make e2e-interop
#	tools/e2e/interop.sh                 # same thing; exits non-zero on failure
#	KEEP=1 tools/e2e/interop.sh          # keep the scratch tree for inspection
#	DSH_BIN=/path/to/dsh tools/e2e/interop.sh
#
# Three checks (§ docs/INTEROP.md):
#   1. DSH → reads ZeoKeel: the real M2 journey writes a zstd session; the
#      published DSH lists it and replays the journal (delegates to
#      tools/e2e/dsh-reads-zeokeel-session.sh, which owns that assertion).
#   2. ZeoKeel → reads DSH: `dsh headless` answers through a local fake model
#      and persists a real v4 session; ZeoKeel (real `zeokeel web`) and DSH
#      both replay it and their event journals must be equal, value for value.
#   3. Encodings: zstd (default) both ways — covered by 1 and 2 — plus the
#      plaintext `.jsonl` encoding in both directions, and the two
#      `encodingMismatch` refusals (a plaintext artifact under a zstd backend,
#      a zstd artifact under a plaintext backend), whose message must be
#      byte-identical on both hosts.
#
# No network and no API key: the model is a local Anthropic-Messages stub
# (tools/e2e/fake-messages-server.py).

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SCRATCH="${ZEOKEEL_INTEROP_DIR:-${TMPDIR:-/tmp}/zeokeel-interop}"
# Reference = the DSH version the frontend is pinned to (0.2.3-alpha.3), the same
# one boot-trace/remote-matrix/tool-matrix compare against; a globally installed
# `dsh` may be a different release and is only used when the pin is missing.
DEFAULT_DSH="$REPO_ROOT/frontend/node_modules/.bin/dsh"
if [ -z "${DSH_BIN:-}" ]; then
  if [ -x "$DEFAULT_DSH" ]; then DSH_BIN="$DEFAULT_DSH"; else DSH_BIN="$(command -v dsh || true)"; fi
fi

# Reading a session from a second host while the first is still running is fine
# (the lease is shared), but the checks stay sequential so every port, pid and
# log file has exactly one owner.
PIDS=()
FAILURES=()
cleanup() {
  for pid in "${PIDS[@]:-}"; do
    [ -n "$pid" ] && kill "$pid" 2>/dev/null || true
  done
  # Evidence must survive a failure: keep the scratch tree when a check failed.
  if [ "${KEEP:-0}" = "1" ] || [ "${#FAILURES[@]}" -gt 0 ]; then
    echo "== kept: $SCRATCH"
  else
    rm -rf "$SCRATCH"
  fi
}
trap cleanup EXIT

fail() {
  FAILURES+=("$1")
  printf 'FAIL: %s\n' "$1"
}
pass() { printf 'PASS: %s\n' "$1"; }
note() { printf '     %s\n' "$*"; }

if [ ! -x "$DSH_BIN" ]; then
  echo "skipped: no published DSH binary found (set DSH_BIN to run this check)"
  exit 0
fi
for tool in go python3 curl; do
  command -v "$tool" >/dev/null || { echo "skipped: $tool is required"; exit 0; }
done
NODE_MAJOR="$(node -p 'process.versions.node.split(".")[0]' 2>/dev/null || echo 0)"
if [ "${NODE_MAJOR:-0}" -lt 22 ]; then
  echo "skipped: node >= 22 is required for the published dsh"
  exit 0
fi

echo "== DSH:      $DSH_BIN ($("$DSH_BIN" --version 2>/dev/null | head -1))"
echo "== scratch:  $SCRATCH"
rm -rf "$SCRATCH"
mkdir -p "$SCRATCH/bin"

export HOME="${HOME:-/root}"
export GOTMPDIR="${GOTMPDIR:-/root/.cache/zeokeel-tmp}"
export TMPDIR="$GOTMPDIR"
export GOCACHE="${GOCACHE:-$REPO_ROOT/.gocache}"
export CGO_ENABLED=0
mkdir -p "$GOTMPDIR"

# --- helpers ---------------------------------------------------------------

# build_zeokeel builds the host under test (pure Go, the shipped shape).
build_zeokeel() {
  if [ -n "${ZEOKEEL_BIN:-}" ] && [ -x "$ZEOKEEL_BIN" ]; then
    echo "== ZeoKeel:  $ZEOKEEL_BIN (from ZEOKEEL_BIN)"
    return
  fi
  ZEOKEEL_BIN="$SCRATCH/bin/zeokeel"
  echo "== building bin/zeokeel (CGO_ENABLED=0 -tags purego)"
  ( cd "$REPO_ROOT" && go build -tags purego -trimpath -buildvcs=false -o "$ZEOKEEL_BIN" ./cmd/zeokeel )
  echo "== ZeoKeel:  $ZEOKEEL_BIN"
}

# boot_web <host: dsh|zeokeel> <home> <log> <patch-or-empty> -> echoes base URL
boot_web() {
  local host="$1" home="$2" log="$3" patch="${4:-}"
  local bin
  if [ "$host" = "dsh" ]; then bin="$DSH_BIN"; else bin="$ZEOKEEL_BIN"; fi
  local args=(--profile web --host 127.0.0.1 --port 0 --no-open)
  [ -n "$patch" ] && args=(--profile web --patch "$patch" --host 127.0.0.1 --port 0 --no-open)
  local env_home
  if [ "$host" = "dsh" ]; then env_home="DSH_HOME"; else env_home="ZEOKEEL_HOME"; fi
  env "$env_home=$home" "$bin" "${args[@]}" >"$log" 2>&1 &
  local pid=$!
  PIDS+=("$pid")
  local url=""
  for _ in $(seq 1 240); do
    url=""
    [ -f "$log" ] && url="$(grep -o 'http://127\.0\.0\.1:[0-9]*/?token=[A-Za-z0-9_-]*' "$log" 2>/dev/null | head -1 || true)"
    [ -n "$url" ] && break
    kill -0 "$pid" 2>/dev/null || { echo "BOOT-FAILED $pid"; return 1; }
    sleep 0.5
  done
  [ -n "$url" ] || { echo "BOOT-FAILED $pid"; return 1; }
  local base="${url%%/\?*}"
  local cookies="$log.cookies"
  curl -s -o /dev/null -c "$cookies" "$url" >/dev/null
  WEB_PID="$pid"
  WEB_BASE="$base"
  WEB_COOKIES="$cookies"
}

stop_web() {
  [ -n "${WEB_PID:-}" ] || return 0
  kill "$WEB_PID" 2>/dev/null || true
  wait "$WEB_PID" 2>/dev/null || true
  WEB_PID=""
}

# api_call <method> <args-json> -> response body
api_call() {
  curl -s -b "$WEB_COOKIES" -H 'content-type: application/json' -X POST "$WEB_BASE/api/$1" \
    --data '{"type":"client-request","rpcId":"interop-'$1'","method":"'"$1"'","payload":{"args":'"$2"'}}'
}

# mismatch_text <log> -> the first `session artifact ...` message the host logged
mismatch_text() {
  python3 - "$1" <<'PY'
import re, sys
text = open(sys.argv[1], encoding="utf-8", errors="replace").read()
match = re.search(r"session artifact .*", text)
print(match.group(0).strip() if match else "")
PY
}

artifact_of() { python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["artifact"])' "$1"; }
session_of()  { python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["sessionId"])' "$1"; }

write_patch() { # write_patch <path> <compression>
  cat > "$1" <<YML
- id: session-persistence-jsonl
  config:
    root: !!js dshHomePath('sessions')
    compression: $2
YML
}

build_zeokeel
write_patch "$SCRATCH/patch-none.yml" none

# --- check 1: published DSH reads a ZeoKeel session (zstd) -----------------

echo
echo "== 1/3 DSH reads ZeoKeel (zstd, the shipped default)"
FORWARD_DIR="$SCRATCH/forward"
if ZEOKEEL_M2_INTEROP_DIR="$FORWARD_DIR" KEEP=1 \
   bash "$REPO_ROOT/tools/e2e/dsh-reads-zeokeel-session.sh" >"$SCRATCH/check1.log" 2>&1; then
  pass "check 1: published DSH listed and replayed the ZeoKeel zstd session"
  note "$(grep -c '' "$SCRATCH/check1.log") lines of evidence in check1.log"
  grep -E '^(session/list|session/events|final answer|PASS)' "$SCRATCH/check1.log" | sed 's/^/     /' || true
  FORWARD_SUMMARY="$FORWARD_DIR/summary.json"
  FORWARD_HOME="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["home"])' "$FORWARD_SUMMARY")"
  FORWARD_SESSION="$(session_of "$FORWARD_SUMMARY")"
  FORWARD_ARTIFACT="$(artifact_of "$FORWARD_SUMMARY")"
  case "$FORWARD_ARTIFACT" in
    *.jsonl.zstd) pass "check 1: the ZeoKeel artifact is zstd-framed ($(basename "$FORWARD_ARTIFACT"))" ;;
    *) fail "check 1: unexpected artifact encoding $FORWARD_ARTIFACT" ;;
  esac
else
  fail "check 1: DSH could not read the ZeoKeel session"
  tail -40 "$SCRATCH/check1.log" | sed 's/^/     /' || true
fi

# --- check 2: ZeoKeel reads a session the published DSH wrote --------------

echo
echo "== 2/3 ZeoKeel reads a session written by the published DSH"
REV_HOME="$SCRATCH/reverse/home"
mkdir -p "$REV_HOME"
PORT_FILE="$SCRATCH/fake-port.txt"
python3 "$REPO_ROOT/tools/e2e/fake-messages-server.py" "$PORT_FILE" >"$SCRATCH/fake-server.log" 2>&1 &
PIDS+=($!)
for _ in $(seq 1 40); do [ -s "$PORT_FILE" ] && break; sleep 0.25; done
FAKE_BASE="$(head -1 "$PORT_FILE" 2>/dev/null || true)"
if [ -z "$FAKE_BASE" ]; then
  fail "check 2: the fake messages server did not start"
else
  note "fake Anthropic-Messages endpoint: $FAKE_BASE"
  REV_WORKSPACE="$SCRATCH/reverse/workspace"
  mkdir -p "$REV_WORKSPACE"
  if ( cd "$REV_WORKSPACE" && DSH_HOME="$REV_HOME" DEEPSEEK_API_KEY=interop-dummy \
        DEEPSEEK_BASE_URL="$FAKE_BASE" timeout 180 "$DSH_BIN" headless "say hi" ) \
        >"$SCRATCH/dsh-headless.log" 2>&1; then
    REV_ANSWER="$(grep -o 'Interop reply: the fake model answered.' "$SCRATCH/dsh-headless.log" | head -1 || true)"
    [ -n "$REV_ANSWER" ] && pass "check 2: dsh headless answered through the fake model" \
      || fail "check 2: dsh headless did not print the fake model's answer"
  else
    fail "check 2: dsh headless did not complete"
    tail -20 "$SCRATCH/dsh-headless.log" | sed 's/^/     /' || true
  fi
  REV_ARTIFACT="$(find "$REV_HOME/sessions" -name 'session.v4.jsonl.zstd' | head -1 || true)"
  REV_SESSION="$(basename "$(dirname "${REV_ARTIFACT:-/nonexistent/x}")")"
  if [ -s "${REV_ARTIFACT:-}" ]; then
    pass "check 2: dsh persisted a v4 session ($(basename "$REV_ARTIFACT"), $(wc -c <"$REV_ARTIFACT") bytes)"
  else
    fail "check 2: dsh did not persist a session artifact"
  fi
  REV_SHA_BEFORE="$(sha256sum "$REV_ARTIFACT" | cut -d' ' -f1)"

  # Both hosts replay the same artifact; the recorded journals must be equal.
  boot_web dsh "$REV_HOME" "$SCRATCH/rev-dsh.log" && \
    api_call session/list '{"_request":{}}' >"$SCRATCH/rev-dsh-list.json" && \
    api_call session/events '{"request":{"address":{"kind":"session","sessionId":"'"$REV_SESSION"'"}}}' \
      >"$SCRATCH/rev-dsh-events.json" && echo "     dsh web booted at $WEB_BASE" || \
    fail "check 2: dsh web did not serve the session"
  stop_web

  boot_web zeokeel "$REV_HOME" "$SCRATCH/rev-zk.log" && \
    api_call session/list '{"_request":{}}' >"$SCRATCH/rev-zk-list.json" && \
    api_call session/events '{"request":{"address":{"kind":"session","sessionId":"'"$REV_SESSION"'"}}}' \
      >"$SCRATCH/rev-zk-events.json" && echo "     zeokeel web booted at $WEB_BASE" || \
    fail "check 2: zeokeel web did not serve the session"
  stop_web

  if python3 - "$REV_SESSION" "$REV_ANSWER" "$REV_SHA_BEFORE" "$REV_ARTIFACT" \
      "$SCRATCH/rev-dsh-list.json" "$SCRATCH/rev-dsh-events.json" \
      "$SCRATCH/rev-zk-list.json" "$SCRATCH/rev-zk-events.json" <<'PY'
import json, sys

session_id, answer, sha_before, artifact, *files = sys.argv[1:]
problems = []

def load(path):
    return json.load(open(path, encoding="utf-8"))

try:
    dsh_list, dsh_events, zk_list, zk_events = (load(p) for p in files)
except (OSError, ValueError) as error:
    print(f"     unreadable evidence: {error}")
    sys.exit(1)

def row(listing):
    result = listing.get("result", {})
    if not result.get("ok"):
        problems.append(f"session/list failed: {json.dumps(result)[:200]}")
        return None
    return next((i for i in result["value"]["items"] if i.get("sessionId") == session_id), None)

dsh_row, zk_row = row(dsh_list), row(zk_list)
for name, value in (("dsh", dsh_row), ("zeokeel", zk_row)):
    if value is None:
        problems.append(f"{name}: session {session_id} missing from session/list")
        continue
    print(f"     {name} session/list: formatStatus={value.get('formatStatus')!r} "
          f"blank={value.get('blank')} cwd={value.get('cwd')}")
    if value.get("formatStatus") != "current":
        problems.append(f"{name}: formatStatus is {value.get('formatStatus')!r}, want 'current'")
    if value.get("blank") is not False:
        problems.append(f"{name}: session listed as blank")

def journal(envelope):
    result = envelope.get("result", {})
    if not result.get("ok"):
        problems.append(f"session/events failed: {json.dumps(result)[:200]}")
        return None, None
    value = result["value"]
    return value.get("cursor"), [r["event"] for r in value.get("records", []) if r.get("type") == "event"]

dsh_cursor, dsh_journal = journal(dsh_events)
zk_cursor, zk_journal = journal(zk_events)
if dsh_journal is not None and zk_journal is not None:
    print(f"     dsh journal: {len(dsh_journal)} events, cursor {dsh_cursor}")
    print(f"     zeokeel journal: {len(zk_journal)} events, cursor {zk_cursor}")
    if dsh_cursor != zk_cursor:
        problems.append(f"cursors differ: dsh {dsh_cursor}, zeokeel {zk_cursor}")
    if dsh_journal != zk_journal:
        if len(dsh_journal) != len(zk_journal):
            problems.append(f"journal lengths differ: dsh {len(dsh_journal)}, zeokeel {len(zk_journal)}")
        for left, right in zip(dsh_journal, zk_journal):
            if left != right:
                problems.append(
                    f"first divergence at seq {left.get('seq')}: dsh {left.get('type')} != zeokeel {right.get('type')}")
                break
    kinds = [event["type"] for event in dsh_journal]
    for required in ("turn/start", "user/message", "request/header", "assistant/message", "step/end", "turn/end"):
        if required not in kinds:
            problems.append(f"journal lacks {required}")
    answers = ["".join(b.get("text", "") for b in event["data"]["message"].get("content", [])
                       if b.get("type") == "text")
               for event in dsh_journal if event["type"] == "assistant/message"]
    if not answers or answers[-1] != answer:
        problems.append(f"assistant answers {answers!r} do not carry the fake model's reply")
    else:
        print(f"     assistant answer: {answers[-1]}")
    end = [e for e in dsh_journal if e["type"] == "turn/end"]
    if not end or end[-1]["data"].get("reason", {}).get("kind") != "completed":
        problems.append("turn/end is not 'completed'")
    if artifact and sha_before:
        import hashlib
        now = hashlib.sha256(open(artifact, "rb").read()).hexdigest()
        if now != sha_before:
            problems.append("a read rewrote the artifact (sha256 changed)")

if problems:
    print("     FAIL:")
    for problem in problems:
        print("       -", problem)
    sys.exit(1)
print(f"     equal journals: both hosts replay the same {len(dsh_journal)} events")
PY
  then
    pass "check 2: both hosts replay the DSH-written session with equal journals"
  else
    fail "check 2: the two hosts disagree about the DSH-written session"
  fi
fi

# --- check 3: encodings ----------------------------------------------------

echo
echo "== 3/3 encodings: zstd (default), plaintext .jsonl, and the two mismatches"

# 3a — zstd, both directions: the artifacts from checks 1 and 2 are zstd-framed
# and each host replayed the other's; nothing else to prove here.
if [ -n "${FORWARD_ARTIFACT:-}" ] && [ -n "${REV_ARTIFACT:-}" ]; then
  pass "check 3a: zstd both ways — DSH read $(basename "$FORWARD_ARTIFACT"), ZeoKeel read $(basename "$REV_ARTIFACT")"
else
  fail "check 3a: missing one of the zstd artifacts"
fi

# 3b — plaintext .jsonl with both hosts configured for compression=none.
NONE_DIR="$SCRATCH/plain"
mkdir -p "$NONE_DIR"
echo "  -- 3b-i ZeoKeel writes plaintext, the published DSH reads it"
if ( cd "$REPO_ROOT" && ZEOKEEL_M2_HOME="$NONE_DIR" go test -tags purego -count=1 -p 1 \
      -run 'TestM2JourneyCreatePromptBashApprovalTurnEnd/compression=none' \
      ./packages/test-support/m2-journey/ ) >"$SCRATCH/plain-journey.log" 2>&1; then
  PLAIN_HOME="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["home"])' "$NONE_DIR/summary.json")"
  PLAIN_SESSION="$(session_of "$NONE_DIR/summary.json")"
  PLAIN_ARTIFACT="$(artifact_of "$NONE_DIR/summary.json")"
  PLAIN_SHA_BEFORE="$(sha256sum "$PLAIN_ARTIFACT" | cut -d' ' -f1)"
  case "$PLAIN_ARTIFACT" in
    *.jsonl) pass "check 3b-i: ZeoKeel wrote a plaintext artifact ($(basename "$PLAIN_ARTIFACT"), $(wc -c <"$PLAIN_ARTIFACT") bytes)" ;;
    *) fail "check 3b-i: unexpected plaintext artifact name $PLAIN_ARTIFACT" ;;
  esac
  if boot_web dsh "$PLAIN_HOME" "$SCRATCH/plain-dsh.log" "$SCRATCH/patch-none.yml"; then
    api_call session/list '{"_request":{}}' >"$SCRATCH/plain-dsh-list.json"
    api_call session/events '{"request":{"address":{"kind":"session","sessionId":"'"$PLAIN_SESSION"'"}}}' \
      >"$SCRATCH/plain-dsh-events.json"
    stop_web
    if python3 - "$PLAIN_SESSION" "$SCRATCH/plain-dsh-list.json" "$SCRATCH/plain-dsh-events.json" <<'PY'
import json, sys
session_id, list_path, events_path = sys.argv[1:]
problems = []
listing = json.load(open(list_path, encoding="utf-8"))["result"]
row = None
if listing.get("ok"):
    row = next((i for i in listing["value"]["items"] if i.get("sessionId") == session_id), None)
if row is None:
    problems.append(f"session/list did not hold {session_id}: {json.dumps(listing)[:200]}")
elif row.get("formatStatus") != "current":
    problems.append(f"formatStatus is {row.get('formatStatus')!r}, want 'current'")
events = json.load(open(events_path, encoding="utf-8"))["result"]
journal = [r["event"] for r in events.get("value", {}).get("records", []) if r.get("type") == "event"] \
    if events.get("ok") else []
kinds = [e["type"] for e in journal]
if not journal:
    problems.append(f"session/events failed: {json.dumps(events)[:200]}")
else:
    answers = ["".join(b.get("text", "") for b in e["data"]["message"].get("content", [])
                       if b.get("type") == "text")
               for e in journal if e["type"] == "assistant/message"]
    print(f"     dsh read the plaintext artifact: {len(journal)} events, "
          f"answer {answers[-1] if answers else '<none>'!r}")
    if "turn/end" not in kinds:
        problems.append("journal lacks turn/end")
if problems:
    print("     FAIL:")
    for problem in problems:
        print("       -", problem)
    sys.exit(1)
PY
    then
      pass "check 3b-i: the published DSH (compression=none) replayed ZeoKeel's plaintext session"
    else
      fail "check 3b-i: the published DSH did not read the plaintext session"
    fi
  else
    stop_web
    fail "check 3b-i: dsh web did not boot on the plaintext home"
  fi
  PLAIN_SHA_AFTER="$(sha256sum "$PLAIN_ARTIFACT" | cut -d' ' -f1)"
  [ "$PLAIN_SHA_BEFORE" = "$PLAIN_SHA_AFTER" ] \
    && pass "check 3b-i: the DSH read left the plaintext artifact byte-identical" \
    || fail "check 3b-i: the DSH read rewrote the plaintext artifact"
else
  fail "check 3b-i: the plaintext ZeoKeel journey did not pass"
  tail -20 "$SCRATCH/plain-journey.log" | sed 's/^/     /' || true
fi

echo "  -- 3b-ii the published DSH writes plaintext, ZeoKeel reads it"
PLAIN_DSH_HOME="$SCRATCH/plain-dsh-home"
mkdir -p "$PLAIN_DSH_HOME"
if ( cd "$SCRATCH" && DSH_HOME="$PLAIN_DSH_HOME" DEEPSEEK_API_KEY=interop-dummy \
      DEEPSEEK_BASE_URL="${FAKE_BASE:-}" timeout 180 "$DSH_BIN" headless --patch "$SCRATCH/patch-none.yml" \
      "plain hi" ) >"$SCRATCH/plain-headless.log" 2>&1; then
  PLAIN_DSH_ARTIFACT="$(find "$PLAIN_DSH_HOME/sessions" -name 'session.v4.jsonl' | head -1 || true)"
  if [ -s "${PLAIN_DSH_ARTIFACT:-}" ]; then
    PLAIN_DSH_SESSION="$(basename "$(dirname "$PLAIN_DSH_ARTIFACT")")"
    pass "check 3b-ii: dsh wrote a plaintext artifact ($(basename "$PLAIN_DSH_ARTIFACT"))"
    if boot_web zeokeel "$PLAIN_DSH_HOME" "$SCRATCH/plain-zk.log" "$SCRATCH/patch-none.yml"; then
      api_call session/list '{"_request":{}}' >"$SCRATCH/plain-zk-list.json"
      api_call session/events '{"request":{"address":{"kind":"session","sessionId":"'"$PLAIN_DSH_SESSION"'"}}}' \
        >"$SCRATCH/plain-zk-events.json"
      stop_web
      if python3 - "$PLAIN_DSH_SESSION" "$SCRATCH/plain-zk-list.json" "$SCRATCH/plain-zk-events.json" <<'PY'
import json, sys
session_id, list_path, events_path = sys.argv[1:]
problems = []
listing = json.load(open(list_path, encoding="utf-8"))["result"]
row = next((i for i in listing["value"]["items"] if i.get("sessionId") == session_id), None) \
    if listing.get("ok") else None
if row is None:
    problems.append(f"session/list did not hold {session_id}: {json.dumps(listing)[:200]}")
elif row.get("formatStatus") != "current":
    problems.append(f"formatStatus is {row.get('formatStatus')!r}, want 'current'")
events = json.load(open(events_path, encoding="utf-8"))["result"]
journal = [r["event"] for r in events.get("value", {}).get("records", []) if r.get("type") == "event"] \
    if events.get("ok") else []
if not journal:
    problems.append(f"session/events failed: {json.dumps(events)[:200]}")
else:
    answers = ["".join(b.get("text", "") for b in e["data"]["message"].get("content", [])
                       if b.get("type") == "text")
               for e in journal if e["type"] == "assistant/message"]
    print(f"     zeokeel read the plaintext artifact: {len(journal)} events, "
          f"answer {answers[-1] if answers else '<none>'!r}")
    if answers and answers[-1] != "Interop reply: the fake model answered.":
        problems.append(f"assistant answer {answers[-1]!r} is not the fake model's reply")
if problems:
    print("     FAIL:")
    for problem in problems:
        print("       -", problem)
    sys.exit(1)
PY
      then
        pass "check 3b-ii: ZeoKeel (compression=none) replayed the DSH-written plaintext session"
      else
        fail "check 3b-ii: ZeoKeel did not read the DSH-written plaintext session"
      fi
    else
      stop_web
      fail "check 3b-ii: zeokeel web did not boot on the plaintext home"
    fi
  else
    fail "check 3b-ii: dsh did not persist a plaintext artifact"
  fi
else
  fail "check 3b-ii: dsh headless (compression=none) did not complete"
  tail -20 "$SCRATCH/plain-headless.log" | sed 's/^/     /' || true
fi

# 3c — the two refusals. A plaintext artifact under the DEFAULT zstd backend
# and a zstd artifact under a plaintext backend must both refuse with the
# message DSH defines (`index.ts` `encodingMismatch`), byte for byte.
echo "  -- 3c-i plaintext artifact under the default zstd backend"
if [ -n "${PLAIN_HOME:-}" ]; then
  boot_web dsh "$PLAIN_HOME" "$SCRATCH/mm-dsh.log" && api_call session/list '{"_request":{}}' \
    >"$SCRATCH/mm-dsh-list.json"
  stop_web
  boot_web zeokeel "$PLAIN_HOME" "$SCRATCH/mm-zk.log" && api_call session/list '{"_request":{}}' \
    >"$SCRATCH/mm-zk-list.json"
  stop_web
  if python3 "$REPO_ROOT/tools/e2e/interop_refusal.py" 'uses .jsonl, but this backend is configured for compression "zstd"' \
      "$SCRATCH/mm-dsh.log" "$SCRATCH/mm-zk.log" "$SCRATCH/mm-dsh-list.json" "$SCRATCH/mm-zk-list.json"
  then
    pass "check 3c-i: both hosts refuse the plaintext artifact with DSH's exact message and the same pending rows"
  else
    fail "check 3c-i: the plaintext-under-zstd refusal is not the DSH one"
  fi
else
  fail "check 3c-i: no plaintext home to test the refusal with"
fi

echo "  -- 3c-ii zstd artifact under a plaintext backend"
if [ -n "${REV_HOME:-}" ]; then
  boot_web dsh "$REV_HOME" "$SCRATCH/mm2-dsh.log" "$SCRATCH/patch-none.yml" \
    && api_call session/list '{"_request":{}}' >"$SCRATCH/mm2-dsh-list.json"
  stop_web
  boot_web zeokeel "$REV_HOME" "$SCRATCH/mm2-zk.log" "$SCRATCH/patch-none.yml" \
    && api_call session/list '{"_request":{}}' >"$SCRATCH/mm2-zk-list.json"
  stop_web
  if python3 "$REPO_ROOT/tools/e2e/interop_refusal.py" 'uses .jsonl.zstd, but this backend is configured for compression "none"' \
      "$SCRATCH/mm2-dsh.log" "$SCRATCH/mm2-zk.log" "$SCRATCH/mm2-dsh-list.json" "$SCRATCH/mm2-zk-list.json"
  then
    pass "check 3c-ii: both hosts refuse the zstd artifact with DSH's exact message and the same pending rows"
  else
    fail "check 3c-ii: the zstd-under-plaintext refusal is not the DSH one"
  fi
else
  fail "check 3c-ii: no zstd home to test the refusal with"
fi

# --- summary ---------------------------------------------------------------

echo
if [ "${#FAILURES[@]}" -eq 0 ]; then
  echo "== interop: 3/3 checks green (zstd both ways, plaintext both ways, both refusals identical)"
  exit 0
fi
echo "== interop: ${#FAILURES[@]} failure(s)"
for failure in "${FAILURES[@]}"; do echo "  - $failure"; done
exit 1