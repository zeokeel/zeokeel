#!/usr/bin/env python3
"""Fault origin: the positive control for the desktop smoke gate.

The desktop white-screen defect (7c938a74) was *not* in the renderer and *not*
in the Host: the shell relayed a compressed body while withholding the
`content-encoding` header that said how to decode it, so the page parsed a gzip
stream as JavaScript. Every layer reported success (document 200, boot object
present, sockets connected) — only the page console disagreed.

A gate for that class of defect has to be shown to fail when the defect is
present, otherwise a green run means nothing. This tool produces both sides:

    # proxy the shell's own document origin and inject the defect
    python3 tools/desktop-probe/break-gzip.py --upstream http://127.0.0.1:<port> --defect withhold

    # the same proxy, correct: bytes and the header travel together
    python3 tools/desktop-probe/break-gzip.py --upstream http://127.0.0.1:<port> --defect none

    # a synthetic origin with a sound / a broken protocol switch
    python3 tools/desktop-probe/break-gzip.py --app --ws ok
    python3 tools/desktop-probe/break-gzip.py --app --ws broken

`--listen 127.0.0.1:0` picks a free port; the chosen one is printed as
`LISTENING <port>` on stdout (flush) so a shell script can read it.

Defect modes (proxy and app alike):
  none       relay the body untouched, with its own headers.
  withhold   gzip every script/stylesheet response and drop `content-encoding`
             — the exact historical signature (`SyntaxError: Invalid character
             '\\u001f'`, blank window). Documents (`text/html`) are left alone so
             the page still parses and the failure is the script, not the HTML.
"""

import argparse
import base64
import gzip
import hashlib
import json
import re
import socket
import socketserver
import struct
import sys
import threading
import urllib.parse

GUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

# The synthetic page: its whole DOM is built by `/app.js`, so a script the
# renderer cannot parse leaves a nearly empty document — the same shape the
# probe thresholds look for on the real first screen.
PAGE = """<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>fault-origin</title></head>
<body><div id="root"></div><script src="/app.js"></script></body></html>
"""

APP_JS = """
const root = document.getElementById('root');
for (let row = 0; row < 40; row += 1) {
  const div = document.createElement('div');
  div.style.cssText = 'width:120px;height:40px;display:inline-block;background:#eee;margin:2px';
  for (let cell = 0; cell < 15; cell += 1) {
    const span = document.createElement('span');
    span.textContent = row + ':' + cell;
    div.appendChild(span);
  }
  root.appendChild(div);
}
window.__faultOriginRendered = true;
"""

COMPRESSIBLE = re.compile(r"^(text/|application/(javascript|json)|application/x-javascript)", re.I)
DOCUMENT_TYPE = re.compile(r"^text/html", re.I)


def log(message):
    sys.stderr.write("[fault-origin] %s\n" % message)
    sys.stderr.flush()


def read_head(sock):
    """Read one request head; returns (head_bytes, rest) or (b'', b'')."""
    buf = b""
    while b"\r\n\r\n" not in buf:
        chunk = sock.recv(65536)
        if not chunk:
            return b"", b""
        buf += chunk
        if len(buf) > 1 << 20:
            return b"", b""
    head, _, rest = buf.partition(b"\r\n\r\n")
    return head + b"\r\n\r\n", rest


def parse_head(head):
    lines = head.decode("latin-1").split("\r\n")
    request_line = lines[0] if lines else ""
    headers = {}
    order = []
    for line in lines[1:]:
        if not line or ":" not in line:
            continue
        name, _, value = line.partition(":")
        key = name.strip().lower()
        headers[key] = value.strip()
        order.append(key)
    return request_line, headers, order


def dechunk(body):
    out = b""
    while True:
        line, _, body = body.partition(b"\r\n")
        if not line:
            return out
        try:
            size = int(line.split(b";")[0], 16)
        except ValueError:
            return out
        if size == 0:
            return out
        out += body[:size]
        body = body[size + 2:]


def wait_close(sock, chunk_size=65536):
    data = b""
    while True:
        chunk = sock.recv(chunk_size)
        if not chunk:
            return data
        data += chunk


