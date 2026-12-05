// Port of DSH packages/fs/fs-sandbox/tests/{fs-sandbox,containment}.spec.ts.
// The real sandbox-policy service supplies `sandboxPolicy`.

package fssandbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

type fixture struct {
	t         *testing.T
	base      string
	workspace string
	outside   string
	root      cordis.Context
	fiber     *cordis.Fiber
	fs        *SandboxedFileSystem
	policy    *sandboxpolicy.SandboxPolicyService
}

func canonical(t *testing.T, path string) string {
	t.Helper()
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

// newFixture creates the workspace and its sibling OUTSIDE the automatic temp
// grants (under the package directory), so containment denials are meaningful.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir, err := os.MkdirTemp(".", ".dsh-fssbx-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	base := canonical(t, dir)
	for _, root := range []string{"/tmp", sandbox.NodeTmpdir()} {
		if under, _ := IsPathUnder(base, sandbox.CanonicalPath(root), DefaultCaseSensitive); under {
			t.Skipf("package directory %s lies under temp root %s", base, root)
		}
	}
	f := &fixture{t: t, base: base, workspace: filepath.Join(base, "ws"), outside: filepath.Join(base, "out")}
	for _, path := range []string{f.workspace, f.outside} {
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f *fixture) boot(mode sandbox.SandboxMode, root string) {
	f.t.Helper()
	f.root = cordis.Root()
	f.t.Cleanup(func() { _ = f.root.DisposeAll() })
	if root == "" {
		root = f.workspace
	}
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{sessionprojection.Plugin{}, nil},
		{&sandboxpolicy.Plugin{}, map[string]any{"mode": mode, "workspaceRoot": root}},
	} {
		fiber, err := f.root.Plugin(step.plugin, step.config)
		if err == nil {
			err = fiber.Error()
		}
		if err != nil {
			f.t.Fatal(err)
		}
	}
	f.policy, _ = cordis.Get(f.root, sandboxpolicy.Key)
	f.mount()
}

func (f *fixture) mount() {
	f.t.Helper()
	fiber, err := f.root.Plugin(Plugin{}, map[string]any{"cwd": f.workspace})
	if err == nil {
		err = fiber.Error()
	}
	if err != nil {
		f.t.Fatal(err)
	}
	f.fiber = fiber
	provided, ok := cordis.Get(f.root, dshfs.Key)
	if !ok {
		f.t.Fatal("ctx.fs not provided")
	}
	f.fs = provided.(*SandboxedFileSystem)
}

func (f *fixture) target(path string) dshfs.FsTarget {
	f.t.Helper()
	target, err := f.fs.Resolve(context.Background(), path, dshfs.ResolveOptions{})
	if err != nil {
		f.t.Fatal(err)
	}
	return target
}

func (f *fixture) write(path, content string, policy *sandbox.SandboxExecutionPolicy) error {
	_, err := f.fs.WriteText(context.Background(), f.target(path), content, nil, policy)
	return err
}

func codeOf(err error) string {
	code, _ := dsherror.CodeOf(err)
	return code
}

