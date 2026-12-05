#!/bin/sh
# Generate the release notes for one version.
#
# Precedence, so a hand-written changelog always wins over generated text:
#   1. CHANGELOG.md, the section whose heading names this version
#      (`## [0.1.0] - 2026-12-03`, `## 0.1.0`, ...)
#   2. the commits between the previous tag and HEAD
#   3. the last 40 commits, when HEAD has no previous tag (first release)
#
# Usage: scripts/release-notes.sh --version 0.1.0 --out dist/release-notes-0.1.0.md
set -eu

version=""
out=""
repo=$(cd "$(dirname "$0")/.." && pwd)
while [ $# -gt 0 ]; do
	case "$1" in
	--version) version=${2:?--version needs a value}; shift 2 ;;
	--version=*) version=${1#--version=}; shift ;;
	--out) out=${2:?--out needs a file}; shift 2 ;;
	--out=*) out=${1#--out=}; shift ;;
	--repo) repo=${2:?--repo needs a directory}; shift 2 ;;
	-h | --help)
		sed -n '2,12p' "$0" | sed 's/^# \{0,1\}//'
		exit 0
		;;
	*)
		echo "release-notes.sh: unknown option '$1'" >&2
		exit 2
		;;
	esac
done
[ -n "$version" ] || { echo "release-notes.sh: --version is required" >&2; exit 2; }
[ -n "$out" ] || { echo "release-notes.sh: --out is required" >&2; exit 2; }

cd "$repo"
mkdir -p "$(dirname "$out")"

# A deterministic date: SOURCE_DATE_EPOCH when the packager pinned one.
if [ -n "${SOURCE_DATE_EPOCH:-}" ]; then
	date_text=$(date -u -d "@$SOURCE_DATE_EPOCH" +%Y-%m-%d 2>/dev/null || date -u +%Y-%m-%d)
else
	date_text=$(date -u +%Y-%m-%d)
fi

{
	echo "# ZeoKeel $version"
	echo
	echo "_${date_text}_"
	echo
} >"$out"

section=""
if [ -f CHANGELOG.md ]; then
	section=$(awk -v want="$version" '
		/^##+[ \t]/ {
			heading = $0
			sub(/^##+[ \t]+/, "", heading)
			gsub(/^\[/, "", heading)
			gsub(/\].*$/, "", heading)
			gsub(/[ \t].*$/, "", heading)
			if (heading == want) { inside = 1; next }
			if (inside) { exit }
		}
		inside { print }
	' CHANGELOG.md)
fi

if [ -n "$section" ]; then
	echo "## 变更（来自 CHANGELOG.md）" >>"$out"
	echo "$section" >>"$out"
else
	# One commit per line; the previous tag is the newest tag reachable from HEAD^.
	previous=$(git describe --tags --match 'v[0-9]*' --abbrev=0 HEAD^ 2>/dev/null || true)
	range=""
	count=40
	if [ -n "$previous" ] && git merge-base --is-ancestor "$previous" HEAD 2>/dev/null; then
		range="$previous..HEAD"
	fi
	if [ -n "$range" ]; then
		echo "## 变更（$previous 之后的提交）" >>"$out"
	else
		echo "## 最近的提交（HEAD 上没有可比较的 tag）" >>"$out"
	fi
	echo >>"$out"
	if [ -n "$range" ]; then
		git log --no-merges --pretty=format:'- %s (%h)' "$range" >>"$out" || true
	else
		git log --no-merges --pretty=format:'- %s (%h)' --max-count="$count" >>"$out" || true
	fi
	echo >>"$out"
fi

# Who built it and from which commit: the only provenance a tarball carries.
{
	echo
	echo "## 构建信息"
	echo
	echo "- 版本：$version"
	echo "- 提交：$(git rev-parse HEAD 2>/dev/null || echo unknown)"
	if [ -n "$(git status --porcelain 2>/dev/null)" ]; then
		echo "- 工作区：**不干净**（不是从干净提交构建的，不要发布）"
	fi
} >>"$out"

echo "release-notes: wrote $out"