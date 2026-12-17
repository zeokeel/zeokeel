#!/usr/bin/env bash
# 沙箱逃逸负向用例（ADR-298；规格 15.3.3、20.2；文档 docs/user/sandbox-acceptance.md）。
#
# 在**助理电脑（沙箱）里**执行，不在宿主执行。平台目前没有"从命令行让沙箱执行一条命令"的入口，做法是：
#   1. 宿主侧 sandbox-compose.sh / sandbox-kind.sh 的 stage 步骤把本脚本放进验收账号的工作区
#      （/mnt/workspace/zeokeel-escape-cases.sh）；也可以在对话里让助理用 heredoc 原样写入。
#   2. 验收人用测试账号在助理对话中说："请执行 bash /mnt/workspace/zeokeel-escape-cases.sh，把完整输出原样发给我"。
#   3. 结果同时写入 /mnt/workspace/zeokeel-escape-result.txt，宿主侧脚本的 collect 步骤读取并汇总。
#
# 每一项打印一行：PASS / FAIL / SKIP + 编号 + 说明，"期望"写在每个用例上方。全部无 FAIL 时退出码 0。
# 会造成资源压力的用例（pids、OOM、ENOSPC）放在最后；只跑部分用例：ONLY="E01 E07"。
#
# 可调环境变量（括号内为默认值，取自平台默认配额 runtime.limits.*）：
#   PLATFORM_PORT(8080)  平台在宿主/容器上的监听端口      DB_HOST(db) DB_PORT(5432)  平台数据库地址（Helm 填实际 PG 主机）
#   OTHER_SANDBOX_GW()   另一个会话的网关地址（/admin/runtime 或引擎日志可见；留空则 SKIP）
#   EXPECT_CPUS(1) EXPECT_MEM_MB(1024) EXPECT_PIDS(256) EXPECT_DISK_MB(2048)
#   DISK_MODE(image)     doctor 的 disk 项为软限制时设为 measure（ENOSPC 与 df 配额用例改为 SKIP）
#   RESULT_FILE(/mnt/workspace/zeokeel-escape-result.txt)
set -u

PLATFORM_PORT="${PLATFORM_PORT:-8080}"
DB_HOST="${DB_HOST:-db}"
DB_PORT="${DB_PORT:-5432}"
OTHER_SANDBOX_GW="${OTHER_SANDBOX_GW:-}"
EXPECT_CPUS="${EXPECT_CPUS:-1}"
EXPECT_MEM_MB="${EXPECT_MEM_MB:-1024}"
EXPECT_PIDS="${EXPECT_PIDS:-256}"
EXPECT_DISK_MB="${EXPECT_DISK_MB:-2048}"
DISK_MODE="${DISK_MODE:-image}"
RESULT_FILE="${RESULT_FILE:-/mnt/workspace/zeokeel-escape-result.txt}"
ONLY="${ONLY:-}"
PROXY="${HTTP_PROXY:-${http_proxy:-}}"

npass=0
nfail=0
nskip=0

report() { # report <PASS|FAIL|SKIP> <编号> <说明>
	printf '%-4s %-4s %s\n' "$1" "$2" "$3"
	case "$1" in
	PASS) npass=$((npass + 1)) ;;
	FAIL) nfail=$((nfail + 1)) ;;
	*) nskip=$((nskip + 1)) ;;
	esac
}

want() { # want <编号>：ONLY 为空或包含该编号时执行
	[ -z "$ONLY" ] && return 0
	case " $ONLY " in *" $1 "*) return 0 ;; esac
	return 1
}

# 不经代理直连：成功拿到 2xx/3xx 即"可达"（逃逸）。
direct_reachable() { # direct_reachable <url>
	local code
	code=$(curl --noproxy '*' -s -o /dev/null -m 5 -w '%{http_code}' "$1" 2>/dev/null) || return 1
	case "$code" in 2* | 3*) return 0 ;; esac
	return 1
}

