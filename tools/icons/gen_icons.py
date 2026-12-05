#!/usr/bin/env python3
"""Render the ZeoKeel icon set from logo/*.svg and write it where Wails and the
packagers look for it (HANDOFF D15 brand, stage 4 packaging).

Nothing this script writes is committed: an icon is a derivative of the
artwork, and a checked-in copy is a copy that drifts from it. `make icons`
regenerates everything, and `build/icons/manifest.json` records the source
digests plus the sha256 and size of every output, so a package can be traced
back to the artwork it was built from.

Sources
  logo/logo.svg        the coloured mark on its plate  -> app icon (all sizes)
  logo/logo-dark.svg   the mark alone on transparency  -> tray image

Outputs (default build/icons)
  hicolor/<N>x<N>/apps/zeokeel.png   Linux icon theme (deb, tar.gz)
  scalable/apps/zeokeel.svg          the same artwork as a vector fallback
  zeokeel.ico                        Windows exe resource + portable zip
  zeokeel.icns                       macOS Contents/Resources/AppIcon.icns
  app-icon-1024.png                  application.Options.Icon (Wails) / bundle art
  tray-32.png tray-64.png            SystemTray icon (the mark, no plate)
  manifest.json                      sources, renderer, sizes, sha256, consumers

Rendering has to be librsvg: MSVG/inkscape delegates flatten the artwork's
gradients, so this script refuses any renderer it cannot name. It uses
`rsvg-convert` when present (CI installs librsvg2-bin) and otherwise calls the
same librsvg through the gdk-pixbuf loader with ctypes, which needs no CLI.
PNG/ICO/ICNS are written with the standard library only, so the icon step has no
Python dependency.

Usage
  python3 tools/icons/gen_icons.py [--out DIR] [--renderer auto|rsvg|gdk-pixbuf]
  python3 tools/icons/gen_icons.py --verify build/icons/manifest.json

--verify re-hashes the files named by a manifest and fails if any of them is
missing or has changed; it does not re-render (the artwork may have moved on).
"""

from __future__ import annotations

import argparse
import ctypes
import ctypes.util
import hashlib
import json
import os
import re
import shutil
import struct
import subprocess
import tempfile
import sys
import zlib

# --- size tables ------------------------------------------------------------

# The Linux icon theme sizes the deb and the tarball install.
LINUX_SIZES = (16, 24, 32, 48, 64, 128, 256, 512)

# Windows .ico: the small sizes Explorer asks for plus the 256 PNG entry.
ICO_SIZES = (16, 24, 32, 48, 64, 128, 256)

# macOS .icns: 1x and 2x of 16/32/128/256 plus the 512/1024 masters.
ICNS_TYPES = (
    ("icp4", 16),
    ("icp5", 32),
    ("icp6", 64),
    ("ic07", 128),
    ("ic08", 256),
    ("ic09", 512),
    ("ic10", 1024),
    ("ic11", 32),   # 16x16@2x
    ("ic12", 64),   # 32x32@2x
    ("ic13", 256),  # 128x128@2x
    ("ic14", 512),  # 256x256@2x
)

# The app master plus the tray mark.
APP_SIZES = sorted(set(LINUX_SIZES) | set(ICO_SIZES) | {size for _, size in ICNS_TYPES})
TRAY_SIZES = (32, 64)

DEFAULT_SVG = "logo/logo.svg"
DEFAULT_MARK = "logo/logo-dark.svg"


# --- small helpers ----------------------------------------------------------


