#!/bin/sh
# 生成多版本用户文档：把每个发布标签（v*）里的 docs/user/**/*.md 和当前工作区的 docs/user
# 转成 Hugo 内容，输出到 website/content/docs/<版本>/，版本列表写到 website/data/docversions.json。
# 只用 git 读取 markdown 文件本身（git ls-tree + git cat-file），不检出、不执行标签里的任何文件。
# 生成物不入库（见 website/.gitignore）。由 scripts/build.sh 调用，也可以单独运行。
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
site_dir=$(CDPATH= cd -- "$script_dir/.." && pwd)
repo_dir=$(CDPATH= cd -- "$site_dir/.." && pwd)
out_dir=$site_dir/content/docs
data_file=$site_dir/data/docversions.json
tmp_dir=$(mktemp -d)
trap 'rm -rf "$tmp_dir"' EXIT INT TERM

log() { echo "gendocs: $*" >&2; }

# 侧栏顺序：没列出的文件排在同组末尾（按文件名）。
order="README.md getting-started.md install.md restore.md sandbox-acceptance.md admin.md business-user.md
app/dsl-basics.md app/objects-fields.md app/validation-cel.md app/state-machine.md app/roles-permissions.md
app/forms-views.md app/workflows-approvals.md app/actions-scripts.md app/connectors.md app/publish-migration.md app/templates.md
ai/personal-assistant.md ai/assistant.md ai/mcp-clients.md ai/mcp-stage-disclosure.md
dev/capabilities.md dev/http-api.md dev/errors.md"

weight_of() {
	w=1
	for o in $order; do
		if [ "$o" = "$1" ]; then echo $((w * 10)); return; fi
		w=$((w + 1))
	done
	echo 1000
}

# 顶层文件所属的侧栏分组
group_of() {
	case $1 in
	getting-started.md) echo "入门" ;;
	install.md | restore.md | sandbox-acceptance.md) echo "安装与运维" ;;
	*) echo "使用手册" ;;
	esac
}

section_title() {
	case $1 in
	app) echo "应用搭建" ;;
	ai) echo "接入 AI" ;;
	dev) echo "开发者参考" ;;
	*) echo "$1" ;;
	esac
}

section_weight() {
	case $1 in
	app) echo 10 ;;
	ai) echo 20 ;;
	dev) echo 30 ;;
	*) echo 100 ;;
	esac
}

yaml_str() { printf '"%s"' "$(printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g')"; }

# convert <源文件> <版本 id> <git 引用> <相对 docs/user 的路径>
# 取第一行一级标题作为 title，其余原样输出；README.md 变成该目录的 _index.md。
convert() {
	src=$1 ver=$2 ref=$3 rel=$4
	case $rel in
	*/*) dir=${rel%/*} base=${rel##*/} ;;
	*) dir="" base=$rel ;;
	esac
	if [ "$base" = "README.md" ]; then
		dst_rel=${dir:+$dir/}_index.md
		key=$dir
	else
		dst_rel=$rel
		key=${rel%.md}
	fi
	dst=$out_dir/$ver/$dst_rel
	mkdir -p "$(dirname "$dst")"
	title=$(awk 'NF { if (sub(/^# +/, "")) print; exit }' "$src")
	[ -n "$title" ] || title=${base%.md}
	{
		echo "---"
		echo "title: $(yaml_str "$title")"
		if [ "$rel" = "README.md" ]; then
			echo "linkTitle: \"概览\""
			echo "outputs: [html, json]"
			echo "docHome: true"
		fi
		echo "weight: $(weight_of "$rel")"
		[ -z "$dir" ] && [ "$rel" != "README.md" ] && echo "docGroup: $(yaml_str "$(group_of "$rel")")"
		echo "docVersion: \"$ver\""
		echo "docRef: \"$ref\""
		echo "docPath: \"$rel\""
		echo "docKey: \"$key\""
		echo "---"
		awk 'BEGIN { done = 0 } !done && NF { done = 1; if ($0 ~ /^# +/) next } { print }' "$src"
	} >"$dst"
}

