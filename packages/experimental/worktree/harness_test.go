// Port of DSH packages/experimental/worktree/tests/harness.ts: a committed
// repository, a composition with the worktree service and the services it
// injects, and stub Agents.

package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/internal/testenv"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

// TestMain lets the test binary act as the Landlock launcher and the scope
// bootstrap the way the zeokeel binary does.
func TestMain(m *testing.M) {
	if code, handled := sandboxlocal.HiddenCommand(os.Args[1:], os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	if code, handled := subprocesslocal.ScopeBootstrapHiddenCommand(os.Args[1:], os.Stderr); handled {
		os.Exit(code)
	}
	// English Git diagnostics for the service's own commands: cases match their text.
	_ = os.Setenv("LC_ALL", "C")
	_ = os.Setenv("LANGUAGE", "")
	os.Exit(m.Run())
}

// gitEnv is the environment of fixture Git: no host configuration or
// inherited repository selectors, English diagnostics.
func gitEnv() []string {
	var env []string
	for _, entry := range os.Environ() {
		// Selectors a case stubs into the host environment never reach fixture Git.
		if key, _, _ := strings.Cut(entry, "="); strings.HasPrefix(key, "GIT_") {
			continue
		}
		env = append(env, entry)
	}
	return append(env, "LC_ALL=C", "LANGUAGE=", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_PARAMETERS=", "GIT_CONFIG_COUNT=0")
}

// gitErr runs fixture Git and returns its trimmed stdout and failure.
func gitErr(cwd string, args ...string) (string, error) {
	command := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
	command.Dir = cwd
	command.Env = gitEnv()
	out, err := command.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return strings.TrimSpace(string(out)), fmt.Errorf("%w: %s", err, exit.Stderr)
		}
	}
	return strings.TrimSpace(string(out)), err
}

