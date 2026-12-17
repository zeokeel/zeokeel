package sandbox

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// 评审 #8（ADR-190）：宿主 root 在用户可控的 upper 目录树里预建目录骨架时，不得跟随任何路径分量上的符号链接。
// 沙箱可以把 upper 中的目录换成指向宿主路径的符号链接；下一次执行前的骨架预建若按路径 mkdir/chown，
// 就会在宿主上建目录并把属主交给沙箱 uid。
func TestMirrorRootfsDirsDoesNotFollowIntermediateSymlink(t *testing.T) {
	base := t.TempDir()
	rootfs := filepath.Join(base, "rootfs")
	upper := filepath.Join(base, "upper")
	outside := filepath.Join(base, "host-etc")
	for _, d := range []string{filepath.Join(rootfs, "a", "b", "c"), filepath.Join(rootfs, "opt", "x"), filepath.Join(upper, "a"), outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// upper/a/b → 宿主目录（中间分量）；upper/opt → 宿主目录（顶层分量）
	if err := os.Symlink(outside, filepath.Join(upper, "a", "b")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(upper, "opt")); err != nil {
		t.Fatal(err)
	}
	uid, gid := uint32(os.Getuid()), uint32(os.Getgid())
	if err := mirrorRootfsDirs(rootfs, upper, uid, gid); err != nil {
		t.Fatalf("mirrorRootfsDirs 失败: %v", err)
	}
	entries, _ := os.ReadDir(outside)
	if len(entries) != 0 {
		t.Fatalf("不应在符号链接指向的宿主目录内建目录，实际: %v", entries)
	}
	if fi, err := os.Lstat(filepath.Join(upper, "a", "b")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("upper 中已有的符号链接应保持不动")
	}
}

// 正常路径：预建全部目录骨架并设属主（root 时验证切换到其它 uid）。
func TestMirrorRootfsDirsCreatesSkeleton(t *testing.T) {
	base := t.TempDir()
	rootfs := filepath.Join(base, "rootfs")
	upper := filepath.Join(base, "upper")
	for _, d := range []string{filepath.Join(rootfs, "usr", "local", "bin"), filepath.Join(rootfs, "etc"), upper} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	uid, gid := uint32(os.Getuid()), uint32(os.Getgid())
	if os.Geteuid() == 0 {
		uid, gid = 100123, 100123
	}
	if err := mirrorRootfsDirs(rootfs, upper, uid, gid); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"usr", "usr/local", "usr/local/bin", "etc"} {
		fi, err := os.Lstat(filepath.Join(upper, d))
		if err != nil || !fi.IsDir() {
			t.Fatalf("%s 应被预建: %v", d, err)
		}
		if st := fi.Sys().(*syscall.Stat_t); st.Uid != uid || st.Gid != gid {
			t.Fatalf("%s 属主 = %d:%d，期望 %d:%d", d, st.Uid, st.Gid, uid, gid)
		}
		if fi.Mode().Perm()&0o700 != 0o700 {
			t.Fatalf("%s 应补齐属主读写执行位: %v", d, fi.Mode())
		}
	}
}

// chownTree 基于目录 fd 递归改属主：不跟随符号链接（链接本身改属主，目标不变）。
func TestChownTreeNoFollow(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("需要 root 才能把属主改为其它 uid（CI 非 root 时跳过：本用例验证宿主 root 的属主切换行为）")
	}
	base := t.TempDir()
	ws := filepath.Join(base, "ws")
	target := filepath.Join(base, "host-secret")
	if err := os.MkdirAll(filepath.Join(ws, "d1", "d2"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "d1", "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(ws, "d1", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(target), filepath.Join(ws, "dirlink")); err != nil {
		t.Fatal(err)
	}
	if err := chownTree(ws, 100200, 100200); err != nil {
		t.Fatalf("chownTree 失败: %v", err)
	}
	for _, p := range []string{ws, filepath.Join(ws, "d1"), filepath.Join(ws, "d1", "d2"), filepath.Join(ws, "d1", "f"), filepath.Join(ws, "d1", "link"), filepath.Join(ws, "dirlink")} {
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		if st := fi.Sys().(*syscall.Stat_t); st.Uid != 100200 {
			t.Errorf("%s 属主 = %d，期望 100200", p, st.Uid)
		}
	}
	for _, p := range []string{target, filepath.Dir(target)} {
		fi, _ := os.Stat(p)
		if st := fi.Sys().(*syscall.Stat_t); st.Uid != 0 {
			t.Errorf("符号链接目标 %s 属主被改为 %d", p, st.Uid)
		}
	}
}
