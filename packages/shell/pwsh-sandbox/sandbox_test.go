// Ports DSH packages/shell/pwsh-sandbox/tests/sandbox.spec.ts and
// tests/foreground-timeout.spec.ts. A recording fake `ctx.sandbox` makes
// wrapping, policy hand-off, fail-closed propagation, and fact stamping
// deterministic. Where DSH needs a real pwsh only to run the passthrough
// argv, the Go port rewrites the wrap to a POSIX runner so the case runs on
// any host; the cases that execute PowerShell itself skip without pwsh.

package pwshsandbox

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	pwshlocal "github.com/zeokeel/zeokeel/packages/shell/pwsh-local"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

var denialSignatures = []string{"access is denied", "access to the path"}

func passthrough(argv []string) sandbox.ConfinedArgv {
	return sandbox.ConfinedArgv{Argv: append([]string{}, argv...), Enforcement: "full", DenialSignatures: denialSignatures, RunnerFailureRules: []sandbox.RunnerFailureRule{}}
}

type behavior func(ctx context.Context, argv []string, policy sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error)

type confineCall struct {
	argv   []string
	policy sandbox.SandboxPolicy
}

type fakeSandbox struct {
	mu       sync.Mutex
	calls    []confineCall
	behavior behavior
}

func (f *fakeSandbox) Confine(ctx context.Context, argv []string, policy sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
	f.mu.Lock()
	f.calls = append(f.calls, confineCall{append([]string{}, argv...), policy})
	f.mu.Unlock()
	return f.behavior(ctx, argv, policy)
}

func (f *fakeSandbox) Calls() []confineCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]confineCall{}, f.calls...)
}

type providePlugin[T any] struct {
	name  string
	key   cordis.ServiceKey[T]
	value T
}

func (p providePlugin[T]) Name() string { return p.name }
func (p providePlugin[T]) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(p.key, p.value)
	return err
}

// fakeRuntime replaces ctx.subprocess.spawn (DSH throwingSubprocessRuntime /
// custom Service subclasses).
type fakeRuntime struct {
	subprocess.Runtime
	mu     sync.Mutex
	spawns int
	spawn  func(subprocess.SpawnSpec) (subprocess.Handle, error)
}

func (r *fakeRuntime) Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	r.mu.Lock()
	r.spawns++
	r.mu.Unlock()
	return r.spawn(spec)
}

func (r *fakeRuntime) count() int { r.mu.Lock(); defer r.mu.Unlock(); return r.spawns }

func mount(t *testing.T, root cordis.Context, p cordis.Plugin, cfg any) {
	t.Helper()
	fiber, err := root.Plugin(p, cfg)
	if err == nil {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", p.Name(), err)
	}
}

type env struct {
	executor *SandboxPwshExecutor
	fake     *fakeSandbox
	runtime  *fakeRuntime
	scratch  string
}

// setup mounts the fake sandbox, the policy service (workspace-write over a
// scratch root, as DSH), a subprocess runtime (the real one unless spawn is
// given), and the executor.
func setup(t *testing.T, b behavior, spawn func(subprocess.SpawnSpec) (subprocess.Handle, error), executorConfig map[string]any) env {
	t.Helper()
	if b == nil {
		b = func(_ context.Context, argv []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
			return passthrough(argv), nil
		}
	}
	scratch := t.TempDir()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, sessionprojection.Plugin{}, nil)
	fake := &fakeSandbox{behavior: b}
	mount(t, root, providePlugin[sandbox.SandboxProvider]{"FakeSandboxProvider", sandbox.Key, fake}, nil)
	mount(t, root, &sandboxpolicy.Plugin{}, map[string]any{"mode": "workspace-write", "workspaceRoot": scratch})
	var runtime *fakeRuntime
	if spawn != nil {
		runtime = &fakeRuntime{spawn: spawn}
		mount(t, root, providePlugin[subprocess.Runtime]{"FakeSubprocess", subprocess.Key, runtime}, nil)
	} else {
		mount(t, root, subprocesslocal.Plugin{}, nil)
		real, _ := cordis.Get(root, subprocess.Key)
		real.(*subprocesslocal.LocalSubprocessRuntime).Internals.SpillDir = t.TempDir()
	}
	cfg := map[string]any{"graceMs": 200}
	for k, v := range executorConfig {
		cfg[k] = v
	}
	p := &Plugin{}
	mount(t, root, p, cfg)
	return env{p.Executor, fake, runtime, scratch}
}

