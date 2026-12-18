package sandbox

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func statfsMB(t *testing.T, f *fixture, s Session, path string) (total, avail int64) {
	t.Helper()
	res := mustExec(t, f, s, "statfs", path)
	if _, err := fmt.Sscanf(strings.TrimSpace(string(res.StdoutHead)), "statfs-ok total=%d avail=%d", &total, &avail); err != nil {
		t.Fatalf("statfs %s 输出 %q: %v", path, res.StdoutHead, err)
	}
	return total, avail
}

// TestIntegrationSessionScratchImage（ADR-462）：image 模式下工作区与会话临时空间分开限额——
// 每会话一个临时镜像挂在 sessions/<runtime>，df / 显示会话临时空间上限，df /mnt/workspace 显示工作区上限；
// 会话可写层的写入不计入工作区；DestroySession 卸载并删除临时镜像。
func TestIntegrationSessionScratchImage(t *testing.T) {
	f := imageFixture(t)
	s := f.session("rt-scratch", 100001)
	s.Limits = Limits{CPUMillis: 1000, MemoryMB: 128, PidsLimit: 16, DiskMB: 64, ScratchMB: 40}

	if total, _ := statfsMB(t, f, s, "/"); total < 36 || total > 40 {
		t.Fatalf("df / 应显示会话临时空间上限约 40 MB，实际 %d", total)
	}
	if total, _ := statfsMB(t, f, s, "/mnt/workspace"); total < 60 || total > 64 {
		t.Fatalf("df /mnt/workspace 应显示工作区上限约 64 MB，实际 %d", total)
	}
	img := filepath.Join(f.base, "users", DisksDirName, "sessions", s.RuntimeID+".img")
	if _, err := os.Stat(img); err != nil {
		t.Fatalf("应创建会话临时镜像: %v", err)
	}
	sessionDir := filepath.Join(f.base, "users", s.UserID, "sessions", s.RuntimeID)
	if src, ok := mountSourceAt(readMountInfoText(), sessionDir); !ok || !strings.HasPrefix(src, "/dev/loop") {
		t.Fatalf("会话目录应挂载临时镜像，实际 %q %v", src, ok)
	}

	// 会话可写层写入 20 MB：不计入工作区用量
	before, _ := f.m.DiskUsage(s.UserID)
	mustExec(t, f, s, "fill", "/var/tmp/big.bin", "20")
	after, _ := f.m.DiskUsage(s.UserID)
	if after.UsedBytes-before.UsedBytes > 4<<20 {
		t.Fatalf("会话可写层写入不应计入工作区：工作区用量 %d → %d", before.UsedBytes, after.UsedBytes)
	}
	su, ok := f.m.SessionDiskUsage(s.UserID, s.RuntimeID)
	if !ok || su.UsedBytes < 20<<20 {
		t.Fatalf("会话临时空间用量应包含 20 MB 写入：%+v %v", su, ok)
	}

	// 已存在的会话再次执行：临时镜像大小在创建时确定，不随限额变化
	s.Limits.ScratchMB = 80
	if total, _ := statfsMB(t, f, s, "/"); total > 40 {
		t.Fatalf("已存在会话的临时空间不应变化，实际 %d", total)
	}

	if err := f.m.DestroySession(context.Background(), s.UserID, s.RuntimeID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(img); !os.IsNotExist(err) {
		t.Fatalf("销毁会话后临时镜像应删除: %v", err)
	}
	if _, ok := mountSourceAt(readMountInfoText(), sessionDir); ok {
		t.Fatal("销毁会话后不应再挂载")
	}
	// 重建（重置）：新的临时镜像按新上限创建
	if total, _ := statfsMB(t, f, s, "/"); total < 76 || total > 80 {
		t.Fatalf("重建后的会话临时空间应约 80 MB，实际 %d", total)
	}
}
