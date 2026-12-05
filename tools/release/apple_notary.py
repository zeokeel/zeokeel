#!/usr/bin/env python3
"""Submit a build to Apple's notary service over HTTP — the same calls
`xcrun notarytool submit --wait` makes — from Linux, with no Apple tooling.

`notarytool` is a thin client over App Store Connect's notary v2 API:

    POST {base}/notary/v2/submissions            (body: the zip/dmg/pkg bytes)
    GET  {base}/notary/v2/submissions/{id}       (poll: In Progress → Accepted)
    GET  {base}/notary/v2/submissions/{id}/logs  (the JSON-lines log on failure)

Authentication is a short-lived ES256 JWT signed with the App Store Connect API
private key (.p8): iss = the key's Issuer ID, kid = the Key ID,
aud = "appstoreconnect-v1", exp <= 20 minutes. This script builds and signs that
token with `openssl` and the standard library only, so a release job can notarize
on a Linux runner. Signing the .app itself still needs a codesign implementation
(rcodesign); this file only covers the notary half.

Usage:
  tools/release/apple_notary.py submit --file ZeoKeel.zip \\
      --api-key AuthKey_ABC123.p8 --api-key-id ABC123 --issuer 6f2b... \\
      --wait

  # Show what would be sent, sign the JWT, make no request:
  tools/release/apple_notary.py submit --file ZeoKeel.zip --api-key ... \\
      --api-key-id ABC123 --issuer 6f2b... --dry-run

Exit codes: 0 accepted, 1 the notary rejected the build or the request failed,
2 the wait timed out (the submission may still finish; the id is printed).
"""

from __future__ import annotations

import argparse
import base64
import datetime
import hashlib
import hmac
import json
import os
import re
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request
from urllib.parse import quote

DEFAULT_BASE = "https://appstoreconnect.apple.com"
AUDIENCE = "appstoreconnect-v1"
TOKEN_LIFETIME = 1200  # seconds; Apple rejects tokens older than 20 minutes
TERMINAL = {"Accepted", "Invalid", "Rejected"}
CHUNK = 8 * 1024 * 1024      # read size while hashing the archive
PART_SIZE = 16 * 1024 * 1024  # S3 multipart part size (above the 5 MiB minimum)


