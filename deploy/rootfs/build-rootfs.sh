#!/usr/bin/env bash
# 构建沙箱根文件系统镜像 zeokeel-rootfs-<YYYYMMDD>.<ext>（第 20.9.1 节、15.3.3；ADR-225）。
#
# 运行时是自研的（namespace / cgroup v2 / overlay），rootfs 是只读 SquashFS（zstd）单层镜像（--format img）：本脚本**不使用 docker**。
# 默认（也是唯一）方法 bootstrap：
#   1. 下载 debuerreotype 官方 Debian trixie slim 最小 rootfs，按 sources.lock 校验 sha256；
#   2. 解压到临时目录，apt 源换成国内 Debian 镜像（ROOTFS_DEBIAN_MIRROR 可改），下载缓存放在 --cache-dir/apt-archives 供下次复用；
#      挂 proc/dev 后 chroot 内 apt-get 安装常用工具与办公软件（DEFAULT_PACKAGES + ROOTFS_EXTRA_PACKAGES）；
#      apt 没有的 Python 包按 pip-requirements.txt 的哈希锁定用 pip 安装（ADR-363），再实际校验办公软件可用；
#   3. 放入 nodejs.org 官方 Node 二进制（按官方 SHASUMS256.txt 与 sources.lock 双重校验）；npm 内置 corepack 已在 Node 25 起移除，
#      按 sources.lock 锁定的 corepack tgz 安装并 enable（pnpm/yarn）；放入 astral-sh 官方 uv/uvx 单文件二进制（ADR-417）；
#      写默认国内源：npm 内置 npmrc、/etc/pip.conf、/etc/uv/uv.toml（ADR-418；平台执行命令时再以环境变量覆盖）；
#   4. 放入静态 zeokeel-call（build-call-client.sh）；实际校验 npx/uv/uvx/pnpm/yarn 与源配置；写 /etc/zeokeel-rootfs-release；
#   5. 清 apt 缓存/日志，卸载挂载；归一属主权限（internal/sandbox/README.md 的 lower 约束）；
#   6. 固定 mtime 写 SquashFS + zstd 单层只读镜像（--format img，mksquashfs -mkfs-time/-all-time）或可复现 tar（--format tar，仅调试），旁写 .sha256。
# 产物只作为本体镜像构建输入（sandbox-img/sandbox.img）；运行时由启动代码只读 loop 挂载，不落宿主机、不需要用户手工导入。
#
# 另有三个子命令供测试与高级用法（不需要网络）：
#   --normalize DIR        只对已解压的 rootfs 目录做属主/权限归一
#   --pack DIR OUT.tar     只做可复现打包（SOURCE_DATE_EPOCH 决定 mtime）
#   --pack-img DIR OUT.img 只做 SquashFS + zstd 只读镜像打包（SOURCE_DATE_EPOCH 固定时间戳）
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo="$(cd "$here/../.." && pwd)"
# shellcheck source=deploy/lib/release-common.sh
. "$here/../lib/release-common.sh"

# 默认安装的软件包（每行一个，便于审阅与追加；ROOTFS_EXTRA_PACKAGES 以空格追加）。
# libatomic1 是 Node 官方二进制的运行库依赖（缺失时 node 无法启动）。
# 第二段是规格 21.9.3 承诺的办公软件（ADR-363）：员工最常见的需求是生成 Word/Excel/PPT/图表、读 PDF、转换文档格式，
# 这些必须开箱即用，不能依赖沙箱内临时 pip install。python-is-python3 提供 python 命令（模型常先敲 python，ADR-375）。python3-pil/lxml/xlsxwriter/typing-extensions 同时是
# python-pptx（apt 没有，见 pip-requirements.txt）的依赖。
# 第三段是 ADR-458 的补齐：libicu76 是 OfficeCLI（.NET 自包含二进制）的运行库；LibreOffice 三个 nogui 组件只用于
# office2pdf 导出 PDF / 截图；requests/bs4/yaml/jinja2/charset-normalizer/xlrd 是常用 Python 库，cryptography 同时是
# pdfminer.six（pip 安装，见 pip-requirements.txt）的依赖；tesseract 中文 OCR；Liberation/Carlito/Caladea 是
# Arial/Times/Calibri/Cambria 的同度量字体（转换 PDF 时版式不走样）；彩色 emoji；7zip 解压 7z/rar5 以外常见压缩包；qpdf 处理 PDF。
DEFAULT_PACKAGES=(
  bash
  python3
  python-is-python3
  python3-pip
  python3-venv
  ca-certificates
  curl
  wget
  git
  openssh-client
  procps
  less
  unzip
  zip
  xz-utils
  bzip2
  file
  jq
  sqlite3
  tzdata
  libatomic1
  ripgrep
  poppler-utils
  pandoc
  fonts-noto-cjk
  fontconfig
  python3-pandas
  python3-openpyxl
  python3-docx
  python3-matplotlib
  python3-pypdf
  python3-xlsxwriter
  python3-pil
  python3-lxml
  python3-typing-extensions
  libicu76
  libreoffice-writer-nogui
  libreoffice-calc-nogui
  libreoffice-impress-nogui
  python3-requests
  python3-bs4
  python3-yaml
  python3-jinja2
  python3-charset-normalizer
  python3-cryptography
  python3-xlrd
  tesseract-ocr
  tesseract-ocr-chi-sim
  fonts-liberation
  fonts-crosextra-carlito
  fonts-crosextra-caladea
  fonts-noto-color-emoji
  7zip
  qpdf
)

