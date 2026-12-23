#!/bin/sh
# 依次运行仓库内全部模糊目标（规格第 17.4 节夜间流水线：每个目标 10 分钟），
# 包括 test/fuzz 与各包内的 Fuzz 目标（如 internal/expr/sqlgen）。
# 用法：test/fuzz/run.sh [每个目标的时长，默认 10m]
# 发现的崩溃输入写入 <包目录>/testdata/fuzz/<目标>/，提交后成为回归种子。
set -eu
here="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=test/lib/common.sh
. "$here/../lib/common.sh"
cd "$(repo_root)"
FUZZTIME="${1:-${FUZZTIME:-10m}}" # 参数优先，其次环境变量（CMake 目标 fuzz 经 env 传入）
status=0
# 候选包：含 "func Fuzz" 的测试文件所在目录（不必为全部包编译测试）；目标名以 go test -list '^Fuzz' 为准
# （遵守构建标签）。go test -fuzz 一次只能针对一个包的一个目标。
dirs=$(grep -rl --include='*_test.go' --exclude-dir=node_modules --exclude-dir=.git '^func Fuzz' . \
	| xargs -n1 dirname | sort -u)
for dir in $dirs; do
	for target in $($GO test -tags ne -list '^Fuzz' "$dir" | grep '^Fuzz' || true); do
		echo "== $dir $target ($FUZZTIME)"
		if ! $GO test -tags ne -run '^$' -fuzz "^${target}\$" -fuzztime "$FUZZTIME" -fuzzminimizetime "${FUZZ_MINIMIZE:-10s}" "$dir"; then
			status=1
		fi
	done
done
exit $status
