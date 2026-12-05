// Port of DSH packages/lsp/lsp-stdio/tests/host.spec.ts (over an OS-backed
// filesystem stand-in; fs-local's own behavior is tested in its package).

package lspstdio

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/fs/fs"
)

func mustWorkspace(t *testing.T, files *osFS, root string) HostWorkspace {
	t.Helper()
	ws, err := CanonicalizeWorkspace(nil, files, root)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

func TestCanonicalizeWorkspace(t *testing.T) {
	files := &osFS{}
	dir := workspace(t, map[string]string{"a.ts": "x"})
	ws := mustWorkspace(t, files, dir)
	if ws.CanonicalPath != dir || ws.FileURL != "file://"+filepath.ToSlash(dir) {
		t.Fatal(ws)
	}
	link := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if alias := mustWorkspace(t, files, link); alias.Target.TargetKey != ws.Target.TargetKey {
		t.Fatal(alias)
	}
	_, err := CanonicalizeWorkspace(nil, files, filepath.Join(dir, "missing"))
	if codeOf(err) != "FS_NOT_FOUND" || !strings.Contains(err.Error(), "does not exist") {
		t.Fatal(err)
	}
	_, err = CanonicalizeWorkspace(nil, files, filepath.Join(dir, "a.ts"))
	if codeOf(err) != "FS_NOT_DIRECTORY" {
		t.Fatal(err)
	}
	files.resolveHook = func(string) error { return fs.NewFsError("denied", "FS_PERMISSION_DENIED", nil) }
	_, err = CanonicalizeWorkspace(nil, files, "/w")
	if codeOf(err) != "FS_PERMISSION_DENIED" || err.Error() != `workspace root "/w" cannot be resolved: denied` {
		t.Fatal(err)
	}
	plain := errors.New("provider defect")
	files.resolveHook = func(string) error { return plain }
	if _, err = CanonicalizeWorkspace(nil, files, "/w"); err != plain {
		t.Fatal(err)
	}
	files.resolveHook = nil
	ctx, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("stop")
	cancel(reason)
	if _, err = CanonicalizeWorkspace(ctx, files, dir); err != reason {
		t.Fatal(err)
	}
}

func TestReadHostSource(t *testing.T) {
	files := &osFS{}
	dir := workspace(t, map[string]string{"src/a.ts": "alpha", "sub/dir/.keep": ""})
	outside := workspace(t, map[string]string{"b.ts": "beta"})
	ws := mustWorkspace(t, files, dir)
	src, err := ReadHostSource(nil, files, "src/a.ts", ws, 100)
	if err != nil || src.Text != "alpha" || src.FileURL != "file://"+filepath.ToSlash(filepath.Join(dir, "src/a.ts")) {
		t.Fatal(src, err)
	}
	if src, err = ReadHostSource(nil, files, filepath.Join(dir, "src/a.ts"), ws, 100); err != nil || src.Text != "alpha" {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "src/a.ts"), filepath.Join(dir, "inside.ts")); err != nil {
		t.Fatal(err)
	}
	if src, err = ReadHostSource(nil, files, "inside.ts", ws, 100); err != nil || src.Text != "alpha" {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "b.ts"), filepath.Join(dir, "escape.ts")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"escape.ts", filepath.Join(outside, "b.ts")} {
		if _, err = ReadHostSource(nil, files, path, ws, 100); codeOf(err) != "LSP_FILE_OUTSIDE_WORKSPACE" || !strings.Contains(err.Error(), "resolves outside the workspace") {
			t.Fatal(path, err)
		}
	}
	if _, err = ReadHostSource(nil, files, "missing.ts", ws, 100); codeOf(err) != "FS_NOT_FOUND" || !strings.HasPrefix(err.Error(), `source "missing.ts" could not be read: `) {
		t.Fatal(err)
	}
	if _, err = ReadHostSource(nil, files, "sub", ws, 100); codeOf(err) != "FS_NOT_REGULAR_FILE" {
		t.Fatal(err)
	}
	// The workspace root itself is inside, then rejected as non-regular.
	if _, err = ReadHostSource(nil, files, ".", ws, 100); codeOf(err) != "FS_NOT_REGULAR_FILE" {
		t.Fatal(err)
	}
	files.resolveHook = func(string) error { return fs.NewFsError("bad path", "FS_IO_ERROR", nil) }
	if _, err = ReadHostSource(nil, files, "x.ts", ws, 100); codeOf(err) != "FS_IO_ERROR" || err.Error() != `source "x.ts" cannot be resolved: bad path` {
		t.Fatal(err)
	}
	files.resolveHook = nil
	plain := errors.New("defect")
	files.streamHook = func(fs.FsTarget) error { return plain }
	if _, err = ReadHostSource(nil, files, "src/a.ts", ws, 100); err != plain {
		t.Fatal(err)
	}
	files.streamHook = nil
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = ReadHostSource(ctx, files, "src/a.ts", ws, 100); nameOf(err) != "AbortError" {
		t.Fatal(err)
	}
}

func TestReadHostSourceByteBounds(t *testing.T) {
	files := &osFS{chunkSize: 4}
	dir := workspace(t, map[string]string{"big.ts": strings.Repeat("x", 20), "multi.ts": "éé", "bad.ts": "\xff\xfe", "fffd.ts": "a�b"})
	ws := mustWorkspace(t, files, dir)
	_, err := ReadHostSource(nil, files, "big.ts", ws, 10)
	if codeOf(err) != "FS_TOO_LARGE" || err.Error() != `source "big.ts" exceeds the 10-byte limit; reading stopped after 12 bytes` {
		t.Fatal(err)
	}
	// "éé" is 4 UTF-8 bytes: exactly at the boundary passes, one less fails.
	if src, err := ReadHostSource(nil, files, "multi.ts", ws, 4); err != nil || src.Text != "éé" {
		t.Fatal(err)
	}
	if _, err := ReadHostSource(nil, files, "multi.ts", ws, 3); codeOf(err) != "FS_TOO_LARGE" {
		t.Fatal(err)
	}
	if _, err := ReadHostSource(nil, files, "bad.ts", ws, 100); codeOf(err) != "FS_NOT_TEXT" {
		t.Fatal(err)
	}
	if src, err := ReadHostSource(nil, files, "fffd.ts", ws, 100); err != nil || src.Text != "a�b" {
		t.Fatal(err)
	}
}
