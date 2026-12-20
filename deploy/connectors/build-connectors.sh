#!/usr/bin/env bash
# 构建连接器发布物 zeokeel-connectors-<YYYYMMDD>.tar（第 23.5.1 节；ADR-382、402）。
#
# 1. 读 sources.lock：每个连接器的固定版本、各架构程序、LICENSE / NOTICE 的地址与 sha256；
# 2. 下载（或从缓存 / file:// 取）并逐个校验 sha256；校验值缺失、仍是占位或不符，立即失败；
# 3. 按第 23.5.1 节组装：<名称>/{connector.yaml, commands.yaml, guide.md, icon.svg, LICENSE, NOTICE, bin/linux-<架构>/<程序>}，
#    有官方技能时另加 skills/<官方目录>/（官方原文原样）、skills.yaml（平台选用）、platform-overlay.md（平台附加说明），
#    connector.yaml 的 version 改写为清单里的版本；任何一项缺失都失败（不打出残缺的包）；
# 4. 属主 0:0、固定 mtime、按名排序打包，旁写 .sha256。
# 客户机离线导入：zeokeel connector import zeokeel-connectors-<日期>.tar
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=deploy/lib/release-common.sh
. "$here/../lib/release-common.sh"

usage() {
  cat <<'USAGE'
用法: deploy/connectors/build-connectors.sh [选项]

构建连接器发布物 zeokeel-connectors-<YYYYMMDD>.tar（飞书 lark-cli、钉钉 dws、企业微信 wecom-cli、腾讯会议 tmeet），并输出 sha256。
第三方程序按 sources.lock 的固定版本和校验值下载，构建时逐个校验，缺一项即失败；包内带各自的 LICENSE / NOTICE。
构建机需要 bash、curl、tar、gzip、sha256sum；客户机只需导入：zeokeel connector import <tar>（不需要网络）。

选项:
  --sources FILE    来源清单（默认 deploy/connectors/sources.lock）
  --defs DIR        连接器定义目录（默认 deploy/connectors，含 <名称>/connector.yaml 等）
  --out-dir DIR     产物目录（默认 ./dist/connectors）
  --out FILE        直接指定产物路径（覆盖 --out-dir 与默认文件名）
  --cache-dir DIR   下载缓存（默认 ~/.cache/zeokeel-connectors；校验通过的文件不重复下载）
  --arch "LIST"     要打入的架构，空格分隔：amd64 arm64（默认两者）
  --date YYYYMMDD   产物日期（默认今天，按 SOURCE_DATE_EPOCH 时取该日期）
  -h, --help        显示本说明

环境变量:
USAGE
  usage_env_source_date_epoch "打包使用的固定 mtime（可复现构建）"
}

sources="$here/sources.lock"
defs="$here"
out_dir="./dist/connectors"
out=""
cache_dir="${HOME:-/tmp}/.cache/zeokeel-connectors"
arches="amd64 arm64"
date_tag=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --sources) require_arg "$1" $# 1; sources="$2"; shift 2 ;;
    --defs) require_arg "$1" $# 1; defs="$2"; shift 2 ;;
    --out-dir) require_arg "$1" $# 1; out_dir="$2"; shift 2 ;;
    --out) require_arg "$1" $# 1; out="$2"; shift 2 ;;
    --cache-dir) require_arg "$1" $# 1; cache_dir="$2"; shift 2 ;;
    --arch) require_arg "$1" $# 1; arches="$2"; shift 2 ;;
    --date) require_arg "$1" $# 1; date_tag="$2"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; die "未知参数 $1" ;;
  esac
done

require_cmds curl tar gzip sha256sum
for a in $arches; do
  [[ "$a" == amd64 || "$a" == arm64 ]] || die "--arch 只能是 amd64 / arm64，当前为 $a"
done
[[ -f "$sources" ]] || die "找不到来源清单 $sources"

epoch="$(release_epoch now)"
if [[ -z "$date_tag" ]]; then
  date_tag="$(release_date_tag "$epoch")"
fi
if [[ -z "$out" ]]; then
  out="$out_dir/zeokeel-connectors-$date_tag.tar"
fi

