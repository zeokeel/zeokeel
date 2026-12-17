package deploy

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// 发布构建脚本共用函数（deploy/lib/release-common.sh）：参数校验、epoch/日期推导、工作目录清理与 .sha256 旁写。
// 两个构建脚本都 source 它；这里用真实 bash 调用验证语义，避免只做静态字符串断言。
func TestReleaseCommonHelpers(t *testing.T) {
	bash := requireBashLinux(t)
	lib, err := filepath.Abs("lib/release-common.sh")
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	script := `
set -euo pipefail
. "$1"
tmp="$2"

# die / require_cmds：错误信息与退出码
out="$( (die "坏掉了") 2>&1 || true )"
case "$out" in *"错误: 坏掉了"*) ;; *) echo "die 输出不对：$out" >&2; exit 1 ;; esac
require_cmds bash
out="$( (require_cmds zeokeel-no-such-command) 2>&1 || true )"
case "$out" in *"缺少命令 zeokeel-no-such-command"*) ;; *) echo "require_cmds 输出不对：$out" >&2; exit 1 ;; esac

# require_arg：参数个数充足时通过，不足时 die
require_arg --out 2 1
out="$( (require_arg --out 1 1) 2>&1 || true )"
case "$out" in *"--out 需要参数"*) ;; *) echo "require_arg 输出不对：$out" >&2; exit 1 ;; esac
require_arg --pack 3 2
out="$( (require_arg --pack 2 2 "--pack 需要 DIR OUT 两个参数") 2>&1 || true )"
case "$out" in *"--pack 需要 DIR OUT 两个参数"*) ;; *) echo "require_arg --pack 输出不对：$out" >&2; exit 1 ;; esac

# release_epoch / release_date_tag：SOURCE_DATE_EPOCH 优先；缺省 day=当日 00:00 UTC、now=当前时刻
[ "$(SOURCE_DATE_EPOCH=1795392000 release_epoch day)" = 1795392000 ]
[ "$(SOURCE_DATE_EPOCH=1795392000 release_epoch now)" = 1795392000 ]
[ "$(release_date_tag 1795392000)" = 20261123 ]
today="$(date -u -d "$(date -u +%Y-%m-%d)" +%s)"
[ "$(SOURCE_DATE_EPOCH= release_epoch day)" = "$today" ]
now="$(SOURCE_DATE_EPOCH= release_epoch now)"
real="$(date +%s)"
[ "$now" -ge "$real" ] && [ "$now" -le $((real + 5)) ]

# release_cleanup_workdir：无挂载时删除工作目录
w="$tmp/w"
mkdir -p "$w/sub"
touch "$w/sub/f"
release_cleanup_workdir "$w"
[ ! -e "$w" ]

# write_sha256_sidecar：旁写 <文件>.sha256（<hex>  <basename>，0644）并把 sha256 打印到 stdout
f="$tmp/blob.bin"
printf 'zeokeel perf sidecar' >"$f"
sum="$(write_sha256_sidecar "$f")"
[ "$sum" = "$(sha256sum "$f" | cut -d' ' -f1)" ]
[ "$(cat "$f.sha256")" = "$sum  blob.bin" ]
[ "$(stat -c %a "$f.sha256")" = 644 ]
`
	cmd := exec.Command(bash, "-c", script, "bash", lib, tmp)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("release-common.sh 函数校验失败：%v\n%s", err, out)
	}
}

// 两个构建脚本都应 source release-common.sh 并通过它完成公共动作（共享函数不是摆设）。
func TestReleaseScriptsUseCommonLib(t *testing.T) {
	for _, rel := range []string{"rootfs/build-rootfs.sh", "connectors/build-connectors.sh"} {
		s := string(read(t, rel))
		if !strings.Contains(s, "lib/release-common.sh") || !strings.Contains(s, ". \"$here/../lib/release-common.sh\"") {
			t.Errorf("%s 应 source deploy/lib/release-common.sh", rel)
		}
	}
	rootfs := string(read(t, "rootfs/build-rootfs.sh"))
	for _, want := range []string{"require_arg", "usage_env_source_date_epoch", "release_epoch day", "release_date_tag", "release_cleanup_workdir", "write_sha256_sidecar"} {
		if !strings.Contains(rootfs, want) {
			t.Errorf("rootfs/build-rootfs.sh 应使用 release-common.sh 的 %s", want)
		}
	}
	conn := string(read(t, "connectors/build-connectors.sh"))
	for _, want := range []string{"require_arg", "usage_env_source_date_epoch", "release_epoch now", "release_date_tag", "release_cleanup_workdir", "write_sha256_sidecar"} {
		if !strings.Contains(conn, want) {
			t.Errorf("connectors/build-connectors.sh 应使用 release-common.sh 的 %s", want)
		}
	}
	// 可复现 tar 语义不同（rootfs pax + clamp-mtime + pax-option；connectors gnu + 指定条目），按设计保留在各自脚本。
	if !strings.Contains(rootfs, "--format=pax") || !strings.Contains(rootfs, "--clamp-mtime") {
		t.Error("rootfs 打包应保留 pax + clamp-mtime 语义")
	}
	if !strings.Contains(conn, "--format=gnu") {
		t.Error("connectors 打包应保留 gnu 格式语义")
	}
}

func TestReleaseCommonLibSyntax(t *testing.T) {
	bash := requireBashLinux(t)
	lib, err := filepath.Abs("lib/release-common.sh")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bash, "-n", lib).CombinedOutput(); err != nil {
		t.Fatalf("release-common.sh 语法错误：%v\n%s", err, out)
	}
}