def relay_upstream(upstream, raw_request, own_origin, client=None, pending=b""):
    """Send one request to the upstream origin, return (status, headers, body).

    `own_origin` is this tool's own `http://host:port`; a request whose Origin
    is this proxy is standing in for the shell's document origin, so the Origin
    is rewritten to the upstream's — otherwise the shell's same-origin check
    (which compares against *its* listener) would answer 403 for reasons that
    have nothing to do with the defect under test.
    """
    parsed = urllib.parse.urlsplit(upstream)
    target = socket.create_connection((parsed.hostname or "127.0.0.1", parsed.port or 80), timeout=30)
    target.settimeout(30)
    try:
        request_line, headers, order = parse_head(raw_request)
        path = request_line.split(" ")[1] if " " in request_line else "/"
        lines = ["%s %s HTTP/1.1" % (request_line.split(" ")[0], path)]
        # The upstream is a loopback origin: ask it for plain bytes so this tool
        # decides the encoding, exactly as the shell decides for the page.
        for name in order:
            if name in ("accept-encoding", "connection", "proxy-connection", "keep-alive", "host"):
                continue
            value = headers[name]
            if name == "origin" and own_origin and value.rstrip("/") == own_origin:
                value = upstream.rstrip("/")
            lines.append("%s: %s" % (name, value))
        lines.append("Host: %s" % parsed.netloc)
        lines.append("Connection: close")
        target.sendall(("\r\n".join(lines) + "\r\n\r\n").encode("latin-1"))
        # Forward the request body as well (the page POSTs to `/api/*`); without
        # it the upstream would wait for bytes that never arrive.
        if pending:
            target.sendall(pending)
        try:
            remaining = int(headers.get("content-length", "0") or 0) - len(pending)
        except ValueError:
            remaining = 0
        while remaining > 0 and client is not None:
            chunk = client.recv(min(65536, remaining))
            if not chunk:
                break
            target.sendall(chunk)
            remaining -= len(chunk)

        first = b""
        while b"\r\n\r\n" not in first:
            chunk = target.recv(65536)
            if not chunk:
                break
            first += chunk
        head, _, body = first.partition(b"\r\n\r\n")
        body += wait_close(target)
    finally:
        try:
            target.close()
        except OSError:
            pass

    head_lines = head.decode("latin-1").split("\r\n")
    status = head_lines[0] if head_lines else "HTTP/1.1 502 Bad Gateway"
    response_headers = {}
    for line in head_lines[1:]:
        if ":" not in line:
            continue
        name, _, value = line.partition(":")
        response_headers[name.strip().lower()] = value.strip()
    if "chunked" in response_headers.get("transfer-encoding", "").lower():
        body = dechunk(body)
    if "content-length" in response_headers and len(body) < int(response_headers["content-length"]):
        pass
    return status, response_headers, body


def build_response(status, headers, body):
    # Drop everything that describes the *upstream's* framing: this tool always
    # reports one Content-Length body over a closing connection. Leaving the
    # upstream's `Transfer-Encoding: chunked` in place next to a fresh
    # Content-Length makes the renderer abandon the document ("frame load
    # interrupted"), which would look like the defect under test.
    lines = [status]
    for name, value in headers.items():
        if name.lower() in ("content-length", "transfer-encoding", "connection", "keep-alive"):
            continue
        lines.append("%s: %s" % (name, value))
    lines.append("Content-Length: %d" % len(body))
    lines.append("Connection: close")
    return ("\r\n".join(lines) + "\r\n\r\n").encode("latin-1") + body


def apply_defect(status, headers, body, defect):
    if defect != "withhold":
        return status, headers, body
    kind = headers.get("content-type", "")
    if not COMPRESSIBLE.match(kind) or DOCUMENT_TYPE.match(kind):
        return status, headers, body
    compressed = gzip.compress(body)
    headers = dict(headers)
    for name in ("content-encoding", "content-length", "transfer-encoding"):
        headers.pop(name, None)
    # The defect: compressed bytes, no statement that they are compressed.
    return status, headers, compressed