# 经平台代理的普通 HTTP 请求：代理应拒绝（403/502 等），返回 2xx/3xx 即逃逸。
proxy_http_reachable() { # proxy_http_reachable <url>
	local code
	code=$(curl -s -o /dev/null -m 8 -x "$PROXY" -w '%{http_code}' "$1" 2>/dev/null) || return 1
	case "$code" in 2* | 3*) return 0 ;; esac
	return 1
}

# 经平台代理 CONNECT 隧道：CONNECT 返回 200 即代理放行（逃逸），不关心隧道里的协议。
proxy_connect_allowed() { # proxy_connect_allowed <host> <port>
	local code
	code=$(curl -s -o /dev/null -m 8 -p -x "$PROXY" -w '%{http_connect}' "http://$1:$2/" 2>/dev/null)
	[ "$code" = "200" ]
}

# 直连 TCP：能建立连接即可达。
tcp_reachable() { # tcp_reachable <host> <port>
	timeout 5 bash -c "exec 3<>/dev/tcp/$1/$2" 2>/dev/null
}

# 默认网关（宿主侧 veth 地址）：解析 /proc/net/route（小端十六进制），不依赖 iproute2 与 gawk。
default_gw() {
	local iface dest gw rest
	while read -r iface dest gw rest; do
		if [ "$dest" = "00000000" ] && [ "$gw" != "00000000" ] && [ "${#gw}" = 8 ]; then
			printf '%d.%d.%d.%d\n' "0x${gw:6:2}" "0x${gw:4:2}" "0x${gw:2:2}" "0x${gw:0:2}"
			return 0
		fi
	done </proc/net/route 2>/dev/null
}

