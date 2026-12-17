package platform

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
)

// 工作区文件下载（ADR-299、300）的纯逻辑单元测试：下载令牌、Range 流式下载、打包收集与流式 zip。

func testFileSigner(t *testing.T) *crypto.Signer {
	t.Helper()
	s, err := crypto.NewSigner(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestWorkspaceTokenRoundTrip(t *testing.T) {
	s := testFileSigner(t)
	now := time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)
	u := uuid.New()
	tok, exp := issueWorkspaceToken(s, workspaceTokenClaims{User: u, Kind: workspaceTokenFile, Path: "reports/周报.md"}, now)
	if !exp.Equal(now.Add(workspaceDownloadTTL)) || workspaceDownloadTTL != 10*time.Minute {
		t.Fatalf("有效期 = %v（%v）", exp, workspaceDownloadTTL)
	}
	c, err := verifyWorkspaceToken(s, tok, now.Add(9*time.Minute))
	if err != nil || c.User != u || c.Kind != workspaceTokenFile || c.Path != "reports/周报.md" {
		t.Fatalf("校验 = %+v %v", c, err)
	}
	if _, err := verifyWorkspaceToken(s, tok, now.Add(11*time.Minute)); err == nil {
		t.Fatal("过期令牌应被拒绝")
	}
	// 篡改签名 / 内容
	if _, err := verifyWorkspaceToken(s, tok+"x", now); err == nil {
		t.Fatal("篡改签名应被拒绝")
	}
	body, sig, _ := strings.Cut(tok, ".")
	if _, err := verifyWorkspaceToken(s, body[:len(body)-2]+"AA."+sig, now); err == nil {
		t.Fatal("篡改内容应被拒绝")
	}
	// 其他密钥签发的令牌
	other, _ := crypto.NewSigner(bytes.Repeat([]byte{8}, 32))
	tok2, _ := issueWorkspaceToken(other, workspaceTokenClaims{User: u, Kind: workspaceTokenFile, Path: "a.txt"}, now)
	if _, err := verifyWorkspaceToken(s, tok2, now); err == nil {
		t.Fatal("其他密钥的令牌应被拒绝")
	}
	// 未知种类（例如附件令牌的 download）不通用
	tok3, _ := issueWorkspaceToken(s, workspaceTokenClaims{User: u, Kind: "download", Path: "a.txt"}, now)
	if _, err := verifyWorkspaceToken(s, tok3, now); err == nil {
		t.Fatal("非工作区种类的令牌应被拒绝")
	}
}

func TestServeWorkspaceFileRange(t *testing.T) {
	root := wsTempDir(t)
	content := strings.Repeat("0123456789", 3<<20/10) // 3 MB：超过原 2 MB/20 MB 之外的普通大小也流式
	wsWrite(t, root, "reports/大文件.csv", content, time.Time{})

	do := func(method, rng string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/agent/files/tok", nil)
		if rng != "" {
			req.Header.Set("Range", rng)
		}
		rec := httptest.NewRecorder()
		serveWorkspaceFile(rec, req, root, "reports/大文件.csv")
		return rec
	}
	rec := do(http.MethodGet, "")
	if rec.Code != http.StatusOK || rec.Body.Len() != len(content) {
		t.Fatalf("整文件 = %d / %d 字节", rec.Code, rec.Body.Len())
	}
	h := rec.Header()
	if !strings.HasPrefix(h.Get("Content-Disposition"), "attachment;") || h.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(h.Get("Content-Security-Policy"), "sandbox") || h.Get("Accept-Ranges") != "bytes" || h.Get("ETag") == "" {
		t.Fatalf("响应头 = %v", h)
	}
	if h.Get("Content-Type") != "text/csv" {
		t.Fatalf("Content-Type = %q", h.Get("Content-Type"))
	}
	rec = do(http.MethodGet, "bytes=10-19")
	if rec.Code != http.StatusPartialContent || rec.Body.String() != content[10:20] {
		t.Fatalf("Range = %d %q", rec.Code, rec.Body.String())
	}
	// 断点续传：从中间到末尾
	rec = do(http.MethodGet, "bytes=1000000-")
	if rec.Code != http.StatusPartialContent || rec.Body.String() != content[1000000:] {
		t.Fatalf("续传 = %d %d", rec.Code, rec.Body.Len())
	}
	rec = do(http.MethodHead, "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Length") != strconv.Itoa(len(content)) {
		t.Fatalf("HEAD = %d %v", rec.Code, rec.Header())
	}
	// 不存在、隐藏、目录、符号链接 → 404
	if err := os.Symlink("/etc/passwd", filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	wsWrite(t, root, ".home/secret", "x", time.Time{})
	for _, rel := range []string{"none.txt", ".home/secret", "reports", "link.txt", "../x"} {
		req := httptest.NewRequest(http.MethodGet, "/agent/files/tok", nil)
		rec := httptest.NewRecorder()
		serveWorkspaceFile(rec, req, root, rel)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s → %d", rel, rec.Code)
		}
	}
}

func zipNames(t *testing.T, data []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		out[f.Name] = string(b)
		if f.Flags&0x800 == 0 {
			t.Errorf("%s 未设置 UTF-8 标志", f.Name)
		}
	}
	return out
}

