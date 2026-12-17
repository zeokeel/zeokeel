package platform

import (
	"os"
	"path/filepath"
	"testing"
)

// runtimeTraversableDir 返回宿主非特权 uid 可穿越、路径短的测试目录（评审 #8：TMPDIR 在 /root 0700 下时
// t.TempDir 会让真实沙箱用例假失败，且 Go 的长目录名会让 unix socket 路径超过 sun_path 上限）。
// 依次尝试 $ZEOKEEL_SANDBOX_TESTDIR、os.TempDir()、/var/tmp、/tmp 中第一个全部祖先对 others 可执行的位置。
func runtimeTraversableDir(t *testing.T) string {
	t.Helper()
	for _, c := range []string{os.Getenv("ZEOKEEL_SANDBOX_TESTDIR"), os.TempDir(), "/var/tmp", "/tmp"} {
		if c == "" || !runtimeAncestorsTraversable(c) {
			continue
		}
		d, err := os.MkdirTemp(c, "sbx")
		if err != nil {
			continue
		}
		if err := os.Chmod(d, 0o755); err != nil {
			_ = os.RemoveAll(d)
			continue
		}
		t.Cleanup(func() { _ = os.RemoveAll(d) })
		return d
	}
	t.Skip("跳过：找不到非特权 uid 可穿越的临时目录；可设置 ZEOKEEL_SANDBOX_TESTDIR 指向一个 0755 目录")
	return ""
}

func runtimeAncestorsTraversable(path string) bool {
	p, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	for {
		fi, err := os.Stat(p)
		if err != nil || !fi.IsDir() || fi.Mode().Perm()&0o001 == 0 {
			return false
		}
		parent := filepath.Dir(p)
		if parent == p {
			return true
		}
		p = parent
	}
}