usage() {
  cat <<'USAGE'
用法: deploy/rootfs/build-rootfs.sh [选项]

构建沙箱根文件系统镜像 zeokeel-rootfs-<YYYYMMDD>.<ext>（Debian trixie slim + bash/python3/pip/node 26/
npm/npx/corepack（pnpm、yarn）/uv/uvx/curl/git/jq 等常用工具 + 办公软件 pandas/openpyxl/python-docx/python-pptx/
matplotlib/pandoc/poppler-utils/ripgrep/fonts-noto-cjk + /usr/local/bin/zeokeel-call），并输出 sha256。
镜像内默认国内源：npm → registry.npmmirror.com；pip/uv → 阿里云 PyPI 镜像；apt → 中科大（USTC）Debian 镜像。
不需要 docker：方法 bootstrap = 官方 Debian 最小 rootfs + chroot 内 apt + Node 官方二进制。
构建机需要 root、网络、curl、tar、xz、chroot、go；构建 SquashFS img 还需要 squashfs-tools（mksquashfs）。
产物 img 仅作为本体镜像的构建输入（sandbox-img/sandbox.img），运行时由启动代码只读 loop 挂载，不落宿主机。

选项:
  --out-dir DIR       产物目录（默认 ./dist/rootfs；亦可 ROOTFS_OUT_DIR）
  --out FILE          直接指定产物路径（覆盖 --out-dir 与默认文件名；亦可 ROOTFS_OUT）
  --format FORMAT     产物格式：img（SquashFS + zstd 单层只读镜像，构建机需 mksquashfs；本体镜像内置）| tar（目录打包，仅开发/兼容；默认 tar）
  --cache-dir DIR     下载缓存目录（默认 ~/.cache/zeokeel-rootfs；已存在且校验通过则不重复下载）
  --arch ARCH         amd64（默认）| arm64
  --method MODE       bootstrap（默认且唯一；docker/debootstrap 方法已移除，见 ADR-225）
  --normalize DIR     只对已解压的 rootfs 目录做属主/权限归一（需 root）
  --pack DIR OUT      只把目录可复现地打包为 OUT（mtime 取 SOURCE_DATE_EPOCH）
  --pack-img DIR OUT  只把目录可复现地打包为 SquashFS + zstd 只读镜像 OUT（时间戳取 SOURCE_DATE_EPOCH）
  --help, -h          显示本帮助

环境变量:
  ROOTFS_EXTRA_PACKAGES   追加 apt 包（空格分隔），如 "build-essential iproute2"
  ROOTFS_EXTRA_PIP_PACKAGES  追加 pip 包（空格分隔，apt 没有时才用；纯 Python 轮子），如 "python-pptx==1.0.2"
  ROOTFS_DEBIAN_MIRROR    apt 源（构建时与镜像内都用它；默认 http://mirrors.ustc.edu.cn/debian，须为 http：
                          装 ca-certificates 之前没有 CA 证书）；用官方源写 http://deb.debian.org/debian
  ROOTFS_NPM_REGISTRY     镜像内 npm/npx/pnpm/yarn 默认源（默认 https://registry.npmmirror.com）
  ROOTFS_PYPI_INDEX       镜像内 pip/uv/uvx 默认源（默认 https://mirrors.aliyun.com/pypi/simple/）
                          两者只是镜像内默认值；平台执行命令时按"运行环境 → 软件源"设置注入环境变量覆盖
USAGE
  usage_env_source_date_epoch "打包统一 mtime（SquashFS 镜像/tar，默认当日 00:00 UTC）；文件名日期取自该时间"
  cat <<'USAGE'
  ROOTFS_OUT / ROOTFS_OUT_DIR / ROOTFS_CACHE_DIR / ROOTFS_ARCH

产物:
  <out-dir>/zeokeel-rootfs-<YYYYMMDD>.<ext>        rootfs（img=SquashFS + zstd 只读镜像；tar=目录打包）
  <out-dir>/zeokeel-rootfs-<YYYYMMDD>.<ext>.sha256 sha256（runtime.base_image 值 / 镜像 digest 参考）

容器交付:
  通过 CMake 目标构建（推荐）：sudo cmake --build build --target sandbox-image
    （等价于本脚本 --format img --out sandbox-img/sandbox.img）；
  产物作为 docker buildx --build-context sandbox-img=sandbox-img 的输入；
  本体镜像内置 /app/sandbox.img，启动代码只读 loop 挂载到 /run/zeokeel/sandbox/<sha256>。
  用户无需手工导入 rootfs，也不需要宿主机 rootfs 目录。
USAGE
}

# normalize_rootfs DIR：属主 root:root；去 setuid/setgid/sticky 与组/他人写；他人可读，目录与可执行文件他人可执行；
# 删除设备文件、FIFO 与 socket（沙箱以 nodev 挂载，且 userns 内无法使用）。符号链接只改属主。
normalize_rootfs() {
  local dir="$1"
  [[ -d "$dir" ]] || die "目录不存在: $dir"
  [[ "$(id -u)" == 0 ]] || die "归一属主需要 root"
  find "$dir" \( -type b -o -type c -o -type p -o -type s \) -delete
  chown -R -h 0:0 "$dir"
  find "$dir" -type d -exec chmod 0755 {} +
  find "$dir" -type f -exec chmod u-s,g-s,o-t,go-w,a+r {} +
  # 属主可执行的文件 → 所有人可执行
  find "$dir" -type f -perm -u+x -exec chmod a+x {} +
}

# pack_rootfs DIR OUT：按名排序、统一属主与 mtime、剔除 atime/ctime，保证同一目录重复打包结果一致。
pack_rootfs() {
  local dir="$1" out="$2" epoch="${SOURCE_DATE_EPOCH:-}"
  [[ -d "$dir" ]] || die "目录不存在: $dir"
  [[ -n "$epoch" ]] || epoch="$(release_epoch day)"
  mkdir -p "$(dirname "$out")"
  tar --sort=name --format=pax --numeric-owner --owner=0 --group=0 \
    --mtime="@$epoch" --clamp-mtime \
    --pax-option=exthdr.name=%d/PaxHeaders/%f,delete=atime,delete=ctime \
    -C "$dir" -cf "$out.tmp.$$" .
  mv -f "$out.tmp.$$" "$out"
  chmod 0644 "$out"
}

# pack_rootfs_img DIR OUT：把 rootfs 目录写入只读 SquashFS + zstd 单层镜像（镜像内置，运行时 loop 挂载，不落宿主机碎文件）。
# 目录内属主/权限/内容由 normalize_rootfs 归一；-mkfs-time/-all-time 固定镜像与全部文件时间戳，
# 兼容 squashfs-tools 4.6（Ubuntu 24.04 构建机不支持 4.7 的 -repro-time），保证同一目录重复打包结果一致。
pack_rootfs_img() {
  local dir="$1" out="$2" epoch="${SOURCE_DATE_EPOCH:-}"
  [[ -d "$dir" ]] || die "目录不存在: $dir"
  require_cmds mksquashfs
  [[ -n "$epoch" ]] || epoch="$(release_epoch day)"
  mkdir -p "$(dirname "$out")"
  rm -f "$out.tmp.$$"
  if ! env -u SOURCE_DATE_EPOCH mksquashfs "$dir" "$out.tmp.$$" -noappend -quiet -no-progress \
    -comp zstd -Xcompression-level 15 -mkfs-time "$epoch" -all-time "$epoch"; then
    rm -f "$out.tmp.$$"
    die "生成 SquashFS 镜像失败"
  fi
  mv -f "$out.tmp.$$" "$out"
  chmod 0644 "$out"
}

