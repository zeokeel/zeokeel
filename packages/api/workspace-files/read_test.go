// Port of DSH packages/api/workspace-files/tests/read.spec.ts and stat.spec.ts.

package workspacefiles

import (
	"context"
	"errors"
	"fmt"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func twentyLines(h *harness) {
	lines := make([]string, 20)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i+1)
	}
	h.write("long.txt", strings.Join(lines, "\n")+"\n")
}

func lateNul(h *harness) {
	h.write("late-nul.txt", strings.Repeat("a", 9000)+"\nb\x00c\n")
}

func expectPage(t *testing.T, got WorkspaceFileText, text string, lines int, eof bool) {
	t.Helper()
	if got.Text != text || got.Lines != lines || got.EOF != eof {
		t.Fatalf("page %q lines=%d eof=%v, want %q %d %v", got.Text, got.Lines, got.EOF, text, lines, eof)
	}
}

func TestReadHappyPath(t *testing.T) {
	h := openWorkspace(t)
	service := h.endpoint(defaultConfig())
	h.write("notes.txt", "hello\nworld\n")
	result, err := service.Read(bg(), h.scope, "notes.txt", WorkspaceFileRange{})
	if err != nil {
		t.Fatal(err)
	}
	expectPage(t, result, "hello\nworld", 2, true)
	if result.Offset != 1 || result.Bytes == nil || *result.Bytes != 12 || result.Version == "" || !strings.HasSuffix(result.AbsolutePath, "notes.txt") {
		t.Fatalf("%+v", result)
	}
	h.write("src/deep/a.ts", "export {}\n")
	if result, _ := service.Read(bg(), h.scope, "src/deep/a.ts", WorkspaceFileRange{}); result.Text != "export {}" {
		t.Fatalf("%+v", result)
	}
	h.write("empty.txt", "")
	if result, _ := service.Read(bg(), h.scope, "empty.txt", WorkspaceFileRange{}); result.Text != "" || result.Lines != 0 || !result.EOF || *result.Bytes != 0 {
		t.Fatalf("%+v", result)
	}
	h.write("zh.txt", "侧栏")
	if result, _ := service.Read(bg(), h.scope, "zh.txt", WorkspaceFileRange{}); result.Text != "侧栏" || *result.Bytes != 6 {
		t.Fatalf("%+v", result)
	}
}

