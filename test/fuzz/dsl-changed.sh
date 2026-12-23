#!/bin/sh
# 判断 <基线>..<目标> 之间是否改动了 DSL 引擎（ADR-513）：改动时 CI 与发布前要跑 DSL 模糊测试（test/fuzz/dsl.sh）。
# 用法：test/fuzz/dsl-changed.sh <基线提交，可为空> [目标提交，默认 HEAD]
# 输出 true / false。基线为空、全零（新分支、新标签）或不存在时输出 true（保守：照跑）。
# DSL 引擎的范围只在这里维护：
#   internal/schema/dsl/        解析器、检查器、增量检查
#   dsl/                        DSL 规格的 JSON Schema 与官方模板
#   cmd/zeokeel/dsl_*           第 8 步运行时检查、正负用例库、变异与差分测试
#   cmd/zeokeel/testdata/dslcorpus/
#   cmd/zeokeel/internal/adapt/ 草稿能力参数、表达式检查、策略编译等检查器适配
#   test/fuzz/dsl*              DSL 模糊目标与本脚本
set -eu
base="${1:-}"
head="${2:-HEAD}"
case "$base" in
"" | 0000000000000000000000000000000000000000)
	echo true
	exit 0
	;;
esac
if ! git rev-parse --verify --quiet "$base^{commit}" >/dev/null; then
	echo true
	exit 0
fi
if git diff --name-only "$base" "$head" -- \
	internal/schema/dsl dsl 'cmd/zeokeel/dsl_*' cmd/zeokeel/testdata/dslcorpus cmd/zeokeel/internal/adapt 'test/fuzz/dsl*' |
	grep -q .; then
	echo true
else
	echo false
fi
