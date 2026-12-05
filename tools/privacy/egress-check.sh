#!/bin/sh
# Privacy egress check: prove the product reaches nothing but loopback.
#
# The run is a first screen (the Web shell and its assets) plus one Agent
# conversation against a local scriptable LLM, all inside a network namespace
# that has no external route. A dummy interface carries the default route, so
# every outbound attempt stays in SYN-SENT (TCP) or a connected UDP socket
# instead of leaving the machine, and `ss` snapshots taken during the run name
# the peer. The assertion is the same for every snapshot: no socket whose peer
# is off loopback, no listener off loopback.
#
# Usage: tools/privacy/egress-check.sh [options]
#   --binary PATH   executable to check (default: <repo>/bin/zeokeel)
#   --keep          keep the scratch directory and print its path
#   --no-netns      observe in the caller's namespace instead of isolating,
#                   filtered to the product's own processes (advisory: a
#                   connection can then succeed before it is seen)
#   --timeout SEC   per-run limit (default: 120)
#   -h, --help      this text
#
# Exit codes: 0 pass, 1 egress found, 2 usage or precondition failure.
set -eu

PROGRAM=$(basename "$0")

usage() {
	sed -n '2,22p' "$0" | sed 's/^# \{0,1\}//'
}

die() {
	echo "$PROGRAM: $*" >&2
	exit 2
}

log() {
	echo "$PROGRAM: $*" >&2
}

# ── argument parsing ───────────────────────────────────────────────────────
BINARY=""
KEEP=0
MODE="netns"
LIMIT="120"
while [ $# -gt 0 ]; do
	case "$1" in
	--binary) BINARY=${2:?--binary needs a value}; shift 2 ;;
	--binary=*) BINARY=${1#--binary=}; shift ;;
	--keep) KEEP=1; shift ;;
	--no-netns) MODE="observe"; shift ;;
	--timeout) LIMIT=${2:?--timeout needs a value}; shift 2 ;;
	--timeout=*) LIMIT=${1#--timeout=}; shift ;;
	-h | --help) usage; exit 0 ;;
	*) die "unknown option '$1'" ;;
	esac
done

REPO=$(cd "$(dirname "$0")/../.." && pwd)

# ── inner phase: the isolated run ──────────────────────────────────────────
# Re-executed by the outer phase inside `unshare`. The environment carries the
# scratch directory, the ports, and the addresses the inner phase may bind.
if [ "${ZEOKEEL_EGRESS_PHASE:-outer}" = "inner" ]; then
	SCRATCH=${ZEOKEEL_EGRESS_SCRATCH:?}
	MOCK_PORT=${ZEOKEEL_EGRESS_MOCK_PORT:?}
	WEB_PORT=${ZEOKEEL_EGRESS_WEB_PORT:?}
	BINARY=${ZEOKEEL_EGRESS_BINARY:?}
	LIMIT=${ZEOKEEL_EGRESS_LIMIT:?}
	MODE=${ZEOKEEL_EGRESS_MODE:?}
	HOME_DIR="$SCRATCH/home"

	if [ "$MODE" = "netns" ]; then
		ip link set lo up
		ip link add dummy0 type dummy
		ip addr add 10.255.255.1/24 dev dummy0
		ip link set dummy0 up
		ip route add default dev dummy0
		ip route get 192.0.2.1 >"$SCRATCH/isolation.txt" 2>&1 || true
		# A DNS server that cannot answer: a resolution attempt shows up as a
		# connected UDP socket instead of silently succeeding.
		printf 'nameserver 10.255.255.53\noptions timeout:1 attempts:1\n' >"$SCRATCH/resolv.conf"
		mount --bind "$SCRATCH/resolv.conf" /etc/resolv.conf 2>>"$SCRATCH/isolation.txt" ||
			echo "mount --bind /etc/resolv.conf failed; DNS attempts may be invisible" >>"$SCRATCH/isolation.txt"
	fi

	# Detector self-test: one deliberate off-loopback attempt, sampled the same
	# way. The analysis below requires it to be found, so a clean report means
	# the sampler works rather than that it saw nothing.
	python3 -c '
import socket, time
s = socket.socket()
s.settimeout(3)
try:
    s.connect(("192.0.2.1", 80))
except OSError:
    pass
