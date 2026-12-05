#!/usr/bin/env bash
# OPTIONAL interop check (HANDOFF.md §3 阶段 1.8): can the PUBLISHED DeepSeek
# Harness open a Session that ZeoKeel wrote?
#
# Not part of `go test ./...` on purpose: CI has no published DSH package. Run
# it by hand (it exits 0 with a "skipped" line when no DSH binary is found):
#
#	DSH_BIN=/path/to/dsh tools/e2e/dsh-reads-zeokeel-session.sh
#	KEEP=1 tools/e2e/dsh-reads-zeokeel-session.sh     # keep the scratch home
#
# What it does:
#   1. runs the real M2 journey (packages/test-support/m2-journey) with
#      ZEOKEEL_M2_HOME so the session artifact stays on disk;
#   2. boots `dsh --profile web` with DSH_HOME set to that SAME ZeoKeel home
#      (PORTING.md §6: one directory serves both hosts);
#   3. logs in with the printed launch token and asks the real DSH host for
#      `session/list` and `session/events`;
#   4. asserts the session is listed (not blank, current format) and that the
#      approval pair, the bash call and `turn/end` replay, with the model's
#      final answer intact.
#
# Nothing here needs a model API key: the journey's model is scripted.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SCRATCH="${ZEOKEEL_M2_INTEROP_DIR:-${TMPDIR:-/tmp}/zeokeel-m2-interop}"
DEFAULT_DSH="/root/.nvm/versions/node/v24.16.0/bin/dsh"
DSH_BIN="${DSH_BIN:-$(command -v dsh || true)}"
[ -n "$DSH_BIN" ] || DSH_BIN="$DEFAULT_DSH"

if [ ! -x "$DSH_BIN" ]; then
  echo "skipped: no published DSH binary found (set DSH_BIN to run this check)"
  exit 0
fi
for tool in go python3 curl; do
  command -v "$tool" >/dev/null || { echo "skipped: $tool is required"; exit 0; }
done

echo "== DSH: $DSH_BIN ($("$DSH_BIN" --version 2>/dev/null | head -1))"
echo "== scratch: $SCRATCH"
rm -rf "$SCRATCH"
mkdir -p "$SCRATCH"

export HOME="${HOME:-/root}"
export GOTMPDIR="${GOTMPDIR:-/root/.cache/zeokeel-tmp}"
export TMPDIR="$GOTMPDIR"
export GOCACHE="${GOCACHE:-$REPO_ROOT/.gocache}"
export CGO_ENABLED=0
mkdir -p "$GOTMPDIR"

echo "== 1/4 running the ZeoKeel M2 journey (zstd artifacts, DSH's own default)"
(
  cd "$REPO_ROOT"
  ZEOKEEL_M2_HOME="$SCRATCH" go test -tags purego -count=1 -p 1 \
    -run 'TestM2JourneyCreatePromptBashApprovalTurnEnd/compression=zstd' \
    ./packages/test-support/m2-journey/
) || { echo "FAIL: the ZeoKeel journey did not pass"; exit 1; }

read -r HOME_DIR SESSION_ID ARTIFACT ARTIFACT_BYTES < <(python3 - "$SCRATCH/summary.json" <<'PY'
import json, sys
s = json.load(open(sys.argv[1]))
print(s["home"], s["sessionId"], s["artifact"], s["artifactBytes"])
PY
)
echo "== ZeoKeel wrote: $ARTIFACT ($ARTIFACT_BYTES bytes, session $SESSION_ID)"
[ -s "$ARTIFACT" ] || { echo "FAIL: the artifact is missing or empty"; exit 1; }

LOG="$SCRATCH/dsh-web.log"
COOKIES="$SCRATCH/dsh-cookies.txt"
PID=""
cleanup() {
  if [ -n "$PID" ] && kill -0 "$PID" 2>/dev/null; then
    kill "$PID" 2>/dev/null || true
    wait "$PID" 2>/dev/null || true
  fi
  if [ "${KEEP:-0}" != "1" ]; then
    rm -rf "$SCRATCH"
  else
    echo "== kept: $SCRATCH"
  fi
}
trap cleanup EXIT

echo "== 2/4 booting dsh --profile web with DSH_HOME=$HOME_DIR"
DSH_HOME="$HOME_DIR" "$DSH_BIN" --profile web --host 127.0.0.1 --port 0 --no-open >"$LOG" 2>&1 &
PID=$!