// git is DSH's harness `git`: trimmed stdout, failing the test on error.
func git(t *testing.T, cwd string, args ...string) string {
	t.Helper()
	out, err := gitErr(cwd, args...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

// exitCode is the exit status of a failed fixture command (-1 otherwise).
func exitCode(err error) int {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return -1
}

func requireTools(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		testenv.SkipDependency(t, "git", err)
	}
	// Directory allocation runs the configured Node executable, as in DSH.
	if _, err := exec.LookPath("node"); err != nil {
		testenv.SkipDependency(t, "node", err)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// repository creates a repository with one commit under parent ("" is the
// temporary directory), removed after the test.
func repository(t *testing.T, parent string) string {
	t.Helper()
	requireTools(t)
	if parent == "" {
		parent = os.TempDir()
	}
	dir, err := os.MkdirTemp(parent, "dsh-worktree-")
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path, err := filepath.EvalSymlinks(dir)
	must(t, err)
	git(t, path, "init", "-b", "main")
	git(t, path, "config", "core.autocrlf", "false")
	git(t, path, "config", "user.name", "Worktree fixture")
	git(t, path, "config", "user.email", "worktree@example.invalid")
	git(t, path, "config", "commit.gpgSign", "false")
	must(t, os.WriteFile(filepath.Join(path, "tracked.txt"), []byte("initial\n"), 0o644))
	git(t, path, "add", "tracked.txt")
	git(t, path, "commit", "-m", "initial")
	return path
}

func contents(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	must(t, err)
	return string(data)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// filterCommand creates a filter whose file marker and transformed output
// reveal its execution; processFilter fails the process-filter handshake
// instead of transforming stdin. DSH writes a Node script; a shell script
// has the same effects.
func filterCommand(t *testing.T, root string, processFilter bool) (command, marker string) {
	t.Helper()
	script := filepath.Join(root, "filter.sh")
	marker = filepath.Join(root, "filter-executed")
	body := "printf 'executed\\n' >> " + shellQuote(marker) + "\n"
	if processFilter {
		body += "exit 1\n"
	} else {
		body += "printf 'filtered\\n'\ncat\n"
	}
	must(t, os.WriteFile(script, []byte(body), 0o644))
	return "sh " + shellQuote(script), marker
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(filepath.ToSlash(value), "'", `'\''`) + "'"
}

// unusedSandbox is DSH `UnusedSandbox`: unconfined fixtures must never
// accidentally exercise the confined branch.
type unusedSandbox struct{}

func (unusedSandbox) Confine(context.Context, []string, sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
	return sandbox.ConfinedArgv{}, errors.New("unexpected confinement in a danger-full-access fixture")
}

// spySandbox records every confinement (DSH `vi.spyOn(ctx.sandbox, 'confine')`).
type spySandbox struct {
	inner sandbox.SandboxProvider
	mu    sync.Mutex
	calls []sandbox.SandboxPolicy
	// fail, when set, refuses every confinement (DSH `mockRejectedValue`).
	fail error
}

func (s *spySandbox) Confine(c context.Context, argv []string, policy sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
	s.mu.Lock()
	s.calls = append(s.calls, policy)
	fail := s.fail
	s.mu.Unlock()
	if fail != nil {
		return sandbox.ConfinedArgv{}, fail
	}
	return s.inner.Confine(c, argv, policy)
}

// record clears the recorded calls and starts recording anew.
func (s *spySandbox) record() {
	s.mu.Lock()
	s.calls = nil
	s.mu.Unlock()
}

func (s *spySandbox) recorded() []sandbox.SandboxPolicy {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sandbox.SandboxPolicy{}, s.calls...)
}

type providerPlugin struct {
	name     string
	provider sandbox.SandboxProvider
}

func (p providerPlugin) Name() string { return p.name }

func (p providerPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(sandbox.Key, p.provider)
	return err
}

// hookedFS is the local filesystem with observable `lstat` and `resolve`
// (DSH's `vi.spyOn(ctx.fs, …)` that calls through).
type hookedFS struct {
	dshfs.FileSystem
	mu      sync.Mutex
	lstat   func(path string, found *dshfs.FsPathInfo)
	resolve func(path string, target dshfs.FsTarget)
}

func (h *hookedFS) Lstat(c context.Context, path string, opts dshfs.ResolveOptions) (*dshfs.FsPathInfo, error) {
	found, err := h.FileSystem.Lstat(c, path, opts)
	h.mu.Lock()
	hook := h.lstat
	h.mu.Unlock()
	if hook != nil && err == nil {
		hook(path, found)
	}
	return found, err
}

func (h *hookedFS) Resolve(c context.Context, path string, opts dshfs.ResolveOptions) (dshfs.FsTarget, error) {
	target, err := h.FileSystem.Resolve(c, path, opts)
	h.mu.Lock()
	hook := h.resolve
	h.mu.Unlock()
	if hook != nil && err == nil {
		hook(path, target)
	}
	return target, err
}

func (h *hookedFS) onLstat(hook func(path string, found *dshfs.FsPathInfo)) {
	h.mu.Lock()
	h.lstat = hook
	h.mu.Unlock()
}

func (h *hookedFS) onResolve(hook func(path string, target dshfs.FsTarget)) {
	h.mu.Lock()
	h.resolve = hook
	h.mu.Unlock()
}

type fsPlugin struct {
	cwd string
	fs  **hookedFS
}

func (fsPlugin) Name() string { return "LocalFileSystem" }

func (p fsPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	local, err := fslocal.NewLocalFileSystem(ctx, fslocal.Config{Cwd: p.cwd, DiffBasisMaxBytes: fslocal.DefaultDiffBasisMaxBytes})
	if err != nil {
		return err
	}
	*p.fs = &hookedFS{FileSystem: local}
	_, err = ctx.Provide(dshfs.Key, dshfs.FileSystem(*p.fs))
	return err
}

// hookedRuntime is the local subprocess runtime with a replaceable
// `resolveExecutable` and counted spawns.
type hookedRuntime struct {
	subprocess.Runtime
	mu      sync.Mutex
	resolve func(c context.Context, command string, env map[string]string, next func() (string, error)) (string, error)
	spawn   func(handle subprocess.Handle) subprocess.Handle
	spawned int
}

func (h *hookedRuntime) ResolveExecutable(c context.Context, command string, env map[string]string) (string, error) {
	h.mu.Lock()
	hook := h.resolve
	h.mu.Unlock()
	next := func() (string, error) { return h.Runtime.ResolveExecutable(c, command, env) }
	if hook != nil {
		return hook(c, command, env, next)
	}
	return next()
}

func (h *hookedRuntime) Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	h.mu.Lock()
	h.spawned++
	wrap := h.spawn
	h.mu.Unlock()
	handle, err := h.Runtime.Spawn(spec)
	if err == nil && wrap != nil {
		handle = wrap(handle)
	}
	return handle, err
}

func (h *hookedRuntime) onResolve(hook func(c context.Context, command string, env map[string]string, next func() (string, error)) (string, error)) {
	h.mu.Lock()
	h.resolve = hook
	h.mu.Unlock()
}

func (h *hookedRuntime) spawns() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.spawned
}

type runtimePlugin struct{ runtime **hookedRuntime }

func (runtimePlugin) Name() string { return "LocalSubprocessRuntime" }

func (p runtimePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	local := subprocesslocal.NewLocalSubprocessRuntime(ctx)
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{func() { _ = local.DisposeManagedProcesses() }}
	}); err != nil {
		return err
	}
	*p.runtime = &hookedRuntime{Runtime: local}
	_, err := ctx.Provide(subprocess.Key, subprocess.Runtime(*p.runtime))
	return err
}

// mount loads one plugin, failing the test when it does not activate.
func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := mountErr(root, plugin, config)
	if err != nil {
		t.Fatal(err)
	}
	return fiber
}

func mountErr(root cordis.Context, plugin cordis.Plugin, config cordis.Value) (*cordis.Fiber, error) {
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	return fiber, err
}

// world is one harness composition.
type world struct {
	t           *testing.T
	root        cordis.Context
	worktrees   *WorktreeService
	fiber       *cordis.Fiber
	agents      *coreagent.AgentRegistry
	directories *workingdirectory.WorkingDirectoryService
	policy      *sandboxpolicy.SandboxPolicyService
	sandbox     *spySandbox
	fs          *hookedFS
	subprocess  *hookedRuntime
}

