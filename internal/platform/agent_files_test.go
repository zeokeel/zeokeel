package platform

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 工作区文件的纯文件逻辑单元测试（不依赖 PG）：路径安全、隐藏文件、符号链接逃逸、大小上限、同名不覆盖、属主。

func wsTempDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func wsWrite(t *testing.T, root, rel, content string, mod time.Time) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if !mod.IsZero() {
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
}

func wantErrCode(t *testing.T, err error, code contract.Code) *contract.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("应返回 %s 错误", code)
	}
	ce := contract.AsError(err)
	if ce == nil {
		t.Fatalf("错误不是 contract.Error: %T %v", err, err)
	}
	if ce.Code != code {
		t.Fatalf("错误码 = %s（%s），want %s", ce.Code, ce.Message, code)
	}
	return ce
}

func TestCleanWorkspacePath(t *testing.T) {
	ok := map[string]string{
		"a.txt":            "a.txt",
		"reports/q3.xlsx":  "reports/q3.xlsx",
		"报告/第三季度 汇总.md":    "报告/第三季度 汇总.md",
		"uploads/a (1).md": "uploads/a (1).md",
	}
	for in, want := range ok {
		got, err := cleanWorkspacePath(in)
		if err != nil || got != want {
			t.Errorf("cleanWorkspacePath(%q) = %q, %v；want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "/etc/passwd", "../x", "a/../b", "a//b", "a/./b", "a/", "a\x00b", `a\b`, "..", "."} {
		if _, err := cleanWorkspacePath(bad); err == nil {
			t.Errorf("cleanWorkspacePath(%q) 应拒绝", bad)
		} else {
			wantErrCode(t, err, contract.CodeValidationFailed)
		}
	}
	// 隐藏文件/目录：不可读（按不存在处理，不泄露）
	for _, hidden := range []string{".env", "a/.git/config", ".ssh/id_rsa"} {
		if _, err := cleanWorkspacePath(hidden); err == nil {
			t.Errorf("cleanWorkspacePath(%q) 应拒绝隐藏文件", hidden)
		} else {
			wantErrCode(t, err, contract.CodeNotFound)
		}
	}
}

func TestWorkspaceMimeAndPreviewable(t *testing.T) {
	cases := []struct {
		name, mime string
		preview    bool
	}{
		{"a.png", "image/png", true},
		{"a.JPG", "image/jpeg", true},
		{"a.webp", "image/webp", true},
		{"a.pdf", "application/pdf", true},
		{"a.txt", "text/plain", true},
		{"a.md", "text/markdown", true},
		{"a.csv", "text/csv", true},
		{"a.json", "application/json", true},
		{"a.svg", "image/svg+xml", false},
		{"a.bin", "application/octet-stream", false},
		{"noext", "application/octet-stream", false},
	}
	for _, c := range cases {
		m := workspaceMime(c.name)
		if m != c.mime {
			t.Errorf("workspaceMime(%q) = %q，want %q", c.name, m, c.mime)
		}
		if p := workspacePreviewable(m); p != c.preview {
			t.Errorf("workspacePreviewable(%q) = %v，want %v", m, p, c.preview)
		}
	}
}

func TestListWorkspaceFiles(t *testing.T) {
	ctx := context.Background()
	root := wsTempDir(t)
	base := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	wsWrite(t, root, "old.txt", "old", base)
	wsWrite(t, root, "reports/q3.md", "# q3", base.Add(2*time.Hour))
	wsWrite(t, root, "uploads/报价单.xlsx", "xlsx", base.Add(time.Hour))
	wsWrite(t, root, ".env", "SECRET=1", base.Add(3*time.Hour))
	wsWrite(t, root, ".cache/x.txt", "x", base.Add(3*time.Hour))
	wsWrite(t, root, "a/.hidden.txt", "h", base.Add(3*time.Hour))
	// 深度：8 段以内可见，第 9 段不列出
	wsWrite(t, root, "1/2/3/4/5/6/7/deep8.txt", "8", base)
	wsWrite(t, root, "1/2/3/4/5/6/7/8/deep9.txt", "9", base)
	// 符号链接（文件与目录）一律不列出，也不跟随
	outside := filepath.Join(t.TempDir(), "outside")
	wsWrite(t, outside, "secret.txt", "s", base)
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linkdir")); err != nil {
		t.Fatal(err)
	}

	files, truncated, err := listWorkspaceFiles(ctx, root, 200, nil)
	if err != nil {
		t.Fatal(err)
	}
	if truncated {
		t.Fatal("不应截断")
	}
	var paths []string
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	want := []string{"reports/q3.md", "uploads/报价单.xlsx", "1/2/3/4/5/6/7/deep8.txt", "old.txt"}
	if strings.Join(paths, ",") != strings.Join(want, ",") {
		t.Fatalf("列出 = %v，want %v（按 modifiedAt 降序，不含隐藏/符号链接/过深）", paths, want)
	}
	q3 := files[0]
	if q3.Name != "q3.md" || q3.Bytes != 4 || q3.Mime != "text/markdown" || !q3.Previewable || !q3.ModifiedAt.Equal(base.Add(2*time.Hour)) {
		t.Fatalf("q3 = %+v", q3)
	}

	// limit 截断
	files, truncated, err = listWorkspaceFiles(ctx, root, 2, nil)
	if err != nil || !truncated || len(files) != 2 || files[0].Path != "reports/q3.md" {
		t.Fatalf("limit=2: %v truncated=%v err=%v", files, truncated, err)
	}
	// 过滤（任务时间窗）
	files, _, err = listWorkspaceFiles(ctx, root, 200, func(f workspaceFile) bool { return f.ModifiedAt.After(base.Add(30 * time.Minute)) })
	if err != nil || len(files) != 2 {
		t.Fatalf("过滤后 = %v, %v", files, err)
	}
	// 目录不存在：空列表而非错误
	files, truncated, err = listWorkspaceFiles(ctx, filepath.Join(root, "nope"), 200, nil)
	if err != nil || len(files) != 0 || truncated {
		t.Fatalf("不存在的目录: %v %v %v", files, truncated, err)
	}
}

func TestReadWorkspaceFile(t *testing.T) {
	ctx := context.Background()
	root := wsTempDir(t)
	wsWrite(t, root, "reports/q3.md", "# q3", time.Time{})
	wsWrite(t, root, ".env", "SECRET=1", time.Time{})
	outside := filepath.Join(t.TempDir(), "outside")
	wsWrite(t, outside, "secret.txt", "secret", time.Time{})
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linkdir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../", filepath.Join(root, "reports", "up")); err != nil {
		t.Fatal(err)
	}

	f, data, err := readWorkspaceFile(ctx, root, "reports/q3.md", workspaceDownloadMaxBytes)
	if err != nil || string(data) != "# q3" || f.Path != "reports/q3.md" || f.Name != "q3.md" || f.Bytes != 4 {
		t.Fatalf("读取 = %+v %q %v", f, data, err)
	}
	for _, p := range []string{"link.txt", "linkdir/secret.txt", "reports/up/outside/secret.txt", "missing.txt", "reports"} {
		_, _, err := readWorkspaceFile(ctx, root, p, workspaceDownloadMaxBytes)
		ce := wantErrCode(t, err, contract.CodeNotFound)
		if ce.Message != "文件不存在" {
			t.Errorf("%s: 消息 = %q", p, ce.Message)
		}
	}
	_, _, err = readWorkspaceFile(ctx, root, ".env", workspaceDownloadMaxBytes)
	wantErrCode(t, err, contract.CodeNotFound)
	_, _, err = readWorkspaceFile(ctx, root, "../x", workspaceDownloadMaxBytes)
	wantErrCode(t, err, contract.CodeValidationFailed)
	_, _, err = readWorkspaceFile(ctx, root, "/etc/passwd", workspaceDownloadMaxBytes)
	wantErrCode(t, err, contract.CodeValidationFailed)

	// 超过上限：validation_failed（field path）
	_, _, err = readWorkspaceFile(ctx, root, "reports/q3.md", 3)
	ce := wantErrCode(t, err, contract.CodeValidationFailed)
	if len(ce.FieldErrors) != 1 || ce.FieldErrors[0].Field != "path" || !strings.Contains(ce.Message, "20 MB") {
		t.Fatalf("超限错误 = %+v", ce)
	}
	// 工作区根不存在 → not_found
	_, _, err = readWorkspaceFile(ctx, filepath.Join(root, "nope"), "a.txt", workspaceDownloadMaxBytes)
	wantErrCode(t, err, contract.CodeNotFound)
}