func (e env) resolve(t *testing.T, r shell.ShellExecRequest) shell.ShellExecSpec {
	t.Helper()
	spec, err := e.executor.Resolve(r)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func (e env) run(t *testing.T, r shell.ShellExecRequest) (shell.ShellRunResult, error) {
	t.Helper()
	ex, err := e.executor.Execute(e.resolve(t, r))
	if err != nil {
		return shell.ShellRunResult{}, err
	}
	return ex.Result()
}

func (e env) start(t *testing.T, r shell.ShellExecRequest) shell.ShellExecution {
	t.Helper()
	r.OnExpiry = shell.ExpiryNone
	ex, err := e.executor.Execute(e.resolve(t, r))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ex.Kill(); <-ex.Done() })
	return ex
}

type spawnError struct {
	message string
	facts   sandbox.SpawnFacts
}

func (e *spawnError) Error() string                  { return e.message }
func (e *spawnError) SpawnFacts() sandbox.SpawnFacts { return e.facts }

func throwing(err error) func(subprocess.SpawnSpec) (subprocess.Handle, error) {
	return func(subprocess.SpawnSpec) (subprocess.Handle, error) { return nil, err }
}

func isUnavailable(err error) bool {
	var target *sandbox.SandboxUnavailableError
	return errors.As(err, &target)
}

func code(err error) string { c, _ := dsherror.CodeOf(err); return c }

var RO = &sandbox.SandboxExecutionPolicy{Mode: "read-only", WorkspaceRoot: "/ws"}

// --- helpers (pure)

func ip(v int) *int { return &v }

func TestIsRunnerSpawnFailure(t *testing.T) {
	workdir := t.TempDir()
	sh, _ := exec.LookPath("sh")
	for _, runner := range []string{sh, "node", "./sandbox-runner"} {
		for _, facts := range []sandbox.SpawnFacts{
			{Code: "ENOENT", Syscall: "spawn " + runner, Path: runner, HasPath: true},
			{Code: "EACCES", Syscall: "spawn " + runner, Path: runner, HasPath: true},
			{Code: "ENOENT", Syscall: "spawn", Path: runner, HasPath: true},
			{Code: "ENOENT", Syscall: "spawn " + runner},
		} {
			if !IsRunnerSpawnFailure(&spawnError{"x", facts}, runner, workdir) {
				t.Errorf("%s %+v", runner, facts)
			}
		}
	}
	file := filepath.Join(workdir, "a-file")
	os.WriteFile(file, []byte("x"), 0o644)
	for _, c := range []struct {
		err     error
		runner  string
		workdir string
	}{
		{&spawnError{"x", sandbox.SpawnFacts{Code: "ENOENT", Syscall: "spawn", Path: "other", HasPath: true}}, "node", workdir},
		{&spawnError{"x", sandbox.SpawnFacts{Code: "ENOENT", Syscall: "spawn other", Path: "node", HasPath: true}}, "node", workdir},
		{&spawnError{"x", sandbox.SpawnFacts{Code: "EMFILE", Syscall: "spawn", Path: "node", HasPath: true}}, "node", workdir},
		{&spawnError{"x", sandbox.SpawnFacts{Code: "ENOENT", Path: "node", HasPath: true}}, "node", workdir},
		{&spawnError{"x", sandbox.SpawnFacts{Code: "ENOENT", Syscall: "spawn"}}, "node", filepath.Join(workdir, "missing")},
		{&spawnError{"x", sandbox.SpawnFacts{Code: "ENOENT", Syscall: "spawn"}}, "", workdir},
		{errors.New("boom"), "node", workdir},
		{nil, "node", workdir},
		{&spawnError{"x", sandbox.SpawnFacts{Code: "ENOENT", Syscall: "spawn", Path: "node", HasPath: true}}, "node", file},
	} {
		if IsRunnerSpawnFailure(c.err, c.runner, c.workdir) {
			t.Errorf("%v %q %q", c.err, c.runner, c.workdir)
		}
	}
}

