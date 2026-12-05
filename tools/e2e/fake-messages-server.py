#!/usr/bin/env python3
"""Minimal Anthropic-Messages-compatible SSE server for the interop check.

The published DSH CLI is pointed at this server through `DEEPSEEK_BASE_URL`
(with any `DEEPSEEK_API_KEY`), so the reverse direction can be exercised
without a real model: DSH still runs its real agent loop, writes a real
`session.v4.jsonl.zstd` and we replay that artifact with ZeoKeel.

Usage: fake-messages-server.py <port-file>
  Binds 127.0.0.1:0, writes "http://127.0.0.1:<port>" to <port-file>, and serves
  POST /v1/messages with a deterministic one-block text stream. Every request
  line is appended to <port-file>.requests.log for evidence.

The reply text is fixed so the interop test can assert on it:
    "Interop reply: the fake model answered."
"""

import json
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

REPLY = "Interop reply: the fake model answered."


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):  # keep stdout quiet; the caller reads port file
        with open(self.server.log_path, "a", encoding="utf-8") as handle:
            handle.write((fmt % args) + "\n")

    def _json(self, status, payload):
        body = json.dumps(payload).encode()
        self.send_response(status)
        self.send_header("content-type", "application/json")
        self.send_header("content-length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        self._json(404, {"type": "error", "error": {"type": "not_found", "message": self.path}})

    def do_POST(self):
        length = int(self.headers.get("content-length") or 0)
        raw = self.rfile.read(length) if length else b""
        try:
            request = json.loads(raw or b"{}")
        except ValueError:
            request = {}
        with open(self.server.log_path, "a", encoding="utf-8") as handle:
            handle.write(json.dumps({
                "path": self.path,
                "model": request.get("model"),
                "stream": request.get("stream"),
                "messages": len(request.get("messages") or []),
                "system": bool(request.get("system")),
                "tools": len(request.get("tools") or []),
            }, ensure_ascii=False) + "\n")

        if not self.path.startswith("/v1/messages"):
            self._json(404, {"type": "error", "error": {"type": "not_found", "message": self.path}})
            return

        events = [
            {"type": "message_start", "message": {
                "id": "msg_interop", "type": "message", "role": "assistant", "model": "deepseek-flash",
                "content": [], "stop_reason": None, "stop_sequence": None,
                "usage": {"input_tokens": 12, "output_tokens": 0}}},
            {"type": "content_block_start", "index": 0,
             "content_block": {"type": "text", "text": ""}},
            {"type": "content_block_delta", "index": 0,
             "delta": {"type": "text_delta", "text": REPLY}},
            {"type": "content_block_stop", "index": 0},
            {"type": "message_delta", "delta": {"stop_reason": "end_turn", "stop_sequence": None},
             "usage": {"output_tokens": 9}},
            {"type": "message_stop"},
        ]
        payload = "".join(
            f"event: {event['type']}\ndata: {json.dumps(event, ensure_ascii=False)}\n\n"
            for event in events
        ).encode()

        self.send_response(200)
        self.send_header("content-type", "text/event-stream")
        self.send_header("cache-control", "no-cache")
        self.send_header("content-length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)
        self.wfile.flush()


def main():
    port_file = sys.argv[1]
    log_path = port_file + ".requests.log"
    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    server.log_path = log_path
    open(log_path, "w", encoding="utf-8").close()
    with open(port_file, "w", encoding="utf-8") as handle:
        handle.write(f"http://127.0.0.1:{server.server_address[1]}\n")
        handle.flush()
    print(f"fake-messages-server: {port_file} -> http://127.0.0.1:{server.server_address[1]}", flush=True)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    try:
        threading.Event().wait()
    except KeyboardInterrupt:
        pass


if __name__ == "__main__":
    main()