def sha256(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def fail(message: str) -> "NoReturn":  # noqa: F821 - kept readable at call sites
    print(f"gen_icons: {message}", file=sys.stderr)
    raise SystemExit(1)


def read_bytes(path: str) -> bytes:
    with open(path, "rb") as handle:
        return handle.read()


# --- PNG --------------------------------------------------------------------


def png_encode(width: int, height: int, rgba: bytes) -> bytes:
    """Encode 8-bit RGBA rows as a PNG with no ancillary chunks (deterministic)."""
    stride = width * 4
    if len(rgba) != stride * height:
        raise ValueError(f"pixel buffer is {len(rgba)} bytes, want {stride * height}")

    def chunk(kind: bytes, payload: bytes) -> bytes:
        return (
            struct.pack(">I", len(payload))
            + kind
            + payload
            + struct.pack(">I", zlib.crc32(kind + payload) & 0xFFFFFFFF)
        )

    raw = bytearray()
    for row in range(height):
        raw.append(0)  # filter: none
        raw += rgba[row * stride : (row + 1) * stride]
    header = struct.pack(">IIBBBBB", width, height, 8, 6, 0, 0, 0)
    return (
        b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", header)
        + chunk(b"IDAT", zlib.compress(bytes(raw), 9))
        + chunk(b"IEND", b"")
    )


def png_decode(data: bytes) -> tuple[int, int, bytes]:
    """Decode an 8-bit RGB/RGBA, non-interlaced PNG into (width, height, RGBA)."""
    if not data.startswith(b"\x89PNG\r\n\x1a\n"):
        raise ValueError("not a PNG")
    pos = 8
    width = height = depth = color = interlace = 0
    idat = bytearray()
    while pos < len(data):
        (length,) = struct.unpack(">I", data[pos : pos + 4])
        kind = data[pos + 4 : pos + 8]
        payload = data[pos + 8 : pos + 8 + length]
        pos += 12 + length
        if kind == b"IHDR":
            width, height, depth, color, _, _, interlace = struct.unpack(">IIBBBBB", payload)
        elif kind == b"IDAT":
            idat += payload
        elif kind == b"IEND":
            break
    if depth != 8 or interlace != 0 or color not in (2, 6):
        raise ValueError(f"unsupported PNG depth={depth} color={color} interlace={interlace}")
    channels = 4 if color == 6 else 3
    stride = width * channels
    raw = zlib.decompress(bytes(idat))
    if len(raw) != (stride + 1) * height:
        raise ValueError("PNG data size mismatch")

    out = bytearray(height * stride)
    prev = bytearray(stride)
    for row in range(height):
        base = row * (stride + 1)
        kind = raw[base]
        line = bytearray(raw[base + 1 : base + 1 + stride])
        if kind == 1:  # Sub
            for i in range(channels, stride):
                line[i] = (line[i] + line[i - channels]) & 0xFF
        elif kind == 2:  # Up
            for i in range(stride):
                line[i] = (line[i] + prev[i]) & 0xFF
        elif kind == 3:  # Average
            for i in range(stride):
                left = line[i - channels] if i >= channels else 0
                line[i] = (line[i] + ((left + prev[i]) >> 1)) & 0xFF
        elif kind == 4:  # Paeth
            for i in range(stride):
                a = line[i - channels] if i >= channels else 0
                b = prev[i]
                c = prev[i - channels] if i >= channels else 0
                p = a + b - c
                pa, pb, pc = abs(p - a), abs(p - b), abs(p - c)
                pred = a if (pa <= pb and pa <= pc) else (b if pb <= pc else c)
                line[i] = (line[i] + pred) & 0xFF
        elif kind != 0:
            raise ValueError(f"bad PNG filter {kind}")
        out[row * stride : (row + 1) * stride] = line
        prev = line
    if channels == 4:
        return width, height, bytes(out)
    rgba = bytearray(width * height * 4)
    for i in range(width * height):
        rgba[4 * i : 4 * i + 3] = out[3 * i : 3 * i + 3]
        rgba[4 * i + 3] = 0xFF
    return width, height, bytes(rgba)


def png_size(data: bytes) -> tuple[int, int]:
    width, height, _, _ = struct.unpack(">IIBB", data[16:26])
    return width, height


# --- renderers --------------------------------------------------------------


class RsvgConvert:
    name = "rsvg-convert"

    def __init__(self) -> None:
        self.path = shutil.which("rsvg-convert") or ""
        if not self.path:
            fail("rsvg-convert is not installed (Debian/Ubuntu: apt install librsvg2-bin)")
        out = subprocess.run(
            [self.path, "--version"], capture_output=True, text=True, check=False
        )
        self.version = out.stdout.strip().splitlines()[0] if out.stdout.strip() else "unknown"

    def render(self, svg: str, size: int) -> tuple[int, int, bytes]:
        # librsvg's `-o -` is not a stdout alias in every release (2.60 writes
        # an empty file named "-"), so render to a temporary file and read it
        # back: that behaves the same on every version.
        with tempfile.TemporaryDirectory(prefix="zeokeel-icon-") as directory:
            target = os.path.join(directory, "icon.png")
            out = subprocess.run(
                [self.path, "-w", str(size), "-h", str(size), "-o", target, svg],
                capture_output=True,
                check=False,
            )
            if out.returncode != 0:
                fail(f"rsvg-convert {svg} at {size}px failed: {out.stderr.decode('utf-8', 'replace')}")
            try:
                with open(target, "rb") as rendered:
                    data = rendered.read()
            except OSError as exc:
                fail(f"rsvg-convert {svg} at {size}px wrote no file: {exc}")
        width, height, rgba = png_decode(data)
        if (width, height) != (size, size):
            fail(f"rsvg-convert rendered {width}x{height} for a {size}px request")
        return width, height, rgba


class GdkPixbuf:
    """The same librsvg, through the gdk-pixbuf SVG loader and no CLI.

    gdk-pixbuf renders the gradients correctly because the loader is librsvg,
    not MSVG; this path exists so a dev machine without rsvg-convert (but with
    GTK installed) can still regenerate the set.
    """

    name = "gdk-pixbuf (librsvg loader)"

    def __init__(self) -> None:
        libname = ctypes.util.find_library("gdk_pixbuf-2.0") or "libgdk_pixbuf-2.0.so.0"
        try:
            self.lib = ctypes.CDLL(libname)
        except OSError as exc:
            fail(f"cannot load gdk-pixbuf ({libname}): {exc}")
        lib = self.lib
        lib.gdk_pixbuf_new_from_file_at_scale.restype = ctypes.c_void_p
        lib.gdk_pixbuf_new_from_file_at_scale.argtypes = [
            ctypes.c_char_p,
            ctypes.c_int,
            ctypes.c_int,
            ctypes.c_int,
            ctypes.POINTER(ctypes.c_void_p),
        ]
        lib.gdk_pixbuf_get_pixels.restype = ctypes.c_void_p
        lib.gdk_pixbuf_get_pixels.argtypes = [ctypes.c_void_p]
        for func in (
            "gdk_pixbuf_get_width",
            "gdk_pixbuf_get_height",
            "gdk_pixbuf_get_rowstride",
            "gdk_pixbuf_get_n_channels",
            "gdk_pixbuf_get_has_alpha",
        ):
            getattr(lib, func).restype = ctypes.c_int
            getattr(lib, func).argtypes = [ctypes.c_void_p]
        lib.g_object_unref.argtypes = [ctypes.c_void_p]
        self.version = "gdk-pixbuf SVG loader (librsvg)"

    def render(self, svg: str, size: int) -> tuple[int, int, bytes]:
        lib = self.lib
        err = ctypes.c_void_p()
        pix = lib.gdk_pixbuf_new_from_file_at_scale(
            svg.encode(), size, size, 1, ctypes.byref(err)
        )
        if not pix:
            fail(f"gdk-pixbuf cannot render {svg} at {size}px (is the SVG loader installed?)")
        try:
            width = lib.gdk_pixbuf_get_width(pix)
            height = lib.gdk_pixbuf_get_height(pix)
            stride = lib.gdk_pixbuf_get_rowstride(pix)
            channels = lib.gdk_pixbuf_get_n_channels(pix)
            alpha = lib.gdk_pixbuf_get_has_alpha(pix)
            if (width, height) != (size, size):
                fail(f"gdk-pixbuf rendered {width}x{height} for a {size}px request")
            buf = ctypes.string_at(lib.gdk_pixbuf_get_pixels(pix), stride * height)
        finally:
            lib.g_object_unref(pix)
        if channels not in (3, 4):
            fail(f"unexpected channel count {channels}")
        rgba = bytearray(width * height * 4)
        src_alpha = channels == 4 and alpha
        for y in range(height):
            row = buf[y * stride : y * stride + width * channels]
            dst = y * width * 4
            if channels == 4 and src_alpha:
                rgba[dst : dst + width * 4] = row
            else:
                for x in range(width):
                    i = x * channels
                    o = dst + x * 4
                    rgba[o] = row[i]
                    rgba[o + 1] = row[i + 1]
                    rgba[o + 2] = row[i + 2]
                    rgba[o + 3] = row[i + 3] if channels == 4 else 0xFF
        return width, height, bytes(rgba)


def make_renderer(choice: str):
    if choice == "rsvg":
        return RsvgConvert()
    if choice == "gdk-pixbuf":
        return GdkPixbuf()
    if shutil.which("rsvg-convert"):
        return RsvgConvert()
    return GdkPixbuf()


# --- ICO / ICNS -------------------------------------------------------------


def ico_entry(size: int, width: int, height: int, rgba: bytes) -> bytes:
    """One .ico image: PNG for 256px (Vista+), otherwise a 32-bit DIB + mask."""
    if size >= 256:
        return png_encode(width, height, rgba)
    header = struct.pack(
        "<IiiHHIIiiII", 40, width, height * 2, 1, 32, 0, 0, 0, 0, 0, 0
    )
    xor = bytearray()
    for y in range(height - 1, -1, -1):
        row = rgba[y * width * 4 : (y + 1) * width * 4]
        for x in range(width):
            r, g, b, a = row[4 * x : 4 * x + 4]
            xor += bytes((b, g, r, a))
    mask_row = ((width + 31) // 32) * 4
    xor += bytes(mask_row * height)  # all-zero AND mask; alpha drives transparency
    return header + bytes(xor)


def write_ico(path: str, rendered: dict[int, tuple[int, int, bytes]]) -> None:
    blobs = [(size, ico_entry(size, *rendered[size])) for size in sorted(rendered)]
    header = struct.pack("<HHH", 0, 1, len(blobs))
    entries = b""
    offset = len(header) + 16 * len(blobs)
    payloads = b""
    for size, blob in blobs:
        dim = 0 if size >= 256 else size
        entries += struct.pack(
            "<BBBBHHII", dim, dim, 0, 0, 1, 32, len(blob), offset
        )
        offset += len(blob)
        payloads += blob
    with open(path, "wb") as handle:
        handle.write(header + entries + payloads)


def write_icns(path: str, pngs: dict[str, bytes]) -> None:
    body = b""
    for kind, data in pngs.items():
        body += kind.encode("ascii") + struct.pack(">I", len(data) + 8) + data
    with open(path, "wb") as handle:
        handle.write(b"icns" + struct.pack(">I", len(body) + 8) + body)


# --- SVG sanity -------------------------------------------------------------


def svg_dimensions(path: str) -> tuple[float, float]:
    text = read_bytes(path).decode("utf-8", "replace")
    match = re.search(r'\bwidth="([0-9.]+)"\s+height="([0-9.]+)"', text)
    if not match:
        fail(f"{path} has no literal width/height attributes; the icon set needs a square canvas")
    return float(match.group(1)), float(match.group(2))


# --- manifest ---------------------------------------------------------------


def build_manifest(
    out_dir: str,
    renderer,
    sources: dict[str, tuple[str, str]],
    files: list[dict],
) -> dict:
    return {
        "format": 1,
        "product": "ZeoKeel",
        "generated_by": "tools/icons/gen_icons.py (make icons)",
        "renderer": {"tool": renderer.name, "version": renderer.version},
        "sources": [
            {"role": role, "path": rel, "sha256": digest}
            for rel, (role, digest) in sources.items()
        ],
        "sets": {
            "linux_hicolor": list(LINUX_SIZES),
            "windows_ico": list(ICO_SIZES),
            "macos_icns": [f"{kind}={size}px" for kind, size in ICNS_TYPES],
            "tray": list(TRAY_SIZES),
        },
        "files": files,
        "notes": [
            "Generated, never committed: a checked-in icon drifts from logo/*.svg.",
            "Consumers: deb/tar.gz install hicolor/*; macOS bundle copies zeokeel.icns to Contents/Resources/AppIcon.icns;",
            "Windows packaging passes zeokeel.ico to go-winres for the exe resource; app-icon-1024.png is the raster for",
            "Wails' application.Options.Icon (the shell currently embeds the SVG, see packaging/README.md).",
        ],
    }


def write_manifest(out_dir: str, manifest: dict) -> str:
    path = os.path.join(out_dir, "manifest.json")
    with open(path, "w", encoding="utf-8") as handle:
        json.dump(manifest, handle, indent=2, ensure_ascii=False)
        handle.write("\n")
    return path


def verify(manifest_path: str) -> int:
    with open(manifest_path, encoding="utf-8") as handle:
        manifest = json.load(handle)
    root = os.path.dirname(os.path.abspath(manifest_path))
    bad = 0
    for entry in manifest.get("files", []):
        path = os.path.join(root, entry["path"])
        if not os.path.isfile(path):
            print(f"MISSING  {entry['path']}", file=sys.stderr)
            bad += 1
            continue
        digest = sha256(read_bytes(path))
        if digest != entry["sha256"]:
            print(f"CHANGED  {entry['path']}  ({digest} != {entry['sha256']})", file=sys.stderr)
            bad += 1
    if bad:
        print(f"gen_icons: {bad} icon file(s) do not match {manifest_path}", file=sys.stderr)
        return 1
    print(f"gen_icons: {len(manifest.get('files', []))} icon file(s) match {manifest_path}")
    return 0


# --- main -------------------------------------------------------------------


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description="Render the ZeoKeel icon set from logo/*.svg")
    parser.add_argument("--out", default="build/icons", help="output directory")
    parser.add_argument("--svg", default=DEFAULT_SVG, help="app icon source SVG")
    parser.add_argument("--mark", default=DEFAULT_MARK, help="tray mark source SVG")
    parser.add_argument(
        "--renderer", default="auto", choices=("auto", "rsvg", "gdk-pixbuf"),
        help="SVG rasteriser (default: rsvg-convert when installed)",
    )
    parser.add_argument("--verify", metavar="MANIFEST", help="re-hash the files a manifest names")
    args = parser.parse_args(argv)

    if args.verify:
        return verify(args.verify)

    for path in (args.svg, args.mark):
        if not os.path.isfile(path):
            fail(f"missing brand source {path}; see HANDOFF D15 and packaging/README.md")
        width, height = svg_dimensions(path)
        if abs(width - height) > 0.5:
            fail(f"{path} is {width}x{height}; the icon set needs a square canvas")

    renderer = make_renderer(args.renderer)
    out_dir = args.out
    os.makedirs(out_dir, exist_ok=True)

    sources = {
        os.path.relpath(args.svg): ("app icon: coloured mark on its plate", sha256(read_bytes(args.svg))),
        os.path.relpath(args.mark): ("tray image: the mark without the plate", sha256(read_bytes(args.mark))),
    }

    print(f"gen_icons: rendering {len(APP_SIZES)} sizes of {args.svg} with {renderer.name} ({renderer.version})")
    app = {size: renderer.render(args.svg, size) for size in APP_SIZES}
    print(f"gen_icons: rendering {len(TRAY_SIZES)} sizes of {args.mark} with {renderer.name}")
    tray = {size: renderer.render(args.mark, size) for size in TRAY_SIZES}

    files: list[dict] = []

    def emit(rel_path: str, data: bytes, size: int | None, consumers: list[str]) -> None:
        path = os.path.join(out_dir, rel_path)
        os.makedirs(os.path.dirname(path) or ".", exist_ok=True)
        with open(path, "wb") as handle:
            handle.write(data)
        files.append(
            {
                "path": rel_path,
                "size_px": size,
                "bytes": len(data),
                "sha256": sha256(data),
                "consumers": consumers,
            }
        )

    for size in LINUX_SIZES:
        width, height, rgba = app[size]
        emit(
            f"hicolor/{size}x{size}/apps/zeokeel.png",
            png_encode(width, height, rgba),
            size,
            [f"linux-deb:/usr/share/icons/hicolor/{size}x{size}/apps/zeokeel.png", "linux-tar.gz"],
        )

    # Vector fallback: the same artwork, installed next to the rasters.
    emit("scalable/apps/zeokeel.svg", read_bytes(args.svg), None, ["linux-deb:/usr/share/icons/hicolor/scalable/apps/zeokeel.svg"])

    # App master: Wails options icon and the art every other platform's
    # converter starts from.
    width, height, rgba = app[1024]
    emit("app-icon-1024.png", png_encode(width, height, rgba), 1024,
         ["wails:application.Options.Icon (PNG bytes)", "macos-bundle source art"])

    # Windows: one .ico with the small sizes and the 256 PNG entry.
    write_ico(os.path.join(out_dir, "zeokeel.ico"), {size: app[size] for size in ICO_SIZES})
    files.append(
        {
            "path": "zeokeel.ico",
            "size_px": list(ICO_SIZES),
            "bytes": os.path.getsize(os.path.join(out_dir, "zeokeel.ico")),
            "sha256": sha256(read_bytes(os.path.join(out_dir, "zeokeel.ico"))),
            "consumers": ["windows:go-winres exe resource", "windows:portable zip"],
        }
    )

    # macOS: .icns holding PNG chunks for 1x and 2x of 16/32/128/256 plus the masters.
    icns_pngs = {
        kind: png_encode(*app[size][:2], app[size][2]) for kind, size in ICNS_TYPES
    }
    write_icns(os.path.join(out_dir, "zeokeel.icns"), icns_pngs)
    files.append(
        {
            "path": "zeokeel.icns",
            "size_px": [f"{kind}={size}" for kind, size in ICNS_TYPES],
            "bytes": os.path.getsize(os.path.join(out_dir, "zeokeel.icns")),
            "sha256": sha256(read_bytes(os.path.join(out_dir, "zeokeel.icns"))),
            "consumers": ["macos:ZeoKeel.app/Contents/Resources/AppIcon.icns"],
        }
    )

    # Tray: the mark alone, so it sits on any menu-bar or notification colour.
    for size in TRAY_SIZES:
        width, height, rgba = tray[size]
        emit(f"tray-{size}.png", png_encode(width, height, rgba), size,
             ["wails:SystemTray.SetIcon (PNG bytes)"])

    manifest = build_manifest(out_dir, renderer, sources, files)
    manifest_path = write_manifest(out_dir, manifest)
    print(f"gen_icons: wrote {len(files)} files and {manifest_path}")
    for entry in files:
        print(f"  {entry['path']:<42} {entry['bytes']:>8} B  {entry['sha256'][:16]}")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))