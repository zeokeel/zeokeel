#!/bin/sh
# DSL 相关代码改动后的本地模糊测试（ADR-513，CLAUDE.md / AGENTS.md）：DSL 的模糊目标各跑 ROUNDS 轮（默认 1，ADR-518），
# 每轮 FUZZTIME（默认 3m），再跑语义变异测试；全部通过才能上线。
# 用法：test/fuzz/dsl.sh [轮数，默认 1] [每个目标每轮的时长，默认 3m]
# 环境变量：FUZZ_PARALLEL（并行进程数，默认 4：每个工作进程各自缓存解析结果，过多会耗尽内存）、ZK_DSL_FUZZ_N（变异组数，默认 100）、
# FUZZ_MINIMIZE（新输入的最小化时限，默认 10s；Go 默认 60s，大输入最小化期间不产生新的执行，ADR-516）。
# 发现的崩溃输入写入 <包目录>/testdata/fuzz/<目标>/，修复后提交，成为回归种子。
set -eu
here="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=test/lib/common.sh
. "$here/../lib/common.sh"
cd "$(repo_root)"
ROUNDS="${1:-${ROUNDS:-1}}"
FUZZTIME="${2:-${FUZZTIME:-3m}}"
PAR="${FUZZ_PARALLEL:-4}"
targets="./internal/schema/dsl:FuzzValidateSource ./internal/schema/dsl:FuzzPatchResource ./internal/schema/dsl:FuzzAssignIDsLight ./test/fuzz:FuzzDSLParse"
i=1
while [ "$i" -le "$ROUNDS" ]; do
	for t in $targets; do
		dir="${t%%:*}"
		name="${t#*:}"
		echo "== 第 $i/$ROUNDS 轮 $dir $name ($FUZZTIME)"
		$GO test -tags ne -run '^$' -fuzz "^${name}\$" -fuzztime "$FUZZTIME" -fuzzminimizetime "${FUZZ_MINIMIZE:-10s}" -parallel "$PAR" "$dir"
	done
	echo "== 第 $i/$ROUNDS 轮 语义变异与增量差分"
	ZK_DSL_FUZZ_N="${ZK_DSL_FUZZ_N:-100}" ZK_DSL_FUZZ_SEED="$i" $GO test -tags ne -count=1 -timeout 60m \
		-run '^(TestDSLMutationSoundness|TestIncrementalMatchesFull)$' ./cmd/zeokeel
	i=$((i + 1))
done
echo "DSL 模糊测试 $ROUNDS 轮全部通过"
