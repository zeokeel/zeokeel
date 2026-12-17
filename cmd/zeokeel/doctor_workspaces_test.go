package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/store"
)

// ADR-298：doctor --after-restore 检查助理工作区与磁盘镜像随备份一并恢复。
func TestWorkspacesAfterRestoreCheck(t *testing.T) {
	dir := t.TempDir()
	withDir, withImg, missing := uuid.New(), uuid.New(), uuid.New()
	if err := os.MkdirAll(filepath.Join(dir, withDir.String(), "workspace"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".disks"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".disks", withImg.String()+".img"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c := workspacesCheck(false, dir, []uuid.UUID{withDir})
	if c.Status != store.StatusInfo {
		t.Fatalf("未启用助理电脑应为提示: %+v", c)
	}
	c = workspacesCheck(true, dir, []uuid.UUID{withDir, withImg})
	if c.Status != store.StatusOK {
		t.Fatalf("工作区目录或磁盘镜像存在即通过: %+v", c)
	}
	c = workspacesCheck(true, dir, []uuid.UUID{withDir, missing})
	if c.Status != store.StatusWarning || len(c.Details) != 1 || !strings.Contains(c.Details[0], missing.String()) {
		t.Fatalf("缺失的工作区应逐个列出: %+v", c)
	}
	c = workspacesCheck(true, filepath.Join(dir, "nope"), []uuid.UUID{withDir})
	if c.Status != store.StatusError {
		t.Fatalf("users_dir 不存在应为错误: %+v", c)
	}
}