# fetch URL DEST SHA256：已存在且校验通过则复用，否则下载到临时文件、校验后改名。
fetch() {
  local url="$1" dest="$2" want="$3" got
  if [[ -f "$dest" ]] && [[ "$(sha256sum "$dest" | cut -d' ' -f1)" == "$want" ]]; then
    echo "    已缓存并校验通过: $(basename "$dest")"
    return 0
  fi
  echo "    下载 $url"
  curl -fsSL --retry 3 -o "$dest.part" "$url"
  got="$(sha256sum "$dest.part" | cut -d' ' -f1)"
  if [[ "$got" != "$want" ]]; then
    rm -f "$dest.part"
    die "sha256 校验失败: $url（期望 $want，实际 $got）"
  fi
  mv -f "$dest.part" "$dest"
}

out="${ROOTFS_OUT:-}"
# 默认国内源（ADR-418）：与 internal/platform/runtime_mirrors.go 的默认值一致。
debian_mirror="${ROOTFS_DEBIAN_MIRROR:-http://mirrors.ustc.edu.cn/debian}"
npm_registry="${ROOTFS_NPM_REGISTRY:-https://registry.npmmirror.com}"
pypi_index="${ROOTFS_PYPI_INDEX:-https://mirrors.aliyun.com/pypi/simple/}"
out_dir="${ROOTFS_OUT_DIR:-$PWD/dist/rootfs}"
cache_dir="${ROOTFS_CACHE_DIR:-${HOME:-/root}/.cache/zeokeel-rootfs}"
arch="${ROOTFS_ARCH:-amd64}"
method="bootstrap"
format="${ROOTFS_FORMAT:-tar}"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --out) require_arg "$1" $# 1; out="$2"; shift 2 ;;
    --out-dir) require_arg "$1" $# 1; out_dir="$2"; shift 2 ;;
    --cache-dir) require_arg "$1" $# 1; cache_dir="$2"; shift 2 ;;
    --arch) require_arg "$1" $# 1; arch="$2"; shift 2 ;;
    --method) require_arg "$1" $# 1; method="$2"; shift 2 ;;
    --format) require_arg "$1" $# 1; format="$2"; shift 2 ;;
    --normalize) require_arg "$1" $# 1 "--normalize 需要目录参数"; normalize_rootfs "$2"; exit 0 ;;
    --pack) require_arg "$1" $# 2 "--pack 需要 DIR OUT 两个参数"; pack_rootfs "$2" "$3"; exit 0 ;;
    --pack-img) require_arg "$1" $# 2 "--pack-img 需要 DIR OUT 两个参数"; pack_rootfs_img "$2" "$3"; exit 0 ;;
    --help|-h) usage; exit 0 ;;
    *) echo "错误: 未知参数 $1" >&2; usage >&2; exit 2 ;;
  esac
done

case "$method" in
  bootstrap) ;;
  docker|debootstrap)
    echo "错误: --method $method 已移除（ADR-225：运行时自研不依赖 docker，统一用 bootstrap 方法）" >&2
    exit 2 ;;
  *) echo "错误: --method 仅支持 bootstrap，当前 $method" >&2; exit 2 ;;
esac
case "$format" in
  img|tar) ;;
  *) echo "错误: --format 仅支持 img|tar，当前 $format" >&2; exit 2 ;;
esac
case "$arch" in
  amd64) node_arch="x64"; uv_triple="x86_64-unknown-linux-gnu" ;;
  arm64) node_arch="arm64"; uv_triple="aarch64-unknown-linux-gnu" ;;
  *) die "--arch 仅支持 amd64|arm64，当前 $arch" ;;
esac

