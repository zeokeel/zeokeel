#!/usr/bin/env python3
"""Raw WebSocket probe: assert the shell's document origin tunnels a real
protocol switch (101) and carries bytes in both directions.

    python3 tools/desktop-probe/wscheck.py --origin http://127.0.0.1:<port> \
        [--path /api/remote.mux] [--cookie 'name=value'] [--timeout 20]

Why raw sockets instead of a WebSocket client library: the question this gate
asks is about *the proxy*, so the evidence has to be the bytes on the wire —
the literal `HTTP/1.1 101 Switching Protocols` status line and the frames that
follow it. A library confirms "a socket opened"; this confirms "the upgrade
survived the shell's response hook, and an upstream frame came back".

The frame sent is the mux's own opening frame (`open` on the `$events`
stream), and the frame expected back is the Host's first downlink item (the
`ready` frame). Both directions therefore carry real application bytes, not
just handshake headers.

Exit status: 0 when the switch and both directions are observed, 1 otherwise
(the reason is printed as one JSON object on stdout).
"""

import argparse
import base64
import hashlib
import json
import os
import socket
import struct
import sys
import time
import urllib.parse

GUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"


def fail(reason, **extra):
    payload = {"ok": False, "reason": reason}
    payload.update(extra)
    print(json.dumps(payload, ensure_ascii=False))
    return 1


def recv_until(sock, marker, deadline):
    buf = b""
    while marker not in buf:
        if time.time() > deadline:
            raise TimeoutError("timed out waiting for %r; got %r" % (marker, buf[-200:]))
        chunk = sock.recv(4096)
        if not chunk:
            raise ConnectionError("connection closed before %r; got %r" % (marker, buf[-200:]))
        buf += chunk
    return buf


def read_exact(sock, count, deadline):
    buf = b""
    while len(buf) < count:
        if time.time() > deadline:
            raise TimeoutError("timed out reading %d bytes" % count)
        chunk = sock.recv(count - len(buf))
        if not chunk:
            raise ConnectionError("connection closed after %d/%d bytes" % (len(buf), count))
        buf += chunk
    return buf


def read_frame(sock, deadline):
    """Read one server frame; answer pings so a heartbeat cannot stall us."""
    while True:
        head = read_exact(sock, 2, deadline)
        fin = head[0] & 0x80
        opcode = head[0] & 0x0F
        masked = head[1] & 0x80
        length = head[1] & 0x7F
        if length == 126:
            length = struct.unpack("!H", read_exact(sock, 2, deadline))[0]
        elif length == 127:
            length = struct.unpack("!Q", read_exact(sock, 8, deadline))[0]
        mask = read_exact(sock, 4, deadline) if masked else b""
        payload = read_exact(sock, length, deadline) if length else b""
        if masked:
            payload = bytes(b ^ mask[i % 4] for i, b in enumerate(payload))
        if opcode == 0x9:  # ping -> pong, same payload
            send_frame(sock, 0xA, payload)
            continue
        if opcode == 0xA:  # pong (heartbeat); keep reading
            continue
        if opcode == 0x8:
            raise ConnectionError("server closed the socket: %r" % payload[:120])
        if opcode == 0x1 and fin:
            return payload


def send_frame(sock, opcode, payload):
    header = bytearray([0x80 | opcode])
    mask = os.urandom(4)
    length = len(payload)
    if length < 126:
        header.append(0x80 | length)
    elif length < 65536:
        header.append(0x80 | 126)
        header += struct.pack("!H", length)
    else:
        header.append(0x80 | 127)
        header += struct.pack("!Q", length)
    header += mask
    masked = bytes(b ^ mask[i % 4] for i, b in enumerate(payload))
    sock.sendall(bytes(header) + masked)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--origin", required=True, help="shell document origin, e.g. http://127.0.0.1:12345")
    parser.add_argument("--path", default="/api/remote.mux")
    parser.add_argument("--cookie", default="", help="Cookie header value to send (the shell adds its own upstream)")
    parser.add_argument("--timeout", type=float, default=20.0)
    parser.add_argument("--open-frame", default='{"type":"open","streamId":"probe","endpoint":"$events","payload":{"args":{}}}')
    args = parser.parse_args()

    parsed = urllib.parse.urlsplit(args.origin)
    host = parsed.hostname or "127.0.0.1"
    port = parsed.port or 80
    deadline = time.time() + args.timeout

    key = base64.b64encode(os.urandom(16)).decode()
    request = (
        "GET %s HTTP/1.1\r\n"
        "Host: %s:%d\r\n"
        "Upgrade: websocket\r\n"
        "Connection: Upgrade\r\n"
        "Sec-WebSocket-Version: 13\r\n"
        "Sec-WebSocket-Key: %s\r\n"
        "%s"
        "\r\n"
    ) % (args.path, host, port, key, ("Cookie: %s\r\n" % args.cookie) if args.cookie else "")

    try:
        sock = socket.create_connection((host, port), timeout=args.timeout)
    except OSError as error:
        return fail("connect failed: %s" % error)
    sock.settimeout(args.timeout)
    try:
        sock.sendall(request.encode())
        head = recv_until(sock, b"\r\n\r\n", deadline)
        status_line = head.split(b"\r\n", 1)[0].decode("latin-1")
        if "101" not in status_line:
            return fail("no protocol switch: %s" % status_line, status=status_line)
        accept = base64.b64encode(hashlib.sha1((key + GUID).encode()).digest()).decode()
        headers = {}
        for line in head.split(b"\r\n")[1:]:
            if b":" in line:
                name, _, value = line.partition(b":")
                headers[name.strip().lower().decode("latin-1")] = value.strip().decode("latin-1")
        # Go writes the canonical `Sec-Websocket-Accept`; header names are
        # case-insensitive (RFC 7230), the value is not.
        if headers.get("sec-websocket-accept") != accept:
            return fail(
                "101 without the matching Sec-WebSocket-Accept",
                status=status_line,
                accept=headers.get("sec-websocket-accept"),
                want=accept,
            )

        sent = args.open_frame.encode()
        send_frame(sock, 0x1, sent)
        received = read_frame(sock, deadline)
        try:
            decoded = json.loads(received.decode())
        except Exception:
            return fail("downlink frame is not JSON", status=status_line, frame=received[:200].decode("latin-1"))
        if decoded.get("type") != "item" or (decoded.get("value") or {}).get("type") != "ready":
            return fail(
                "downlink frame is not the $events ready item",
                status=status_line,
                frame=decoded,
            )
        print(
            json.dumps(
                {
                    "ok": True,
                    "status": status_line,
                    "sentBytes": len(sent),
                    "receivedBytes": len(received),
                    "receivedType": decoded.get("type"),
                    "valueType": (decoded.get("value") or {}).get("type"),
                    "clientIdPresent": bool((decoded.get("value") or {}).get("clientId")),
                },
                ensure_ascii=False,
            )
        )
        return 0
    except (TimeoutError, ConnectionError, OSError) as error:
        return fail("%s: %s" % (type(error).__name__, error))
    finally:
        try:
            sock.close()
        except OSError:
            pass


if __name__ == "__main__":
    sys.exit(main())