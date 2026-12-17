package deploy

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// 验收脚本共用函数（deploy/acceptance/common.sh）：账号选择、放置逃逸用例脚本、收集结果与 doctor 判定。
// 两个验收入口（compose / kind）只在 accept_exec（在容器内执行）上有差异；这里用假 accept_exec 真实执行共用逻辑。
func TestAcceptanceCommonHelpers(t *testing.T) {
	bash := requireBashLinux(t)
	lib, err := filepath.Abs("acceptance/common.sh")
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	script := `
set -euo pipefail
. "$1"
tmp="$2"
USERS_DIR="$tmp/users"
STATE_FILE="$tmp/state"
mkdir -p "$USERS_DIR/u1/workspace"
src="$tmp/escape-cases.sh"
printf '%s\n' '#!/bin/sh' 'echo escape-source' >"$src"
capture="$tmp/capture.sh"

# 假 accept_exec：
#  - sh -c 'cd ...'（找账号）→ 输出 u1；
#  - sh -c 'cat > ...'（写入工作区）→ 把 stdin 存到 capture；FAIL_STAGE=1 时模拟失败；
#  - cat <结果文件>（collect）→ 输出 capture 内容。
accept_exec() {
	if [ "$1" = sh ] && [ "$2" = -c ]; then
		case "$3" in
		"cd "*)
			if [ "${PICK_NONE:-}" = 1 ]; then return 0; fi
			printf 'u1\n' ;;
		"cat > "*)
			[ "${FAIL_STAGE:-}" = 1 ] && return 1
			cat >"$capture" ;;
		*) echo "unexpected accept_exec: $*" >&2; return 1 ;;
		esac
	elif [ "$1" = cat ]; then
		cat "$capture" 2>/dev/null || true
	else
		echo "unexpected accept_exec: $*" >&2
		return 1
	fi
}

# accept_pick_user：ACCEPT_USER_ID 优先；否则经 accept_exec 找最近使用且有 workspace 的账号
out="$(ACCEPT_USER_ID=u9 accept_pick_user)"
[ "$out" = u9 ]
out="$(ACCEPT_USER_ID= accept_pick_user)"
[ "$out" = u1 ]

# ACCEPT_USER_ID 直接给出时 accept_stage 成功：写状态文件、把用例脚本内容经 stdin 送入、ok 计数
out="$(ACCEPT_USER_ID=u7 accept_stage "$src" "自定义提示")"
case "$out" in *"PASS 已放入 $USERS_DIR/u7/workspace/zeokeel-escape-cases.sh（用户 u7）"*) ;; *) echo "accept_stage 输出不对：$out" >&2; exit 1 ;; esac
[ "$(cat "$STATE_FILE")" = u7 ]
cmp -s "$src" "$capture"

# 没有验收账号：pend 并返回非 0
if out="$(ACCEPT_USER_ID= PICK_NONE=1 accept_stage "$src")"; then
	echo "没有账号时 accept_stage 应返回非 0" >&2
	exit 1
fi
case "$out" in *"PEND 没有找到已有工作区的验收账号"*) ;; *) echo "accept_stage pend 输出不对：$out" >&2; exit 1 ;; esac

# 写入失败：bad 并带失败提示
if out="$(ACCEPT_USER_ID=u7 FAIL_STAGE=1 accept_stage "$src" "image 模式提示")"; then
	echo "写入失败时 accept_stage 应返回非 0" >&2
	exit 1
fi
case "$out" in *"FAIL 写入 $USERS_DIR/u7/workspace 失败（image 模式提示）"*) ;; *) echo "accept_stage 失败输出不对：$out" >&2; exit 1 ;; esac

# accept_collect：从状态文件恢复账号，读取结果文件并判定 PASS / FAIL / 未完成
printf 'E01 PASS\n== 结论：PASS\n' >"$capture"
out="$(accept_collect 0)"
case "$out" in *"PASS 逃逸负向用例全部通过（SKIP 项见上，按文档人工确认）"*) ;; *) echo "accept_collect PASS 输出不对：$out" >&2; exit 1 ;; esac
case "$out" in *"== 结论：PASS"*) ;; *) echo "accept_collect 应回显结果文件：$out" >&2; exit 1 ;; esac

printf 'E01 FAIL\n== 结论：FAIL\n' >"$capture"
out="$(accept_collect 0)"
case "$out" in *"FAIL 逃逸负向用例存在 FAIL"*) ;; *) echo "accept_collect FAIL 输出不对：$out" >&2; exit 1 ;; esac

: >"$capture"
out="$(accept_collect 0)"
case "$out" in *"PEND 逃逸负向用例尚未执行完"*) ;; *) echo "accept_collect PEND 输出不对：$out" >&2; exit 1 ;; esac

rm -f "$STATE_FILE"
out="$(ACCEPT_USER_ID= accept_collect 0)"
case "$out" in *"PEND 逃逸用例：未放置脚本（先运行 stage）"*) ;; *) echo "accept_collect 无状态输出不对：$out" >&2; exit 1 ;; esac

# accept_doctor_verdict：rc=0 且无 [ERROR] 才通过；disk 类 WARN 给软限制提示；可按入口覆盖提示文案
out="$(accept_doctor_verdict 0 "[INFO] ok")"
case "$out" in *"PASS runtime doctor 无 [ERROR]"*) ;; *) echo "doctor 通过判定不对：$out" >&2; exit 1 ;; esac
out="$(accept_doctor_verdict 1 "boom")"
case "$out" in *"FAIL runtime doctor 失败（退出码 1）"*) ;; *) echo "doctor 失败判定不对：$out" >&2; exit 1 ;; esac
out="$(accept_doctor_verdict 0 "[ERROR] broken")"
case "$out" in *"FAIL runtime doctor 失败"*) ;; *) echo "doctor 有 [ERROR] 应失败：$out" >&2; exit 1 ;; esac
out="$(accept_doctor_verdict 0 "[WARN] disk quota soft")"
case "$out" in *"WARN 磁盘配额为软限制（逃逸用例请设 DISK_MODE=measure）"*) ;; *) echo "doctor disk WARN 默认文案不对：$out" >&2; exit 1 ;; esac
out="$(accept_doctor_verdict 0 "[WARN] disk quota soft" "Kubernetes 默认软限制")"
case "$out" in *"WARN Kubernetes 默认软限制"*) ;; *) echo "doctor disk WARN 自定义文案不对：$out" >&2; exit 1 ;; esac
`
	cmd := exec.Command(bash, "-c", script, "bash", lib, tmp)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("acceptance/common.sh 函数校验失败：%v\n%s", err, out)
	}
}

