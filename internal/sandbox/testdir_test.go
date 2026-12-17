package sandbox

import (
	"os"
	"path/filepath"
	"testing"
)

// traversableTempDir 返回一个「宿主非特权 uid 可穿越、路径短」的测试临时目录（评审 #8 测试可运行性）。
//
// 沙箱 init 以 host_uid（非特权）运行，必须能穿越到 UsersDir/.init 与 workspace；t.TempDir() 落在 TMPDIR 下，
// 当 TMPDIR 在 /root（0700）里时会出现 "permission denied" 的假失败；Go 的每用例目录名又很长，
// 会让 unix socket 路径超过 sun_path 上限。因此按顺序挑第一个全部祖先目录都对 others 可执行的位置：
// $ZEOKEEL_SANDBOX_TESTDIR、os.TempDir()、/var/tmp、/tmp，在其下建短名目录（0755），用例结束删除。
func traversableTempDir(t *testing.T) string {
	t.Helper()
	for _, c := range []string{os.Getenv("ZEOKEEL_SANDBOX_TESTDIR"), os.TempDir(), "/var/tmp", "/tmp"} {
		if c == "" || !ancestorsTraversable(c) {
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
	t.Skip("跳过：找不到非特权 uid 可穿越的临时目录（TMPDIR、/var/tmp、/tmp 的某级祖先对 others 不可执行）；" +
		"可设置 ZEOKEEL_SANDBOX_TESTDIR 指向一个 0755 目录")
	return ""
}

// ancestorsTraversable 判断 path 自身及全部祖先目录对 others 都有执行（穿越）权限。
func ancestorsTraversable(path string) bool {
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

func TestAncestorsTraversable(t *testing.T) {
	if !ancestorsTraversable("/") {
		t.Fatal("/ 应可穿越")
	}
	base := traversableTempDir(t)
	closed := filepath.Join(base, "closed", "inner")
	if err := os.MkdirAll(closed, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(closed), 0o700); err != nil {
		t.Fatal(err)
	}
	if ancestorsTraversable(closed) {
		t.Fatal("祖先为 0700 时不可穿越")
	}
	if !ancestorsTraversable(base) {
		t.Fatal("traversableTempDir 返回的目录应可穿越")
	}
}
