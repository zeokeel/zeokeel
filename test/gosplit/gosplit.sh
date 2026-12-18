#!/bin/sh
# 把一个大测试包按顶层用例拆成 N 份中的第 K 份运行（CMake test-go 分片调用，见 cmake/Tests.cmake）。
# 包内用例默认串行，单包会成为整轮测试的长尾；拆成多个 go test 进程后可并行。
# 每个进程有自己的 PG 容器（test/pgtest 按进程启动），与按包分片的隔离方式相同。
# 用法：sh test/gosplit/gosplit.sh <包> <份数 N> <第 K 份，0 起> [go test 参数...]
set -eu
GO=${GO:-go}
if [ $# -lt 3 ]; then
	echo "用法：gosplit.sh <包> <份数> <第几份（0 起）> [go test 参数...]" >&2
	exit 2
fi
pkg=$1
n=$2
k=$3
shift 3
case "$n$k" in
*[!0-9]*)
	echo "份数与序号必须是非负整数：$n $k" >&2
	exit 2
	;;
esac
if [ "$n" -lt 1 ] || [ "$k" -ge "$n" ]; then
	echo "份数须 ≥ 1，序号须小于份数：$n $k" >&2
	exit 2
fi

# -list 与正式运行使用同样的参数（构建标签、-race），共用同一份编译缓存。
names=$($GO test -list '.*' "$@" "$pkg" | grep -E '^(Test|Example|Fuzz)' || true)
list=""
i=0
for t in $names; do
	if [ $((i % n)) -eq "$k" ]; then
		list="$list|$t"
	fi
	i=$((i + 1))
done
if [ -z "$list" ]; then
	echo "$pkg 第 $k/$n 份没有用例"
	exit 0
fi
exec $GO test "$@" -run "^(${list#|})\$" "$pkg"