// 两验收脚本共用 common.sh 的 accept_* 与 test/lib/common.sh 的 wait_ready，不再各自复制同构段；
// escape-cases.sh 在沙箱内执行，必须保持自包含（不 source 宿主脚本）。
func TestAcceptanceScriptsShareHelpers(t *testing.T) {
	bash := requireBashLinux(t)
	lib, err := filepath.Abs("acceptance/common.sh")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bash, "-n", lib).CombinedOutput(); err != nil {
		t.Fatalf("acceptance/common.sh 语法错误：%v\n%s", err, out)
	}
	for _, rel := range []string{"acceptance/sandbox-compose.sh", "acceptance/sandbox-kind.sh"} {
		s := string(read(t, rel))
		for _, want := range []string{`. "$here/common.sh"`, `. "$here/../../test/lib/common.sh"`, "accept_exec"} {
			if !strings.Contains(s, want) {
				t.Errorf("%s 缺少 %q", rel, want)
			}
		}
		for _, want := range []string{"accept_stage", "accept_collect", "accept_doctor_verdict", "ACCEPT_CGROUP_PROBE"} {
			if !strings.Contains(s, want) {
				t.Errorf("%s 应使用 common.sh 的 %s", rel, want)
			}
		}
		for _, bad := range []string{"pick_user()", "for i in $(seq 0 \"$wait\")", "mkdir /sys/fs/cgroup/zeokeel-accept-probe"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s 不应再保留重复实现 %q", rel, bad)
			}
		}
	}
	// 共享 helper 的实现集中在 common.sh（按名检查，防回退）
	common := string(read(t, "acceptance/common.sh"))
	for _, want := range []string{"accept_pick_user()", "accept_stage()", "accept_collect()", "accept_doctor_verdict()", "ACCEPT_CGROUP_PROBE="} {
		if !strings.Contains(common, want) {
			t.Errorf("acceptance/common.sh 缺少 %q", want)
		}
	}
	escape := string(read(t, "acceptance/escape-cases.sh"))
	if strings.Contains(escape, "common.sh") {
		t.Error("escape-cases.sh 在沙箱内执行，必须保持自包含（不得 source common.sh）")
	}
}