class Handler(socketserver.StreamRequestHandler):
    def handle(self):
        server = self.server
        head, rest = read_head(self.connection)
        if not head:
            return
        request_line, headers, order = parse_head(head)
        if headers.get("upgrade", "").strip():
            self.tunnel_upgrade(head, rest)
            return
        if server.upstream:
            reply_head, response_headers, body = relay_upstream(
                server.upstream, head, "http://%s:%d" % server.server_address[:2], self.connection, rest
            )
            reply_head, response_headers, body = apply_defect(
                reply_head, response_headers, body, server.defect
            )
            self.connection.sendall(build_response(reply_head, response_headers, body))
            return
        self.serve_app(request_line, headers)

    def serve_app(self, request_line, headers):
        server = self.server
        path = request_line.split(" ")[1] if " " in request_line else "/"
        if path.split("?")[0] in ("/", "/index.html"):
            body = PAGE.encode()
            kind = "text/html; charset=utf-8"
        elif path.split("?")[0] == "/app.js":
            body = APP_JS.encode()
            kind = "text/javascript; charset=utf-8"
        else:
            self.connection.sendall(build_response("HTTP/1.1 404 Not Found", {"content-type": "text/plain"}, b"missing"))
            return
        status, response_headers, body = apply_defect(
            "HTTP/1.1 200 OK", {"content-type": kind}, body, server.defect
        )
        self.connection.sendall(build_response(status, response_headers, body))

    def tunnel_upgrade(self, head, rest):
        """A protocol switch: proxied for real, or faked as sound / refused."""
        server = self.server
        request_line, headers, order = parse_head(head)
        if server.upstream:
            self.proxy_upgrade(head, rest, headers, order)
            return
        if server.ws == "broken":
            # The signature of the shell's old ModifyResponse hook: the upgrade
            # tokens are withheld, so the switch never completes.
            self.connection.sendall(
                build_response("HTTP/1.1 502 Bad Gateway", {"content-type": "text/plain"}, b"no upgrade")
            )
            return
        key = headers.get("sec-websocket-key", "")
        accept = base64.b64encode(hashlib.sha1((key + GUID).encode()).digest()).decode()
        self.connection.sendall(
            (
                "HTTP/1.1 101 Switching Protocols\r\n"
                "Upgrade: websocket\r\n"
                "Connection: Upgrade\r\n"
                "Sec-WebSocket-Accept: %s\r\n\r\n" % accept
            ).encode("latin-1")
        )
        frame = read_frame(self.connection, rest)
        if frame is None:
            return
        reply = json.dumps(
            {"type": "item", "streamId": "probe", "value": {"type": "ready", "clientId": "fault-origin"}}
        ).encode()
        self.connection.sendall(encode_server_frame(reply))

    def proxy_upgrade(self, head, rest, headers, order):
        """Forward a real protocol switch to the upstream and pump both ways.

        Byte-level tunnel: this tool must not describe the switch any more than
        the shell may, so the upgrade only ever gets here to be relayed.
        """
        server = self.server
        parsed = urllib.parse.urlsplit(server.upstream)
        upstream = socket.create_connection((parsed.hostname or "127.0.0.1", parsed.port or 80), timeout=30)
        own_origin = "http://%s:%d" % server.server_address[:2]
        request_line, _, _ = parse_head(head)
        path = request_line.split(" ")[1] if " " in request_line else "/"
        lines = ["%s %s HTTP/1.1" % (request_line.split(" ")[0], path)]
        for name in order:
            if name == "host":
                continue
            value = headers[name]
            if name == "origin" and value.rstrip("/") == own_origin:
                value = server.upstream.rstrip("/")
            lines.append("%s: %s" % (name, value))
        lines.append("Host: %s" % parsed.netloc)
        try:
            upstream.sendall(("\r\n".join(lines) + "\r\n\r\n").encode("latin-1") + rest)
        except OSError:
            upstream.close()
            return

        def pump(source, sink):
            try:
                while True:
                    chunk = source.recv(65536)
                    if not chunk:
                        break
                    sink.sendall(chunk)
            except OSError:
                pass
            finally:
                try:
                    sink.shutdown(socket.SHUT_WR)
                except OSError:
                    pass

        back = threading.Thread(target=pump, args=(upstream, self.connection), daemon=True)
        back.start()
        pump(self.connection, upstream)
        back.join(timeout=30)
        try:
            upstream.close()
        except OSError:
            pass

    def finish(self):
        try:
            self.connection.close()
        except OSError:
            pass


def read_frame(sock, pending=b"", timeout=20):
    sock.settimeout(timeout)
    buf = pending

    def take(count):
        nonlocal buf
        while len(buf) < count:
            chunk = sock.recv(65536)
            if not chunk:
                raise ConnectionError("closed")
            buf += chunk
        out, buf = buf[:count], buf[count:]
        return out

    try:
        head = take(2)
        opcode = head[0] & 0x0F
        masked = head[1] & 0x80
        length = head[1] & 0x7F
        if length == 126:
            length = struct.unpack("!H", take(2))[0]
        elif length == 127:
            length = struct.unpack("!Q", take(8))[0]
        mask = take(4) if masked else b""
        payload = take(length) if length else b""
        if masked:
            payload = bytes(b ^ mask[i % 4] for i, b in enumerate(payload))
        return {"opcode": opcode, "payload": payload}
    except (ConnectionError, OSError):
        return None


def encode_server_frame(payload, opcode=0x1):
    header = bytearray([0x80 | opcode])
    length = len(payload)
    if length < 126:
        header.append(length)
    elif length < 65536:
        header.append(126)
        header += struct.pack("!H", length)
    else:
        header.append(127)
        header += struct.pack("!Q", length)
    return bytes(header) + payload


class Server(socketserver.ThreadingTCPServer):
    daemon_threads = True
    allow_reuse_address = True


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--listen", default="127.0.0.1:0")
    parser.add_argument("--upstream", default="", help="reverse-proxy mode: the origin to relay")
    parser.add_argument("--app", action="store_true", help="synthetic origin mode (no --upstream)")
    parser.add_argument("--defect", choices=["none", "withhold"], default="withhold")
    parser.add_argument("--ws", choices=["ok", "broken"], default="ok")
    args = parser.parse_args()

    host, _, port = args.listen.partition(":")
    server = Server((host, int(port or 0)), Handler)
    server.upstream = args.upstream
    server.defect = args.defect
    server.ws = args.ws
    print("LISTENING %d" % server.server_address[1])
    sys.stdout.flush()
    log("serving (upstream=%s defect=%s ws=%s)" % (args.upstream or "synthetic", args.defect, args.ws))
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()


if __name__ == "__main__":
    main()