def b64url(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode("ascii")


def der_to_raw_ecdsa(signature: bytes) -> bytes:
    """Convert an ASN.1 DER ECDSA signature into the JWS raw R||S form (64 bytes)."""
    def read_tlv(buf: bytes, pos: int) -> tuple[int, bytes, int]:
        tag = buf[pos]
        length = buf[pos + 1]
        pos += 2
        if length & 0x80:
            count = length & 0x7F
            length = int.from_bytes(buf[pos : pos + count], "big")
            pos += count
        return tag, buf[pos : pos + length], pos + length

    tag, body, _ = read_tlv(signature, 0)
    if tag != 0x30:
        raise ValueError("not a DER SEQUENCE")
    out = bytearray()
    pos = 0
    for _ in range(2):
        tag, value, pos = read_tlv(body, pos)
        if tag != 0x02:
            raise ValueError("not a DER INTEGER")
        value = value.lstrip(b"\x00")
        if len(value) > 32:
            raise ValueError("ECDSA integer longer than 32 bytes")
        out += value.rjust(32, b"\x00")
    return bytes(out)


def sign_es256(key_path: str, message: bytes) -> bytes:
    """Sign with the P-256 key in a .p8 file via openssl, return the raw signature."""
    if not os.path.isfile(key_path):
        raise SystemExit(f"apple_notary: API key file {key_path} does not exist")
    with tempfile.TemporaryDirectory() as tmp:
        payload = os.path.join(tmp, "payload")
        signature = os.path.join(tmp, "signature.der")
        with open(payload, "wb") as handle:
            handle.write(message)
        run = subprocess.run(
            ["openssl", "dgst", "-sha256", "-sign", key_path, "-out", signature, payload],
            capture_output=True,
        )
        if run.returncode != 0:
            raise SystemExit(
                "apple_notary: openssl could not sign the token: "
                + run.stderr.decode("utf-8", "replace").strip()
            )
        with open(signature, "rb") as handle:
            return der_to_raw_ecdsa(handle.read())


def make_token(key_path: str, key_id: str, issuer: str, now: int | None = None) -> str:
    issued = now if now is not None else int(time.time())
    header = {"alg": "ES256", "kid": key_id, "typ": "JWT"}
    claims = {"iss": issuer, "iat": issued, "exp": issued + TOKEN_LIFETIME, "aud": AUDIENCE}
    signing_input = (
        b64url(json.dumps(header, separators=(",", ":")).encode())
        + "."
        + b64url(json.dumps(claims, separators=(",", ":")).encode())
    )
    signature = sign_es256(key_path, signing_input.encode("ascii"))
    return signing_input + "." + b64url(signature)


class S3MultipartUpload:
    """SigV4-signed multipart upload against the S3 object the notary reserved.

    Apple returns only temporary credentials plus a bucket and key, so the
    upload is built here with the standard library (the release runner installs
    no AWS SDK). Every request carries `x-amz-security-token`: these credentials
    are scoped to this one object and expire quickly.
    """

    def __init__(
        self,
        bucket: str,
        object_key: str,
        access_key: str,
        secret_key: str,
        session_token: str,
        region: str = "us-west-2",
        endpoint: str = "https://s3.us-west-2.amazonaws.com",
    ) -> None:
        self.bucket = bucket
        self.object_key = object_key
        self.access_key = access_key
        self.secret_key = secret_key
        self.session_token = session_token
        self.region = region
        self.endpoint = endpoint.rstrip("/")
        self.host = self.endpoint.split("//", 1)[1]
        # Path-style bucket addressing: no DNS wildcard, no virtual-host rewrite.
        self.base_path = "/" + quote(bucket + "/" + object_key, safe="/~")

    def _sign(self, method: str, query: str, payload_hash: str, extra: dict[str, str]) -> dict[str, str]:
        now = datetime.datetime.now(datetime.timezone.utc)
        amz_date = now.strftime("%Y%m%dT%H%M%SZ")
        date_stamp = now.strftime("%Y%m%d")
        headers = {
            "host": self.host,
            "x-amz-content-sha256": payload_hash,
            "x-amz-date": amz_date,
            "x-amz-security-token": self.session_token,
        }
        headers.update({name.lower(): value for name, value in extra.items()})
        signed_headers = ";".join(sorted(headers))
        canonical_headers = "".join(f"{name}:{headers[name]}\n" for name in sorted(headers))
        canonical_request = "\n".join(
            [method, self.base_path, query, canonical_headers, signed_headers, payload_hash]
        )
        scope = f"{date_stamp}/{self.region}/s3/aws4_request"
        string_to_sign = "\n".join(
            [
                "AWS4-HMAC-SHA256",
                amz_date,
                scope,
                hashlib.sha256(canonical_request.encode()).hexdigest(),
            ]
        )

        def keyed(key: bytes, message: str) -> bytes:
            return hmac.new(key, message.encode(), hashlib.sha256).digest()

        key = keyed(f"AWS4{self.secret_key}".encode(), date_stamp)
        key = keyed(key, self.region)
        key = keyed(key, "s3")
        key = keyed(key, "aws4_request")
        signature = hmac.new(key, string_to_sign.encode(), hashlib.sha256).hexdigest()
        headers["Authorization"] = (
            f"AWS4-HMAC-SHA256 Credential={self.access_key}/{scope}, "
            f"SignedHeaders={signed_headers}, Signature={signature}"
        )
        return headers

    def _request(self, method: str, query: str = "", payload: bytes = b"", extra: dict[str, str] | None = None) -> tuple[dict, bytes]:
        headers = self._sign(method, query, hashlib.sha256(payload).hexdigest(), extra or {})
        url = f"{self.endpoint}{self.base_path}" + (f"?{query}" if query else "")
        request = urllib.request.Request(url, data=payload if payload else None, method=method)
        for name, value in headers.items():
            request.add_header(name, value)
        try:
            with urllib.request.urlopen(request, timeout=600) as response:
                return dict(response.headers), response.read()
        except urllib.error.HTTPError as error:
            detail = error.read().decode("utf-8", "replace")[:1000]
            raise SystemExit(
                f"apple_notary: S3 {method} failed with HTTP {error.code}: {detail}"
            )
        except urllib.error.URLError as error:
            raise SystemExit(f"apple_notary: cannot reach S3 ({self.host}): {error.reason}")

    def upload(self, archive: str, size: int) -> None:
        headers, body = self._request("POST", query="uploads=")
        found = re.search(r"<UploadId>([^<]+)</UploadId>", body.decode("utf-8", "replace"))
        if not found:
            raise SystemExit(
                "apple_notary: S3 did not return a multipart upload id: "
                + body.decode("utf-8", "replace")[:500]
            )
        upload_id = found.group(1)
        parts: list[tuple[int, str]] = []
        try:
            with open(archive, "rb") as handle:
                for number, offset in enumerate(range(0, size, PART_SIZE), start=1):
                    piece = handle.read(PART_SIZE)
                    if not piece:
                        break
                    part_headers, _ = self._request(
                        "PUT",
                        query=f"partNumber={number}&uploadId={quote(upload_id, safe='')}",
                        payload=piece,
                    )
                    etag = (part_headers.get("ETag") or part_headers.get("Etag") or "").strip('"')
                    if not etag:
                        raise SystemExit(f"apple_notary: S3 returned no ETag for part {number}")
                    parts.append((number, etag))
                    print(
                        f"apple_notary: part {number} uploaded "
                        f"({min(offset + len(piece), size)}/{size} bytes)",
                        flush=True,
                    )
            manifest = "<CompleteMultipartUpload>" + "".join(
                f"<Part><PartNumber>{number}</PartNumber><ETag>\"{etag}\"</ETag></Part>"
                for number, etag in parts
            ) + "</CompleteMultipartUpload>"
            self._request(
                "POST",
                query=f"uploadId={quote(upload_id, safe='')}",
                payload=manifest.encode(),
                # S3 signs the complete request as XML; omitting this header makes
                # the signature mismatch (SignatureDoesNotMatch, HTTP 403).
                extra={"content-type": "application/xml"},
            )
        except SystemExit:
            # Leave no dangling multipart upload behind on a failed run.
            try:
                self._request("DELETE", query=f"uploadId={quote(upload_id, safe='')}")
            except SystemExit:
                pass
            raise


class Notary:
    def __init__(self, base_url: str, token: str) -> None:
        self.base = base_url.rstrip("/")
        self.token = token

    def _request(self, method: str, path: str, body: bytes | None = None, headers=None):
        request = urllib.request.Request(self.base + path, data=body, method=method)
        request.add_header("Authorization", "Bearer " + self.token)
        request.add_header("Accept", "application/json")
        for name, value in (headers or {}).items():
            request.add_header(name, value)
        try:
            with urllib.request.urlopen(request, timeout=300) as response:
                payload = response.read()
                return response.status, payload
        except urllib.error.HTTPError as error:
            return error.code, error.read()
        except urllib.error.URLError as error:
            raise SystemExit(f"apple_notary: cannot reach {self.base}: {error.reason}")

    def create(self, name: str, digest: str, size: int) -> dict:
        """Reserve a submission and receive the S3 credentials for the upload."""
        body = json.dumps(
            {"submissionName": name, "sha256": digest, "fileSize": size}
        ).encode()
        status, payload = self._request(
            "POST", "/notary/v2/submissions", body, {"Content-Type": "application/json"}
        )
        if status not in (200, 201):
            raise SystemExit(
                f"apple_notary: creating the submission failed with HTTP {status}: "
                + payload.decode("utf-8", "replace")[:2000]
            )
        return json.loads(payload)["data"]

    def commit(self, submission_id: str) -> dict:
        """Tell Apple the upload finished so it can start processing."""
        status, payload = self._request(
            "POST",
            f"/notary/v2/submissions/{submission_id}/commit",
            json.dumps({}).encode(),
            {"Content-Type": "application/json"},
        )
        if status not in (200, 201):
            raise SystemExit(
                f"apple_notary: committing the submission failed with HTTP {status}: "
                + payload.decode("utf-8", "replace")[:2000]
            )
        data = json.loads(payload)["data"]
        return {"id": data["id"], "status": data.get("attributes", {}).get("status", "")}

    def submit(self, archive: str) -> dict:
        """Submit one archive using Apple's documented notary v2 flow.

        The archive is NOT posted to the notary endpoint: Apple answers the
        reservation with temporary S3 credentials plus a bucket and object key,
        the bytes go to S3 as a SigV4-signed multipart upload, and a commit
        starts processing. Posting the archive directly (what this script used
        to do) is rejected by the API gateway with 413/504 for anything past a
        couple of megabytes.
        """
        digest = hashlib.sha256()
        with open(archive, "rb") as handle:
            for chunk in iter(lambda: handle.read(CHUNK), b""):
                digest.update(chunk)
        size = os.path.getsize(archive)
        data = self.create(os.path.basename(archive), digest.hexdigest(), size)
        submission_id = data["id"]
        attributes = data.get("attributes") or {}
        missing = [
            name
            for name in ("awsAccessKeyId", "awsSecretAccessKey", "awsSessionToken", "bucket", "object")
            if not attributes.get(name)
        ]
        if missing:
            raise SystemExit(
                "apple_notary: the notary did not return upload credentials "
                f"(missing {', '.join(missing)})"
            )
        uploader = S3MultipartUpload(
            bucket=attributes["bucket"],
            object_key=attributes["object"],
            access_key=attributes["awsAccessKeyId"],
            secret_key=attributes["awsSecretAccessKey"],
            session_token=attributes["awsSessionToken"],
        )
        uploader.upload(archive, size)
        print(
            f"apple_notary: uploaded {size} bytes to s3://{uploader.bucket}",
            flush=True,
        )
        # Apple starts processing as soon as the S3 object lands; there is no
        # separate commit endpoint (POST/PATCH .../commit are 404).
        return {"id": submission_id, "status": ""}

    def status(self, submission_id: str) -> str:
        status, payload = self._request("GET", f"/notary/v2/submissions/{submission_id}")
        if status != 200:
            raise SystemExit(
                f"apple_notary: status query failed with HTTP {status}: "
                + payload.decode("utf-8", "replace")[:2000]
            )
        return json.loads(payload)["data"].get("attributes", {}).get("status", "")

    def logs(self, submission_id: str) -> list[str]:
        status, payload = self._request(
            "GET", f"/notary/v2/submissions/{submission_id}/logs"
        )
        if status != 200:
            return [f"(log list unavailable: HTTP {status})"]
        # The endpoint answers with one `submissionsLog` object whose
        # `developerLogUrl` is a presigned JSON-lines URL, not a list of entries.
        data = json.loads(payload).get("data") or {}
        url = (data.get("attributes") or {}).get("developerLogUrl", "") if isinstance(data, dict) else ""
        if not url:
            return ["(logs unavailable: the notary returned no developerLogUrl)"]
        lines: list[str] = []
        try:
            with urllib.request.urlopen(url, timeout=120) as response:
                for raw in response.read().decode("utf-8", "replace").splitlines():
                    lines.append(raw)
        except (urllib.error.URLError, OSError) as error:
            lines.append(f"(cannot fetch the notary log: {error})")
        return lines


def wait_for(notary: Notary, submission_id: str, timeout: int, interval: int) -> str:
    deadline = time.time() + timeout
    status = notary.status(submission_id)
    while status not in TERMINAL:
        if time.time() >= deadline:
            print(
                f"apple_notary: still '{status}' after {timeout}s; submission {submission_id} "
                "may finish later — re-check it before publishing",
                file=sys.stderr,
            )
            raise SystemExit(2)
        print(f"apple_notary: {submission_id} is '{status}'; waiting {interval}s", flush=True)
        time.sleep(interval)
        status = notary.status(submission_id)
    return status


def describe_key(path: str) -> str | None:
    match = re.search(r"AuthKey_([A-Z0-9]+)\.p8$", os.path.basename(path))
    return match.group(1) if match else None


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(
        description="Submit a build to Apple's notary service over HTTP (no Apple tooling)."
    )
    sub = parser.add_subparsers(dest="command", required=True)
    submit = sub.add_parser("submit", help="submit an archive and optionally wait")
    submit.add_argument("--file", required=True, help="zip/dmg/pkg to notarize")
    submit.add_argument("--api-key", required=True, help="App Store Connect API .p8 key")
    submit.add_argument(
        "--api-key-id",
        default="",
        help="API key id (default: read from AuthKey_<id>.p8)",
    )
    submit.add_argument("--issuer", required=True, help="API key issuer id")
    submit.add_argument("--wait", action="store_true", help="poll until the notary decides")
    submit.add_argument("--timeout", type=int, default=3600, help="max wait in seconds")
    submit.add_argument("--poll-interval", type=int, default=15)
    submit.add_argument("--base-url", default=DEFAULT_BASE, help="override the API root")
    submit.add_argument("--dry-run", action="store_true", help="sign the JWT but send nothing")
    args = parser.parse_args(argv)

    if not os.path.isfile(args.file):
        raise SystemExit(f"apple_notary: {args.file} does not exist")
    key_id = args.api_key_id or describe_key(args.api_key)
    if not key_id:
        raise SystemExit(
            "apple_notary: --api-key-id is required (the file name is not AuthKey_<id>.p8)"
        )

    with open(args.file, "rb") as handle:
        digest = hashlib.sha256(handle.read()).hexdigest()
    token = make_token(args.api_key, key_id, args.issuer)

    if args.dry_run:
        header = token.split(".")[0]
        claims = json.loads(
            base64.urlsafe_b64decode(token.split(".")[1] + "==").decode()
        )
        print(f"apple_notary: dry run, no request sent")
        print(f"  archive : {args.file} ({os.path.getsize(args.file)} bytes, sha256 {digest})")
        print(f"  base    : {args.base_url}")
        print(f"  jwt     : header {json.loads(base64.urlsafe_b64decode(header + '=='))}")
        print(f"  claims  : {claims}")
        print(f"  POST {args.base_url.rstrip('/')}/notary/v2/submissions (reserve; returns S3 credentials)")
        print(f"  then SigV4 multipart upload of the archive to S3, {PART_SIZE} bytes per part")
        if args.wait:
            print("  then GET .../notary/v2/submissions/{id} until Accepted/Invalid/Rejected")
        return 0

    notary = Notary(args.base_url, token)
    created = notary.submit(args.file)
    print(f"apple_notary: submitted {os.path.basename(args.file)} as {created['id']} "
          f"(status {created['status'] or 'unknown'})")

    status = created["status"]
    if args.wait and status not in TERMINAL:
        status = wait_for(notary, created["id"], args.timeout, max(1, args.poll_interval))

    if status == "Accepted":
        print(f"apple_notary: submission {created['id']} accepted")
        return 0

    print(
        f"apple_notary: submission {created['id']} is '{status or 'unknown'}'",
        file=sys.stderr,
    )
    for line in notary.logs(created["id"]):
        print(line, file=sys.stderr)
    return 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))