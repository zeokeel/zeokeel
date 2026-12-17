#!/usr/bin/env bash
# 验收入口共用部分（deploy/acceptance/sandbox-compose.sh 与 sandbox-kind.sh 共用；ADR-298；规格 15.3.3）。
# 结果计数与输出、汇总与退出码：0 全部 PASS；1 有 FAIL；2 逃逸用例尚待人工执行。
# 使用方需先定义 accept_exec（在 zeokeel 容器内执行命令，透传 stdin）与 STATE_FILE（记录验收账号，脚本各自定义），
# 并 source 本文件；USERS_DIR / CONFIG / RESULT_WAIT 在此给默认值，可用环境变量覆盖。

# 验收/部署默认值
USERS_DIR="${USERS_DIR:-/var/lib/zeokeel/users}"
CONFIG="${CONFIG:-/etc/zeokeel/zeokeel.yaml}"
RESULT_WAIT="${RESULT_WAIT:-1800}"

# 容器内 cgroupfs 可写性探测命令（compose 与 kind 共用；cgroup v2 下建/删临时目录）
ACCEPT_CGROUP_PROBE='[ "$(stat -fc %T /sys/fs/cgroup)" = cgroup2fs ] && mkdir /sys/fs/cgroup/zeokeel-accept-probe && rmdir /sys/fs/cgroup/zeokeel-accept-probe'

npass=0
nfail=0
npend=0
summary=()

ok() {
	npass=$((npass + 1))
	summary+=("PASS $1")
	echo "PASS $1"
}
bad() {
	nfail=$((nfail + 1))
	summary+=("FAIL $1")
	echo "FAIL $1"
}
warn() {
	summary+=("WARN $1")
	echo "WARN $1"
}
pend() {
	npend=$((npend + 1))
	summary+=("PEND $1")
	echo "PEND $1"
}

# finish <路径标题>：打印汇总并按结果退出（0 PASS / 1 FAIL / 2 待人工）。
finish() {
	local title="${1:-验收}"
	echo
	echo "================ 汇总（$title） ================"
	printf '%s\n' "${summary[@]}"
	echo "PASS=$npass FAIL=$nfail 待人工=$npend"
	if [ "$nfail" -gt 0 ]; then
		echo "结论：FAIL —— 不得开启助理电脑"
		exit 1
	fi
	if [ "$npend" -gt 0 ]; then
		echo "结论：未完成 —— 逃逸用例待人工执行"
		exit 2
	fi
	echo "结论：PASS —— 请在 docs/user/sandbox-acceptance.md 的签字表登记"
	exit 0
}

# accept_doctor_verdict <退出码> <输出> [磁盘软限制提示]：判定 runtime doctor 输出（无 [ERROR] 且退出码 0）。
accept_doctor_verdict() {
	local rc="$1" out="$2" warnmsg="${3:-磁盘配额为软限制（逃逸用例请设 DISK_MODE=measure）}"
	printf '%s\n' "$out"
	if [ "$rc" -eq 0 ] && ! printf '%s' "$out" | grep -q '\[ERROR\]'; then
		ok "runtime doctor 无 [ERROR]"
	else
		bad "runtime doctor 失败（退出码 $rc）"
	fi
	if printf '%s' "$out" | grep -E '\[WARN\].*disk|disk.*\[WARN\]' >/dev/null; then
		warn "$warnmsg"
	fi
}

# accept_pick_user：验收账号的用户 ID（ACCEPT_USER_ID 或 users 目录中最近使用、已有 workspace 的目录）。
accept_pick_user() {
	if [ -n "${ACCEPT_USER_ID:-}" ]; then
		echo "$ACCEPT_USER_ID"
		return
	fi
	accept_exec sh -c "cd $USERS_DIR && for d in \$(ls -t); do [ -d \"\$d/workspace\" ] && { echo \"\$d\"; break; }; done" 2>/dev/null || true
}

# accept_stage <escape-cases.sh> [失败提示]：把逃逸用例脚本放进验收账号工作区；成功时 ok 并返回 0，
# 没有可用账号或写入失败时已计 pend/bad 并返回非 0。
accept_stage() {
	local src="$1" hint="${2:-}" u ws
	u=$(accept_pick_user)
	if [ -z "$u" ]; then
		pend "没有找到已有工作区的验收账号：先用测试账号让助理执行一次 python3 --version，再运行 $0 stage（或设 ACCEPT_USER_ID）"
		return 1
	fi
	echo "$u" >"$STATE_FILE"
	ws="$USERS_DIR/$u/workspace"
	if accept_exec sh -c 'cat > "$1" && chown --reference="$(dirname "$1")" "$1" && chmod 0644 "$1" && rm -f "$(dirname "$1")/zeokeel-escape-result.txt"' sh "$ws/zeokeel-escape-cases.sh" <"$src"; then
		ok "已放入 $ws/zeokeel-escape-cases.sh（用户 $u）"
	else
		bad "写入 $ws 失败${hint:+（$hint）}"
		return 1
	fi
}

# accept_collect <等待秒数>：等待并判定沙箱内写出的逃逸用例结果文件（PASS / FAIL / 未完成）。
accept_collect() {
	local wait="${1:-0}" u ws out="" i
	u="${ACCEPT_USER_ID:-$(cat "$STATE_FILE" 2>/dev/null || true)}"
	if [ -z "$u" ]; then
		pend "逃逸用例：未放置脚本（先运行 stage）"
		return
	fi
	ws="$USERS_DIR/$u/workspace"
	echo "== 等待逃逸用例结果（$ws/zeokeel-escape-result.txt，最多 ${wait} 秒）"
	for i in $(seq 0 "$wait"); do
		out=$(accept_exec cat "$ws/zeokeel-escape-result.txt" 2>/dev/null || true)
		case "$out" in *"== 结论："*) break ;; esac
		[ "$wait" -gt 0 ] && sleep 1
	done
	case "$out" in
	*"== 结论：PASS"*)
		printf '%s\n' "$out"
		ok "逃逸负向用例全部通过（SKIP 项见上，按文档人工确认）"
		;;
	*"== 结论：FAIL"*)
		printf '%s\n' "$out"
		bad "逃逸负向用例存在 FAIL"
		;;
	*) pend "逃逸负向用例尚未执行完（在助理对话中执行后运行 $0 collect）" ;;
	esac
}