func TestClassifyRunnerFailure(t *testing.T) {
	rules := []sandbox.RunnerFailureRule{{AllowedExitCodes: []int{127}, FatalSignatures: []string{"fake-runner: "}, InformationalLines: []string{"fake-runner: partial enforcement"}}}
	if got := ClassifyRunnerFailure(ip(127), "fake-runner: partial enforcement\nfake-runner: profile refused\n", rules); got == nil || got.Detail != "fake-runner: profile refused" {
		t.Fatal(got)
	}
	for _, c := range []struct {
		exit   *int
		stderr string
		rules  []sandbox.RunnerFailureRule
	}{
		{ip(0), "fake-runner: x", rules}, {nil, "fake-runner: x", rules}, {ip(1), "fake-runner: x", rules},
		{ip(127), "clean output", rules}, {ip(127), "fake-runner: x", []sandbox.RunnerFailureRule{{FatalSignatures: []string{"  "}}}},
	} {
		if got := ClassifyRunnerFailure(c.exit, c.stderr, c.rules); got != nil {
			t.Errorf("%q: %+v", c.stderr, got)
		}
	}
	acl := []sandbox.RunnerFailureRule{{AllowedExitCodes: []int{127}, FatalSignatures: []string{"windows-acl-run: "}}}
	if ClassifyRunnerFailure(ip(3), "windows-acl-run: something the command printed", acl) != nil {
		t.Fatal("non-127 exit classified")
	}
	if got := ClassifyRunnerFailure(ip(127), "windows-acl-run: missing --workspace", acl); got == nil || got.Detail != "windows-acl-run: missing --workspace" {
		t.Fatal(got)
	}
}

func TestMatchesSignature(t *testing.T) {
	if !MatchesSignature(ip(1), "Access to the path is denied.", []string{"access to the path"}) ||
		!MatchesSignature(ip(1), "ACCESS IS DENIED.", []string{"access is denied"}) ||
		MatchesSignature(ip(1), "clean", []string{"access is denied"}) ||
		MatchesSignature(ip(0), "access is denied", []string{"access is denied"}) ||
		MatchesSignature(nil, "access is denied", []string{"access is denied"}) {
		t.Fatal("matchesSignature dialect")
	}
}

// --- asynchronous confinement

type emptyReader struct{}

func (emptyReader) ReadFromByte(int64) subprocess.OutputRead { return subprocess.OutputRead{} }

type pendingHandle struct {
	done    chan struct{}
	outcome subprocess.Outcome
	err     error
}

func (*pendingHandle) Stdin() io.WriteCloser       { return nil }
func (*pendingHandle) Stdout() io.ReadCloser       { return nil }
func (*pendingHandle) Stderr() io.ReadCloser       { return nil }
func (*pendingHandle) Control() io.ReadWriteCloser { return nil }
func (*pendingHandle) Collected() subprocess.CollectedOutputs {
	return subprocess.CollectedOutputs{Stdout: emptyReader{}, Stderr: emptyReader{}}
}
func (h *pendingHandle) Done() (subprocess.Outcome, error)       { <-h.done; return h.outcome, h.err }
func (h *pendingHandle) Settled() <-chan struct{}                { return h.done }
func (*pendingHandle) Terminate()                                {}
func (*pendingHandle) WaitForExit(context.Context) (bool, error) { return true, nil }

func nodeWrap(_ context.Context, _ []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
	return passthrough([]string{"node"}), nil
}

func TestReportsCallerCancellationWhenAFailedLaunchResultIsReadAfterAbort(t *testing.T) {
	failure := &spawnError{"launch refused", sandbox.SpawnFacts{Code: "ENOENT", Syscall: "spawn node", Path: "node", HasPath: true}}
	e := setup(t, nodeWrap, throwing(failure), nil)
	signal, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("caller abandoned the failed launch")
	ex, err := e.executor.Execute(e.resolve(t, shell.ShellExecRequest{Command: "Write-Output ready", Signal: signal}))
	if err != nil {
		t.Fatal(err)
	}
	<-ex.Done()
	cancel(reason)
	if _, err := ex.Result(); err != reason {
		t.Fatal(err)
	}
}