func TestReadLineWindow(t *testing.T) {
	h := openWorkspace(t)
	config := defaultConfig()
	config.MaxLines = 5
	service := h.endpoint(config)
	twentyLines(h)
	read := func(path string, window WorkspaceFileRange) WorkspaceFileText {
		t.Helper()
		result, err := service.Read(bg(), h.scope, path, window)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	expectPage(t, read("long.txt", WorkspaceFileRange{Offset: num(6), Limit: num(3)}), "line 6\nline 7\nline 8", 3, false)
	expectPage(t, read("long.txt", WorkspaceFileRange{Offset: num(16), Limit: num(5)}), "line 16\nline 17\nline 18\nline 19\nline 20", 5, true)
	expectPage(t, read("long.txt", WorkspaceFileRange{Offset: num(19), Limit: num(5)}), "line 19\nline 20", 2, true)
	h.write("two.txt", "a\nb\n")
	h.write("three.txt", "a\nb\n\n")
	expectPage(t, read("two.txt", WorkspaceFileRange{Limit: num(2)}), "a\nb", 2, true)
	expectPage(t, read("three.txt", WorkspaceFileRange{Limit: num(2)}), "a\nb", 2, false)
	expectPage(t, read("three.txt", WorkspaceFileRange{Offset: num(3)}), "", 1, true)
	past := read("long.txt", WorkspaceFileRange{Offset: num(21)})
	expectPage(t, past, "", 0, true)
	if past.Offset != 21 {
		t.Fatal(past.Offset)
	}
	defaulted := read("long.txt", WorkspaceFileRange{})
	if len(strings.Split(defaulted.Text, "\n")) != 5 || defaulted.EOF {
		t.Fatalf("%+v", defaulted)
	}
	for _, window := range []WorkspaceFileRange{{Limit: num(6)}, {Offset: num(0)}, {Limit: num(1.5)}, {Offset: num(-3)}} {
		_, err := service.Read(bg(), h.scope, "long.txt", window)
		if code, _ := failureOf(t, err); code != "gateway/bad-request" {
			t.Fatal(code)
		}
	}
	h.write("crlf.txt", "a\r\nb\r\n")
	if got := read("crlf.txt", WorkspaceFileRange{}); got.Text != "a\r\nb\r" {
		t.Fatalf("%q", got.Text)
	}
}

func TestReadAccessAndKinds(t *testing.T) {
	h := openWorkspace(t)
	service := h.endpoint(defaultConfig())
	h.write(filepath.Join(h.outside, "notes.txt"), "outside\nread only\n")
	result, err := service.Read(bg(), h.scope, filepath.Join(h.outside, "notes.txt"), WorkspaceFileRange{})
	if err != nil {
		t.Fatal(err)
	}
	expectPage(t, result, "outside\nread only", 2, true)
	if result, err := service.Read(bg(), h.scope, "../outside/notes.txt", WorkspaceFileRange{}); err != nil || !result.EOF {
		t.Fatal(result, err)
	}
	h.write(filepath.Join(h.outside, "secret.txt"), "no")
	h.symlink(filepath.Join(h.outside, "secret.txt"), filepath.Join(h.workspace, "link.txt"))
	h.write("real.txt", "fine")
	h.symlink(filepath.Join(h.workspace, "real.txt"), filepath.Join(h.workspace, "alias.txt"))
	if err := os.MkdirAll(filepath.Join(h.workspace, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ path, code, kind string }{
		{"link.txt", CodeNotRegularFile, "symlink"},
		{"alias.txt", CodeNotRegularFile, "symlink"},
		{"src", CodeNotRegularFile, "directory"},
		{"nope.txt", CodeNotFound, ""},
		{"", "gateway/bad-request", ""},
	} {
		_, err := service.Read(bg(), h.scope, c.path, WorkspaceFileRange{})
		code, details := failureOf(t, err)
		if code != c.code || (c.kind != "" && details["kind"] != c.kind) {
			t.Fatalf("%s: %s %v", c.path, code, details)
		}
	}
}

func TestReadPageByteCap(t *testing.T) {
	h := openWorkspace(t)
	h.write("big.txt", strings.Repeat("x", 4096))
	h.write("exact.txt", strings.Repeat("x", 31)+"\n"+strings.Repeat("y", 32)+"\n")
	rows := make([]string, 2000)
	for i := range rows {
		rows[i] = fmt.Sprintf("row %d %s", i, strings.Repeat("z", 100))
	}
	h.write("huge.txt", strings.Join(rows, "\n"))
	at := func(maxBytes int64) *WorkspaceFiles {
		config := defaultConfig()
		config.MaxBytes = maxBytes
		return &WorkspaceFiles{ctx: h.ctx, fs: h.fs, config: config}
	}
	_, err := at(1024).Read(bg(), h.scope, "big.txt", WorkspaceFileRange{})
	if code, details := failureOf(t, err); code != CodeTooLarge || details["limit"] != int64(1024) {
		t.Fatal(code, details)
	}
	if result, err := at(64).Read(bg(), h.scope, "exact.txt", WorkspaceFileRange{}); err != nil || len(result.Text) != 64 {
		t.Fatal(result, err)
	}
	_, err = at(63).Read(bg(), h.scope, "exact.txt", WorkspaceFileRange{})
	if code, _ := failureOf(t, err); code != CodeTooLarge {
		t.Fatal(code)
	}
	result, err := at(1024).Read(bg(), h.scope, "huge.txt", WorkspaceFileRange{Offset: num(1990), Limit: num(3)})
	if err != nil || len(strings.Split(result.Text, "\n")) != 3 || result.EOF || *result.Bytes <= 200000 {
		t.Fatal(result, err)
	}
}

func TestReadTextOnly(t *testing.T) {
	h := openWorkspace(t)
	h.fs.chunk = 1000
	service := h.endpoint(defaultConfig())
	h.write("bin.dat", "\xff\xfe\xfd")
	_, err := service.Read(bg(), h.scope, "bin.dat", WorkspaceFileRange{})
	if code, _ := failureOf(t, err); code != CodeNotText {
		t.Fatal(code)
	}
	h.write("nul.dat", "a\x00b")
	_, err = service.Read(bg(), h.scope, "nul.dat", WorkspaceFileRange{})
	if code, _ := failureOf(t, err); code != CodeNotText {
		t.Fatal(code)
	}
	lateNul(h)
	_, err = service.Read(bg(), h.scope, "late-nul.txt", WorkspaceFileRange{Offset: num(2)})
	if code, _ := failureOf(t, err); code != CodeNotText {
		t.Fatal(code)
	}
	result, err := service.Read(bg(), h.scope, "late-nul.txt", WorkspaceFileRange{Limit: num(1)})
	if err != nil || len(result.Text) != 9000 || result.EOF {
		t.Fatal(len(result.Text), err)
	}
}

// gatedFS runs mutate after the path gate looked, or replaces streamText.
type gatedFS struct {
	*localFS
	afterLstat func()
	stream     func() (iter.Seq2[string, error], error)
}

func (g *gatedFS) Lstat(ctx context.Context, path string, opts dshfs.ResolveOptions) (*FsPathInfo, error) {
	entry, err := g.localFS.Lstat(ctx, path, opts)
	if g.afterLstat != nil {
		g.afterLstat()
	}
	return entry, err
}

func (g *gatedFS) StreamText(ctx context.Context, target FsTarget) (iter.Seq2[string, error], error) {
	if g.stream != nil {
		return g.stream()
	}
	return g.localFS.StreamText(ctx, target)
}

func TestReadFileChangingUnderItsGate(t *testing.T) {
	h := openWorkspace(t)
	path := h.write("fleeting.txt", "x")
	gated := &gatedFS{localFS: h.fs, afterLstat: func() { _ = os.Remove(path) }}
	service := &WorkspaceFiles{ctx: h.ctx, fs: gated, config: defaultConfig()}
	_, err := service.Read(bg(), h.scope, "fleeting.txt", WorkspaceFileRange{})
	if code, _ := failureOf(t, err); code != CodeNotFound {
		t.Fatal(code)
	}
	h.write("fleeting.txt", "x")
	gated.afterLstat = func() { _ = os.Remove(path); _ = os.Mkdir(path, 0o755) }
	_, err = service.Read(bg(), h.scope, "fleeting.txt", WorkspaceFileRange{})
	if code, details := failureOf(t, err); code != CodeNotRegularFile || details["kind"] != "directory" {
		t.Fatal(code, details)
	}
	gated.afterLstat = nil
	h.write("notes.txt", "x")
	refusal := fsError("disk unreadable", "FS_IO_ERROR")
	gated.stream = func() (iter.Seq2[string, error], error) { return nil, refusal }
	if _, err := service.Read(bg(), h.scope, "notes.txt", WorkspaceFileRange{}); !errors.Is(err, refusal) {
		t.Fatal(err)
	}
}

func TestStat(t *testing.T) {
	h := openWorkspace(t)
	service := h.endpoint(defaultConfig())
	h.write("notes.txt", "hello\n")
	stat, err := service.Stat(bg(), h.scope, "notes.txt")
	if err != nil || stat.AbsolutePath != filepath.Join(h.workspace, "notes.txt") || stat.Version == "" || *stat.Bytes != 6 {
		t.Fatal(stat, err)
	}
	read, _ := service.Read(bg(), h.scope, "notes.txt", WorkspaceFileRange{})
	if read.Version != stat.Version {
		t.Fatal(read.Version, stat.Version)
	}
	cancelled, cancel := context.WithCancel(bg())
	cancel()
	if _, err := service.Stat(cancelled, h.scope, "notes.txt"); err == nil {
		t.Fatal("aborted stat succeeded")
	}
	h.fs.noSize = true
	if stat, _ := service.Stat(bg(), h.scope, "notes.txt"); stat.Bytes != nil {
		t.Fatal("bytes reported")
	}
	h.fs.noSize = false
	outside := h.write(filepath.Join(h.outside, "o.txt"), "o")
	if stat, err := service.Stat(bg(), h.scope, outside); err != nil || stat.AbsolutePath != outside {
		t.Fatal(stat, err)
	}
	h.symlink(outside, filepath.Join(h.workspace, "link"))
	for _, c := range []struct{ path, code string }{{"link", CodeNotRegularFile}, {".", CodeNotRegularFile}, {"missing", CodeNotFound}, {"", "gateway/bad-request"}} {
		_, err := service.Stat(bg(), h.scope, c.path)
		if code, _ := failureOf(t, err); code != c.code {
			t.Fatal(c.path, code)
		}
	}
}
