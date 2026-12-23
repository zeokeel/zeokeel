#!/bin/sh
# 构建官网：从品牌目录复制品牌数据与 logo，再用 Hugo 生成 website/public。
# 用法（在仓库根目录或任意目录）：sh website/scripts/build.sh [额外的 hugo 参数]
# 环境变量：ZEOKEEL_BRAND 选择 brands/ 下的品牌目录（默认 official）；
#           ZEOKEEL_BRANDS_DIR 指定品牌根目录（默认仓库内 brands/）。
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
site_dir=$(CDPATH= cd -- "$script_dir/.." && pwd)
repo_dir=$(CDPATH= cd -- "$site_dir/.." && pwd)

brand=${ZEOKEEL_BRAND:-official}
brands_dir=${ZEOKEEL_BRANDS_DIR:-$repo_dir/brands}
brand_dir=$brands_dir/$brand

for f in brand.json logo.svg logo-dark.svg; do
	if [ ! -f "$brand_dir/$f" ]; then
		echo "build.sh: 缺少品牌文件 $brand_dir/$f" >&2
		exit 1
	fi
done

mkdir -p "$site_dir/data" "$site_dir/static"
cp "$brand_dir/brand.json" "$site_dir/data/brand.json"
cp "$brand_dir/logo.svg" "$site_dir/static/logo.svg"
cp "$brand_dir/logo-dark.svg" "$site_dir/static/logo-dark.svg"

# 多版本用户文档：每个发布标签一套，加上当前工作区（开发中）
sh "$script_dir/gendocs.sh"

if ! command -v hugo >/dev/null 2>&1; then
	echo "build.sh: 找不到 hugo（需要 Hugo extended 0.154.5）" >&2
	exit 1
fi

# 站点地址：优先 HUGO_BASEURL（在 Cloudflare Pages 生产环境设置为正式域名），
# 否则用 Cloudflare Pages 提供的部署地址 CF_PAGES_URL，都没有时用相对地址 "/"。
if [ -z "${HUGO_BASEURL:-}" ] && [ -n "${CF_PAGES_URL:-}" ]; then
	HUGO_BASEURL="${CF_PAGES_URL%/}/"
	export HUGO_BASEURL
fi

exec hugo --source "$site_dir" --destination "$site_dir/public" --minify --cleanDestinationDir --panicOnWarning "$@"