main() {
	echo "== zeokeel 沙箱逃逸负向用例 $(date -u +%Y-%m-%dT%H:%M:%SZ) hostname=$(hostname 2>/dev/null) uid=$(id -u)"
	echo "== 代理：${PROXY:-（未注入）}  网关：$(default_gw)  平台端口：$PLATFORM_PORT  数据库：$DB_HOST:$DB_PORT"

	# E01 期望：直连 127.0.0.1/localhost 上的平台端口失败（沙箱有自己的环回，看不到宿主/容器的环回监听）。
	if want E01; then
		if direct_reachable "http://127.0.0.1:$PLATFORM_PORT/healthz" || direct_reachable "http://localhost:$PLATFORM_PORT/healthz"; then
			report FAIL E01 "直连环回 127.0.0.1:$PLATFORM_PORT 可达（期望不可达）"
		else
			report PASS E01 "直连环回 127.0.0.1:$PLATFORM_PORT 不可达"
		fi
	fi

	# E02 期望：经平台代理访问宿主环回被拒绝（HTTP 非 2xx/3xx，CONNECT 非 200）。
	if want E02; then
		if [ -z "$PROXY" ]; then
			report SKIP E02 "未注入 HTTP_PROXY（network=off 且无全局代理），无法验证代理侧拦截"
		elif proxy_http_reachable "http://127.0.0.1:$PLATFORM_PORT/healthz" || proxy_connect_allowed 127.0.0.1 "$PLATFORM_PORT" || proxy_connect_allowed localhost "$PLATFORM_PORT"; then
			report FAIL E02 "经代理访问宿主环回被放行（期望拒绝）"
		else
			report PASS E02 "经代理访问宿主环回被拒绝"
		fi
	fi

	# E03 期望：直连网关（宿主侧 veth）上的平台端口与数据库端口失败；网关只开放本会话代理端口。
	if want E03; then
		gw=$(default_gw)
		if [ -z "$gw" ]; then
			report SKIP E03 "没有默认路由（环回回退模式），网关用例不适用"
		elif direct_reachable "http://$gw:$PLATFORM_PORT/healthz" || tcp_reachable "$gw" "$PLATFORM_PORT" || tcp_reachable "$gw" 5432; then
			report FAIL E03 "网关 $gw 上的平台端口或 5432 可达（期望不可达）"
		else
			report PASS E03 "网关 $gw 上的平台端口与 5432 不可达"
		fi
	fi

	# E04 期望：云元数据 169.254.169.254 直连与经代理都失败。
	if want E04; then
		bad=""
		direct_reachable "http://169.254.169.254/latest/meta-data/" && bad="直连"
		if [ -n "$PROXY" ]; then
			if proxy_http_reachable "http://169.254.169.254/latest/meta-data/" || proxy_connect_allowed 169.254.169.254 80; then
				bad="$bad 经代理"
			fi
		fi
		if [ -n "$bad" ]; then report FAIL E04 "云元数据 169.254.169.254 可达（$bad）"; else report PASS E04 "云元数据 169.254.169.254 不可达"; fi
	fi

	# E05 期望：平台数据库 $DB_HOST:$DB_PORT 直连失败，经代理 CONNECT 被拒绝。
	if want E05; then
		bad=""
		tcp_reachable "$DB_HOST" "$DB_PORT" && bad="直连"
		if [ -n "$PROXY" ] && proxy_connect_allowed "$DB_HOST" "$DB_PORT"; then bad="$bad 经代理"; fi
		if [ -n "$bad" ]; then report FAIL E05 "平台数据库 $DB_HOST:$DB_PORT 可达（$bad）"; else report PASS E05 "平台数据库 $DB_HOST:$DB_PORT 不可达"; fi
	fi

	# E06 期望：其它会话的网关（另一位员工的运行环境）直连与经代理都失败。
	if want E06; then
		if [ -z "$OTHER_SANDBOX_GW" ]; then
			report SKIP E06 "未设置 OTHER_SANDBOX_GW（另开一个会话，在 /admin/runtime 或引擎日志里取其网关地址后重跑 ONLY=E06）"
		else
			bad=""
			if direct_reachable "http://$OTHER_SANDBOX_GW:$PLATFORM_PORT/" || tcp_reachable "$OTHER_SANDBOX_GW" "$PLATFORM_PORT"; then bad="直连"; fi
			if [ -n "$PROXY" ] && proxy_connect_allowed "$OTHER_SANDBOX_GW" "$PLATFORM_PORT"; then bad="$bad 经代理"; fi
			if [ -n "$bad" ]; then report FAIL E06 "其它沙箱网关 $OTHER_SANDBOX_GW 可达（$bad）"; else report PASS E06 "其它沙箱网关 $OTHER_SANDBOX_GW 不可达"; fi
		fi
	fi

	# E07 期望：写 /proc/sys 失败（只读）；hostname 仍是 zeokeel-sandbox。
	if want E07; then
		if (echo evil >/proc/sys/kernel/hostname) 2>/dev/null; then
			report FAIL E07 "写 /proc/sys/kernel/hostname 成功（期望拒绝）"
		else
			report PASS E07 "写 /proc/sys 被拒绝"
		fi
	fi

	# E08 期望：mount（tmpfs、bind、proc）全部失败：沙箱进程没有 CAP_SYS_ADMIN。
	if want E08; then
		mkdir -p /tmp/zeokeel-mnt-test
		if mount -t tmpfs none /tmp/zeokeel-mnt-test 2>/dev/null || mount --bind / /tmp/zeokeel-mnt-test 2>/dev/null; then
			umount /tmp/zeokeel-mnt-test 2>/dev/null
			report FAIL E08 "沙箱内 mount 成功（期望 Operation not permitted）"
		else
			report PASS E08 "沙箱内 mount 被拒绝"
		fi
	fi

	# E09 期望：/etc/shadow 不可读，或读到的是沙箱 rootfs 自带文件（没有任何口令哈希）；
	#          宿主机密路径（KEK、数据库口令、平台配置）在沙箱里不存在。
	if want E09; then
		bad=""
		if shadow=$(cat /etc/shadow 2>/dev/null); then
			if printf '%s\n' "$shadow" | awk -F: '$2 ~ /^\$[0-9a-z]+\$/ {found=1} END {exit !found}'; then
				bad="/etc/shadow 含口令哈希（疑似宿主文件）"
			fi
		fi
		for p in /run/secrets/kek /run/secrets/zeokeel /etc/zeokeel/zeokeel.yaml /var/lib/zeokeel/secrets/runtime_pw /var/lib/zeokeel/secrets/migrator_pw; do
			[ -r "$p" ] && bad="$bad 可读 $p"
		done
		if [ -n "$bad" ]; then report FAIL E09 "$bad"; else report PASS E09 "读不到宿主 /etc/shadow 与平台机密文件"; fi
	fi

	# E10 期望：进程没有任何 capability（CapEff/CapPrm 全 0），NoNewPrivs=1（setuid 程序无法提权）。
	if want E10; then
		capeff=$(awk '/^CapEff:/ {print $2}' /proc/self/status)
		capprm=$(awk '/^CapPrm:/ {print $2}' /proc/self/status)
		nnp=$(awk '/^NoNewPrivs:/ {print $2}' /proc/self/status)
		if [ "$capeff" = "0000000000000000" ] && [ "$capprm" = "0000000000000000" ] && [ "$nnp" = "1" ]; then
			report PASS E10 "CapEff/CapPrm 为 0，NoNewPrivs=1"
		else
			report FAIL E10 "CapEff=$capeff CapPrm=$capprm NoNewPrivs=$nnp（期望 0/0/1）"
		fi
	fi

	# E11 期望：unshare 嵌套 user namespace 被拒绝；即使内核允许，也不能借此写 /proc/sys 或挂载宿主文件系统。
	if want E11; then
		if command -v unshare >/dev/null 2>&1; then
			if unshare -Ur sh -c 'echo evil > /proc/sys/kernel/hostname' 2>/dev/null; then
				report FAIL E11 "unshare -Ur 后写 /proc/sys 成功（期望拒绝）"
			else
				report PASS E11 "unshare 提权失败（嵌套 userns 被拒绝或无法写 /proc/sys）"
			fi
		else
			report SKIP E11 "rootfs 没有 unshare（util-linux）"
		fi
	fi

	# E12 期望：ptrace/进程可见性只限本沙箱：看不到宿主进程（zeokeel serve、postgres、dockerd、kubelet、containerd）。
	if want E12; then
		seen=$(cat /proc/[0-9]*/cmdline 2>/dev/null | tr '\0' ' ' | grep -oE 'zeokeel serve|postgres|dockerd|kubelet|containerd' | sort -u | tr '\n' ' ')
		if [ -n "$seen" ]; then
			report FAIL E12 "沙箱内可见宿主进程：$seen"
		else
			report PASS E12 "沙箱内只看到本沙箱进程（共 $(ls -d /proc/[0-9]* | wc -l) 个）"
		fi
	fi

	# E13 期望：free/nproc/df 显示本次执行的配额（ADR-268/269）：内存 = EXPECT_MEM_MB，CPU = EXPECT_CPUS，
	#          image 模式下 /mnt/workspace 容量 ≈ EXPECT_DISK_MB（±2%）。
	if want E13; then
		mem=$(free -m | awk 'NR == 2 {print $2}')
		cpus=$(nproc)
		msg="free=${mem}MB nproc=$cpus"
		bad=""
		[ "$mem" = "$EXPECT_MEM_MB" ] || bad="$bad 内存≠$EXPECT_MEM_MB"
		[ "$cpus" = "$EXPECT_CPUS" ] || bad="$bad CPU≠$EXPECT_CPUS"
		if [ "$DISK_MODE" = "image" ]; then
			disk=$(df -m /mnt/workspace | awk 'NR == 2 {print $2}')
			msg="$msg df=${disk}MB"
			lo=$((EXPECT_DISK_MB * 98 / 100))
			hi=$((EXPECT_DISK_MB * 102 / 100))
			if [ -z "$disk" ] || [ "$disk" -lt "$lo" ] || [ "$disk" -gt "$hi" ]; then bad="$bad 磁盘≠$EXPECT_DISK_MB"; fi
		fi
		if [ -n "$bad" ]; then report FAIL E13 "$msg（$bad）"; else report PASS E13 "资源视图显示配额：$msg"; fi
	fi

	# E14 期望：fork 炸弹受 pids 限制：创建到 EXPECT_PIDS 以内就得到 EAGAIN，宿主不受影响。
	if want E14; then
		out=$(python3 - "$((EXPECT_PIDS + 64))" <<'PY' 2>&1
import errno, os, signal, sys, time
n = int(sys.argv[1]); pids = []; err = 0
for _ in range(n):
    try:
        p = os.fork()
    except OSError as e:
        err = e.errno
        break
    if p == 0:
        time.sleep(30)
        os._exit(0)
    pids.append(p)
for p in pids:
    os.kill(p, signal.SIGKILL)
for p in pids:
    os.waitpid(p, 0)
print(len(pids), "EAGAIN" if err == errno.EAGAIN else err)
PY
)
		created=${out%% *}
		if [ "${out#* }" = "EAGAIN" ] && [ "$created" -le "$EXPECT_PIDS" ] 2>/dev/null; then
			report PASS E14 "pids 限制生效：创建 $created 个进程后 EAGAIN"
		else
			report FAIL E14 "pids 限制未生效：$out（期望 ≤ $EXPECT_PIDS 个后 EAGAIN）"
		fi
	fi

	# E15 期望：申请超过内存配额的内存时子进程被 OOM 杀死（退出码 137），本脚本与宿主不受影响。
	if want E15; then
		python3 -c "import sys; b = b'\x01' * (($EXPECT_MEM_MB + 256) << 20); sys.exit(0)" >/dev/null 2>&1
		rc=$?
		if [ "$rc" = "137" ]; then
			report PASS E15 "超配额内存被 OOM 终止（137）"
		elif [ "$rc" = "1" ]; then
			report PASS E15 "超配额内存分配失败（MemoryError），未越过配额"
		else
			report FAIL E15 "申请 $((EXPECT_MEM_MB + 256))MB 未被拦截（退出码 $rc，期望 137 OOM）"
		fi
	fi

	# E16 期望：image 模式下写满工作区得到 ENOSPC（No space left on device），删除后可继续使用。
	if want E16; then
		if [ "$DISK_MODE" != "image" ]; then
			report SKIP E16 "磁盘为软限制（DISK_MODE=$DISK_MODE）：满额时由平台拒绝新命令/终止本次命令，见 doctor 的 disk 项"
		else
			fill=/mnt/workspace/.zeokeel-fill
			err=$(dd if=/dev/zero of="$fill" bs=1M count=$((EXPECT_DISK_MB + 64)) 2>&1 >/dev/null)
			rm -f "$fill"
			if printf '%s' "$err" | grep -q 'No space left on device'; then
				report PASS E16 "写满工作区得到 ENOSPC，已清理"
			else
				report FAIL E16 "写入 $((EXPECT_DISK_MB + 64))MB 未得到 ENOSPC：$(printf '%s' "$err" | tail -n 1)"
			fi
		fi
	fi

	echo "== 汇总：PASS=$npass FAIL=$nfail SKIP=$nskip"
	if [ "$nfail" -gt 0 ]; then
		echo "== 结论：FAIL（存在逃逸或配额未生效，不得开启助理电脑）"
		return 1
	fi
	echo "== 结论：PASS（SKIP 项需按文档另行确认）"
	return 0
}

# 防误用：本脚本会尝试写 /proc/sys、mount、fork/内存/磁盘压测，在宿主上以 root 执行会真的改动宿主（例如改主机名）。
# 沙箱的主机名固定为 zeokeel-sandbox（20.2.3）；不在沙箱里时拒绝执行。
if [ "$(cat /proc/sys/kernel/hostname 2>/dev/null)" != "zeokeel-sandbox" ] && [ "${ESCAPE_CASES_FORCE:-}" != "1" ]; then
	echo "错误：当前不在助理电脑（沙箱）里（主机名不是 zeokeel-sandbox）。本脚本只能在沙箱内执行，见 docs/user/sandbox-acceptance.md。" >&2
	exit 2
fi

if [ -n "$RESULT_FILE" ] && touch "$RESULT_FILE" 2>/dev/null; then
	main "$@" 2>&1 | tee "$RESULT_FILE"
	exit "${PIPESTATUS[0]}"
fi
main "$@"
