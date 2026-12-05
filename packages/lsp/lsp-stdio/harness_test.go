// Shared harness for the lsp-stdio tests: an OS-backed `ctx.fs` stand-in
// (fs-local is ported separately), the fake-server launcher, and plugin
// mounting through the real kernel, lsp seam, and subprocess-local.

package lspstdio

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/lsp/lsp"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// osFS is a minimal realpath-identity filesystem provider over the host OS.
type osFS struct {
	fs.FileSystem
	resolveHook func(path string) error
	streamHook  func(target fs.FsTarget) error
	chunkSize   int
}

func (o *osFS) Resolve(ctx context.Context, path string, opts fs.ResolveOptions) (fs.FsTarget, error) {
	if ctx.Err() != nil {
		return fs.FsTarget{}, context.Cause(ctx)
	}
	if o.resolveHook != nil {
		if err := o.resolveHook(path); err != nil {
			return fs.FsTarget{}, err
		}
	}
	abs := path
	if !filepath.IsAbs(abs) {
		base := opts.Cwd
		if base == "" {
			base, _ = os.Getwd()
		}
		abs = filepath.Join(base, path)
	}
	abs = filepath.Clean(abs)
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	return fs.FsTarget{TargetKey: fs.FsTargetKey(abs), DisplayPath: path}, nil
}

func (o *osFS) ProcessPath(t fs.FsTarget) string { return string(t.TargetKey) }
func (o *osFS) FileURL(t fs.FsTarget) string {
	return "file://" + filepath.ToSlash(string(t.TargetKey))
}
func (o *osFS) Contains(parent, child fs.FsTarget) bool {
	p, c := string(parent.TargetKey), string(child.TargetKey)
	return c == p || strings.HasPrefix(c, p+string(filepath.Separator))
}

func (o *osFS) Stat(ctx context.Context, t fs.FsTarget) (*fs.FsInfo, error) {
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	info, err := os.Stat(string(t.TargetKey))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fs.NewFsError(err.Error(), "FS_IO_ERROR", err)
	}
	kind := "other"
	switch {
	case info.IsDir():
		kind = "directory"
	case info.Mode().IsRegular():
		kind = "file"
	}
	return &fs.FsInfo{Version: "v", Type: kind}, nil
}

func (o *osFS) StreamText(ctx context.Context, t fs.FsTarget) (fs.TextStream, error) {
	if o.streamHook != nil {
		if err := o.streamHook(t); err != nil {
			return nil, err
		}
	}
	info, err := os.Stat(string(t.TargetKey))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fs.NewFsError("no such file: "+t.DisplayPath, "FS_NOT_FOUND", err)
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fs.NewFsError("not a regular file: "+t.DisplayPath, "FS_NOT_REGULAR_FILE", nil)
	}
	data, err := os.ReadFile(string(t.TargetKey))
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(data) {
		return nil, fs.NewFsError("not UTF-8 text: "+t.DisplayPath, "FS_NOT_TEXT", nil)
	}
	size := o.chunkSize
	if size <= 0 {
		size = 4096
	}
	text := string(data)
	return func(yield func(string, error) bool) {
		for len(text) > 0 {
			n := min(size, len(text))
			for n < len(text) && !utf8.RuneStart(text[n]) {
				n++
			}
			if ctx.Err() != nil {
				yield("", context.Cause(ctx))
				return
			}
			if !yield(text[:n], nil) {
				return
			}
			text = text[n:]
		}
	}, nil
}

func codeOf(err error) string {
	code, _ := dsherror.CodeOf(err)
	return code
}

func nameOf(err error) string {
	if named, ok := err.(interface{ ErrorName() string }); ok {
		return named.ErrorName()
	}
	var he *dsherror.HarnessError
	if errors.As(err, &he) {
		return he.Name
	}
	return ""
}

func fakeCommand(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

// fakeEnv is the explicit child env selecting fixture behavior.
func fakeEnv(extra map[string]string) map[string]string {
	// GORACE: a -race fake server otherwise sleeps 1s in os.Exit.
	env := map[string]string{"LSP_FAKE_SERVER": "1", "GORACE": "atexit_sleep_ms=0"}
	for k, v := range extra {
		env[k] = v
	}
	return env
}

// runtimeFor mounts subprocess-local on a fresh root.
func runtimeFor(t *testing.T) (cordis.Context, subprocess.Runtime) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { root.DisposeAll() })
	mustMount(t, root, subprocesslocal.Plugin{}, nil)
	runtime, _ := cordis.Get(root, subprocess.Key)
	runtime.(*subprocesslocal.LocalSubprocessRuntime).Internals.SpillDir = t.TempDir()
	return root, runtime
}

func mustMount(t *testing.T, root cordis.Context, p cordis.Plugin, cfg any) *cordis.Fiber {
	t.Helper()
	fiber, err := mountPlugin(root, p, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return fiber
}

func mountPlugin(root cordis.Context, p cordis.Plugin, cfg any) (*cordis.Fiber, error) {
	fiber, err := root.Plugin(p, cfg)
	if err == nil {
		err = fiber.Error()
	}
	return fiber, err
}

type fsPlugin struct{ fs fs.FileSystem }

func (fsPlugin) Name() string { return "test-fs" }
func (p fsPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(fs.Key, p.fs)
	return err
}

// world is a mounted host: fs + lsp + subprocess-local.
type world struct {
	root cordis.Context
	lsp  *lsp.Lsp
	fs   *osFS
}

func newWorld(t *testing.T) *world {
	t.Helper()
	root, _ := runtimeFor(t)
	files := &osFS{}
	mustMount(t, root, fsPlugin{files}, nil)
	mustMount(t, root, lsp.Plugin{}, nil)
	seam, _ := cordis.Get(root, lsp.Key)
	return &world{root: root, lsp: seam, fs: files}
}

// server is one fake server table entry.
func server(t *testing.T, extensions map[string]string, env map[string]string, extra map[string]any) map[string]any {
	ext := map[string]any{}
	for k, v := range extensions {
		ext[k] = v
	}
	envAny := map[string]any{}
	for k, v := range fakeEnv(env) {
		envAny[k] = v
	}
	entry := map[string]any{
		"command":             fakeCommand(t),
		"extensionToLanguage": ext,
		"env":                 envAny,
		"shutdownTimeoutMs":   1000,
		"killGraceMs":         200,
	}
	for k, v := range extra {
		entry[k] = v
	}
	return entry
}

func (w *world) mount(t *testing.T, servers map[string]any) *cordis.Fiber {
	t.Helper()
	return mustMount(t, w.root, &Plugin{}, map[string]any{"servers": servers})
}

// workspace creates a temp workspace with the given files.
func workspace(t *testing.T, files map[string]string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func query(op lsp.LspOperation, file, root string) lsp.LspQueryRequest {
	return lsp.LspQueryRequest{Operation: op, FilePath: file, Position: lsp.LspPosition{Line: 0, Character: 1}, WorkspaceRoot: root}
}
