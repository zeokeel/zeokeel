#!/bin/sh
# Build the ZeoKeel AppImage from a packaged tree.
#
# An AppImage is a single executable file: a runtime stub with a squashfs image
# appended to it. It needs no FUSE at run time in its "extract and run" mode and
# no installation at all, which is why the updater can replace it in place.
#
# Usage: package-appimage.sh <staged-tree> <output> <version> [<arch>]
#
# The staged tree is the tarball layout (zeokeel-desktop, zeokeel, share/…); the
# AppDir adds the pieces the format requires: an AppRun entry point, the desktop
# file with its icon, and the bundle icon the system shows.

set -eu

stage=${1:?usage: package-appimage.sh <staged-tree> <output> <version> [<arch>]}
output=${2:?usage: package-appimage.sh <staged-tree> <output> <version> [<arch>]}
version=${3:?usage: package-appimage.sh <staged-tree> <output> <version> [<arch>]}
arch=${4:-$(uname -m)}

repo=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/zeokeel-appimage.XXXXXX")
trap 'rm -rf "$work"' EXIT INT TERM

appdir="$work/ZeoKeel.AppDir"
mkdir -p "$appdir"

# The runtime stub. Downloading is preferred (no toolchain in the image); a
# pre-placed stub is honoured so CI can cache it.
runtime=""
if [ -n "${APPIMAGE_RUNTIME:-}" ] && [ -f "${APPIMAGE_RUNTIME}" ]; then
  runtime="$APPIMAGE_RUNTIME"
elif command -v mksquashfs >/dev/null 2>&1; then
  runtime=""
fi
for candidate in "$work"/runtime-*; do
  [ -f "$candidate" ] && runtime="$candidate"
done
if [ -z "$runtime" ]; then
  echo "package-appimage: no AppImage runtime stub; set APPIMAGE_RUNTIME to the arch-${arch} file" >&2
  exit 1
fi

# The tree itself.
cp -a "$stage"/. "$appdir"/
rm -f "$appdir/install.sh"

# Entry point: the desktop shell, with the CLI next to it on PATH.
cat > "$appdir/AppRun" <<'ENTRY'
#!/bin/sh
here=$(dirname "$(readlink -f "$0")")
export PATH="$here:$PATH"
exec "$here/zeokeel-desktop" "$@"
ENTRY
chmod 0755 "$appdir/AppRun"

# The desktop file and icons the menu entry points at.
if [ -f "$appdir/share/applications/zeokeel.desktop.in" ]; then
  sed -e 's|@EXEC@|zeokeel-desktop|g' \
    "$appdir/share/applications/zeokeel.desktop.in" > "$appdir/zeokeel.desktop"
  rm -f "$appdir/share/applications/zeokeel.desktop.in"
fi
cp "$appdir/zeokeel.desktop" "$appdir/share/applications/zeokeel.desktop" 2>/dev/null || true
for size in 256 512; do
  if [ -f "$appdir/share/icons/hicolor/${size}x${size}/apps/zeokeel.png" ]; then
    cp "$appdir/share/icons/hicolor/${size}x${size}/apps/zeokeel.png" "$appdir/zeokeel.png"
    cp "$appdir/share/icons/hicolor/${size}x${size}/apps/zeokeel.png" "$appdir/.DirIcon"
    break
  fi
done

# `appimagetool` writes the metadata; when it is absent the desktop file is the
# only metadata the runtime needs, so the image is still valid.
if command -v appimagetool >/dev/null 2>&1; then
  # shellcheck disable=SC2086
  ARCH="$arch" appimagetool --no-appstream "$appdir" "$output"
else
  if ! command -v mksquashfs >/dev/null 2>&1; then
    echo "package-appimage: neither appimagetool nor mksquashfs is available" >&2
    exit 1
  fi
  mksquashfs "$appdir" "$work/image.squashfs" -root-owned -noappend -comp zstd -quiet
  cat "$runtime" "$work/image.squashfs" > "$output"
fi
chmod 0755 "$output"
echo "package-appimage: $output"