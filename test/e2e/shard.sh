#!/bin/sh
# 端到端测试分片并行（make test-e2e）：把 ./test/e2e 的顶层用例轮流分到 N 个 go test 进程。
# 每个进程有自己的 PG 容器（test/pgtest 按进程启动），用例之间共用的集群级角色不会冲突。
# 用法：sh test/e2e/shard.sh [分片数，默认 3] [额外 go test 参数...]
set -eu
GO=${GO:-go}
N=${1:-3}
[ $# -gt 0 ] && shift
OUT=${E2E_SHARD_DIR:-$(mktemp -d)}

tests=$($GO test -tags ne -list '.*' ./test/e2e/ | grep '^Test' || true)
if [ -z "$tests" ]; then
	echo "没有找到端到端用例" >&2
	exit 1
fi

i=0
for t in $tests; do
	k=$((i % N))
	eval "g$k=\"\${g$k:-}|$t\""
	i=$((i + 1))
done

pids=""
k=0
while [ $k -lt "$N" ]; do
	eval "list=\${g$k:-}"
	if [ -n "$list" ]; then
		re="^(${list#|})\$"
		$GO test -tags ne -count=1 -timeout 60m -run "$re" "$@" ./test/e2e/ >"$OUT/shard$k.log" 2>&1 &
		pids="$pids $!:$k"
	fi
	k=$((k + 1))
done

fail=0
for p in $pids; do
	pid=${p%%:*}
	k=${p##*:}
	if wait "$pid"; then
		echo "分片 $k：通过（$(tail -1 "$OUT/shard$k.log")）"
	else
		echo "分片 $k：失败，日志 $OUT/shard$k.log" >&2
		grep -E '^(--- FAIL|FAIL|panic)' "$OUT/shard$k.log" >&2 || true
		fail=1
	fi
done
exit $fail
