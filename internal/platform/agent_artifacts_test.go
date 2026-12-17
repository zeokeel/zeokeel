package platform

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 任务产物登记（第 20.3.12 节、ADR-202）：任务 done 时登记任务执行期间工作区里新增/修改的文件。
func TestCollectWorkspaceArtifacts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "workspace")
	old := time.Now().Add(-2 * time.Hour)
	since := time.Now().Add(-time.Minute)
	write := func(rel, content string, mod time.Time) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	write("报告/月报.xlsx", "xlsx", time.Now())
	write("old.txt", "old", old)
	write(".cache/tmp.bin", "x", time.Now())
	arts, err := collectWorkspaceArtifacts(context.Background(), dir, since)
	if err != nil {
		t.Fatal(err)
	}
	if len(arts) != 1 || arts[0].WorkspacePath != "报告/月报.xlsx" || arts[0].Name != "月报.xlsx" || arts[0].Bytes != 4 || len(arts[0].SHA256) != 64 || arts[0].Kind != "file" {
		t.Fatalf("产物 = %+v", arts)
	}
	none, err := collectWorkspaceArtifacts(context.Background(), filepath.Join(dir, "missing"), since)
	if err != nil || len(none) != 0 {
		t.Fatalf("工作区不存在时应为空：%v %v", none, err)
	}
}
