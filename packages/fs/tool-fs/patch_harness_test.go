// Port of DSH packages/fs/tool-fs/tests/patch/harness.ts: isolated
// real-provider fixtures (fs-local or fs-sandbox) for patch reports and
// observation state. `vi.spyOn` on provider methods becomes spyFs hooks.

package toolfs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	fspatch "github.com/zeokeel/zeokeel/packages/fs/fs-patch"
	fssandbox "github.com/zeokeel/zeokeel/packages/fs/fs-sandbox"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

func patchText(operations ...string) string {
	return strings.Join(append(append([]string{"*** Begin Patch"}, operations...), "*** End Patch"), "\n")
}

func addOp(path string, content ...string) string {
	c := "new"
	if len(content) > 0 {
		c = content[0]
	}
	return "*** Add File: " + path + "\n+" + c
}

func updateOp(path string, beforeAfter ...string) string {
	before, after := "old", "new"
	if len(beforeAfter) == 2 {
		before, after = beforeAfter[0], beforeAfter[1]
	}
	return "*** Update File: " + path + "\n@@\n-" + before + "\n+" + after
}

func removeOp(path string) string { return "*** Delete File: " + path }

func moveOp(source, destination string, beforeAfter ...string) string {
	before, after := "old", "new"
	if len(beforeAfter) == 2 {
		before, after = beforeAfter[0], beforeAfter[1]
	}
	return "*** Update File: " + source + "\n*** Move to: " + destination + "\n@@\n-" + before + "\n+" + after
}

// spyFs wraps a real provider with optional per-method overrides.
type spyFs struct {
	dshfs.FileSystem
	mu           sync.Mutex
	resolveFn    func(c context.Context, path string, options dshfs.ResolveOptions) (dshfs.FsTarget, error)
	moveFn       func(c context.Context, source, destination dshfs.FsTarget, options dshfs.MoveOptions, policy *sandbox.SandboxExecutionPolicy) (dshfs.FsMoveOutcome, error)
	writeFn      func(c context.Context, target dshfs.FsTarget, content string, intent *dshfs.FsWriteIntent, policy *sandbox.SandboxExecutionPolicy) (dshfs.FsWriteOutcome, error)
	lstatFn      func(c context.Context, path string, options dshfs.ResolveOptions) (*dshfs.FsPathInfo, error)
	readTextFn   func(c context.Context, target dshfs.FsTarget) (string, error)
	patchFn      func(c context.Context, target dshfs.FsTarget, hunks []fspatch.PatchHunk, expected *dshfs.FsVersion, policy *sandbox.SandboxExecutionPolicy) (dshfs.FsEditOutcome, error)
	statFn       func(c context.Context, target dshfs.FsTarget) (*dshfs.FsInfo, error)
	resolveCalls int
	statPaths    []string
	readCalls    int
	patchCalls   []*dshfs.FsVersion
	moveCalls    []dshfs.MoveOptions
}

func (s *spyFs) Resolve(c context.Context, path string, options dshfs.ResolveOptions) (dshfs.FsTarget, error) {
	s.mu.Lock()
	s.resolveCalls++
	s.mu.Unlock()
	if s.resolveFn != nil {
		return s.resolveFn(c, path, options)
	}
	return s.FileSystem.Resolve(c, path, options)
}

func (s *spyFs) Stat(c context.Context, target dshfs.FsTarget) (*dshfs.FsInfo, error) {
	s.mu.Lock()
	s.statPaths = append(s.statPaths, target.DisplayPath)
	s.mu.Unlock()
	if s.statFn != nil {
		return s.statFn(c, target)
	}
	return s.FileSystem.Stat(c, target)
}

func (s *spyFs) Lstat(c context.Context, path string, options dshfs.ResolveOptions) (*dshfs.FsPathInfo, error) {
	if s.lstatFn != nil {
		return s.lstatFn(c, path, options)
	}
	return s.FileSystem.Lstat(c, path, options)
}

func (s *spyFs) ReadText(c context.Context, target dshfs.FsTarget) (string, error) {
	s.mu.Lock()
	s.readCalls++
	s.mu.Unlock()
	if s.readTextFn != nil {
		return s.readTextFn(c, target)
	}
	return s.FileSystem.ReadText(c, target)
}