URL=""
for _ in $(seq 1 120); do
  URL="$(grep -o 'http://127\.0\.0\.1:[0-9]*/?token=[A-Za-z0-9_-]*' "$LOG" | head -1 || true)"
  [ -n "$URL" ] && break
  kill -0 "$PID" 2>/dev/null || { echo "FAIL: dsh exited during boot"; cat "$LOG"; exit 1; }
  sleep 0.5
done
[ -n "$URL" ] || { echo "FAIL: dsh never printed a launch URL"; cat "$LOG"; exit 1; }
BASE="${URL%%/\?*}"
echo "== dsh web at $BASE"

if grep -q 'did not activate' "$LOG"; then
  echo "!! dsh reported entries that did not activate:"
  grep -A2 'did not activate' "$LOG" | head -20
fi

echo "== 3/4 logging in with the launch token"
STATUS="$(curl -s -o /dev/null -w '%{http_code}' -c "$COOKIES" "$URL")"
[ "$STATUS" = "303" ] || { echo "FAIL: token login returned $STATUS"; exit 1; }

call() { # call <endpoint> <args-json>
  curl -s -b "$COOKIES" -H 'content-type: application/json' -X POST "$BASE/api/$1" \
    --data '{"type":"client-request","rpcId":"interop-'$1'","method":"'"$1"'","payload":{"args":'"$2"'}}'
}

LIST_JSON="$(call session/list '{"_request":{}}')"
EVENTS_JSON="$(call session/events '{"request":{"address":{"kind":"session","sessionId":"'"$SESSION_ID"'"}}}')"

echo "== 4/4 asserting what the published DSH reports"
python3 - "$SESSION_ID" "$ARTIFACT" "$LIST_JSON" "$EVENTS_JSON" <<'PY'
import json, sys

session_id, artifact, list_raw, events_raw = sys.argv[1:5]
problems = []

listing = json.loads(list_raw)
if not listing.get("result", {}).get("ok"):
    problems.append(f"session/list failed: {listing}")
rows = listing.get("result", {}).get("value", {}).get("items", [])
row = next((r for r in rows if r.get("sessionId") == session_id), None)
if row is None:
    problems.append(f"session/list does not hold {session_id}: {rows}")
else:
    print("session/list:", json.dumps(row, ensure_ascii=False))
    if row.get("blank") is not False:
        problems.append(f"session listed as blank: {row}")
    if row.get("formatStatus") != "current":
        problems.append(f"format status is {row.get('formatStatus')!r}, want 'current'")

events = json.loads(events_raw)
if not events.get("result", {}).get("ok"):
    problems.append(f"session/events failed: {events}")
value = events.get("result", {}).get("value", {})
records = [r["event"] for r in value.get("records", []) if r.get("type") == "event"]
types = [r["type"] for r in records]
print(f"session/events: cursor {value.get('cursor')}, {len(records)} events")

def once(kind):
    return [r for r in records if r["type"] == kind]

for kind in ("turn/start", "user/message", "assistant/message", "tool/call",
             "approval/asked", "approval/decided", "tool/result", "turn/end"):
    if not once(kind):
        problems.append(f"replayed journal lacks {kind}")

decided = [r["data"]["outcome"] for r in once("approval/decided")]
if decided != ["rejected", "allowed-once"]:
    problems.append(f"approval outcomes = {decided}, want ['rejected', 'allowed-once']")

calls = [r["data"]["name"] for r in once("tool/call")]
if calls != ["bash", "bash"]:
    problems.append(f"tool calls = {calls}, want two bash calls")

end = once("turn/end")
if end and end[-1]["data"].get("reason", {}).get("kind") != "completed":
    problems.append(f"turn/end reason = {end[-1]['data'].get('reason')}")

assistant = []
for record in once("assistant/message"):
    text = "".join(b.get("text", "") for b in record["data"]["message"].get("content", [])
                   if b.get("type") == "text")
    assistant.append(text)
if not assistant or "m2-approved.txt" not in assistant[-1]:
    problems.append(f"assistant answers = {assistant}")

print("journal:", " ".join(types))
print("approval outcomes:", decided)
print("final answer:", assistant[-1] if assistant else "<none>")

if problems:
    print("FAIL:")
    for problem in problems:
        print("  -", problem)
    sys.exit(1)
print(f"PASS: the published DSH listed and replayed the ZeoKeel session ({artifact})")
PY