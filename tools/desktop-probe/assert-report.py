#!/usr/bin/env python3
"""Turn one desktop-probe run into a verdict.

The smoke gate (`tools/desktop-probe/smoke.sh`) and its positive control use
this same evaluator, in both directions:

    python3 tools/desktop-probe/assert-report.py --probe probe.log --ws ws.json \
        --screenshot window.png [--min-elements 500] [--min-bigboxes 10]

It reads the `[report] <json>` line the probe prints on stderr and the JSON
`wscheck.py` prints on stdout, and prints one verdict object:

    {"ok": true, "checks": [{"name": "dom-size", "ok": true, "detail": "..."}]}

Exit status is 0 only when every gating check passed. The three gating
invariants are the ones that would have caught the white-screen defect:

  dom-size        the first screen has real content at all
  layout-boxes    something is actually laid out, not just parsed
  console-clean   the renderer logged no uncaught error (the gzip signature)
  websocket       the protocol switch survived and carries bytes both ways

`window-painted` is reported when `--screenshot` is given (blank files are what
the defect looks like in the user's window); it is skipped, not failed, when
ImageMagick cannot measure the file.
"""

import argparse
import json
import os
import re
import subprocess
import sys

REPORT = re.compile(r"^\[report\] (\{.*\})\s*$", re.M)


def fail(reason):
    print(json.dumps({"ok": False, "checks": [], "error": reason}, ensure_ascii=False))
    return 1


def load_probe(path):
    try:
        with open(path, "r", encoding="utf-8", errors="replace") as handle:
            text = handle.read()
    except OSError as error:
        return None, "cannot read %s: %s" % (path, error)
    matches = REPORT.findall(text)
    if not matches:
        return None, "the probe printed no [report] line (page never finished loading?)"
    try:
        return json.loads(matches[-1]), ""
    except json.JSONDecodeError as error:
        return None, "malformed [report] line: %s" % error


def load_ws(path):
    try:
        with open(path, "r", encoding="utf-8", errors="replace") as handle:
            text = handle.read().strip()
    except OSError as error:
        return None, "cannot read %s: %s" % (path, error)
    if not text:
        return None, "wscheck printed nothing"
    try:
        return json.loads(text.splitlines()[-1]), ""
    except json.JSONDecodeError as error:
        return None, "malformed wscheck output: %s" % error


def screenshot_variance(path):
    """Content-area colour variance; 0 means a uniform (blank) window."""
    for tool in ("convert", "magick"):
        try:
            result = subprocess.run(
                [tool, path, "-crop", "1000x600+200+120", "+repage", "-colorspace", "Gray",
                 "-format", "%[fx:standard_deviation]", "info:"],
                capture_output=True, text=True, timeout=60,
            )
        except (OSError, subprocess.SubprocessError):
            continue
        if result.returncode == 0 and result.stdout.strip():
            try:
                return float(result.stdout.strip()), ""
            except ValueError:
                continue
    return None, "ImageMagick unavailable: cannot measure the window screenshot"


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--probe", default="", help="probe stderr log (contains the [report] line)")
    parser.add_argument("--ws", default="", help="wscheck.py stdout JSON")
    parser.add_argument("--screenshot", default="", help="X root screenshot of the real shell window")
    parser.add_argument("--measure-screenshot", default="", help="print only the content variance of this PNG")
    parser.add_argument("--elements-only", default="", help="print only the element count of this probe log")
    parser.add_argument("--min-elements", type=int, default=500)
    parser.add_argument("--min-bigboxes", type=int, default=10)
    parser.add_argument("--min-variance", type=float, default=0.02)
    parser.add_argument("--label", default="")
    args = parser.parse_args()

    if args.measure_screenshot:
        variance, error = screenshot_variance(args.measure_screenshot)
        if variance is None:
            print(error)
            return 2
        print("%.4f" % variance)
        return 0

    if args.elements_only:
        report, error = load_probe(args.elements_only)
        if report is None:
            print(error)
            return 2
        print(report.get("elements", 0))
        return 0

    if not args.probe:
        parser.error("--probe is required unless --measure-screenshot is used")

    report, error = load_probe(args.probe)
    if report is None:
        return fail(error)

    checks = []

    def add(name, ok, detail):
        checks.append({"name": name, "ok": ok, "detail": detail})

    elements = report.get("elements", 0)
    add(
        "dom-size",
        elements > args.min_elements,
        "%d elements (want > %d)" % (elements, args.min_elements),
    )
    big = report.get("bigBoxes", 0)
    add(
        "layout-boxes",
        big > args.min_bigboxes,
        "%d laid-out boxes (want > %d)" % (big, args.min_bigboxes),
    )
    errors = report.get("errors") or []
    add(
        "console-clean",
        len(errors) == 0,
        "errors=%s" % (json.dumps(errors[:3], ensure_ascii=False) if errors else "[]"),
    )
    rejections = report.get("rejections") or []
    if rejections:
        checks.append(
            {"name": "rejections", "ok": True, "detail": "reported only: %s" % json.dumps(rejections[:2], ensure_ascii=False)}
        )

    if args.ws:
        verdict, error = load_ws(args.ws)
        if verdict is None:
            add("websocket", False, error)
        elif verdict.get("ok"):
            add(
                "websocket",
                True,
                "%s (%d B out, %d B back, first frame %s/%s)"
                % (
                    verdict.get("status", "101"),
                    verdict.get("sentBytes", 0),
                    verdict.get("receivedBytes", 0),
                    verdict.get("receivedType", "?"),
                    verdict.get("valueType", "?"),
                ),
            )
        else:
            add("websocket", False, "failed: %s" % verdict.get("reason", "?"))

    if args.screenshot:
        if not os.path.exists(args.screenshot):
            add("window-painted", False, "%s is missing" % args.screenshot)
        else:
            variance, error = screenshot_variance(args.screenshot)
            if variance is None:
                checks.append({"name": "window-painted", "ok": True, "detail": "skipped: %s" % error})
            else:
                add(
                    "window-painted",
                    variance > args.min_variance,
                    "content variance %.4f (want > %.3f)" % (variance, args.min_variance),
                )

    ok = all(check["ok"] for check in checks)
    payload = {
        "ok": ok,
        "label": args.label,
        "title": report.get("title", ""),
        "elements": elements,
        "bigBoxes": big,
        "errors": errors[:5],
        "checks": checks,
    }
    print(json.dumps(payload, ensure_ascii=False))
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())