func (s *spyFs) PatchText(c context.Context, target dshfs.FsTarget, hunks []fspatch.PatchHunk, expected *dshfs.FsVersion, policy *sandbox.SandboxExecutionPolicy) (dshfs.FsEditOutcome, error) {
	s.mu.Lock()
	s.patchCalls = append(s.patchCalls, expected)
	s.mu.Unlock()
	if s.patchFn != nil {
		return s.patchFn(c, target, hunks, expected, policy)
	}
	return s.FileSystem.PatchText(c, target, hunks, expected, policy)
}

func (s *spyFs) MoveFile(c context.Context, source, destination dshfs.FsTarget, options dshfs.MoveOptions, policy *sandbox.SandboxExecutionPolicy) (dshfs.FsMoveOutcome, error) {
	s.mu.Lock()
	s.moveCalls = append(s.moveCalls, options)
	s.mu.Unlock()
	if s.moveFn != nil {
		return s.moveFn(c, source, destination, options, policy)
	}
	return s.FileSystem.MoveFile(c, source, destination, options, policy)
}

func (s *spyFs) WriteText(c context.Context, target dshfs.FsTarget, content string, intent *dshfs.FsWriteIntent, policy *sandbox.SandboxExecutionPolicy) (dshfs.FsWriteOutcome, error) {
	if s.writeFn != nil {
		return s.writeFn(c, target, content, intent, policy)
	}
	return s.FileSystem.WriteText(c, target, content, intent, policy)
}

// spyProvider builds the real provider inside its own fiber and provides
// the spy wrapper as `ctx.fs`.
type spyProvider struct {
	spy     *spyFs
	cwd     string
	sandbox bool
}

func (spyProvider) Name() string { return "spy-fs" }

func (p spyProvider) Activate(ctx cordis.Context, _ cordis.Value) error {
	config, err := schemastery.Parse[fslocal.Config](fslocal.ConfigSchema, map[string]any{"cwd": p.cwd})
	if err != nil {
		return err
	}
	if p.sandbox {
		policy, _ := cordis.Get(ctx, sandboxpolicy.Key)
		inner, err := fssandbox.NewSandboxedFileSystem(ctx, config, policy)
		if err != nil {
			return err
		}
		p.spy.FileSystem = inner
	} else {
		inner, err := fslocal.NewLocalFileSystem(ctx, config)
		if err != nil {
			return err
		}
		p.spy.FileSystem = inner
	}
	_, err = ctx.Provide(dshfs.Key, dshfs.FileSystem(p.spy))
	return err
}

type observed struct {
	path        string
	observation dshfs.FsObservation
}

type patchFixtureOptions struct {
	noPolicy   bool
	mode       sandbox.SandboxMode
	applyPatch *bool
}

type patchFixture struct {
	*env
	t            *testing.T
	fs           *spyFs
	workspace    string
	cancel       context.CancelFunc
	exec         *tools.ToolExecution
	agent        *agenttest.Stub
	sandbox      *FsSandboxController
	policy       *sandbox.SandboxExecutionPolicy
	mu           sync.Mutex
	observations []observed
}