func TestReportsSynchronousSpawnErrorsThroughThePreparedHandleResult(t *testing.T) {
	attributable := &spawnError{"sync-enoent-start", sandbox.SpawnFacts{Code: "ENOENT", Syscall: "spawn node", Path: "node", HasPath: true}}
	closed := setup(t, func(context.Context, []string, sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		return sandbox.ConfinedArgv{Argv: []string{"node", "--", "pwsh"}, Enforcement: "full", DenialSignatures: []string{}, RunnerFailureRules: []sandbox.RunnerFailureRule{{FatalSignatures: []string{"fake-runner: "}}}}, nil
	}, throwing(attributable), nil)
	if _, err := closed.run(t, shell.ShellExecRequest{Command: "echo never", SandboxPolicy: RO}); !isUnavailable(err) {
		t.Fatal(err)
	}
	contained := closed.start(t, shell.ShellExecRequest{Command: "echo never", SandboxPolicy: RO})
	<-contained.Done()
	if contained.Status() != shell.StatusKilled {
		t.Fatal(contained.Status())
	}
	if _, err := contained.Result(); !isUnavailable(err) {
		t.Fatal(err)
	}
	foreign := &spawnError{"sync-emfile-start", sandbox.SpawnFacts{Code: "EMFILE", Syscall: "spawn", Path: "node", HasPath: true}}
	passed := setup(t, nil, throwing(foreign), nil)
	if _, err := passed.run(t, shell.ShellExecRequest{Command: "echo never", SandboxPolicy: RO}); err != foreign {
		t.Fatal(err)
	}
	background := passed.start(t, shell.ShellExecRequest{Command: "echo never", SandboxPolicy: RO})
	<-background.Done()
	if _, err := background.Result(); err != foreign || background.Status() != shell.StatusKilled {
		t.Fatal(err)
	}
}

func TestPreservesCancellationWhenAPendingSubprocessLaunchLaterRejects(t *testing.T) {
	handle := &pendingHandle{done: make(chan struct{})}
	entered := make(chan context.Context, 1)
	e := setup(t, nodeWrap, func(spec subprocess.SpawnSpec) (subprocess.Handle, error) { entered <- spec.Signal; return handle, nil }, nil)
	signal, cancel := context.WithCancelCause(context.Background())
	ex, err := e.executor.Execute(e.resolve(t, shell.ShellExecRequest{Command: "Write-Output ready", Signal: signal}))
	if err != nil {
		t.Fatal(err)
	}
	spawnSignal := <-entered
	cancel(errors.New("caller cancelled pending launch"))
	<-spawnSignal.Done() // DSH AbortSignal.any propagates synchronously
	handle.err = &spawnError{"launch refused", sandbox.SpawnFacts{Code: "ENOENT", Syscall: "spawn node", Path: "node", HasPath: true}}
	close(handle.done)
	if result, err := ex.Result(); err != nil || !result.Aborted || result.TimedOut {
		t.Fatalf("%+v %v", result, err)
	}
}

func TestCancelsBeforeALateConfinementReplyCanSpawn(t *testing.T) {
	for _, onExpiry := range []string{shell.ExpiryKill, shell.ExpiryNone} {
		t.Run(onExpiry, func(t *testing.T) {
			entered := make(chan context.Context, 1)
			response := make(chan struct{})
			e := setup(t, func(ctx context.Context, _ []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
				entered <- ctx
				<-response
				return passthrough([]string{"pwsh"}), nil
			}, throwing(errors.New("unexpected process allocation")), nil)
			signal, cancel := context.WithCancelCause(context.Background())
			reason := errors.New("cancel pending confinement")
			pending := make(chan error, 1)
			go func() {
				_, err := e.executor.Execute(e.resolve(t, shell.ShellExecRequest{OnExpiry: onExpiry, Command: "Write-Output ready", Signal: signal}))
				pending <- err
			}()
			prep := <-entered
			cancel(reason)
			<-prep.Done()
			close(response)
			if err := <-pending; err != reason {
				t.Fatal(err)
			}
			if e.runtime.count() != 0 {
				t.Fatal("spawned")
			}
		})
	}
}

// --- executor (runner rewrites run on any POSIX host)