// base mounts every service the worktree service injects, without it.
func base(t *testing.T, root string, mode string) *world {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	w := &world{t: t, root: ctx}
	mount(t, ctx, session.Plugin{}, nil)
	mount(t, ctx, sessionprojection.Plugin{}, nil)
	agents, err := agenttest.Mount(ctx)
	must(t, err)
	w.agents = agents
	mount(t, ctx, &systemprompt.Plugin{}, nil)
	mount(t, ctx, fsPlugin{cwd: root, fs: &w.fs}, nil)
	mount(t, ctx, runtimePlugin{runtime: &w.subprocess}, nil)
	if mode == "danger-full-access" {
		mount(t, ctx, providerPlugin{name: "UnusedSandbox", provider: unusedSandbox{}}, nil)
	} else {
		probe := cordis.Root()
		t.Cleanup(func() { _ = probe.DisposeAll() })
		mount(t, probe, &sandboxlocal.Plugin{}, nil)
		local, _ := cordis.Get(probe, sandbox.Key)
		w.sandbox = &spySandbox{inner: local}
		mount(t, ctx, providerPlugin{name: "LocalSandboxProvider", provider: w.sandbox}, nil)
	}
	mount(t, ctx, &sandboxpolicy.Plugin{}, map[string]any{"mode": mode, "workspaceRoot": root})
	mount(t, ctx, &workingdirectory.Plugin{}, nil)
	w.directories, _ = cordis.Get(ctx, workingdirectory.Key)
	w.policy, _ = cordis.Get(ctx, sandboxpolicy.Key)
	return w
}

// harness is DSH `harness(root, config, mode)`; mode "" is danger-full-access.
func harness(t *testing.T, root string, config map[string]any, mode string) *world {
	t.Helper()
	if mode == "" {
		mode = "danger-full-access"
	}
	w := base(t, root, mode)
	var value any
	if config != nil {
		value = config
	}
	w.fiber = mount(t, w.root, &Plugin{}, value)
	w.worktrees, _ = cordis.Get(w.root, Key)
	return w
}

// agentStub is the harness Agent.
type agentStub = agenttest.Stub

// scopePlugin is DSH's `ctx.plugin(() => {})`: an empty fiber an Agent owns.
type scopePlugin struct{}

func (*scopePlugin) Name() string { return "agent-scope" }

func (*scopePlugin) Activate(cordis.Context, cordis.Value) error { return nil }

// stubAgent is an Agent whose standalone Session was opened in cwd.
func (w *world) stubAgent(cwd, name string) *agenttest.Stub {
	w.t.Helper()
	scope, _ := mount(w.t, w.root, &scopePlugin{}, nil).Context()
	s, err := session.NewSession(session.SessionID(name), nil, &session.SessionHeader{
		Version: session.SessionFormatVersion, ID: session.SessionID(name), Cwd: cwd,
	}, nil, nil)
	must(w.t, err)
	return agenttest.WithSession(scope, s)
}

// testAgent registers a stub Agent; name "" is `worktree-test`. Go
// registration returns after the creation listeners, so it is also DSH
// `announcedAgent`.
func (w *world) testAgent(cwd string, name ...string) *agenttest.Stub {
	w.t.Helper()
	id := "worktree-test"
	if len(name) > 0 {
		id = name[0]
	}
	agent := w.stubAgent(cwd, id)
	_, err := w.agents.Register(w.root, agent)
	must(w.t, err)
	return agent
}

func (w *world) cwd(agent coreagent.Agent) string {
	return w.directories.Get(agent.Session())
}

func (w *world) resolvePolicy(agent coreagent.Agent) sandbox.SandboxExecutionPolicy {
	w.t.Helper()
	policy, err := w.policy.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: agent.Session()})
	must(w.t, err)
	return policy
}

func (w *world) create(agent coreagent.Agent, request CreateWorktreeRequest) (CreatedWorktree, error) {
	return w.worktrees.Create(agent, request, context.Background(), nil)
}

func (w *world) mustCreate(agent coreagent.Agent, request CreateWorktreeRequest) CreatedWorktree {
	w.t.Helper()
	created, err := w.create(agent, request)
	must(w.t, err)
	return created
}

func (w *world) restore(agent coreagent.Agent, request CreatedWorktree) (RestoredWorktree, error) {
	return w.worktrees.Restore(agent, RestoreWorktreeRequest(request), context.Background(), nil)
}

func named(name string) CreateWorktreeRequest { return CreateWorktreeRequest{Name: &name} }

func ptr[T any](value T) *T { return &value }

// wantCode asserts a WorktreeError with code whose message contains part.
func wantCode(t *testing.T, err error, code WorktreeErrorCode, part string) {
	t.Helper()
	if !IsWorktreeError(err, code) {
		t.Fatalf("want %s, got %v", code, err)
	}
	if part != "" && !strings.Contains(err.Error(), part) {
		t.Fatalf("message %q lacks %q", err.Error(), part)
	}
}
