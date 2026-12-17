package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 每用户磁盘镜像集成测试（ADR-269）：迁移已有数据、扩容、缩小、用量不允许时拒绝缩小、迁移失败保留原数据。
// 需要 root、/dev/loop-control 与 e2fsprogs；不满足时 Skip。

func imageFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, func(c *RuntimeConfig) { c.DiskMode = DiskModeImage })
	if f.m.DiskMode() != DiskModeImage {
		t.Skipf("本机不能使用磁盘镜像：%s", f.m.DiskModeReason())
	}
	t.Cleanup(func() { _ = f.m.ReleaseDisks(context.Background()) })
	return f
}

func mustExec(t *testing.T, f *fixture, s Session, args ...string) *ExecResult {
	t.Helper()
	res, err := f.runHelper(t, s, 20*time.Second, args...)
	if err != nil {
		t.Fatalf("Exec %v: %v", args, err)
	}
	return res
}

func diskTotalMB(t *testing.T, f *fixture, user string) int64 {
	t.Helper()
	u, ok := f.m.DiskUsage(user)
	if !ok {
		t.Fatalf("用户 %s 应使用磁盘镜像", user)
	}
	return u.TotalBytes >> 20
}

func TestIntegrationDiskImageMigrateAndResize(t *testing.T) {
	f := imageFixture(t)
	s := f.session("rt-disk", 100001)
	s.Limits = Limits{CPUMillis: 1000, MemoryMB: 128, PidsLimit: 16, DiskMB: 64}
	// 升级前已有数据：users/<user>/workspace/old.txt（measure 模式期间写入）
	userDir := filepath.Join(f.base, "users", s.UserID)
	if err := os.MkdirAll(filepath.Join(userDir, "workspace"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFileT(t, filepath.Join(userDir, "workspace", "old.txt"), "old-data", 0o644)

	res := mustExec(t, f, s, "read", "/mnt/workspace/old.txt")
	if !strings.Contains(string(res.StdoutHead), "read-ok: old-data") {
		t.Fatalf("迁移后沙箱内应能读到原数据：%q warnings=%v", res.StdoutHead, res.Warnings)
	}
	img := filepath.Join(f.base, "users", DisksDirName, s.UserID+".img")
	if _, err := os.Stat(img); err != nil {
		t.Fatalf("应创建磁盘镜像: %v", err)
	}
	if got := diskTotalMB(t, f, s.UserID); got < 63 || got > 64 {
		t.Fatalf("镜像可见容量 %d MB，期望约 64", got)
	}
	if left, _ := filepath.Glob(filepath.Join(f.base, "users", DisksDirName, "*.premigrate-*")); len(left) > 0 {
		t.Errorf("迁移成功后应删除旧目录备份: %v", left)
	}

	// 扩容（在线）
	s.Limits.DiskMB = 96
	mustExec(t, f, s, "read", "/mnt/workspace/old.txt")
	if got := diskTotalMB(t, f, s.UserID); got < 95 || got > 96 {
		t.Fatalf("扩容后容量 %d MB，期望约 96", got)
	}
	// 缩小（空闲且用量允许）
	s.Limits.DiskMB = 48
	res = mustExec(t, f, s, "read", "/mnt/workspace/old.txt")
	if !strings.Contains(string(res.StdoutHead), "read-ok: old-data") {
		t.Fatalf("缩小后数据应仍在：%q", res.StdoutHead)
	}
	if got := diskTotalMB(t, f, s.UserID); got < 47 || got > 48 {
		t.Fatalf("缩小后容量 %d MB，期望约 48（warnings=%v）", got, res.Warnings)
	}
	// 用量超过新上限：拒绝缩小，保持原大小并告警
	big := make([]byte, 30<<20)
	if err := os.WriteFile(filepath.Join(userDir, "workspace", "big.bin"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	s.Limits.DiskMB = 24
	res = mustExec(t, f, s, "read", "/mnt/workspace/old.txt")
	if got := diskTotalMB(t, f, s.UserID); got < 47 {
		t.Fatalf("用量不允许时不应缩小，容量 %d MB", got)
	}
	if !strings.Contains(strings.Join(res.Warnings, "；"), "磁盘上限调小未生效") {
		t.Fatalf("应告警调小未生效：%v", res.Warnings)
	}
	// 删除工作区（GC）：镜像内无会话目录时连同镜像删除
	if err := f.m.DestroySession(context.Background(), s.UserID, s.RuntimeID); err != nil {
		t.Fatal(err)
	}
	if err := f.m.DestroyWorkspace(context.Background(), s.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(img); !os.IsNotExist(err) {
		t.Fatalf("删除工作区后镜像应被删除: %v", err)
	}
	if _, ok := f.m.DiskUsage(s.UserID); ok {
		t.Fatal("删除后不应再挂载")
	}
}

func TestIntegrationDiskImageMigrationFailureKeepsData(t *testing.T) {
	f := imageFixture(t)
	s := f.session("rt-disk2", 100002)
	s.Limits = Limits{CPUMillis: 1000, MemoryMB: 128, PidsLimit: 16, DiskMB: 16}
	userDir := filepath.Join(f.base, "users", s.UserID)
	// 旧数据 40MB > 配额 16MB：迁移必然失败
	if err := os.MkdirAll(filepath.Join(userDir, "workspace"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userDir, "workspace", "big.bin"), make([]byte, 40<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	writeFileT(t, filepath.Join(userDir, "workspace", "keep.txt"), "keep", 0o644)
	res := mustExec(t, f, s, "read", "/mnt/workspace/keep.txt")
	if !strings.Contains(string(res.StdoutHead), "read-ok: keep") {
		t.Fatalf("迁移失败时应继续使用原目录：%q", res.StdoutHead)
	}
	if !strings.Contains(strings.Join(res.Warnings, "；"), "软限制") {
		t.Fatalf("应告警退回软限制：%v", res.Warnings)
	}
	if _, ok := f.m.DiskUsage(s.UserID); ok {
		t.Fatal("迁移失败的用户不应使用镜像")
	}
	if _, err := os.Stat(filepath.Join(f.base, "users", DisksDirName, s.UserID+".img")); !os.IsNotExist(err) {
		t.Fatalf("迁移失败应删除新建的镜像: %v", err)
	}
	if fi, err := os.Stat(filepath.Join(userDir, "workspace", "big.bin")); err != nil || fi.Size() != 40<<20 {
		t.Fatalf("原数据应保持不变: %v", err)
	}
}
