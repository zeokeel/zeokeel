// Port of DSH packages/api/workspace-files/tests/harness.ts: a real local
// backend over a temp workspace beside a sibling directory outside it.

package workspacefiles

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
)

type harness struct {
	t         *testing.T
	workspace string
	outside   string
	ctx       cordis.Context
	fs        *localFS
	scope     *WorkspaceFileScope
}

func defaultConfig() Config {
	return Config{
		MaxBytes: 1024 * 1024, MaxFileBytes: 1024 * 1024, MaxLines: 5000, MaxEntries: 2000,
		Search: SearchLimits{MaxResults: 512, MaxEntries: 100000, GraceMs: 3000, TimeoutMs: 30000, StderrMaxBytes: 65536},
	}
}

func openWorkspace(t *testing.T) *harness {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, workspace: filepath.Join(root, "workspace"), outside: filepath.Join(root, "outside"), ctx: cordis.Root()}
	for _, dir := range []string{h.workspace, h.outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	h.fs = &localFS{cwd: h.workspace}
	h.scope = &WorkspaceFileScope{SessionID: "s-test", WorkspaceRoot: h.workspace}
	t.Cleanup(func() { _ = h.ctx.DisposeAll() })
	return h
}

func (h *harness) endpoint(config Config) *WorkspaceFiles {
	h.t.Helper()
	service, err := New(h.ctx, h.fs, config)
	if err != nil {
		h.t.Fatal(err)
	}
	return service
}

func (h *harness) write(rel, content string) string {
	h.t.Helper()
	path := rel
	if !filepath.IsAbs(rel) {
		path = filepath.Join(h.workspace, rel)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		h.t.Fatal(err)
	}
	return path
}

func (h *harness) symlink(target, link string) {
	h.t.Helper()
	if err := os.Symlink(target, link); err != nil {
		h.t.Fatal(err)
	}
}

// failureOf returns the Remote failure's code and details; a non-Remote
// error or success fails the test.
func failureOf(t *testing.T, err error) (string, map[string]any) {
	t.Helper()
	if err == nil {
		t.Fatal("expected the operation to fail")
	}
	remote := gateway.RemoteErrorOf(err)
	if remote == nil {
		t.Fatalf("not a Remote error: %v", err)
	}
	return remote.Code, remote.Details
}

func bg() context.Context { return context.Background() }

func num(v float64) *float64 { return &v }