for m in "$debian_mirror" "$npm_registry" "$pypi_index"; do
  [[ "$m" =~ ^https?://[^[:space:]\"\'\\]+$ ]] || die "源地址必须是 http(s):// 开头且不含空白与引号：$m"
done
[[ "$debian_mirror" == http://* ]] || die "ROOTFS_DEBIAN_MIRROR 须为 http://（slim 镜像装 ca-certificates 之前没有 CA 证书；apt 以签名校验包）"

[[ "$(id -u)" == 0 ]] || die "bootstrap 需要 root（chroot、挂载 proc/dev、归一属主）"
require_cmds curl tar xz sha256sum chroot mount umount go find
if [[ "$arch" != "amd64" && "$(uname -m)" == "x86_64" ]]; then
  die "跨架构构建需要 binfmt/qemu，本脚本只支持在同架构构建机上构建"
fi

# 读取来源锁定清单（KEY=VALUE；只取已知键，不执行任意代码）。
lock="$here/sources.lock"
[[ -f "$lock" ]] || die "缺少来源清单 $lock"
declare -A LOCK=()
while IFS='=' read -r k v; do
  [[ -z "$k" || "$k" == \#* ]] && continue
  LOCK["$k"]="$v"
done <"$lock"
deb_url="${LOCK[DEBIAN_ROOTFS_URL_$arch]:-}"
deb_sha="${LOCK[DEBIAN_ROOTFS_SHA256_$arch]:-}"
deb_suite="${LOCK[DEBIAN_SUITE]:-trixie}"
node_ver="${LOCK[NODE_VERSION]:-}"
node_dist="${LOCK[NODE_DIST_URL]:-}"
node_sha="${LOCK[NODE_SHA256_$arch]:-}"
uv_ver="${LOCK[UV_VERSION]:-}"
uv_dist="${LOCK[UV_DIST_URL]:-}"
uv_sha="${LOCK[UV_SHA256_$arch]:-}"
corepack_ver="${LOCK[COREPACK_VERSION]:-}"
corepack_url="${LOCK[COREPACK_URL]:-}"
corepack_sha="${LOCK[COREPACK_SHA256]:-}"
officecli_ver="${LOCK[OFFICECLI_VERSION]:-}"
officecli_dist="${LOCK[OFFICECLI_DIST_URL]:-}"
officecli_sha="${LOCK[OFFICECLI_SHA256_$arch]:-}"
officecli_src_url="${LOCK[OFFICECLI_SRC_URL]:-}"
officecli_src_sha="${LOCK[OFFICECLI_SRC_SHA256]:-}"
[[ -n "$deb_url" && -n "$deb_sha" && -n "$node_ver" && -n "$node_dist" && -n "$node_sha" ]] \
  || die "sources.lock 缺少 $arch 的来源或 sha256"
[[ -n "$uv_ver" && -n "$uv_dist" && -n "$uv_sha" && -n "$corepack_ver" && -n "$corepack_url" && -n "$corepack_sha" ]] \
  || die "sources.lock 缺少 uv / corepack 的版本或 sha256"
[[ -n "$officecli_ver" && -n "$officecli_dist" && -n "$officecli_sha" && -n "$officecli_src_url" && -n "$officecli_src_sha" ]] \
  || die "sources.lock 缺少 OfficeCLI 的版本或 $arch 的 sha256"

epoch="$(release_epoch day)"
export SOURCE_DATE_EPOCH="$epoch"
stamp="$(release_date_tag "$epoch")"
if [[ -z "$out" ]]; then
  if [[ "$format" == img ]]; then out="$out_dir/zeokeel-rootfs-$stamp.img"; else out="$out_dir/zeokeel-rootfs-$stamp.tar"; fi
fi
read -r -a extra_pkgs <<<"${ROOTFS_EXTRA_PACKAGES:-}"
packages=("${DEFAULT_PACKAGES[@]}" "${extra_pkgs[@]}")

mkdir -p "$cache_dir"
work="$(mktemp -d "${TMPDIR:-/tmp}/zeokeel-rootfs.XXXXXX")"
root="$work/root"
mounted=()
cleanup() { release_cleanup_workdir "$work" ${mounted[@]+"${mounted[@]}"}; }
trap cleanup EXIT

echo "==> [1/7] 获取官方 Debian $deb_suite slim rootfs（$arch）"
deb_tar="$cache_dir/debian-$deb_suite-slim-$arch-${deb_sha:0:12}.tar.gz"
fetch "$deb_url" "$deb_tar" "$deb_sha"

echo "==> [2/7] 获取 Node $node_ver 官方二进制（linux-$node_arch）"
node_file="node-v$node_ver-linux-$node_arch.tar.xz"
curl -fsSL --retry 3 -o "$work/SHASUMS256.txt" "$node_dist/v$node_ver/SHASUMS256.txt"
official="$(awk -v f="$node_file" '$2 == f {print $1}' "$work/SHASUMS256.txt")"
[[ "$official" == "$node_sha" ]] || die "官方 SHASUMS256.txt 中 $node_file 的 sha256（$official）与 sources.lock（$node_sha）不一致"
fetch "$node_dist/v$node_ver/$node_file" "$cache_dir/$node_file" "$node_sha"

echo "==> [2b/7] 获取 uv $uv_ver（$uv_triple）与 corepack $corepack_ver"
uv_file="uv-$uv_triple.tar.gz"
curl -fsSL --retry 3 -o "$work/$uv_file.sha256" "$uv_dist/$uv_ver/$uv_file.sha256"
official="$(awk '{print $1}' "$work/$uv_file.sha256")"
[[ "$official" == "$uv_sha" ]] || die "官方 $uv_file.sha256（$official）与 sources.lock UV_SHA256_$arch（$uv_sha）不一致"
uv_cached="$cache_dir/uv-$uv_ver-$uv_triple.tar.gz"
fetch "$uv_dist/$uv_ver/$uv_file" "$uv_cached" "$uv_sha"
corepack_cached="$cache_dir/corepack-$corepack_ver.tgz"
fetch "$corepack_url" "$corepack_cached" "$corepack_sha"

echo "==> [2c/7] 获取 OfficeCLI $officecli_ver 官方二进制（linux-$node_arch，ADR-458）"
officecli_file="officecli-linux-$node_arch"
curl -fsSL --retry 5 --retry-delay 3 -o "$work/officecli-SHA256SUMS" "$officecli_dist/v$officecli_ver/SHA256SUMS"
official="$(awk -v f="$officecli_file" '$2 == f {print $1}' "$work/officecli-SHA256SUMS")"
[[ "$official" == "$officecli_sha" ]] || die "官方 SHA256SUMS 中 $officecli_file 的 sha256（$official）与 sources.lock（$officecli_sha）不一致"
officecli_cached="$cache_dir/officecli-$officecli_ver-linux-$node_arch"
fetch "$officecli_dist/v$officecli_ver/$officecli_file" "$officecli_cached" "$officecli_sha"
# 官方技能（ADR-459）：取同版本源码包（sources.lock 的 OFFICECLI_SRC_SHA256 锁定），只用其中 skills/ 与 LICENSE。
officecli_src_cached="$cache_dir/officecli-$officecli_ver-src.tar.gz"
fetch "$officecli_src_url" "$officecli_src_cached" "$officecli_src_sha"

echo "==> [3/7] 解压 Debian rootfs → $root"
mkdir -p "$root"
tar --numeric-owner -xzf "$deb_tar" -C "$root"
[[ -x "$root/usr/bin/apt-get" ]] || die "Debian rootfs 不完整（缺 apt-get）"

echo "==> [4/7] chroot 内安装软件包：${packages[*]}"
mount -t proc proc "$root/proc"; mounted+=("$root/proc")
mount --bind /dev "$root/dev"; mounted+=("$root/dev")
cp -L /etc/resolv.conf "$root/etc/resolv.conf"
# 阻止 chroot 内的包启动服务
printf '#!/bin/sh\nexit 101\n' >"$root/usr/sbin/policy-rc.d"
chmod 0755 "$root/usr/sbin/policy-rc.d"
# apt 源换成国内 Debian 镜像（debian-security 随前缀一起替换）；镜像内保留该源，沙箱里临时 apt-get install 同样走国内源。
sed -i "s#http://deb.debian.org/debian#${debian_mirror}#g" "$root/etc/apt/sources.list.d/debian.sources"
# 复用 apt 下载缓存：把 --cache-dir/apt-archives 绑定到 chroot 的 /var/cache/apt/archives；
# 官方 slim 镜像的 docker-clean 会在每次安装后删 .deb，构建期间临时移开，装完放回。
apt_cache="$cache_dir/apt-archives"
mkdir -p "$apt_cache/partial" "$root/var/cache/apt/archives"
mount --bind "$apt_cache" "$root/var/cache/apt/archives"; mounted+=("$root/var/cache/apt/archives")
docker_clean="$root/etc/apt/apt.conf.d/docker-clean"
[[ -f "$docker_clean" ]] && mv "$docker_clean" "$work/docker-clean"
chroot "$root" /usr/bin/env -i PATH=/usr/sbin:/usr/bin:/sbin:/bin DEBIAN_FRONTEND=noninteractive LANG=C.UTF-8 \
  /bin/sh -c 'apt-get update && apt-get install -y --no-install-recommends "$@"' sh "${packages[@]}"
umount "$root/var/cache/apt/archives"
unset 'mounted[${#mounted[@]}-1]'
[[ -f "$work/docker-clean" ]] && mv "$work/docker-clean" "$docker_clean"
chroot "$root" /usr/bin/env -i PATH=/usr/sbin:/usr/bin:/sbin:/bin LANG=C.UTF-8 apt-get clean

# apt 没有的 Python 包：按 pip-requirements.txt 的哈希锁定安装到 /usr/local/lib/python3*/dist-packages（只读镜像内），
# --no-deps 让依赖全部来自上面的 apt 包（不在构建时编译、不拉未锁定的传递依赖）。
pip_req="$here/pip-requirements.txt"
[[ -f "$pip_req" ]] || die "缺少 $pip_req"
cp "$pip_req" "$root/tmp/pip-requirements.txt"
chroot "$root" /usr/bin/env -i PATH=/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin LANG=C.UTF-8 \
  /usr/bin/python3 -m pip install --break-system-packages --no-cache-dir --no-deps --require-hashes \
  --only-binary=:all: --index-url "$pypi_index" -r /tmp/pip-requirements.txt
read -r -a extra_pip <<<"${ROOTFS_EXTRA_PIP_PACKAGES:-}"
if [[ ${#extra_pip[@]} -gt 0 ]]; then
  chroot "$root" /usr/bin/env -i PATH=/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin LANG=C.UTF-8 \
    /usr/bin/python3 -m pip install --break-system-packages --no-cache-dir --index-url "$pypi_index" "${extra_pip[@]}"
fi
pip_pkgs="$(grep -Eo '^[A-Za-z0-9_.-]+==[^ ]+' "$pip_req" | paste -sd' ')"
[[ ${#extra_pip[@]} -eq 0 ]] || pip_pkgs="$pip_pkgs ${extra_pip[*]}"

# matplotlib 默认字体不含中文，图表里的中文会显示成方框：系统级默认改用 Noto Sans CJK SC（员工可在脚本里覆盖）。
# Debian 的 Noto CJK 是 TTC，matplotlib 只读第 0 个字面（JP），rc 里写 SC 也会解析成 JP、个别汉字是日文字形（N9）：
# 构建时用 fontTools（matplotlib 的依赖，已在镜像内）从 TTC 抽出 SC 字面，放进 matplotlib 自带字体目录（只给 matplotlib 用，
# 不进 fontconfig，避免字体列表里出现重复的 SC），ADR-375。
cat >"$root/tmp/extract-cjk-sc.py" <<'PYEXTRACT'
import os, sys
import matplotlib
from fontTools.ttLib import TTCollection
dst_dir = os.path.join(matplotlib.get_data_path(), "fonts", "ttf")
for weight in ("Regular", "Bold"):
    src = "/usr/share/fonts/opentype/noto/NotoSansCJK-%s.ttc" % weight
    for font in TTCollection(src).fonts:
        if font["name"].getDebugName(1) == "Noto Sans CJK SC":
            font.save(os.path.join(dst_dir, "NotoSansCJKsc-%s.otf" % weight))
            break
    else:
        sys.exit("%s 中没有 Noto Sans CJK SC 字面" % src)
PYEXTRACT
chroot "$root" /usr/bin/env -i PATH=/usr/sbin:/usr/bin:/sbin:/bin LANG=C.UTF-8 HOME=/tmp \
  /usr/bin/python3 /tmp/extract-cjk-sc.py || die "从 Noto CJK TTC 抽取简体中文字面失败"
cat >"$root/etc/matplotlibrc" <<'MPLRC'
# zeokeel rootfs：图表默认中文字体（ADR-363、ADR-375）
font.family: sans-serif
font.sans-serif: Noto Sans CJK SC, DejaVu Sans
axes.unicode_minus: False
MPLRC
# fontconfig：沙箱 LANG=C.UTF-8 不带语言，中文回退默认落到 Noto Sans CJK JP。用 prefer 让中文优先简体字形，
# 拉丁字母仍先用 DejaVu（pandoc/LibreOffice 等经 fontconfig 选字体的程序都生效），ADR-375。
cat >"$root/etc/fonts/local.conf" <<'FCLOCAL'
<?xml version="1.0"?>
<!DOCTYPE fontconfig SYSTEM "urn:fontconfig:fonts.dtd">
<!-- zeokeel rootfs：中文默认简体字形（ADR-375） -->
<fontconfig>
  <alias><family>sans-serif</family><prefer><family>DejaVu Sans</family><family>Noto Sans CJK SC</family></prefer></alias>
  <alias><family>serif</family><prefer><family>DejaVu Serif</family><family>Noto Serif CJK SC</family></prefer></alias>
  <alias><family>monospace</family><prefer><family>DejaVu Sans Mono</family><family>Noto Sans Mono CJK SC</family></prefer></alias>
  <!-- 常见 Windows 中文字体名 → Noto CJK（ADR-458）：Office 文档里写死的字体名在转 PDF 时有对应字形 -->
  <alias binding="same"><family>SimSun</family><accept><family>Noto Serif CJK SC</family></accept></alias>
  <alias binding="same"><family>NSimSun</family><accept><family>Noto Serif CJK SC</family></accept></alias>
  <alias binding="same"><family>宋体</family><accept><family>Noto Serif CJK SC</family></accept></alias>
  <alias binding="same"><family>新宋体</family><accept><family>Noto Serif CJK SC</family></accept></alias>
  <alias binding="same"><family>FangSong</family><accept><family>Noto Serif CJK SC</family></accept></alias>
  <alias binding="same"><family>仿宋</family><accept><family>Noto Serif CJK SC</family></accept></alias>
  <alias binding="same"><family>FangSong_GB2312</family><accept><family>Noto Serif CJK SC</family></accept></alias>
  <alias binding="same"><family>仿宋_GB2312</family><accept><family>Noto Serif CJK SC</family></accept></alias>
  <alias binding="same"><family>KaiTi</family><accept><family>Noto Serif CJK SC</family></accept></alias>
  <alias binding="same"><family>楷体</family><accept><family>Noto Serif CJK SC</family></accept></alias>
  <alias binding="same"><family>KaiTi_GB2312</family><accept><family>Noto Serif CJK SC</family></accept></alias>
  <alias binding="same"><family>楷体_GB2312</family><accept><family>Noto Serif CJK SC</family></accept></alias>
  <alias binding="same"><family>SimHei</family><accept><family>Noto Sans CJK SC</family></accept></alias>
  <alias binding="same"><family>黑体</family><accept><family>Noto Sans CJK SC</family></accept></alias>
  <alias binding="same"><family>Microsoft YaHei</family><accept><family>Noto Sans CJK SC</family></accept></alias>
  <alias binding="same"><family>微软雅黑</family><accept><family>Noto Sans CJK SC</family></accept></alias>
  <alias binding="same"><family>DengXian</family><accept><family>Noto Sans CJK SC</family></accept></alias>
  <alias binding="same"><family>等线</family><accept><family>Noto Sans CJK SC</family></accept></alias>
  <alias binding="same"><family>PingFang SC</family><accept><family>Noto Sans CJK SC</family></accept></alias>
  <!-- 同度量替代（fontconfig 30-metric-aliases 已有，这里写明以便构建校验）：Calibri → Carlito，Cambria → Caladea -->
  <alias binding="same"><family>Calibri</family><accept><family>Carlito</family></accept></alias>
  <alias binding="same"><family>Cambria</family><accept><family>Caladea</family></accept></alias>
</fontconfig>
FCLOCAL
chroot "$root" /usr/bin/env -i PATH=/usr/sbin:/usr/bin:/sbin:/bin LANG=C.UTF-8 fc-cache -f >/dev/null

# 办公软件实际可用校验（B1）：缺任一项不产出半成品。
chroot "$root" /usr/bin/env -i PATH=/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin LANG=C.UTF-8 HOME=/tmp MPLBACKEND=Agg \
  /bin/sh -ec '
    python3 -c "import docx, openpyxl, pandas, matplotlib, pptx, pypdf, xlsxwriter"
    pandoc --version | head -1
    pdftotext -v 2>&1 | head -1
    rg --version | head -1
    fc-list | grep -q "Noto Sans CJK" || { echo "缺少中文字体 Noto Sans CJK" >&2; exit 1; }
  ' || die "办公软件校验失败（python-docx/openpyxl/pandas/matplotlib/python-pptx/pandoc/poppler/ripgrep/中文字体）"
# python/pip 命令与中文字体校验（N4、N9，ADR-375）：模型常先敲 python/pip；图表与文档中文必须是简体字形。
chroot "$root" /usr/bin/env -i PATH=/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin LANG=C.UTF-8 HOME=/tmp MPLBACKEND=Agg \
  /bin/sh -ec '
    python --version
    pip --version
    python -c "import docx"
    python -c "
from matplotlib import font_manager as fm
name = fm.FontProperties(fname=fm.findfont(fm.FontProperties(family=[\"sans-serif\"]))).get_name()
print(\"matplotlib 默认字体:\", name)
assert name == \"Noto Sans CJK SC\", name
"
    for fam in sans-serif serif monospace; do
      got="$(fc-match -f "%{family[0]}" "$fam:charset=4e2d")"
      echo "fontconfig $fam 中文: $got"
      case "$got" in *"CJK SC") ;; *) echo "fontconfig $fam 中文回退不是简体: $got" >&2; exit 1 ;; esac
    done
  ' || die "python/pip 命令或简体中文字体校验失败（python-is-python3/matplotlib/fontconfig）"

# OfficeCLI 与 PDF 导出（ADR-458）：真实二进制放 /usr/local/lib/officecli，/usr/local/bin 下是平台包装脚本。
install -d -m 0755 "$root/usr/local/lib/officecli"
install -m 0755 "$officecli_cached" "$root/usr/local/lib/officecli/officecli"
install -m 0755 "$here/bin/officecli" "$root/usr/local/bin/officecli"   # rootfs/bin/officecli
install -m 0755 "$here/bin/office2pdf" "$root/usr/local/bin/office2pdf" # rootfs/bin/office2pdf
# 工具技能（第 20.4.4.1 节，ADR-459）：官方技能目录原样复制（不改一字），平台只加 skills.yaml 与 platform-overlay.md。
# 选用的目录与 rootfs/skills/officecli/skills.yaml 一致；morph-ppt* 依赖浏览器预览与脚本，不提供。
officecli_skill_dirs=(officecli officecli-docx officecli-xlsx officecli-pptx officecli-word-form
  officecli-data-dashboard officecli-financial-model officecli-pitch-deck officecli-academic-paper)
skills_dst="$root/usr/share/zeokeel/skills/officecli"
officecli_src_tmp="$work/officecli-src"
mkdir -p "$officecli_src_tmp"
tar -xzf "$officecli_src_cached" -C "$officecli_src_tmp" --no-same-owner --no-same-permissions \
  "OfficeCLI-$officecli_ver/LICENSE" "${officecli_skill_dirs[@]/#/OfficeCLI-$officecli_ver/skills/}"
install -d -m 0755 "$skills_dst/skills"
for d in "${officecli_skill_dirs[@]}"; do
  [[ -f "$officecli_src_tmp/OfficeCLI-$officecli_ver/skills/$d/SKILL.md" ]] || die "OfficeCLI 源码包缺少官方技能 $d"
  # 只收 .md 文件（官方技能目录里现在也只有 .md）
  (cd "$officecli_src_tmp/OfficeCLI-$officecli_ver/skills" && find "$d" -type f -name '*.md' -print0) \
    | while IFS= read -r -d '' f; do
        install -D -m 0644 "$officecli_src_tmp/OfficeCLI-$officecli_ver/skills/$f" "$skills_dst/skills/$f"
      done
done
find "$skills_dst" -type d -exec chmod 0755 {} +
install -m 0644 "$officecli_src_tmp/OfficeCLI-$officecli_ver/LICENSE" "$skills_dst/LICENSE"
install -m 0644 "$here/skills/officecli/skills.yaml" "$skills_dst/skills.yaml"                 # rootfs/skills/officecli/skills.yaml
install -m 0644 "$here/skills/officecli/platform-overlay.md" "$skills_dst/platform-overlay.md" # rootfs/skills/officecli/platform-overlay.md
mkdir -p "$root/usr/share/doc/officecli"
printf 'OfficeCLI %s（https://github.com/iOfficeAI/OfficeCLI），Apache License 2.0。\n' "$officecli_ver" \
  >"$root/usr/share/doc/officecli/README.zeokeel"

# 办公工具实际可用校验（ADR-458）：缺任一项不产出半成品。在沙箱同样的环境（HOME 在 /tmp 下、无网络依赖）里：
# OfficeCLI 新建并读写 docx/xlsx/pptx；office2pdf 把三者都转成 PDF；pdftoppm 出第一页 PNG；OCR、Python 库、7z、qpdf、字体映射。
chroot "$root" /usr/bin/env -i PATH=/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin LANG=C.UTF-8 HOME=/tmp/officetest \
  WANT_OFFICECLI="$officecli_ver" /bin/sh -ec '
    mkdir -p "$HOME" && cd "$HOME"
    got="$(officecli --version)"; echo "officecli $got"
    [ "$got" = "$WANT_OFFICECLI" ] || { echo "officecli 版本 $got 与锁定的 $WANT_OFFICECLI 不一致" >&2; exit 1; }
    officecli >/dev/null
    if officecli install >/dev/null 2>&1; then echo "officecli install 应被拒绝" >&2; exit 1; fi
    officecli create a.docx
    officecli add a.docx /body --type paragraph --prop text=办公校验
    officecli get a.docx /body --json | grep -q 办公校验
    officecli create b.xlsx
    officecli set b.xlsx /Sheet1/A1 --prop value=2
    officecli get b.xlsx /Sheet1/A1 --json | grep -q "\"2\""
    officecli create c.pptx
    officecli add c.pptx / --type slide
    officecli view c.pptx outline >/dev/null
    mkdir -p png
    for f in a.docx b.xlsx c.pptx; do
      pdf="$(office2pdf "$f" pdf)"
      [ -s "$pdf" ] || { echo "office2pdf 没有生成 $f 的 PDF" >&2; exit 1; }
      pdftoppm -png -r 50 -f 1 -l 1 "$pdf" "png/${f%.*}"
    done
    ls png/*.png | wc -l | grep -qx 3 || { echo "pdftoppm -png 截图数量不对" >&2; ls -la png >&2; exit 1; }
    ls /tmp | grep -q "^lo-" && { echo "office2pdf 没有清理 LibreOffice 配置目录" >&2; exit 1; }
    tesseract --list-langs 2>&1 | grep -qx chi_sim || { echo "tesseract 缺少 chi_sim" >&2; exit 1; }
    python3 -c "import requests, bs4, yaml, jinja2, xlrd, pdfplumber, charset_normalizer; import pdfplumber.display"
    7z i >/dev/null
    qpdf --version | head -1
    for pair in "SimSun:Noto Serif CJK SC" "Microsoft YaHei:Noto Sans CJK SC" "FangSong:Noto Serif CJK SC" \
      "KaiTi:Noto Serif CJK SC" "SimHei:Noto Sans CJK SC" "Calibri:Carlito" "Cambria:Caladea"; do
      want="${pair#*:}"; got="$(fc-match -f "%{family[0]}" "${pair%%:*}")"
      [ "$got" = "$want" ] || { echo "字体 ${pair%%:*} 应映射到 $want，实际 $got" >&2; exit 1; }
    done
  ' || die "办公工具校验失败（officecli/office2pdf/pdftoppm/tesseract chi_sim/Python 库/7z/qpdf/字体映射）"
rm -rf "$root/tmp/officetest" "$root"/tmp/lo-* "$root/tmp/pip-requirements.txt" "$root/tmp/extract-cjk-sc.py" \
  "$root/tmp/matplotlib"* "$root/root/.cache"

echo "==> [5/7] 放入 Node $node_ver（npm/npx）、corepack $corepack_ver（pnpm/yarn）、uv $uv_ver（uv/uvx）、默认国内源与 zeokeel-call"
# 不带 C 头文件（约 58MB）：rootfs 默认没有编译器；需要编译原生扩展时 node-gyp 会经代理自行下载头文件。
tar -xJf "$cache_dir/$node_file" -C "$root/usr/local" --strip-components=1 --no-same-owner \
  --exclude='*/CHANGELOG.md' --exclude='*/README.md' --exclude='*/LICENSE' --exclude='*/include'
mkdir -p "$root/usr/share/doc/nodejs"
tar -xJf "$cache_dir/$node_file" -C "$root/usr/share/doc/nodejs" --strip-components=1 --no-same-owner \
  "node-v$node_ver-linux-$node_arch/LICENSE"

# corepack（pnpm/yarn 启动器，ADR-417）：Node 25 起官方包不再自带。本地 tgz 无依赖，npm -g 安装不联网；
# enable 在 /usr/local/bin 生成 pnpm/pnpx/yarn/yarnpkg 垫片，首次运行时按 COREPACK_NPM_REGISTRY 下载对应版本到 ~/.cache。
cp "$corepack_cached" "$root/tmp/corepack.tgz"
chroot "$root" /usr/bin/env -i PATH=/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin LANG=C.UTF-8 HOME=/tmp \
  npm install -g --offline --no-audit --no-fund --prefix /usr/local /tmp/corepack.tgz >/dev/null \
  || die "安装 corepack 失败"
chroot "$root" /usr/bin/env -i PATH=/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin LANG=C.UTF-8 HOME=/tmp \
  corepack enable --install-directory /usr/local/bin pnpm yarn || die "corepack enable 失败"

# uv / uvx（ADR-417）：astral-sh 官方单文件静态二进制，放 /usr/local/bin。
tar -xzf "$uv_cached" -C "$work" --no-same-owner
install -m 0755 "$work/uv-$uv_triple/uv" "$root/usr/local/bin/uv"
install -m 0755 "$work/uv-$uv_triple/uvx" "$root/usr/local/bin/uvx"

# 默认国内源（ADR-418）：写进镜像全局配置；平台执行命令时注入 NPM_CONFIG_REGISTRY / PIP_INDEX_URL / UV_DEFAULT_INDEX 等覆盖。
# npm 用内置配置文件 lib/node_modules/npm/npmrc：沙箱设置了 NPM_CONFIG_PREFIX=$HOME/.npm-global，
# 全局配置 $PREFIX/etc/npmrc 会随之移到工作区，只有内置配置不受影响（/etc/npmrc 在 prefix=/usr/local 时 npm 不读）。
printf '# zeokeel rootfs：默认 npm 源（ADR-418）\nregistry=%s\n' "$npm_registry" >"$root/usr/local/lib/node_modules/npm/npmrc"
cat >"$root/etc/pip.conf" <<PIPCONF
# zeokeel rootfs：默认 PyPI 源（ADR-418）；PIP_INDEX_URL 环境变量优先
[global]
index-url = $pypi_index
PIPCONF
mkdir -p "$root/etc/uv"
cat >"$root/etc/uv/uv.toml" <<UVTOML
# zeokeel rootfs：默认 PyPI 源（ADR-418）；UV_DEFAULT_INDEX / UV_INDEX_URL 环境变量优先
[[index]]
url = "$pypi_index"
default = true
UVTOML
"$repo/deploy/rootfs/build-call-client.sh" "$root" linux "$arch"
[[ -x "$root/usr/local/bin/zeokeel-call" ]] || die "未生成 /usr/local/bin/zeokeel-call"

# 命令型 MCP 工具与默认源实际校验（ADR-417、ADR-418）：模拟沙箱环境（NPM_CONFIG_PREFIX 在 HOME 下），
# 版本命令不联网；pnpm/yarn 首次运行与 uv 解析会经默认国内源联网（顺带验证源可达），缓存放 /tmp，结束后清掉。
chroot "$root" /usr/bin/env -i PATH=/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin LANG=C.UTF-8 HOME=/tmp/home \
  NPM_CONFIG_PREFIX=/tmp/home/.npm-global COREPACK_HOME=/tmp/corepack COREPACK_ENABLE_DOWNLOAD_PROMPT=0 \
  COREPACK_NPM_REGISTRY="$npm_registry" UV_CACHE_DIR=/tmp/uv-cache \
  WANT_NPM="$npm_registry" WANT_PYPI="$pypi_index" \
  /bin/sh -ec '
    mkdir -p "$HOME"
    echo "node $(node --version)  npm $(npm --version)  npx $(npx --version)  corepack $(corepack --version)"
    uv --version
    uvx --version
    echo "pnpm $(pnpm --version)  yarn $(yarn --version)"
    got="$(npm config get registry)"
    echo "npm config get registry: $got"
    [ "${got%/}" = "${WANT_NPM%/}" ] || { echo "npm 默认源不是 $WANT_NPM" >&2; exit 1; }
    pip config list
    pip config list | grep -qxF "$(printf "global.index-url=\047%s\047" "$WANT_PYPI")" \
      || { echo "pip 默认源不是 $WANT_PYPI" >&2; exit 1; }
    echo six | uv pip compile --no-header -v - 2>&1 | grep -F "${WANT_PYPI%/}/six/" | head -1 \
      | grep -q . || { echo "uv 默认源不是 $WANT_PYPI" >&2; exit 1; }
    echo "uv 默认源: $WANT_PYPI"
  ' || die "命令型 MCP 工具或默认源校验失败（npx/uv/uvx/pnpm/yarn/npm、pip、uv 源配置）"
rm -rf "$root/tmp/home" "$root/tmp/corepack" "$root/tmp/uv-cache" "$root/tmp/corepack.tgz"

py_ver="$(chroot "$root" /usr/bin/python3 -c 'import platform; print(platform.python_version())')"
node_got="$(chroot "$root" /usr/local/bin/node -v)"
[[ "$node_got" == "v$node_ver" ]] || die "rootfs 内 node 版本 $node_got 与期望 v$node_ver 不一致"
deb_ver="$(cat "$root/etc/debian_version")"
cat >"$root/etc/zeokeel-rootfs-release" <<RELEASE
ZEOKEEL_ROOTFS_VERSION=$stamp
ZEOKEEL_ROOTFS_ARCH=$arch
DEBIAN_SUITE=$deb_suite
DEBIAN_VERSION=$deb_ver
NODE_VERSION=$node_ver
PYTHON_VERSION=$py_ver
PACKAGES="${packages[*]}"
PIP_PACKAGES="$pip_pkgs"
DEBIAN_ROOTFS_SHA256=$deb_sha
NODE_SHA256=$node_sha
UV_VERSION=$uv_ver
COREPACK_VERSION=$corepack_ver
OFFICECLI_VERSION=$officecli_ver
NPM_REGISTRY=$npm_registry
PYPI_INDEX=$pypi_index
DEBIAN_MIRROR=$debian_mirror
RELEASE

echo "==> [6/7] 清理与归一属主权限"
for ((i = ${#mounted[@]} - 1; i >= 0; i--)); do umount "${mounted[$i]}"; done
mounted=()
rm -f "$root/usr/sbin/policy-rc.d"
: >"$root/etc/resolv.conf"
rm -rf "$root"/var/lib/apt/lists/* "$root"/var/cache/apt/* "$root"/var/cache/debconf/*-old \
  "$root"/var/log/apt/* "$root"/tmp/* "$root"/var/tmp/* "$root"/root/.cache
find "$root/var/log" -type f -exec truncate -s 0 {} +
normalize_rootfs "$root"
# 必需内容校验：缺任一项不产出半成品
for want in bin/bash usr/bin/python3 usr/local/bin/node usr/local/bin/npm usr/local/bin/npx usr/local/bin/corepack \
  usr/local/bin/pnpm usr/local/bin/yarn usr/local/bin/uv usr/local/bin/uvx usr/local/bin/zeokeel-call usr/bin/curl usr/bin/git \
  etc/pip.conf etc/uv/uv.toml usr/local/lib/node_modules/npm/npmrc \
  usr/local/bin/officecli usr/local/lib/officecli/officecli usr/local/bin/office2pdf usr/bin/soffice usr/bin/tesseract; do
  [[ -e "$root/$want" ]] || die "rootfs 缺少必需文件 /$want"
done

echo "==> [7/7] 打包 → $out"
if [[ "$format" == img ]]; then
  pack_rootfs_img "$root" "$out"
else
  pack_rootfs "$root" "$out"
fi
sha="$(write_sha256_sidecar "$out")"

cat <<INFO

==> 已生成沙箱根文件系统发布物
  文件:    $out（$(du -h "$out" | cut -f1)）
  sha256:  $sha（已写入 $(basename "$out").sha256）
  格式:    img=SquashFS + zstd 单层只读镜像；tar=目录打包（仅调试）
  内容:    Debian $deb_ver（$deb_suite slim）+ Python $py_ver + Node $node_ver + corepack $corepack_ver + uv $uv_ver + OfficeCLI $officecli_ver + LibreOffice（PDF 导出）+ zeokeel-call
  默认源:  npm $npm_registry；PyPI $pypi_index；apt $debian_mirror
  软件包:  ${packages[*]}
  pip 包:  $pip_pkgs

容器镜像构建（sandbox.img 作为 named build context 内置；运行时不落宿主机、不解压）:
  docker buildx build --build-context sandbox-img=$(dirname "$out") -f deploy/Dockerfile -t zeokeel:<tag> .
  # 若文件名不是 sandbox.img，先复制/链接为 sandbox-img/sandbox.img
INFO
