package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 评审 #5：进程崩溃遗留的 exec-* 执行目录、暂存挂载目录与执行级 cgroup 目录，在启动与周期维护时回收；
// 本进程正在执行的 exec 与过新的目录（可能属于同宿主其它实例）不动。
func TestManagerCleanupStale(t *testing.T) {
	base := t.TempDir()
	cfg := DefaultRuntimeConfig()
	cfg.DiskMode = DiskModeMeasure // 单元夹具不挂磁盘镜像（ADR-269 由 integration_diskimage_test.go 覆盖）
	cfg.Enabled = true
	cfg.RootfsDir = filepath.Join(base, "rootfs")
	cfg.UsersDir = filepath.Join(base, "users")
	cfg.StagingDir = filepath.Join(cfg.UsersDir, ".staging")
	cfg.CgroupRoot = filepath.Join(base, "cg") // 普通目录模拟 cgroup 树
	m, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	mk := func(p string, at time.Time) string {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
		return p
	}
	sess := filepath.Join(cfg.UsersDir, "u1", "sessions", "rt1")
	staleExec := mk(filepath.Join(sess, "exec-1-aaaa"), old)
	freshExec := mk(filepath.Join(sess, "exec-2-bbbb"), time.Now())
	activeExec := mk(filepath.Join(sess, "exec-3-cccc"), old)
	upper := mk(filepath.Join(sess, "upper"), old)
	staleStage := mk(filepath.Join(cfg.StagingDir, "exec-1-aaaa", "proc"), old)
	_ = os.Chtimes(filepath.Dir(staleStage), old, old)
	staleCg := mk(filepath.Join(cfg.CgroupRoot, "exec-1-aaaa"), old)
	busyCg := mk(filepath.Join(cfg.CgroupRoot, "exec-4-dddd"), old)
	if err := os.WriteFile(filepath.Join(busyCg, "cgroup.procs"), []byte("12345\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(busyCg, old, old)
	m.markExecActive("3-cccc", true)

	rep, err := m.CleanupStale(context.Background(), time.Hour)
	if err != nil {
		t.Fatalf("CleanupStale 失败: %v", err)
	}
	gone := func(p string) bool { _, err := os.Lstat(p); return os.IsNotExist(err) }
	if !gone(staleExec) || !gone(filepath.Dir(staleStage)) || !gone(staleCg) {
		t.Fatalf("陈旧目录应被回收: %+v", rep)
	}
	for _, keep := range []string{freshExec, activeExec, upper, busyCg} {
		if gone(keep) {
			t.Fatalf("%s 不应被回收", keep)
		}
	}
	if len(rep.ExecDirs) != 1 || len(rep.StagingDirs) != 1 || len(rep.Cgroups) != 1 {
		t.Fatalf("回收报告异常: %+v", rep)
	}
	if rep.Empty() {
		t.Fatal("报告不应为空")
	}
	// ctx 取消时立即返回错误
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.CleanupStale(ctx, time.Hour); err == nil {
		t.Fatal("ctx 已取消应返回错误")
	}
}
