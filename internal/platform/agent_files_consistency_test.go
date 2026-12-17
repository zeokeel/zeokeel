package platform

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 上传 / 删除一致性（ADR-302）的纯文件逻辑：先写临时文件、提交后改名；孤儿临时文件清理。

func TestStageAndCommitWorkspaceUpload(t *testing.T) {
	ctx := context.Background()
	root := wsTempDir(t)
	st, err := stageWorkspaceUpload(ctx, root, "", "报价单.xlsx", []byte("v1"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Rel != "uploads/报价单.xlsx" || filepath.Dir(st.Tmp) != workspaceTmpDir {
		t.Fatalf("暂存 = %+v", st)
	}
	// 提交前：目标名不存在，列表看不到临时文件
	if _, err := os.Stat(filepath.Join(root, "uploads", "报价单.xlsx")); !os.IsNotExist(err) {
		t.Fatalf("提交前目标文件不应存在：%v", err)
	}
	files, _, err := listWorkspaceFiles(ctx, root, 0, nil)
	if err != nil || len(files) != 0 {
		t.Fatalf("提交前列表 = %+v %v", files, err)
	}
	// 提交前另一个同名文件抢先落地：提交时改用下一个可用名，不覆盖
	wsWrite(t, root, "uploads/报价单.xlsx", "别人", time.Time{})
	f, err := commitWorkspaceUpload(ctx, root, st)
	if err != nil {
		t.Fatal(err)
	}
	if f.Path != "uploads/报价单 (1).xlsx" || f.Bytes != 2 {
		t.Fatalf("提交 = %+v", f)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "uploads", "报价单.xlsx")); string(b) != "别人" {
		t.Fatalf("被覆盖：%q", b)
	}
	if fi, err := os.Stat(filepath.Join(root, "uploads", "报价单 (1).xlsx")); err != nil || fi.Mode().Perm() != 0o644 {
		t.Fatalf("提交后文件 = %v %v", fi, err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(st.Tmp))); !os.IsNotExist(err) {
		t.Fatalf("临时文件应已删除：%v", err)
	}

	// 放弃：只删临时文件
	st2, err := stageWorkspaceUpload(ctx, root, "uploads", "合同.pdf", []byte("pdf"))
	if err != nil {
		t.Fatal(err)
	}
	discardWorkspaceUpload(root, st2)
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(st2.Tmp))); !os.IsNotExist(err) {
		t.Fatalf("放弃后临时文件应删除：%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "uploads", "合同.pdf")); !os.IsNotExist(err) {
		t.Fatalf("放弃后不应有目标文件：%v", err)
	}
}

func TestSweepWorkspaceTmp(t *testing.T) {
	ctx := context.Background()
	root := wsTempDir(t)
	now := time.Now()
	wsWrite(t, root, workspaceTmpDir+"/old", "x", now.Add(-2*time.Hour))
	wsWrite(t, root, workspaceTmpDir+"/new", "y", now.Add(-time.Minute))
	wsWrite(t, root, "uploads/keep.txt", "k", now.Add(-48*time.Hour))
	n, err := sweepWorkspaceTmp(ctx, root, now, time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("清理 = %d %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(root, workspaceTmpDir, "old")); !os.IsNotExist(err) {
		t.Fatal("超过 1 小时的临时文件应删除")
	}
	for _, p := range []string{workspaceTmpDir + "/new", "uploads/keep.txt"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(p))); err != nil {
			t.Fatalf("%s 不应删除：%v", p, err)
		}
	}
	// 没有临时目录 / 工作区不存在：不报错
	if n, err := sweepWorkspaceTmp(ctx, wsTempDir(t), now, time.Hour); err != nil || n != 0 {
		t.Fatalf("空工作区 = %d %v", n, err)
	}
	if n, err := sweepWorkspaceTmp(ctx, filepath.Join(t.TempDir(), "none"), now, time.Hour); err != nil || n != 0 {
		t.Fatalf("不存在 = %d %v", n, err)
	}
}

func TestMergeAttachValue(t *testing.T) {
	// 单文件字段：替换
	if v := mergeAttachValue(nil, "f2", false); v != "f2" {
		t.Fatalf("单文件 = %v", v)
	}
	// 多文件字段：追加，兼容 ID 数组与对象数组，去重
	got := mergeAttachValue([]any{"f1", map[string]any{"id": "f3", "name": "x"}}, "f2", true)
	arr, ok := got.([]string)
	if !ok || len(arr) != 3 || arr[0] != "f1" || arr[1] != "f3" || arr[2] != "f2" {
		t.Fatalf("多文件 = %#v", got)
	}
	if arr := mergeAttachValue([]any{"f2"}, "f2", true).([]string); len(arr) != 1 {
		t.Fatalf("去重 = %v", arr)
	}
	if arr := mergeAttachValue(nil, "f2", true).([]string); len(arr) != 1 || arr[0] != "f2" {
		t.Fatalf("空多文件 = %v", arr)
	}
}