# ---- 读清单 ----
declare -A VER URL SHA INNER
declare -a CONNS=()
lineno=0
while IFS= read -r line || [[ -n "$line" ]]; do
  lineno=$((lineno + 1))
  line="${line%%#*}"
  [[ -z "${line//[[:space:]]/}" ]] && continue
  read -r conn item a b c extra <<<"$line"
  [[ -z "${extra:-}" ]] || die "sources.lock 第 $lineno 行字段太多"
  [[ -d "$defs/$conn" && -f "$defs/$conn/connector.yaml" ]] || die "sources.lock 第 $lineno 行：没有定义连接器 $conn（缺少 $defs/$conn/connector.yaml）"
  [[ " ${CONNS[*]} " == *" $conn "* ]] || CONNS+=("$conn")
  case "$item" in
    version)
      [[ -n "${a:-}" && -z "${b:-}" ]] || die "sources.lock 第 $lineno 行：版本行格式为 <连接器> version <版本号>"
      [[ "$a" =~ ^[0-9A-Za-z][0-9A-Za-z.+_-]{0,63}$ ]] || die "$conn version 不合法：$a"
      VER[$conn]="$a" ;;
    bin-amd64|bin-arm64|license|notice|skills)
      [[ -n "${a:-}" && -n "${b:-}" ]] || die "sources.lock 第 $lineno 行：缺少地址或校验值"
      URL[$conn:$item]="$a"; SHA[$conn:$item]="$b"; INNER[$conn:$item]="${c:-}" ;;
    *) die "sources.lock 第 $lineno 行：未知项目 $item" ;;
  esac
