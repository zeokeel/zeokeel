package sandbox

import (
	"context"
	"path/filepath"
	"testing"
)

// EnsureUserDisk（ADR-299）：平台文件操作前确保员工磁盘镜像已挂载；measure 模式与镜像不存在时为空操作。
func TestEnsureUserDiskMeasureNoop(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	cfg := DefaultRuntimeConfig()
	cfg.DiskMode = DiskModeMeasure
	cfg.RootfsDir = filepath.Join(base, "rootfs")
	cfg.UsersDir = filepath.Join(base, "users")
	m, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.EnsureUserDisk(context.Background(), "0193a5c0-0000-7000-8000-000000000001"); err != nil {
		t.Fatalf("measure 模式应为空操作：%v", err)
	}
	if err := m.EnsureUserDisk(context.Background(), "../x"); err == nil {
		t.Fatal("非法用户标识应报错")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := m.EnsureUserDisk(ctx, "0193a5c0-0000-7000-8000-000000000001"); err == nil {
		t.Fatal("已取消的 ctx 应报错")
	}
}