func TestWriteWorkspaceUpload(t *testing.T) {
	ctx := context.Background()
	root := wsTempDir(t)
	f, err := writeWorkspaceUpload(ctx, root, "", "报价单.xlsx", []byte("v1"))
	if err != nil {
		t.Fatal(err)
	}
	if f.Path != "uploads/报价单.xlsx" || f.Name != "报价单.xlsx" || f.Bytes != 2 {
		t.Fatalf("上传 = %+v", f)
	}
	// 同名不覆盖
	f2, err := writeWorkspaceUpload(ctx, root, "uploads", "报价单.xlsx", []byte("v2"))
	if err != nil || f2.Path != "uploads/报价单 (1).xlsx" {
		t.Fatalf("第二次上传 = %+v %v", f2, err)
	}
	f3, err := writeWorkspaceUpload(ctx, root, "uploads", "报价单.xlsx", []byte("v3"))
	if err != nil || f3.Path != "uploads/报价单 (2).xlsx" {
		t.Fatalf("第三次上传 = %+v %v", f3, err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "uploads", "报价单.xlsx")); string(b) != "v1" {
		t.Fatalf("原文件被覆盖：%q", b)
	}
	fi, err := os.Stat(filepath.Join(root, "uploads", "报价单 (1).xlsx"))
	if err != nil || fi.Mode().Perm() != 0o644 {
		t.Fatalf("文件权限 = %v %v，want 0644", fi.Mode(), err)
	}
	// 无扩展名
	f4, _ := writeWorkspaceUpload(ctx, root, "notes", "README", []byte("a"))
	f5, err := writeWorkspaceUpload(ctx, root, "notes", "README", []byte("b"))
	if f4.Path != "notes/README" || err != nil || f5.Path != "notes/README (1)" {
		t.Fatalf("无扩展名 = %+v / %+v %v", f4, f5, err)
	}

	// 非法文件名
	for _, name := range []string{"", "a/b.txt", `a\b.txt`, "..", ".env", ".hidden", "a\x00b", strings.Repeat("长", 201)} {
		_, err := writeWorkspaceUpload(ctx, root, "", name, []byte("x"))
		ce := wantErrCode(t, err, contract.CodeValidationFailed)
		if len(ce.FieldErrors) != 1 || ce.FieldErrors[0].Field != "name" {
			t.Errorf("name=%q 字段错误 = %+v", name, ce.FieldErrors)
		}
	}
	// 非法目录
	for _, dir := range []string{"/tmp", "../x", ".ssh", "a/../b"} {
		_, err := writeWorkspaceUpload(ctx, root, dir, "a.txt", []byte("x"))
		if err == nil {
			t.Errorf("dir=%q 应拒绝", dir)
		}
	}
	// 目录是指向工作区外的符号链接：拒绝，且外部目录不被写入
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "evil")); err != nil {
		t.Fatal(err)
	}
	if _, err := writeWorkspaceUpload(ctx, root, "evil", "a.txt", []byte("x")); err == nil {
		t.Fatal("符号链接目录应拒绝")
	}
	if _, err := os.Stat(filepath.Join(outside, "a.txt")); !os.IsNotExist(err) {
		t.Fatal("不得写到工作区之外")
	}
	// 超过 2 MiB
	_, err = writeWorkspaceUpload(ctx, root, "", "big.bin", bytes.Repeat([]byte("x"), workspaceUploadMaxBytes+1))
	ce := wantErrCode(t, err, contract.CodeValidationFailed)
	if ce.FieldErrors[0].Field != "contentBase64" {
		t.Fatalf("超限字段 = %+v", ce.FieldErrors)
	}
}