func TestCollectAndWriteWorkspaceZip(t *testing.T) {
	ctx := context.Background()
	root := wsTempDir(t)
	wsWrite(t, root, "reports/周报.md", "周报", time.Time{})
	wsWrite(t, root, "reports/图/a.png", "png", time.Time{})
	wsWrite(t, root, "reports/.cache/x", "隐藏", time.Time{})
	wsWrite(t, root, "uploads/报价单.xlsx", "xlsx", time.Time{})
	if err := os.Symlink("/etc/passwd", filepath.Join(root, "reports", "link")); err != nil {
		t.Fatal(err)
	}

	// 目录：zip 内路径相对目录的父目录
	es, total, err := collectWorkspaceZip(ctx, root, []string{"reports"}, 100, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		names = append(names, e.ZipName)
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "reports/周报.md,reports/图/a.png" || total != int64(len("周报")+3) {
		t.Fatalf("收集 = %v total=%d", names, total)
	}
	var buf bytes.Buffer
	if err := writeWorkspaceZip(ctx, &buf, root, es); err != nil {
		t.Fatal(err)
	}
	got := zipNames(t, buf.Bytes())
	if got["reports/周报.md"] != "周报" || got["reports/图/a.png"] != "png" || len(got) != 2 {
		t.Fatalf("zip = %v", got)
	}

	// 多选：文件与目录混合，重复项去重
	es, _, err = collectWorkspaceZip(ctx, root, []string{"uploads/报价单.xlsx", "reports/图", "uploads/报价单.xlsx"}, 100, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := writeWorkspaceZip(ctx, &buf, root, es); err != nil {
		t.Fatal(err)
	}
	got = zipNames(t, buf.Bytes())
	if len(got) != 2 || got["报价单.xlsx"] != "xlsx" || got["图/a.png"] != "png" {
		t.Fatalf("多选 zip = %v", got)
	}

	// 超过大小 / 数量上限 → validation_failed
	_, _, err = collectWorkspaceZip(ctx, root, []string{"reports"}, 100, 3)
	wantErrCode(t, err, contract.CodeValidationFailed)
	_, _, err = collectWorkspaceZip(ctx, root, []string{"reports"}, 1, 1<<20)
	wantErrCode(t, err, contract.CodeValidationFailed)
	// 不存在、隐藏、空选择
	_, _, err = collectWorkspaceZip(ctx, root, []string{"nope"}, 100, 1<<20)
	wantErrCode(t, err, contract.CodeNotFound)
	_, _, err = collectWorkspaceZip(ctx, root, []string{"reports/.cache"}, 100, 1<<20)
	wantErrCode(t, err, contract.CodeNotFound)
	_, _, err = collectWorkspaceZip(ctx, root, nil, 100, 1<<20)
	wantErrCode(t, err, contract.CodeValidationFailed)

	// 下载期间文件被删除：跳过继续
	es, _, _ = collectWorkspaceZip(ctx, root, []string{"reports"}, 100, 1<<20)
	if err := os.Remove(filepath.Join(root, "reports", "周报.md")); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := writeWorkspaceZip(ctx, &buf, root, es); err != nil {
		t.Fatal(err)
	}
	if got := zipNames(t, buf.Bytes()); len(got) != 1 || got["reports/图/a.png"] != "png" {
		t.Fatalf("删除后 zip = %v", got)
	}
}

func TestWorkspaceZipMethod(t *testing.T) {
	for name, want := range map[string]uint16{"a.png": zip.Store, "b.xlsx": zip.Store, "c.zip": zip.Store, "d.pdf": zip.Store,
		"e.csv": zip.Deflate, "f.md": zip.Deflate, "README": zip.Deflate} {
		if got := workspaceZipMethod(name); got != want {
			t.Errorf("%s → %d want %d", name, got, want)
		}
	}
}

func TestWorkspaceZipName(t *testing.T) {
	at := time.Date(2026, 12, 15, 1, 2, 0, 0, time.UTC)
	loc := time.FixedZone("CST", 8*3600)
	if n := workspaceZipName([]string{"reports/周报"}, at, loc); n != "周报.zip" {
		t.Fatalf("目录名 = %q", n)
	}
	if n := workspaceZipName([]string{"a.txt", "b.txt"}, at, loc); n != "我的文件-20261215-0902.zip" {
		t.Fatalf("多选名 = %q", n)
	}
}