time.sleep(2)
' >/dev/null 2>&1 &
	CONTROL=$!
	sleep 0.6
	ss -tanp --no-header >"$SCRATCH/control.log" 2>/dev/null || true
	wait "$CONTROL" 2>/dev/null || true

	# `ss` snapshots for the whole phase: any socket the run creates is caught
	# whether it lives for microseconds or for the whole process.
	(
		while :; do
			ss -tanp --no-header >>"$SCRATCH/sockets.log" 2>/dev/null || true
			ss -uanp --no-header >>"$SCRATCH/sockets.log" 2>/dev/null || true
			sleep 0.2
		done
	) &
	SAMPLER=$!

	python3 "$SCRATCH/mock-llm.py" "$MOCK_PORT" >"$SCRATCH/mock.log" 2>&1 &
	MOCK=$!
	i=0
	while [ $i -lt 100 ]; do
		if curl -fsS --max-time 1 "http://127.0.0.1:$MOCK_PORT/health" >/dev/null 2>&1; then
			break
		fi
		i=$((i + 1))
		sleep 0.1
	done

	# The profile home is fresh: no user patch, no saved route, no account.
	APP_ENV="HOME=$HOME_DIR ZEOKEEL_HOME=$HOME_DIR TMPDIR=$SCRATCH/tmp
		DEEPSEEK_BASE_URL=http://127.0.0.1:$MOCK_PORT DEEPSEEK_API_KEY=mock-key"

	# ── 1. first screen ────────────────────────────────────────────────────
	(
		cd "$SCRATCH/workspace"
		env $APP_ENV "$BINARY" web --host 127.0.0.1 --port "$WEB_PORT" --no-open \
			>"$SCRATCH/web.out" 2>"$SCRATCH/web.err"
	) &
	WEB=$!
	# The server prints its one-shot access token; the shell is served only
	# under that token, which the first request turns into a session cookie.
	TOKEN=""
	i=0
	while [ $i -lt 400 ]; do
		TOKEN=$(sed -n 's/.*[?&]token=\([A-Za-z0-9_-][A-Za-z0-9_-]*\).*/\1/p' "$SCRATCH/web.out" 2>/dev/null | head -1)
		[ -n "$TOKEN" ] && break
		i=$((i + 1))
		sleep 0.1
	done
	# The token request answers 303 with a session cookie, so the fetch follows
	# the redirect and keeps the jar for the assets below.
	SCREEN="no"
	if [ -n "$TOKEN" ]; then
		if curl -fsSL --max-time 20 -c "$SCRATCH/cookies" -b "$SCRATCH/cookies" \
			"http://127.0.0.1:$WEB_PORT/?token=$TOKEN" >"$SCRATCH/index.html" 2>"$SCRATCH/index.err"; then
			SCREEN="yes"
		fi
	fi
	if [ "$SCREEN" = "yes" ]; then
		# The shell's own assets: the manifest and the scripts it loads first.
		curl -fsS --max-time 5 -b "$SCRATCH/cookies" \
			"http://127.0.0.1:$WEB_PORT/manifest.webmanifest" >"$SCRATCH/manifest.json" 2>/dev/null || true
		sed -n 's/.*\(src\|href\)="\([^"]*\)".*/\2/p' "$SCRATCH/index.html" |
			grep -E '\.(js|css|webmanifest)$|\.js\?' | head -3 >"$SCRATCH/assets.list"
		while IFS= read -r asset; do
			[ -n "$asset" ] || continue
			asset=$(printf '%s' "$asset" | sed 's/&amp;/\&/g')
			case $asset in
			/*) ;;
			./*) asset="/${asset#./}" ;;
			*) asset="/$asset" ;;
			esac
			curl -fsS --max-time 20 -b "$SCRATCH/cookies" \
				"http://127.0.0.1:$WEB_PORT$asset" >/dev/null 2>>"$SCRATCH/assets.err" ||
				echo "asset fetch failed: $asset" >>"$SCRATCH/assets.err"
		done <"$SCRATCH/assets.list"
	fi
	kill "$WEB" 2>/dev/null || true
	wait "$WEB" 2>/dev/null || true

	# ── 2. one conversation ────────────────────────────────────────────────
	(
		cd "$SCRATCH/workspace"
		env $APP_ENV timeout "$LIMIT" "$BINARY" headless "say hi" \
			>"$SCRATCH/headless.out" 2>"$SCRATCH/headless.err"
	) || echo "headless exit $?" >>"$SCRATCH/headless.err"

	kill "$MOCK" 2>/dev/null || true
	wait "$MOCK" 2>/dev/null || true
	kill "$SAMPLER" 2>/dev/null || true
	wait "$SAMPLER" 2>/dev/null || true
	ss -tanp --no-header >>"$SCRATCH/sockets.log" 2>/dev/null || true
	ss -uanp --no-header >>"$SCRATCH/sockets.log" 2>/dev/null || true
	exit 0
fi

# ── outer phase ────────────────────────────────────────────────────────────
[ -n "$BINARY" ] || BINARY="$REPO/bin/zeokeel"
[ -x "$BINARY" ] || die "no executable at $BINARY (build it with: make build)"

for tool in unshare ip ss curl python3 timeout; do
	command -v "$tool" >/dev/null 2>&1 || die "required tool '$tool' is not installed"
done

free_port() {
	python3 - <<'EOF'
import socket
s = socket.socket()
s.bind(("127.0.0.1", 0))
print(s.getsockname()[1])
s.close()
EOF
}

SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/zeokeel-egress.XXXXXX")
cleanup() {
	if [ "$KEEP" = "1" ]; then
		log "artifacts kept in $SCRATCH"
	else
		rm -rf "$SCRATCH"
	fi
}
trap cleanup EXIT INT TERM

MOCK_PORT=$(free_port)
WEB_PORT=$(free_port)
mkdir -p "$SCRATCH/home" "$SCRATCH/workspace" "$SCRATCH/tmp"

cat >"$SCRATCH/mock-llm.py" <<'PY'
"""Loopback Messages-protocol mock: one successful streamed turn, nothing else.

It exists so the conversation path is real (the product's own transport, tool
loop, and session writer all run) while its only peer stays 127.0.0.1.
"""
import json
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

TEXT = "loopback-ok"


def frame(name, payload):
    return f"event: {name}\ndata: {json.dumps(payload, separators=(',', ':'))}\n\n".encode()


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):
        pass

    def do_GET(self):
        body = b"ok" if self.path == "/health" else b"not found"
        self.send_response(200 if self.path == "/health" else 404)
        self.send_header("content-length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        length = int(self.headers.get("content-length") or 0)
        self.rfile.read(length)
        self.send_response(200)
        self.send_header("content-type", "text/event-stream")
        self.send_header("cache-control", "no-cache")
        self.send_header("connection", "close")
        self.end_headers()
        body = b"".join([
            frame("message_start", {"type": "message_start", "message": {
                "id": "mock", "type": "message", "role": "assistant", "model": "mock",
                "content": [], "usage": {"input_tokens": 3, "output_tokens": 0}}}),
            frame("content_block_start", {"type": "content_block_start", "index": 0,
                                        "content_block": {"type": "text", "text": ""}}),
            frame("content_block_delta", {"type": "content_block_delta", "index": 0,
                                        "delta": {"type": "text_delta", "text": TEXT}}),
            frame("content_block_stop", {"type": "content_block_stop", "index": 0}),
            frame("message_delta", {"type": "message_delta",
                                    "delta": {"stop_reason": "end_turn"},
                                    "usage": {"output_tokens": 3}}),
            frame("message_stop", {"type": "message_stop"}),
        ])
        self.wfile.write(body)
        self.wfile.flush()
        self.close_connection = True


server = ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1])), Handler)
print("ready", flush=True)
server.serve_forever()
PY

if [ "$MODE" = "netns" ]; then
	if ! unshare -nm -- true >/dev/null 2>&1; then
		die "cannot create a network namespace here; rerun with --no-netns for advisory mode"
	fi
	log "running isolated: unshare -nm, loopback only, dummy default route"
	ZEOKEEL_EGRESS_PHASE=inner \
	ZEOKEEL_EGRESS_SCRATCH=$SCRATCH \
	ZEOKEEL_EGRESS_MOCK_PORT=$MOCK_PORT \
	ZEOKEEL_EGRESS_WEB_PORT=$WEB_PORT \
	ZEOKEEL_EGRESS_BINARY=$BINARY \
	ZEOKEEL_EGRESS_LIMIT=$LIMIT \
	ZEOKEEL_EGRESS_MODE=$MODE \
		unshare -nm -- sh "$0" || die "the isolated run failed"
else
	log "advisory mode: observing the caller's namespace (no isolation)"
	ZEOKEEL_EGRESS_PHASE=inner \
	ZEOKEEL_EGRESS_SCRATCH=$SCRATCH \
	ZEOKEEL_EGRESS_MOCK_PORT=$MOCK_PORT \
	ZEOKEEL_EGRESS_WEB_PORT=$WEB_PORT \
	ZEOKEEL_EGRESS_BINARY=$BINARY \
	ZEOKEEL_EGRESS_LIMIT=$LIMIT \
	ZEOKEEL_EGRESS_MODE=$MODE \
		sh "$0" || die "the observed run failed"
fi

# ── assertions ─────────────────────────────────────────────────────────────
STATUS=0
fail() {
	log "FAIL: $*"
	STATUS=1
}

if ! grep -q 'loopback-ok' "$SCRATCH/headless.out" 2>/dev/null; then
	fail "the conversation did not complete over loopback (no answer in headless.out)"
fi
if ! grep -qi '<!doctype html' "$SCRATCH/index.html" 2>/dev/null; then
	fail "the first screen was not served (no HTML in index.html)"
fi

# Observing mode shares the namespace with everything else on the machine, so
# only the product's own processes are evidence; an isolated run needs no
# filter (nothing else can be there).
SNAPSHOTS="$SCRATCH/sockets.log"
if [ "$MODE" = "observe" ]; then
	SNAPSHOTS="$SCRATCH/product-sockets.log"
	grep -E 'users:\(\("(zeokeel|node|ssh|git|pnpm|npm)"]' "$SCRATCH/sockets.log" >"$SNAPSHOTS" 2>/dev/null || : >"$SNAPSHOTS"
fi

# Every snapshot line that names an off-loopback peer, and every listener off
# loopback, is a finding. Listeners are read from the same snapshots: the run
# ends by killing them, so a final snapshot alone would see none.
: >"$SCRATCH/offenders.log"
if [ -s "$SNAPSHOTS" ]; then
	awk '
	function bare(a) {
		if (index(a, "]") > 0) a = substr(a, 1, index(a, "]") - 1)
		else sub(/:[^:]*$/, "", a)
		gsub(/^\[|\]$/, "", a)
		return a
	}
	$1 == "LISTEN" {
		a = bare($4)
		if (a != "127.0.0.1" && a != "::1") print "listener", $4
		next
	}
	NF >= 5 {
		peer = bare($5)
		# No peer (unconnected socket), or a datagram bound locally, is not a
		# destination; every real peer must be loopback.
		if (peer == "" || peer == "0.0.0.0" || peer == "::" || peer == "*") next
		if (peer != "127.0.0.1" && peer != "::1") print "peer", $1, $4, $5
	}
	' "$SNAPSHOTS" | sort -u >>"$SCRATCH/offenders.log"
fi

# Positive controls: a PASS is only meaningful when the sampler saw both the
# conversation and the first screen, and when the namespace really was isolated.
SOCKETS=$(wc -l <"$SCRATCH/sockets.log" 2>/dev/null | tr -d ' ')
if ! grep -q "127.0.0.1:$MOCK_PORT" "$SCRATCH/sockets.log" 2>/dev/null; then
	fail "the sampler never saw the conversation socket to 127.0.0.1:$MOCK_PORT"
fi
if ! grep -q "127.0.0.1:$WEB_PORT" "$SCRATCH/sockets.log" 2>/dev/null; then
	fail "the sampler never saw the first-screen listener on 127.0.0.1:$WEB_PORT"
fi
if [ "$MODE" = "netns" ] && ! grep -q 'dev dummy0' "$SCRATCH/isolation.txt" 2>/dev/null; then
	fail "isolation was not established (no default route on the dummy interface)"
fi

if ! awk '
	function bare(a) {
		if (index(a, "]") > 0) a = substr(a, 1, index(a, "]") - 1)
		else sub(/:[^:]*$/, "", a)
		gsub(/^\[|\]$/, "", a)
		return a
	}
	NF >= 5 && bare($5) == "192.0.2.1" { found = 1 }
	END { exit(found ? 0 : 1) }
' "$SCRATCH/control.log" 2>/dev/null; then
	fail "the detector missed its own off-loopback control connection"
fi

OFFENDERS=$(wc -l <"$SCRATCH/offenders.log" | tr -d ' ')
if [ "$OFFENDERS" != "0" ]; then
	while read -r line; do
		fail "off-loopback socket: $line"
	done <"$SCRATCH/offenders.log"
else
	log "ok: no socket left loopback ($SOCKETS snapshot lines)"
fi

# A failed attempt can be silent (no socket to sample): its error text is not.
for pattern in 'dial tcp' 'no such host' 'network is unreachable' 'i/o timeout' 'connection refused'; do
	if grep -qi -- "$pattern" "$SCRATCH/headless.err" "$SCRATCH/web.err" 2>/dev/null; then
		log "note: log mentions '$pattern' (inspect $SCRATCH/*.err)"
	fi
done

if [ "$STATUS" = "0" ]; then
	log "PASS: first screen + one conversation used loopback only"
else
	log "FAIL: unexpected egress, see the report above"
fi
exit "$STATUS"