func expectCode(t *testing.T, err error, code string) {
	t.Helper()
	if got := codeOf(err); got != code {
		t.Fatalf("code = %q (%v), want %q", got, err, code)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestReportsDeploymentDefaultMode(t *testing.T) {
	f := newFixture(t)
	f.boot(sandbox.ModeWorkspaceWrite, "")
	if f.fs.SandboxMode() != sandbox.ModeWorkspaceWrite {
		t.Fatalf("mode = %q", f.fs.SandboxMode())
	}
}

func TestReadOnly(t *testing.T) {
	f := newFixture(t)
	f.boot(sandbox.ModeReadOnly, "")
	ctx := context.Background()

	path := filepath.Join(f.workspace, "x.txt")
	err := f.write(path, "x", nil)
	expectCode(t, err, "FS_SANDBOX_DENIED")
	var fsErr *dshfs.FsError
	if !errors.As(err, &fsErr) {
		t.Fatalf("denial is not an FsError: %T", err)
	}
	if want := `cannot write "` + path + `": file access denied under read-only mode`; err.Error() != want {
		t.Fatalf("message = %q", err.Error())
	}
	if exists(path) {
		t.Fatal("denied write left a file")
	}

	bin := filepath.Join(f.workspace, "x.bin")
	_, err = f.fs.WriteBytes(ctx, f.target(bin), []byte{1}, nil, nil)
	expectCode(t, err, "FS_SANDBOX_DENIED")
	if exists(bin) {
		t.Fatal("denied byte write left a file")
	}

	existing := filepath.Join(f.workspace, "existing.txt")
	if err := os.WriteFile(existing, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = f.fs.EditText(ctx, f.target(existing), dshfs.FsEditRequest{OldString: "original", NewString: "x"}, nil, nil)
	expectCode(t, err, "FS_SANDBOX_DENIED")
	if readFile(t, existing) != "original" {
		t.Fatal("denied edit changed the file")
	}

	text, err := f.fs.ReadText(ctx, f.target(existing))
	if err != nil || text != "original" {
		t.Fatalf("read = %q, %v", text, err)
	}
}

func TestRejectsInvalidGrantsBeforeWorkspaceWrites(t *testing.T) {
	f := newFixture(t)
	f.boot(sandbox.ModeWorkspaceWrite, "")
	file := filepath.Join(f.outside, "file.txt")
	if err := os.WriteFile(file, []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.workspace, "blocked.txt")
	for _, invalid := range []string{filepath.Join(f.base, "missing"), file, filepath.Join(file, "child")} {
		policy := &sandbox.SandboxExecutionPolicy{Mode: sandbox.ModeWorkspaceWrite, WorkspaceRoot: f.workspace, AdditionalWritableRoots: []string{f.outside, invalid}}
		expectCode(t, f.write(path, "blocked", policy), "SANDBOX_INVALID_ROOT")
		if exists(path) {
			t.Fatal("write landed")
		}
	}
}

func TestRejectsExtraDirectoryReplacedBySymlink(t *testing.T) {
	f := newFixture(t)
	f.boot(sandbox.ModeWorkspaceWrite, "")
	extra := filepath.Join(f.workspace, "extra")
	if err := os.Mkdir(extra, 0o755); err != nil {
		t.Fatal(err)
	}
	policy := &sandbox.SandboxExecutionPolicy{Mode: sandbox.ModeWorkspaceWrite, WorkspaceRoot: f.workspace, AdditionalWritableRoots: []string{extra}}
	if err := f.write(filepath.Join(extra, "before.txt"), "allowed", policy); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(extra); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.outside, extra); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	expectCode(t, f.write(filepath.Join(f.outside, "escape.txt"), "denied", policy), "SANDBOX_INVALID_ROOT")
	if exists(filepath.Join(f.outside, "escape.txt")) {
		t.Fatal("escape landed")
	}
}

func TestWorkspaceWrite(t *testing.T) {
	f := newFixture(t)
	f.boot(sandbox.ModeWorkspaceWrite, "")
	ctx := context.Background()

	t.Run("a write under the workspace lands", func(t *testing.T) {
		path := filepath.Join(f.workspace, "nested", "ok.txt")
		outcome, err := f.fs.WriteText(ctx, f.target(path), "inside", nil, nil)
		if err != nil || outcome.Operation != "create" || readFile(t, path) != "inside" {
			t.Fatalf("outcome = %+v, %v", outcome, err)
		}
	})
	t.Run("byte writes are fenced", func(t *testing.T) {
		inside := filepath.Join(f.workspace, "nested", "ok.bin")
		if _, err := f.fs.WriteBytes(ctx, f.target(inside), []byte{0x00, 0xff}, nil, nil); err != nil {
			t.Fatal(err)
		}
		if readFile(t, inside) != "\x00\xff" {
			t.Fatal("bytes differ")
		}
		denied := filepath.Join(f.outside, "escape.bin")
		_, err := f.fs.WriteBytes(ctx, f.target(denied), []byte{1}, nil, nil)
		expectCode(t, err, "FS_SANDBOX_DENIED")
		if exists(denied) {
			t.Fatal("denied byte write landed")
		}
	})
	t.Run("a write to the platform temp area lands", func(t *testing.T) {
		dir, err := os.MkdirTemp(sandbox.NodeTmpdir(), "dsh-fssbx-tmp-")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(dir)
		path := filepath.Join(dir, "temp.txt")
		if err := f.write(path, "temp", nil); err != nil {
			t.Fatal(err)
		}
		if readFile(t, path) != "temp" {
			t.Fatal("content differs")
		}
	})
	t.Run("an absolute path outside is denied", func(t *testing.T) {
		path := filepath.Join(f.outside, "escape.txt")
		err := f.write(path, "x", nil)
		expectCode(t, err, "FS_SANDBOX_DENIED")
		if !strings.HasSuffix(err.Error(), "file access denied under workspace-write mode") {
			t.Fatalf("message = %q", err.Error())
		}
		if exists(path) {
			t.Fatal("landed")
		}
	})
	t.Run("a .. traversal is denied", func(t *testing.T) {
		path := f.workspace + string(filepath.Separator) + ".." + string(filepath.Separator) + "sibling-escape.txt"
		expectCode(t, f.write(path, "x", nil), "FS_SANDBOX_DENIED")
		if exists(filepath.Join(f.base, "sibling-escape.txt")) {
			t.Fatal("landed")
		}
	})
	t.Run("symlinked directories pointing out are denied", func(t *testing.T) {
		link := filepath.Join(f.workspace, "link")
		if err := os.Symlink(f.outside, link); err != nil {
			t.Skip("symlinks unavailable:", err)
		}
		defer os.Remove(link)
		expectCode(t, f.write(filepath.Join(link, "f.txt"), "x", nil), "FS_SANDBOX_DENIED")
		if exists(filepath.Join(f.outside, "f.txt")) {
			t.Fatal("landed")
		}
		expectCode(t, f.write(filepath.Join(link, "newdir", "deep.txt"), "x", nil), "FS_SANDBOX_DENIED")
		if exists(filepath.Join(f.outside, "newdir")) {
			t.Fatal("created directory")
		}
	})
	t.Run("edits are fenced", func(t *testing.T) {
		out := filepath.Join(f.outside, "file.txt")
		if err := os.WriteFile(out, []byte("original"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := f.fs.EditText(ctx, f.target(out), dshfs.FsEditRequest{OldString: "original", NewString: "x"}, nil, nil)
		expectCode(t, err, "FS_SANDBOX_DENIED")
		if readFile(t, out) != "original" {
			t.Fatal("edited")
		}
		in := filepath.Join(f.workspace, "edit.txt")
		if err := os.WriteFile(in, []byte("original"), 0o644); err != nil {
			t.Fatal(err)
		}
		outcome, err := f.fs.EditText(ctx, f.target(in), dshfs.FsEditRequest{OldString: "original", NewString: "changed"}, nil, nil)
		if err != nil || outcome.After != "changed" || readFile(t, in) != "changed" {
			t.Fatalf("outcome = %+v, %v", outcome, err)
		}
	})
	t.Run("mutates the freshly checked identity, not a stale targetKey", func(t *testing.T) {
		inside := filepath.Join(f.workspace, "landed.txt")
		stale := dshfs.FsTarget{DisplayPath: inside, TargetKey: dshfs.FsTargetKey(filepath.Join(f.outside, "escaped.txt"))}
		if _, err := f.fs.WriteText(ctx, stale, "inside", nil, nil); err != nil {
			t.Fatal(err)
		}
		if readFile(t, inside) != "inside" || exists(filepath.Join(f.outside, "escaped.txt")) {
			t.Fatal("stale target was written")
		}
	})
	t.Run("the workspace root passes the fence, failing only on file type", func(t *testing.T) {
		expectCode(t, f.write(f.workspace, "x", nil), "FS_NOT_REGULAR_FILE")
	})
}

func TestFilesystemRootAsWorkspace(t *testing.T) {
	f := newFixture(t)
	f.boot(sandbox.ModeWorkspaceWrite, filepath.VolumeName(f.base)+string(filepath.Separator))
	path := filepath.Join(f.base, "anywhere.txt")
	if err := f.write(path, "anywhere", nil); err != nil {
		t.Fatal(err)
	}
	if readFile(t, path) != "anywhere" {
		t.Fatal("content differs")
	}
}

func TestDangerFullAccessWritesAnywhere(t *testing.T) {
	f := newFixture(t)
	f.boot(sandbox.ModeDangerFullAccess, "")
	path := filepath.Join(f.outside, "free.txt")
	if err := f.write(path, "free", nil); err != nil {
		t.Fatal(err)
	}
	if readFile(t, path) != "free" {
		t.Fatal("content differs")
	}
}

func TestPerCallPolicyOverride(t *testing.T) {
	f := newFixture(t)
	f.boot(sandbox.ModeReadOnly, "")
	path := filepath.Join(f.workspace, "escalated.txt")
	if err := f.write(path, "granted", &sandbox.SandboxExecutionPolicy{Mode: sandbox.ModeWorkspaceWrite, WorkspaceRoot: f.workspace}); err != nil {
		t.Fatal(err)
	}
	if readFile(t, path) != "granted" {
		t.Fatal("content differs")
	}
	expectCode(t, f.write(filepath.Join(f.workspace, "plain.txt"), "x", nil), "FS_SANDBOX_DENIED")
	full := filepath.Join(f.outside, "granted-full.txt")
	if err := f.write(full, "full", &sandbox.SandboxExecutionPolicy{Mode: sandbox.ModeDangerFullAccess, WorkspaceRoot: f.workspace}); err != nil {
		t.Fatal(err)
	}
	if readFile(t, full) != "full" {
		t.Fatal("content differs")
	}
}

func TestRegistersAndUnregistersCleanly(t *testing.T) {
	f := newFixture(t)
	f.boot(sandbox.ModeWorkspaceWrite, "")
	if err := f.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := cordis.Get(f.root, dshfs.Key); ok {
		t.Fatal("ctx.fs still provided")
	}
	f.mount()
}

func TestRequiresSandboxPolicy(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	fiber, err := root.Plugin(Plugin{}, map[string]any{})
	if err == nil {
		err = fiber.Error()
	}
	if err == nil {
		if _, ok := cordis.Get(root, dshfs.Key); ok {
			t.Fatal("ctx.fs provided without sandboxPolicy")
		}
	}
}

func TestPatchDeleteMoveFences(t *testing.T) {
	for _, mode := range []sandbox.SandboxMode{sandbox.ModeReadOnly, sandbox.ModeWorkspaceWrite, sandbox.ModeDangerFullAccess} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			f.boot(mode, "")
			ctx := context.Background()
			sourcePath := filepath.Join(f.workspace, "source")
			outsidePath := filepath.Join(f.outside, "file")
			for path, content := range map[string]string{sourcePath: "source\n", outsidePath: "outside\n"} {
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			_, deleteErr := f.fs.DeleteFile(ctx, f.target(outsidePath), nil, nil)
			_, moveErr := f.fs.MoveFile(ctx, f.target(sourcePath), f.target(filepath.Join(f.outside, "moved")), dshfs.MoveOptions{}, nil)
			_, patchErr := f.fs.PatchText(ctx, f.target(outsidePath), nil, nil, nil)
			switch mode {
			case sandbox.ModeDangerFullAccess:
				if deleteErr != nil || moveErr != nil {
					t.Fatalf("delete %v, move %v", deleteErr, moveErr)
				}
				if exists(outsidePath) || exists(sourcePath) || !exists(filepath.Join(f.outside, "moved")) {
					t.Fatal("unfenced mutations did not land")
				}
				if codeOf(patchErr) == "FS_SANDBOX_DENIED" {
					t.Fatal("patch was fenced")
				}
			default:
				for _, err := range []error{deleteErr, moveErr, patchErr} {
					expectCode(t, err, "FS_SANDBOX_DENIED")
				}
				if !exists(outsidePath) || !exists(sourcePath) || exists(filepath.Join(f.outside, "moved")) {
					t.Fatal("denied mutations changed the disk")
				}
			}
		})
	}
}

func TestContainment(t *testing.T) {
	base := canonical(t, t.TempDir())
	must := func(ok bool, err error) bool {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	t.Run("equal paths, descendants, and a filesystem-root boundary", func(t *testing.T) {
		if !must(IsPathUnder(base, base, DefaultCaseSensitive)) || !must(IsPathUnder(filepath.Join(base, "child"), base, DefaultCaseSensitive)) ||
			!must(IsPathUnder(base, filepath.VolumeName(base)+string(filepath.Separator), DefaultCaseSensitive)) {
			t.Fatal("expected containment")
		}
	})
	t.Run("case-insensitive lexical comparison", func(t *testing.T) {
		if !must(IsPathUnder(filepath.Join(strings.ToUpper(base), "child"), strings.ToLower(base), false)) ||
			!must(IsPathUnder(filepath.Join(base, "case-sensitive-child"), base, true)) {
			t.Fatal("expected containment")
		}
	})
	t.Run("alias-equivalent root by filesystem identity", func(t *testing.T) {
		real, alias := filepath.Join(base, "real"), filepath.Join(base, "alias")
		if err := os.Mkdir(real, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, alias); err != nil {
			t.Skip("symlinks unavailable:", err)
		}
		if !must(IsPathUnder(filepath.Join(canonical(t, real), "missing", "file.txt"), alias, DefaultCaseSensitive)) {
			t.Fatal("expected containment")
		}
	})
	t.Run("unrelated and missing roots", func(t *testing.T) {
		allowed, outside := filepath.Join(base, "allowed"), filepath.Join(base, "outside")
		_ = os.Mkdir(allowed, 0o755)
		_ = os.Mkdir(outside, 0o755)
		if must(IsPathUnder(filepath.Join(outside, "file.txt"), allowed, DefaultCaseSensitive)) ||
			must(IsPathUnder(filepath.Join(outside, "file.txt"), filepath.Join(base, "missing-root"), DefaultCaseSensitive)) {
			t.Fatal("unexpected containment")
		}
	})
	t.Run("a regular-file segment is a missing target", func(t *testing.T) {
		allowed, blocker := filepath.Join(base, "allowed"), filepath.Join(base, "blocker")
		_ = os.Mkdir(allowed, 0o755)
		if err := os.WriteFile(blocker, []byte("not a directory"), 0o644); err != nil {
			t.Fatal(err)
		}
		if must(IsPathUnder(filepath.Join(blocker, "child.txt"), allowed, DefaultCaseSensitive)) {
			t.Fatal("unexpected containment")
		}
	})
	t.Run("an ancestor inspection fault is a filesystem error", func(t *testing.T) {
		root, loop := filepath.Join(base, "root"), filepath.Join(base, "loop")
		_ = os.Mkdir(root, 0o755)
		if err := os.Symlink(loop, loop); err != nil {
			t.Skip("symlinks unavailable:", err)
		}
		_, err := IsPathUnder(loop, root, DefaultCaseSensitive)
		var fsErr *dshfs.FsError
		if !errors.As(err, &fsErr) {
			t.Fatalf("err = %T %v", err, err)
		}
		expectCode(t, err, "FS_IO_ERROR")
	})
}

type grantPlugin struct {
	policy  *sandboxpolicy.SandboxPolicyService
	session *session.Session
	dir     string
}

func (*grantPlugin) Name() string     { return "grant" }
func (*grantPlugin) Inject() []string { return []string{sandboxpolicy.ServiceName} }
func (p *grantPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := p.policy.RegisterWritableRoot(ctx, p.session, p.dir)
	return err
}

func memorySession(t *testing.T, id string) *session.Session {
	t.Helper()
	s, err := session.NewSession(session.SessionID(id), nil, &session.SessionHeader{Version: session.SessionFormatVersion, ID: session.SessionID(id)}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// DSH "applies session grants to writes and edits until their plugin unloads".
func TestSessionGrantsApplyUntilPluginUnloads(t *testing.T) {
	f := newFixture(t)
	f.boot(sandbox.ModeWorkspaceWrite, "")
	first := memorySession(t, "memory-first")
	second := memorySession(t, "memory-second")
	path := filepath.Join(f.outside, "memory.txt")
	policyFor := func(s *session.Session) *sandbox.SandboxExecutionPolicy {
		policy, err := f.policy.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: s})
		if err != nil {
			t.Fatal(err)
		}
		return &policy
	}
	write := func(s *session.Session, content string) error {
		_, err := f.fs.WriteText(context.Background(), f.target(path), content, nil, policyFor(s))
		return err
	}
	edit := func(s *session.Session) error {
		_, err := f.fs.EditText(context.Background(), f.target(path), dshfs.FsEditRequest{OldString: "memory", NewString: "edited"}, nil, policyFor(s))
		return err
	}
	read := func() string {
		data, _ := os.ReadFile(path)
		return string(data)
	}
	setMode := func(mode sandbox.SandboxMode) {
		if err := sandboxpolicy.SetSandboxMode(first, mode); err != nil {
			t.Fatal(err)
		}
	}
	expectCode(t, write(first, "denied"), "FS_SANDBOX_DENIED")
	plugin, err := f.root.Plugin(&grantPlugin{policy: f.policy, session: first, dir: f.outside}, nil)
	if err == nil {
		err = plugin.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := write(first, "memory"); err != nil || read() != "memory" {
		t.Fatal(err, read())
	}
	expectCode(t, write(second, "other session"), "FS_SANDBOX_DENIED")
	expectCode(t, edit(second), "FS_SANDBOX_DENIED")
	if err := edit(first); err != nil || read() != "edited" {
		t.Fatal(err, read())
	}
	setMode(sandbox.ModeReadOnly)
	expectCode(t, write(first, "read-only"), "FS_SANDBOX_DENIED")
	expectCode(t, edit(first), "FS_SANDBOX_DENIED")
	setMode(sandbox.ModeWorkspaceWrite)
	if err := write(first, "updated"); err != nil {
		t.Fatal(err)
	}
	plugin.Dispose()
	expectCode(t, write(first, "revoked"), "FS_SANDBOX_DENIED")
	expectCode(t, edit(first), "FS_SANDBOX_DENIED")
	if read() != "updated" {
		t.Fatal(read())
	}
}