# 子目录没有 README.md 时补一个分组页
finish_sections() {
	ver=$1 ref=$2
	for d in "$out_dir/$ver"/*/; do
		[ -d "$d" ] || continue
		name=$(basename "$d")
		[ -f "$d/_index.md" ] && continue
		{
			echo "---"
			echo "title: $(yaml_str "$(section_title "$name")")"
			echo "weight: $(section_weight "$name")"
			echo "docVersion: \"$ver\""
			echo "docRef: \"$ref\""
			echo "docPath: $(yaml_str "$name/")"
			echo "docKey: $(yaml_str "$name")"
			echo "docSection: true"
			echo "---"
		} >"$d/_index.md"
	done
}

# 只允许形如 v1.2.3 / v1.2.3-rc.1 的标签，保证能安全地用作目录名和 URL
valid_tag() { printf '%s' "$1" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$'; }
# 只允许普通文件名字符（含中文），拒绝 ..、绝对路径等
valid_rel() {
	case $1 in
	/* | *..* | *'\'* | *'"'*) return 1 ;;
	esac
	case $1 in
	*.md) return 0 ;;
	esac
	return 1
}

# 清理上次生成的版本目录（只删 content/docs 下的子目录，_index.md 是入库的）
mkdir -p "$out_dir"
for d in "$out_dir"/*/; do [ -d "$d" ] && rm -rf "$d"; done

versions_json=""
add_version() { # id label ref date dev
	entry=$(printf '{"id":%s,"label":%s,"ref":%s,"date":%s,"dev":%s}' "$(yaml_str "$1")" "$(yaml_str "$2")" "$(yaml_str "$3")" "$(yaml_str "$4")" "$5")
	versions_json=${versions_json:+$versions_json,}$entry
}

# 1) 当前工作区：/docs/latest/
if [ -d "$repo_dir/docs/user" ]; then
	(cd "$repo_dir/docs/user" && find . -type f -name '*.md' | sed 's|^\./||' | sort) >"$tmp_dir/files"
	while IFS= read -r rel; do
		valid_rel "$rel" || { log "跳过不支持的文件名 $rel"; continue; }
		convert "$repo_dir/docs/user/$rel" latest main "$rel"
	done <"$tmp_dir/files"
	finish_sections latest main
	add_version latest "开发中" main "" true
else
	log "工作区没有 docs/user，跳过开发中版本"
fi

# 2) 发布标签
have_git=0
if command -v git >/dev/null 2>&1 && git -C "$repo_dir" rev-parse --git-dir >/dev/null 2>&1; then
	have_git=1
fi
count=0
if [ $have_git = 1 ]; then
	# Cloudflare Pages 等 CI 是浅克隆且可能没有标签：补取标签，失败时只构建当前版本
	if [ "$(git -C "$repo_dir" rev-parse --is-shallow-repository 2>/dev/null || echo false)" = "true" ] ||
		[ -z "$(git -C "$repo_dir" tag --list 'v*' | head -n 1)" ]; then
		log "仓库是浅克隆或没有标签，尝试 git fetch --tags"
		git -C "$repo_dir" fetch --quiet --tags --unshallow 2>/dev/null ||
			git -C "$repo_dir" fetch --quiet --tags 2>/dev/null ||
			log "取标签失败：只生成当前版本的文档（在 CI 里设置完整克隆或允许访问远端）"
	fi
	git -C "$repo_dir" tag --list 'v*' --sort=-v:refname >"$tmp_dir/tags"
	while IFS= read -r tag; do
		valid_tag "$tag" || { log "跳过标签 $tag（名称不符合 vX.Y.Z）"; continue; }
		git -C "$repo_dir" ls-tree -r --full-tree "$tag" -- docs/user >"$tmp_dir/tree" 2>/dev/null || true
		if ! grep -q "$(printf '\t')docs/user/.*\.md$" "$tmp_dir/tree"; then
			log "标签 $tag 没有 docs/user，跳过"
			continue
		fi
		n=0
		while IFS="$(printf '\t')" read -r meta path; do
			set -- $meta
			mode=$1 type=$2 sha=$3
			[ "$type" = blob ] && [ "$mode" = 100644 ] || continue
			rel=${path#docs/user/}
			valid_rel "$rel" || continue
			git -C "$repo_dir" cat-file blob "$sha" >"$tmp_dir/doc.md"
			convert "$tmp_dir/doc.md" "$tag" "$tag" "$rel"
			n=$((n + 1))
		done <"$tmp_dir/tree"
		finish_sections "$tag" "$tag"
		date=$(git -C "$repo_dir" log -1 --format=%cs "$tag" 2>/dev/null || echo "")
		add_version "$tag" "$tag" "$tag" "$date" false
		count=$((count + 1))
	done <"$tmp_dir/tags"
else
	log "不是 git 仓库或没有 git：只生成当前版本的文档"
fi

mkdir -p "$(dirname "$data_file")"
printf '[%s]\n' "$versions_json" >"$data_file"
log "已生成 $count 个发布版本和开发中版本的文档"