done <"$sources"
[[ ${#CONNS[@]} -gt 0 ]] || die "sources.lock 里没有任何连接器"

# 每个已定义的连接器都必须在清单里
for d in "$defs"/*/; do
  n="$(basename "$d")"
  [[ -f "$d/connector.yaml" ]] || continue
  [[ " ${CONNS[*]} " == *" $n "* ]] || die "连接器 $n 没有出现在 sources.lock 里"
done

# ---- 必需项 ----
missing=()
for conn in "${CONNS[@]}"; do
  [[ -n "${VER[$conn]:-}" ]] || missing+=("$conn version")
  for a in $arches; do
    [[ -n "${URL[$conn:bin-$a]:-}" ]] || missing+=("$conn bin-$a")
  done
  [[ -n "${URL[$conn:license]:-}" ]] || missing+=("$conn license")
  if grep -Eq '^license:[[:space:]]*Apache-2\.0' "$defs/$conn/connector.yaml"; then
    [[ -n "${URL[$conn:notice]:-}" ]] || missing+=("$conn notice")
  fi
  for f in connector.yaml commands.yaml guide.md icon.svg; do
    [[ -f "$defs/$conn/$f" ]] || missing+=("$conn/$f")
  done
  # 官方技能：清单登记了 skills 就必须有平台的 skills.yaml 与 platform-overlay.md，反之亦然
  if [[ -n "${URL[$conn:skills]:-}" || -f "$defs/$conn/skills.yaml" ]]; then
    [[ -n "${URL[$conn:skills]:-}" ]] || missing+=("$conn skills")
    for f in skills.yaml platform-overlay.md; do
      [[ -f "$defs/$conn/$f" ]] || missing+=("$conn/$f")
    done
  fi
done
[[ ${#missing[@]} -eq 0 ]] || die "缺少：${missing[*]}"

# ---- 下载与校验 ----
mkdir -p "$cache_dir"
fetch() { # fetch <连接器:项目> → 打印缓存路径
  local key="$1" url="${URL[$1]}" sha="${SHA[$1]}"
  [[ "$sha" =~ ^[0-9a-f]{64}$ ]] || die "${key/:/ } 的校验值还是占位或格式不对（$sha），请先在 sources.lock 填入官方发布物的 sha256"
  local dst="$cache_dir/$sha-$(basename "${url%%\?*}")"
  if [[ ! -f "$dst" ]] || [[ "$(sha256sum "$dst" | cut -d' ' -f1)" != "$sha" ]]; then
    case "$url" in
      file://*) cp "${url#file://}" "$dst.part" || die "读取 $url 失败" ;;
      https://*) curl -fsSL --retry 3 -o "$dst.part" "$url" || die "下载 $url 失败" ;;
      *) die "${key/:/ } 的地址必须是 https:// 或 file://：$url" ;;
    esac
    mv "$dst.part" "$dst"
  fi
  local got
  got="$(sha256sum "$dst" | cut -d' ' -f1)"
  if [[ "$got" != "$sha" ]]; then
    rm -f "$dst"
    die "${key/:/ } 校验失败：期望 $sha，实际 $got（$url）"
  fi
  printf '%s\n' "$dst"
}

work="$(mktemp -d)"
cleanup() { release_cleanup_workdir "$work"; }
trap cleanup EXIT
stage="$work/stage"
mkdir -p "$stage"

# place_dir <连接器:项目> <目标目录>：从归档里原样取出一个目录（官方技能，ADR-419）
place_dir() {
  local key="$1" dst="$2" src inner
  src="$(fetch "$key")"
  inner="${INNER[$key]}"
  [[ -n "$inner" ]] || die "${key/:/ } 必须写归档内的目录"
  case "${URL[$key]%%\?*}" in
    *.tar.gz|*.tgz) ;;
    *) die "${key/:/ } 必须是 .tar.gz / .tgz 归档" ;;
  esac
  local x="$work/x-${key//[:\/]/-}"
  mkdir -p "$x"
  tar -xzf "$src" -C "$x" --no-same-owner || die "解开 ${key/:/ } 失败"
  [[ -d "$x/$inner" && ! -L "$x/$inner" ]] || die "${key/:/ } 的归档里没有目录 $inner"
  # 官方目录里不允许符号链接（导入时会被拒绝）
  [[ -z "$(find "$x/$inner" -type l -print -quit)" ]] || die "${key/:/ } 的 $inner 里有符号链接"
  cp -R "$x/$inner" "$dst"
}

# place <连接器:项目> <目标文件>：归档按归档内路径取出，其余原样复制
place() {
  local key="$1" dst="$2" src inner
  src="$(fetch "$key")"
  inner="${INNER[$key]}"
  case "${URL[$key]%%\?*}" in
    *.tar.gz|*.tgz)
      [[ -n "$inner" ]] || die "${key/:/ } 是归档，必须写归档内路径"
      local x="$work/x-${key//[:\/]/-}"
      mkdir -p "$x"
      tar -xzf "$src" -C "$x" --no-same-owner || die "解开 ${key/:/ } 失败"
      [[ -f "$x/$inner" && ! -L "$x/$inner" ]] || die "${key/:/ } 的归档里没有 $inner"
      cp "$x/$inner" "$dst" ;;
    *)
      [[ -z "$inner" ]] || die "${key/:/ } 不是归档，不能写归档内路径"
      cp "$src" "$dst" ;;
  esac
}

for conn in "${CONNS[@]}"; do
  c="$stage/$conn"
  mkdir -p "$c"
  for f in commands.yaml guide.md icon.svg; do
    cp "$defs/$conn/$f" "$c/$f"
  done
  # 随连接器提供的技能（第 23.5.3.2 节，ADR-419）：官方 skills 目录原样放进 skills/，平台只加 skills.yaml 与附加说明
  if [[ -n "${URL[$conn:skills]:-}" ]]; then
    place_dir "$conn:skills" "$c/skills"
    cp "$defs/$conn/skills.yaml" "$defs/$conn/platform-overlay.md" "$c/"
    for d in $(sed -nE 's/.*dir:[[:space:]]*([A-Za-z0-9_-]+).*/\1/p' "$c/skills.yaml"); do
      [[ -f "$c/skills/$d/SKILL.md" ]] || die "$conn/skills.yaml 选用的官方技能 $d 在官方归档里不存在"
    done
  fi
  sed -E "s/^version:.*/version: ${VER[$conn]}/" "$defs/$conn/connector.yaml" >"$c/connector.yaml"
  grep -q "^version: ${VER[$conn]}\$" "$c/connector.yaml" || die "$conn/connector.yaml 缺少 version 行"
  bin="$(sed -nE 's/^bin:[[:space:]]*([A-Za-z0-9._-]+).*/\1/p' "$c/connector.yaml")"
  [[ -n "$bin" ]] || die "$conn/connector.yaml 缺少 bin"
  for a in $arches; do
    mkdir -p "$c/bin/linux-$a"
    place "$conn:bin-$a" "$c/bin/linux-$a/$bin"
    chmod 0755 "$c/bin/linux-$a/$bin"
  done
  place "$conn:license" "$c/LICENSE"
  if [[ -n "${URL[$conn:notice]:-}" ]]; then
    place "$conn:notice" "$c/NOTICE"
  fi
  [[ -s "$c/LICENSE" ]] || die "$conn 的 LICENSE 为空"
  echo "已组装 $conn ${VER[$conn]}（$arches）"
done

# ---- 打包 ----
find "$stage" -type d -exec chmod 0755 {} +
find "$stage" -type f ! -path '*/bin/*' -exec chmod 0644 {} +
mkdir -p "$(dirname "$out")"
mapfile -t names < <(printf '%s\n' "${CONNS[@]}" | sort)
tar --sort=name --mtime="@$epoch" --owner=0 --group=0 --numeric-owner --format=gnu \
  -cf "$out.part" -C "$stage" "${names[@]}"
mv "$out.part" "$out"
write_sha256_sidecar "$out" >/dev/null
echo "产物：$out"
cat "$out.sha256"
echo "导入：zeokeel connector import $(basename "$out")"