func TestWrapsTheExactPwshArgvWithThePerCallPolicy(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	e := setup(t, func(context.Context, []string, sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		// The fake runner stands in for pwsh: the wrap's argv is what spawns.
		return sandbox.ConfinedArgv{Argv: []string{sh, "-c", "exit 0"}, Enforcement: "full", DenialSignatures: denialSignatures, RunnerFailureRules: []sandbox.RunnerFailureRule{}}, nil
	}, nil, map[string]any{"pwshPath": "/opt/microsoft/powershell/7/pwsh"})
	result, err := e.run(t, shell.ShellExecRequest{Command: "echo wrapped", SandboxPolicy: RO})
	if err != nil || *result.ExitCode != 0 {
		t.Fatalf("%+v %v", result, err)
	}
	calls := e.fake.Calls()
	if len(calls) != 1 || !reflect.DeepEqual(calls[0].policy, *RO) {
		t.Fatalf("%+v", calls)
	}
	argv := calls[0].argv
	want := []string{"/opt/microsoft/powershell/7/pwsh", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", pwshlocal.ENCODING_PREAMBLE + "echo wrapped"}
	if !reflect.DeepEqual(argv, want) {
		t.Fatalf("%q", argv)
	}
	if !reflect.DeepEqual(result.Sandbox, &shell.ShellSandboxInfo{Mode: "read-only", Enforcement: "full"}) {
		t.Fatalf("%+v", *result.Sandbox)
	}
}

func TestAdvertisesTheDeploymentDefaultAndStampsTheDeploymentPolicy(t *testing.T) {
	e := setup(t, nil, nil, nil)
	if e.executor.SandboxMode() != "workspace-write" {
		t.Fatal(e.executor.SandboxMode())
	}
	if got := e.resolve(t, shell.ShellExecRequest{Command: "echo fallback"}).SandboxPolicy; got.Mode != "workspace-write" || got.WorkspaceRoot != e.scratch {
		t.Fatalf("%+v", got)
	}
}

func TestAnAbortedCallerSignalOutranksRunnerSpawnAttribution(t *testing.T) {
	e := setup(t, func(context.Context, []string, sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		return sandbox.ConfinedArgv{Argv: []string{"definitely-not-a-real-runner", "--", "pwsh"}, Enforcement: "full", DenialSignatures: []string{}, RunnerFailureRules: []sandbox.RunnerFailureRule{}}, nil
	}, nil, nil)
	signal, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("caller-cancel"))
	if _, err := e.run(t, shell.ShellExecRequest{Command: "echo never", SandboxPolicy: RO, Signal: signal}); err == nil || err.Error() != "caller-cancel" {
		t.Fatal(err)
	}
}

func missingRunner(context.Context, []string, sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
	return sandbox.ConfinedArgv{Argv: []string{"definitely-not-a-real-runner", "--", "pwsh"}, Enforcement: "full", DenialSignatures: []string{}, RunnerFailureRules: []sandbox.RunnerFailureRule{{FatalSignatures: []string{"fake-runner: "}}}}, nil
}

func TestARunnerLaunchRefusalFailsClosed(t *testing.T) {
	e := setup(t, missingRunner, nil, nil)
	if _, err := e.run(t, shell.ShellExecRequest{Command: "echo never-runs", SandboxPolicy: RO}); !isUnavailable(err) || code(err) != sandbox.SANDBOX_UNAVAILABLE {
		t.Fatal(err)
	}
}

func TestARunnerThatRefusesAtRuntimeFailsClosed(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	e := setup(t, func(context.Context, []string, sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		return sandbox.ConfinedArgv{Argv: []string{sh, "-c", "echo 'fake-runner: profile refused' >&2; exit 127", "--"}, Enforcement: "full", DenialSignatures: []string{}, RunnerFailureRules: []sandbox.RunnerFailureRule{{FatalSignatures: []string{"fake-runner: "}}}}, nil
	}, nil, nil)
	if _, err := e.run(t, shell.ShellExecRequest{Command: "echo never-runs", SandboxPolicy: RO}); !isUnavailable(err) || !strings.Contains(err.Error(), "fake-runner: profile refused") {
		t.Fatal(err)
	}
}

