#!/bin/sh
# Install ZeoKeel from a release tarball into a prefix (default /usr/local).
#
#   sudo ./install.sh                # /usr/local: bin/zeokeel-desktop, bin/zeokeel, icons, entry, man pages
#   ./install.sh --prefix "$HOME/.local"   # per-user install, no root
#   ./install.sh --uninstall         # remove exactly what the install placed
#
# The script only copies files and renders the desktop entry's Exec/TryExec
# lines, because a tarball carries no fixed install path. A deb does the same
# job from /usr and does not use this script.
set -eu

prefix=/usr/local
uninstall=0
dry_run=0
while [ $# -gt 0 ]; do
	case "$1" in
	--prefix) prefix=${2:?--prefix needs a directory}; shift 2 ;;
	--prefix=*) prefix=${1#--prefix=}; shift ;;
	--uninstall) uninstall=1; shift ;;
	--dry-run) dry_run=1; shift ;;
	-h | --help)
		sed -n '2,12p' "$0" | sed 's/^# \{0,1\}//'
		exit 0
		;;
	*)
		echo "install.sh: unknown option '$1'" >&2
		exit 2
		;;
	esac
done

case "$prefix" in
/*) ;;
*)
	echo "install.sh: --prefix must be an absolute path (got '$prefix')" >&2
	exit 2
	;;
esac
here=$(cd "$(dirname "$0")" && pwd)

lib="$prefix/lib/zeokeel"
bindir="$prefix/bin"
apps="$prefix/share/applications"
icons="$prefix/share/icons/hicolor"
man1="$prefix/share/man/man1"

run() {
	if [ "$dry_run" -eq 1 ]; then
		echo "would: $*"
	else
		"$@"
	fi
}

if [ "$uninstall" -eq 1 ]; then
	run rm -f "$bindir/zeokeel-desktop" "$bindir/zeokeel" "$apps/zeokeel.desktop"
	run rm -f "$man1/zeokeel.1" "$man1/zeokeel-desktop.1"
	for size in 16 24 32 48 64 128 256 512; do
		run rm -f "$icons/${size}x${size}/apps/zeokeel.png"
	done
	run rm -f "$icons/scalable/apps/zeokeel.svg" "$icons/icon-theme.cache"
	run rm -rf "$lib"
	echo "install.sh: removed ZeoKeel from $prefix (data in ~/.zeokeel is untouched)"
	exit 0
fi

for file in zeokeel-desktop zeokeel install.sh share/applications/zeokeel.desktop.in; do
	[ -e "$here/$file" ] || {
		echo "install.sh: $here/$file is missing; run it from the unpacked tarball" >&2
		exit 1
	}
done

run mkdir -p "$lib" "$bindir" "$apps" "$man1" "$icons/scalable/apps"
run install -m 0755 "$here/zeokeel-desktop" "$lib/zeokeel-desktop"
run install -m 0755 "$here/zeokeel" "$bindir/zeokeel"
# Symlink so argv[0], the tray and the window class all read `zeokeel-desktop`.
run ln -sfn "$lib/zeokeel-desktop" "$bindir/zeokeel-desktop"

for size in 16 24 32 48 64 128 256 512; do
	run mkdir -p "$icons/${size}x${size}/apps"
	run install -m 0644 "$here/share/icons/hicolor/${size}x${size}/apps/zeokeel.png" \
		"$icons/${size}x${size}/apps/zeokeel.png"
done
run install -m 0644 "$here/share/icons/hicolor/scalable/apps/zeokeel.svg" "$icons/scalable/apps/zeokeel.svg"

# A tarball has no fixed install path, so the entry's Exec is rendered here.
if [ "$dry_run" -eq 1 ]; then
	echo "would: render zeokeel.desktop with Exec=$bindir/zeokeel-desktop"
	sed "s|@EXEC@|$bindir/zeokeel-desktop|g" "$here/share/applications/zeokeel.desktop.in" >/dev/null
else
	sed "s|@EXEC@|$bindir/zeokeel-desktop|g" "$here/share/applications/zeokeel.desktop.in" >"$apps/zeokeel.desktop"
	chmod 0644 "$apps/zeokeel.desktop"
fi

run install -m 0644 "$here/share/man/man1/zeokeel.1" "$man1/zeokeel.1"
run install -m 0644 "$here/share/man/man1/zeokeel-desktop.1" "$man1/zeokeel-desktop.1"

# Refresh the caches only when the tools exist; a per-user prefix usually has none.
if [ "$dry_run" -eq 0 ]; then
	command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database -q "$apps" || true
	command -v gtk-update-icon-cache >/dev/null 2>&1 && gtk-update-icon-cache -q -t -f "$icons" || true
fi

echo "install.sh: installed into $prefix"
echo "  desktop: $bindir/zeokeel-desktop"
echo "  server:  $bindir/zeokeel web --no-open"
echo "  data:    \${ZEOKEEL_HOME:-$HOME/.zeokeel}"