func setupPatch(t *testing.T, options patchFixtureOptions) *patchFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(root, "workspace")
	providerRoot := filepath.Join(root, "provider")
	for _, dir := range []string{workspace, providerRoot} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e := base(t, nil)
	spy := &spyFs{}
	if options.mode != "" {
		mount(t, e.root, &sandboxpolicy.Plugin{}, map[string]any{"mode": string(options.mode)})
	}
	mount(t, e.root, spyProvider{spy: spy, cwd: providerRoot, sandbox: options.mode != ""}, nil)
	mount(t, e.root, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": workspace})
	if !options.noPolicy {
		e.policy()
	}
	applyPatch := true
	if options.applyPatch != nil {
		applyPatch = *options.applyPatch
	}
	e.toolfs(map[string]any{"applyPatch": applyPatch})
	signal, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	agent := e.agent(workspace)
	controller, err := NewFsSandboxController(e.root, spy)
	if err != nil {
		t.Fatal(err)
	}
	f := &patchFixture{env: e, t: t, fs: spy, workspace: workspace, cancel: cancel, agent: agent, sandbox: controller}
	f.exec = &tools.ToolExecution{CallID: "patch-test", RootCallID: "patch-test", Name: "apply_patch", Agent: agent, Signal: signal}
	if options.mode != "" {
		f.policy = &sandbox.SandboxExecutionPolicy{Mode: options.mode, WorkspaceRoot: workspace}
	}
	if _, err := dshfs.OnObserved(e.root, func(target dshfs.FsTarget, observation dshfs.FsObservation, _ any) {
		f.mu.Lock()
		f.observations = append(f.observations, observed{target.DisplayPath, observation})
		f.mu.Unlock()
	}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *patchFixture) path(name string) string { return filepath.Join(f.workspace, name) }

func (f *patchFixture) target(name string) dshfs.FsTarget {
	f.t.Helper()
	target, err := f.fs.FileSystem.Resolve(context.Background(), name, dshfs.ResolveOptions{Cwd: f.workspace})
	if err != nil {
		f.t.Fatal(err)
	}
	return target
}

func (f *patchFixture) clearObservations() {
	f.mu.Lock()
	f.observations = nil
	f.mu.Unlock()
}

// file writes a fixture and (by default) records it as observed.
func (f *patchFixture) file(name, content string, observe ...bool) dshfs.FsTarget {
	f.t.Helper()
	if err := os.WriteFile(f.path(name), []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
	target := f.target(name)
	if len(observe) == 0 || observe[0] {
		info, err := f.fs.FileSystem.Stat(context.Background(), target)
		if err != nil || info == nil {
			f.t.Fatalf("fixture file missing: %v", err)
		}
		dshfs.EmitObserved(f.root, target, dshfs.FsObservation{Kind: "present", Version: info.Version}, f.exec)
	}
	f.clearObservations()
	return target
}

// absent records confirmed absence for name.
func (f *patchFixture) absent(name string) {
	dshfs.EmitObserved(f.root, f.target(name), dshfs.FsObservation{Kind: "absent"}, f.exec)
	f.clearObservations()
}

func (f *patchFixture) record(kind, name string, args ...any) PatchOperationRecord {
	index, patchLine := 0, 2
	if len(args) > 0 {
		index = args[0].(int)
	}
	if len(args) > 1 {
		patchLine = args[1].(int)
	}
	record := PatchOperationRecord{Kind: kind, Path: filepath.Join(f.workspace, name), Index: index, PatchLine: patchLine}
	if len(args) > 2 {
		record.Destination = filepath.Join(f.workspace, args[2].(string))
	}
	return record
}

func (f *patchFixture) run(text string) PatchExecutionReport {
	f.t.Helper()
	report, err := f.sandbox.executePatch(patchEnv{ctx: f.root, fs: f.fs, sandbox: f.sandbox, exec: f.exec}, PatchExecutionRequest{Patch: text, SandboxPolicy: f.policy})
	if err != nil {
		f.t.Fatal(err)
	}
	return report
}

func (f *patchFixture) bytes(name string) (string, bool) {
	data, err := os.ReadFile(f.path(name))
	if err != nil {
		if !os.IsNotExist(err) {
			f.t.Fatal(err)
		}
		return "", false
	}
	return string(data), true
}

func (f *patchFixture) editIntent(name string) (*dshfs.FsVersion, error) {
	return dshfs.EditIntent(context.Background(), f.root, f.target(name), f.exec)
}

func (f *patchFixture) version(name string) dshfs.FsVersion {
	info, err := f.fs.FileSystem.Stat(context.Background(), f.target(name))
	if err != nil || info == nil {
		return "missing-fixture"
	}
	return info.Version
}

// callPatch runs apply_patch through the ToolsService with the fixture agent.
func (f *patchFixture) callPatch(text string) tools.ToolExecutionResult {
	return f.call(f.agent, "apply_patch", map[string]any{"input": text})
}