func TestBackgroundProviderRejectionsWithRunnerIdentitySettleAsRunnerFailed(t *testing.T) {
	e := setup(t, missingRunner, nil, nil)
	proc := e.start(t, shell.ShellExecRequest{Command: "echo never", SandboxPolicy: RO})
	<-proc.Done()
	yes := true
	if got := proc.Sandbox(); !reflect.DeepEqual(got, &shell.ShellSandboxInfo{Mode: "read-only", Enforcement: "full", RunnerFailed: &yes}) {
		t.Fatalf("%+v", got)
	}
	if d := proc.ReadOutput().Delta; !strings.Contains(d, "subprocess failed before reporting an outcome") {
		t.Fatal(d)
	}
}

// --- cases that execute PowerShell (DSH describe.skipIf(!pwshAvailable()))

func pwshAvailable(t *testing.T) {
	t.Helper()
	path := pwshlocal.ResolvePwshPath("", nil, "")
	if exec.Command(path, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", "$true").Run() != nil {
		t.Skip("pwsh is not available on this host")
	}
}

func TestPwshBackgroundConfinedRunsStampCleanFacts(t *testing.T) {
	pwshAvailable(t)
	e := setup(t, nil, nil, nil)
	clean := e.start(t, shell.ShellExecRequest{Command: "echo background-ok", SandboxPolicy: RO})
	<-clean.Done()
	if got := clean.Sandbox(); !reflect.DeepEqual(got, &shell.ShellSandboxInfo{Mode: "read-only", Enforcement: "full"}) {
		t.Fatalf("%+v", got)
	}
}

func TestPwshDangerFullAccessBypassesConfine(t *testing.T) {
	pwshAvailable(t)
	e := setup(t, nil, nil, nil)
	result, err := e.run(t, shell.ShellExecRequest{Command: "echo full", SandboxPolicy: &sandbox.SandboxExecutionPolicy{Mode: "danger-full-access", WorkspaceRoot: "/ws"}})
	if err != nil || *result.ExitCode != 0 || len(e.fake.Calls()) != 0 || !reflect.DeepEqual(result.Sandbox, &shell.ShellSandboxInfo{Mode: "danger-full-access"}) {
		t.Fatalf("%+v %v", result, err)
	}
	proc := e.start(t, shell.ShellExecRequest{Command: "echo full-bg", SandboxPolicy: &sandbox.SandboxExecutionPolicy{Mode: "danger-full-access", WorkspaceRoot: "/ws"}})
	<-proc.Done()
	if proc.Sandbox() != nil || len(e.fake.Calls()) != 0 {
		t.Fatal(proc.Sandbox())
	}
}

// --- foreground deadline (foreground-timeout.spec.ts, real short timers)

func TestPwshPreparationDeadline(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan error, 1)
	e := setup(t, func(ctx context.Context, _ []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		entered <- struct{}{}
		if err := <-release; err != nil {
			return sandbox.ConfinedArgv{}, err
		}
		return sandbox.ConfinedArgv{Argv: []string{"fixture-runner"}, Enforcement: "full"}, nil
	}, throwing(errors.New("unexpected process allocation")), map[string]any{"timeoutMs": 100, "graceMs": 100})

	timeoutMs := 30.0
	ex, err := e.executor.Execute(e.resolve(t, shell.ShellExecRequest{Command: "fixture command", TimeoutMs: &timeoutMs}))
	<-entered
	if err != nil {
		t.Fatal(err)
	}
	result, err := ex.Result()
	want := shell.ShellRunResult{TimedOut: true, TimeoutMs: 30, Sandbox: &shell.ShellSandboxInfo{Mode: "workspace-write"}}
	if err != nil || !reflect.DeepEqual(result, want) {
		t.Fatalf("%+v %v", result, err)
	}
	release <- nil
	time.Sleep(20 * time.Millisecond)
	if e.runtime.count() != 0 {
		t.Fatal("late preparation spawned")
	}

	failure := errors.New("confinement unavailable")
	go func() { <-entered; release <- failure }()
	long := 1_000.0
	if _, err := e.executor.Execute(e.resolve(t, shell.ShellExecRequest{Command: "fixture command", TimeoutMs: &long})); err != failure {
		t.Fatal(err)
	}
}