// 工作区根不存在时上传会创建（users 目录 0711、workspace 0700）；属主跟随工作区根目录。
func TestWriteWorkspaceUploadCreatesRootAndChowns(t *testing.T) {
	ctx := context.Background()
	usersDir := filepath.Join(t.TempDir(), "users")
	root := filepath.Join(usersDir, "u1", "workspace")
	if _, err := writeWorkspaceUpload(ctx, root, "", "a.txt", []byte("x")); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(root)
	if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("workspace = %v %v，want 0700 目录", fi, err)
	}
	if fi, _ := os.Stat(filepath.Join(usersDir, "u1")); fi.Mode().Perm() != 0o711 {
		t.Fatalf("用户目录权限 = %v，want 0711", fi.Mode().Perm())
	}
	if os.Geteuid() != 0 {
		t.Skip("属主调整需要 root")
	}
	// 工作区根属主为沙箱 uid 时，上传的文件与新建目录也归该 uid
	if err := os.Chown(root, 165001, 165001); err != nil {
		t.Fatal(err)
	}
	f, err := writeWorkspaceUpload(ctx, root, "inbox/sub", "b.txt", []byte("y"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{f.Path, "inbox", "inbox/sub"} {
		fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		st := fi.Sys().(*syscall.Stat_t)
		if st.Uid != 165001 || st.Gid != 165001 {
			t.Errorf("%s 属主 = %d:%d，want 165001", p, st.Uid, st.Gid)
		}
	}
}

func TestWorkspaceRootSymlinkRejected(t *testing.T) {
	ctx := context.Background()
	real := wsTempDir(t)
	wsWrite(t, real, "a.txt", "a", time.Time{})
	link := filepath.Join(t.TempDir(), "workspace")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := listWorkspaceFiles(ctx, link, 10, nil); err == nil {
		t.Fatal("工作区根为符号链接时应拒绝列出")
	}
	if _, _, err := readWorkspaceFile(ctx, link, "a.txt", workspaceDownloadMaxBytes); err == nil {
		t.Fatal("工作区根为符号链接时应拒绝读取")
	}
	if _, err := writeWorkspaceUpload(ctx, link, "", "b.txt", []byte("x")); err == nil {
		t.Fatal("工作区根为符号链接时应拒绝上传")
	}
}

func TestDeleteWorkspaceFile(t *testing.T) {
	ctx := context.Background()
	root := wsTempDir(t)
	wsWrite(t, root, "uploads/a.txt", "a", time.Time{})
	outside := filepath.Join(t.TempDir(), "outside")
	wsWrite(t, outside, "keep.txt", "k", time.Time{})
	if err := os.Symlink(filepath.Join(outside, "keep.txt"), filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := deleteWorkspaceFile(ctx, root, "uploads/a.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "uploads", "a.txt")); !os.IsNotExist(err) {
		t.Fatal("文件应已删除")
	}
	wantErrCode(t, deleteWorkspaceFile(ctx, root, "uploads/a.txt"), contract.CodeNotFound)
	wantErrCode(t, deleteWorkspaceFile(ctx, root, "uploads"), contract.CodeNotFound) // 目录不可删
	wantErrCode(t, deleteWorkspaceFile(ctx, root, "link.txt"), contract.CodeNotFound)
	if _, err := os.Stat(filepath.Join(outside, "keep.txt")); err != nil {
		t.Fatal("符号链接指向的外部文件不得被删除")
	}
	wantErrCode(t, deleteWorkspaceFile(ctx, root, "../x"), contract.CodeValidationFailed)
}

func TestUploadNameVariant(t *testing.T) {
	cases := map[string]string{"报价单.xlsx": "报价单 (3).xlsx", "README": "README (3)", "a.tar.gz": "a.tar (3).gz"}
	for in, want := range cases {
		if got := uploadNameVariant(in, 3); got != want {
			t.Errorf("uploadNameVariant(%q) = %q，want %q", in, got, want)
		}
	}
}
