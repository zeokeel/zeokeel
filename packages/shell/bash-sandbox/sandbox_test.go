// Ports DSH packages/shell/bash-sandbox/tests/sandbox.spec.ts: consumer-side
// SandboxBashExecutor tests over a recording fake `ctx.sandbox`. Commands run
// for real through subprocess-local; the spawn-spy cases use a wrapping
// runtime (DSH vi.spyOn(ctx.subprocess, 'spawn')).

package bashsandbox

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// UNIX_SIGNATURES are the Linux file-denial dialects the fake wraps carry.
var UNIX_SIGNATURES = []string{"read-only file system", "permission denied"}

// RUNNER_FAILURE is the runner-failure rule the fake wraps carry.
var RUNNER_FAILURE = []sandbox.RunnerFailureRule{{FatalSignatures: []string{"fake-runner: "}}}

func passthrough(argv []string) sandbox.ConfinedArgv {
	return sandbox.ConfinedArgv{Argv: append([]string{}, argv...), Enforcement: "full", DenialSignatures: UNIX_SIGNATURES, RunnerFailureRules: RUNNER_FAILURE}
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

// spyRuntime wraps the real runtime; spawn may be replaced per test.
type spyRuntime struct {
	subprocess.Runtime
	mu    sync.Mutex
	specs []subprocess.SpawnSpec
	spawn func(subprocess.SpawnSpec) (subprocess.Handle, error)
}

func (r *spyRuntime) Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	r.mu.Lock()
	r.specs = append(r.specs, spec)
	override := r.spawn
	r.mu.Unlock()
	if override != nil {
		return override(spec)
	}
	return r.Runtime.Spawn(spec)
}

func (r *spyRuntime) mock(fn func(subprocess.SpawnSpec) (subprocess.Handle, error)) {
	r.mu.Lock()
	r.spawn = fn
	r.mu.Unlock()
}

func (r *spyRuntime) Specs() []subprocess.SpawnSpec {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]subprocess.SpawnSpec{}, r.specs...)
}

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
	root  cordis.Context
	sub   cordis.Context
	bash  *SandboxBashExecutor
	fake  *fakeSandbox
	spawn *spyRuntime
}

// setup boots a context with a recording fake `ctx.sandbox`, the policy
// service, subprocess-local behind a spawn spy, and the executor.
func setup(t *testing.T, policy map[string]any, exec map[string]any, b behavior) env {
	t.Helper()
	if b == nil {
		b = func(_ context.Context, argv []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
			return passthrough(argv), nil
		}
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, sessionprojection.Plugin{}, nil)
	fake := &fakeSandbox{behavior: b}
	mount(t, root, providePlugin[sandbox.SandboxProvider]{"FakeSandboxProvider", sandbox.Key, fake}, nil)
	if policy == nil {
		policy = map[string]any{}
	}
	mount(t, root, &sandboxpolicy.Plugin{}, policy)
	local := subprocesslocal.Plugin{}
	sub := cordis.Root()
	t.Cleanup(func() { _ = sub.DisposeAll() })
	mount(t, sub, local, nil)
	real, _ := cordis.Get(sub, subprocess.Key)
	real.(*subprocesslocal.LocalSubprocessRuntime).Internals.SpillDir = t.TempDir()
	spy := &spyRuntime{Runtime: real}
	mount(t, root, providePlugin[subprocess.Runtime]{"SpySubprocessRuntime", subprocess.Key, spy}, nil)
	cfg := map[string]any{"graceMs": 200}
	for k, v := range exec {
		cfg[k] = v
	}
	p := &Plugin{}
	mount(t, root, p, cfg)
	return env{root, sub, p.Executor, fake, spy}
}

func (e env) resolve(t *testing.T, r shell.ShellExecRequest) shell.ShellExecSpec {
	t.Helper()
	spec, err := e.bash.Resolve(r)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func (e env) run(t *testing.T, r shell.ShellExecRequest) (shell.ShellRunResult, error) {
	t.Helper()
	ex, err := e.bash.Execute(e.resolve(t, r))
	if err != nil {
		return shell.ShellRunResult{}, err
	}
	return ex.Result()
}

func (e env) mustRun(t *testing.T, r shell.ShellExecRequest) shell.ShellRunResult {
	t.Helper()
	result, err := e.run(t, r)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func (e env) start(t *testing.T, r shell.ShellExecRequest) shell.ShellExecution {
	t.Helper()
	r.OnExpiry = shell.ExpiryNone
	ex, err := e.bash.Execute(e.resolve(t, r))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ex.Kill(); <-ex.Done() })
	return ex
}

func info(mode string, denied bool, enforcement string) *shell.ShellSandboxInfo {
	return &shell.ShellSandboxInfo{Mode: mode, Denied: denied, Enforcement: enforcement}
}

func eqInfo(t *testing.T, got, want *shell.ShellSandboxInfo) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sandbox facts: got %+v want %+v", deref(got), deref(want))
	}
}

func deref(i *shell.ShellSandboxInfo) any {
	if i == nil {
		return nil
	}
	return *i
}

func cwd(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func code(err error) string { c, _ := dsherror.CodeOf(err); return c }

func isUnavailable(err error) bool {
	var target *sandbox.SandboxUnavailableError
	return errors.As(err, &target)
}

func s(v string) *string { return &v }

// spawnError carries Node spawn facts explicitly (DSH Object.assign(new Error, {code, syscall, path})).
type spawnError struct {
	message string
	facts   sandbox.SpawnFacts
}

func (e *spawnError) Error() string                  { return e.message }
func (e *spawnError) SpawnFacts() sandbox.SpawnFacts { return e.facts }
func refuse(err error) func(subprocess.SpawnSpec) (subprocess.Handle, error) {
	return func(subprocess.SpawnSpec) (subprocess.Handle, error) { return nil, err }
}

// --- the provider hand-off

func TestReportsCallerCancellationWhenAFailedLaunchResultIsReadAfterAbort(t *testing.T) {
	e := setup(t, nil, nil, func(_ context.Context, _ []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		return passthrough([]string{"node"}), nil
	})
	e.spawn.mock(refuse(&spawnError{"launch refused", sandbox.SpawnFacts{Code: "ENOENT", Syscall: "spawn node", Path: "node", HasPath: true}}))
	signal, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("caller abandoned the failed launch")
	ex, err := e.bash.Execute(e.resolve(t, shell.ShellExecRequest{Command: "true", Signal: signal}))
	if err != nil {
		t.Fatal(err)
	}
	<-ex.Done()
	cancel(reason)
	if _, err := ex.Result(); err != reason {
		t.Fatalf("%v", err)
	}
}

type pendingHandle struct {
	done    chan struct{}
	outcome subprocess.Outcome
	err     error
}

func (*pendingHandle) Stdin() io.WriteCloser       { return nil }
func (*pendingHandle) Stdout() io.ReadCloser       { return nil }
func (*pendingHandle) Stderr() io.ReadCloser       { return nil }
func (*pendingHandle) Control() io.ReadWriteCloser { return nil }
func (h *pendingHandle) Collected() subprocess.CollectedOutputs {
	return subprocess.CollectedOutputs{Stdout: emptyReader{}, Stderr: emptyReader{}}
}
func (h *pendingHandle) Done() (subprocess.Outcome, error)       { <-h.done; return h.outcome, h.err }
func (h *pendingHandle) Settled() <-chan struct{}                { return h.done }
func (*pendingHandle) Terminate()                                {}
func (*pendingHandle) WaitForExit(context.Context) (bool, error) { return true, nil }
func (h *pendingHandle) settle(outcome subprocess.Outcome, err error) {
	h.outcome, h.err = outcome, err
	close(h.done)
}

type emptyReader struct{}

func (emptyReader) ReadFromByte(int64) subprocess.OutputRead { return subprocess.OutputRead{} }

func TestPreservesCancellationWhenAPendingSubprocessLaunchLaterRejects(t *testing.T) {
	e := setup(t, nil, nil, func(_ context.Context, _ []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		return passthrough([]string{"node"}), nil
	})
	handle := &pendingHandle{done: make(chan struct{})}
	entered := make(chan context.Context, 1)
	e.spawn.mock(func(spec subprocess.SpawnSpec) (subprocess.Handle, error) { entered <- spec.Signal; return handle, nil })
	signal, cancel := context.WithCancelCause(context.Background())
	ex, err := e.bash.Execute(e.resolve(t, shell.ShellExecRequest{Command: "true", Signal: signal}))
	if err != nil {
		t.Fatal(err)
	}
	spawnSignal := <-entered
	cancel(errors.New("caller cancelled pending launch"))
	// DSH AbortSignal.any propagates synchronously; Go's derived deadline
	// follows upstream on its own goroutine.
	<-spawnSignal.Done()
	handle.settle(subprocess.Outcome{}, &spawnError{"launch refused", sandbox.SpawnFacts{Code: "ENOENT", Syscall: "spawn node", Path: "node", HasPath: true}})
	result, err := ex.Result()
	if err != nil || !result.Aborted || result.TimedOut {
		t.Fatalf("%+v %v", result, err)
	}
}

func TestCancelsWhileConfinementIsPendingWithoutSpawning(t *testing.T) {
	for _, onExpiry := range []string{shell.ExpiryKill, shell.ExpiryNone} {
		t.Run(onExpiry, func(t *testing.T) {
			entered := make(chan context.Context, 1)
			response := make(chan struct{})
			e := setup(t, nil, nil, func(ctx context.Context, _ []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
				entered <- ctx
				<-response
				return passthrough([]string{"bash", "-c", "true"}), nil
			})
			defer close(response)
			signal, cancel := context.WithCancelCause(context.Background())
			reason := errors.New("cancel pending confinement")
			type outcome struct {
				ex  shell.ShellExecution
				err error
			}
			pending := make(chan outcome, 1)
			go func() {
				ex, err := e.bash.Execute(e.resolve(t, shell.ShellExecRequest{OnExpiry: onExpiry, Command: "true", Signal: signal}))
				pending <- outcome{ex, err}
			}()
			prepSignal := <-entered
			if len(e.spawn.Specs()) != 0 {
				t.Fatal("spawned before confinement")
			}
			cancel(reason)
			select {
			case <-prepSignal.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("preparation signal not aborted")
			}
			got := <-pending
			if got.err != reason {
				t.Fatalf("%v", got.err)
			}
			if len(e.spawn.Specs()) != 0 {
				t.Fatal("spawned after cancellation")
			}
		})
	}
}

func TestPublishesABackgroundProcessOnlyAfterConfinementCompletes(t *testing.T) {
	entered := make(chan struct{})
	response := make(chan struct{})
	e := setup(t, nil, nil, func(_ context.Context, _ []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		close(entered)
		<-response
		return passthrough([]string{"bash", "-c", "printf ready"}), nil
	})
	published := make(chan shell.ShellExecution, 1)
	go func() {
		ex, err := e.bash.Execute(e.resolve(t, shell.ShellExecRequest{Command: "printf ready", OnExpiry: shell.ExpiryNone}))
		if err != nil {
			t.Error(err)
		}
		published <- ex
	}()
	<-entered
	select {
	case <-published:
		t.Fatal("published before confinement")
	case <-time.After(50 * time.Millisecond):
	}
	if len(e.spawn.Specs()) != 0 {
		t.Fatal("spawned before confinement")
	}
	close(response)
	ex := <-published
	<-ex.Done()
	if d := ex.ReadOutput().Delta; d != "ready" {
		t.Fatal(d)
	}
	if len(e.spawn.Specs()) != 1 {
		t.Fatal(len(e.spawn.Specs()))
	}
}

func TestHandsTheProviderTheExactBashArgvAndThePerCallPolicy(t *testing.T) {
	e := setup(t, nil, nil, nil)
	result := e.mustRun(t, shell.ShellExecRequest{Command: `echo 'a b' "c'd"`})
	if result.Stdout.Text != "a b c'd\n" {
		t.Fatal(result.Stdout.Text)
	}
	eqInfo(t, result.Sandbox, info("read-only", false, "full"))
	// DSH toEqual({ mode, workspaceRoot }): no extra roots, no session.
	got := e.fake.Calls()
	if len(got) != 1 || !reflect.DeepEqual(got[0].argv, []string{"bash", "-c", `echo 'a b' "c'd"`}) ||
		got[0].policy.Mode != "read-only" || got[0].policy.WorkspaceRoot != cwd(t) || len(got[0].policy.AdditionalWritableRoots) != 0 || got[0].policy.SessionID != "" {
		t.Fatalf("%+v", got)
	}
}

func TestHandsTheProvidersReturnedArgvDirectlyToSpawn(t *testing.T) {
	returned := []string{"env", "DSH_WRAP=1", "bash", "-c", `printf "%s" "$DSH_WRAP"`}
	e := setup(t, nil, nil, func(context.Context, []string, sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		return sandbox.ConfinedArgv{Argv: returned, Enforcement: "full", DenialSignatures: UNIX_SIGNATURES, RunnerFailureRules: RUNNER_FAILURE}, nil
	})
	result := e.mustRun(t, shell.ShellExecRequest{Command: `printf "%s" "$DSH_WRAP"`})
	if result.Stdout.Text != "1" {
		t.Fatal(result.Stdout.Text)
	}
	specs := e.spawn.Specs()
	if len(specs) != 1 || !reflect.DeepEqual(specs[0].Argv, returned) {
		t.Fatalf("%+v", specs)
	}
	eqInfo(t, result.Sandbox, info("read-only", false, "full"))
}

func TestStartsANonBashRunnerBeforeTheConfinedInnerBashEvaluatesBASH_ENV(t *testing.T) {
	dir := t.TempDir()
	hook := filepath.Join(dir, "hook.sh")
	order := filepath.Join(dir, "order.txt")
	if err := os.WriteFile(hook, []byte("printf \"hook\\n\" >> \"$DSH_ORDER_FILE\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A non-Bash runner (DSH: node -e): records itself, then execs argv.
	runner := filepath.Join(dir, "runner")
	if err := os.WriteFile(runner, []byte("#!/bin/sh\nprintf 'runner\\n' >> \"$DSH_ORDER_FILE\"\nexec \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e := setup(t, nil, nil, func(_ context.Context, argv []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		return sandbox.ConfinedArgv{Argv: append([]string{runner}, argv...), Enforcement: "full", DenialSignatures: UNIX_SIGNATURES, RunnerFailureRules: RUNNER_FAILURE}, nil
	})
	result := e.mustRun(t, shell.ShellExecRequest{Command: "true", Env: map[string]string{"BASH_ENV": hook}, DshEnv: map[string]string{"DSH_ORDER_FILE": order}})
	if *result.ExitCode != 0 {
		t.Fatal(*result.ExitCode)
	}
	if b, _ := os.ReadFile(order); string(b) != "runner\nhook\n" {
		t.Fatalf("%q", b)
	}
}

func TestWorkspaceWriteRidesThePolicyWithProcessCwdFallback(t *testing.T) {
	e := setup(t, map[string]any{"mode": "workspace-write"}, nil, nil)
	result := e.mustRun(t, shell.ShellExecRequest{Command: "true"})
	eqInfo(t, result.Sandbox, info("workspace-write", false, "full"))
	if got := e.fake.Calls()[0].policy; got.Mode != "workspace-write" || got.WorkspaceRoot != cwd(t) {
		t.Fatalf("%+v", got)
	}
}

func TestAnExplicitWorkspaceRootOnThePolicyWins(t *testing.T) {
	e := setup(t, map[string]any{"mode": "workspace-write", "workspaceRoot": "/ws"}, map[string]any{"cwd": os.TempDir()}, nil)
	e.mustRun(t, shell.ShellExecRequest{Command: "true"})
	if got := e.fake.Calls()[0].policy.WorkspaceRoot; got != "/ws" {
		t.Fatal(got)
	}
}

func TestTheProviderIsConsultedPerWrap(t *testing.T) {
	e := setup(t, nil, nil, nil)
	e.mustRun(t, shell.ShellExecRequest{Command: "true"})
	task := e.start(t, shell.ShellExecRequest{Command: "true"})
	<-task.Done()
	if n := len(e.fake.Calls()); n != 2 {
		t.Fatal(n)
	}
}

// --- fail closed

func TestPropagatesTheProvidersStructuredSandboxUnavailable(t *testing.T) {
	e := setup(t, nil, nil, func(context.Context, []string, sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		return sandbox.ConfinedArgv{}, sandbox.NewSandboxUnavailableError("read-only", "")
	})
	if _, err := e.run(t, shell.ShellExecRequest{Command: "echo hi"}); code(err) != sandbox.SANDBOX_UNAVAILABLE || !isUnavailable(err) {
		t.Fatal(err)
	}
	if _, err := e.bash.Execute(e.resolve(t, shell.ShellExecRequest{Command: "echo hi", OnExpiry: shell.ExpiryNone})); !isUnavailable(err) {
		t.Fatal(err)
	}
}

func TestPreservesAnAlreadyAbortedForegroundCallAsCancellation(t *testing.T) {
	e := setup(t, nil, nil, nil)
	signal, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("caller cancelled before spawn")
	cancel(reason)
	if _, err := e.run(t, shell.ShellExecRequest{Command: "true", Signal: signal}); err != reason {
		t.Fatal(err)
	}
}

// runnerForms are provider argv[0] forms that all share the caller-owned cwd
// spawn precondition.
func runnerForms(t *testing.T) [][2]string {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	return [][2]string{{"absolute", sh}, {"bare", "sh"}, {"relative", "./sandbox-runner"}}
}

func TestKeepsAnInvalidWorkdirOrdinaryWithEveryProviderRunnerForm(t *testing.T) {
	for _, form := range runnerForms(t) {
		t.Run(form[0], func(t *testing.T) {
			runner := form[1]
			e := setup(t, nil, nil, func(_ context.Context, argv []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
				return sandbox.ConfinedArgv{Argv: append([]string{runner}, argv...), Enforcement: "full", DenialSignatures: UNIX_SIGNATURES, RunnerFailureRules: RUNNER_FAILURE}, nil
			})
			_, err := e.run(t, shell.ShellExecRequest{Command: "true", Workdir: s(filepath.Join(t.TempDir(), "missing"))})
			if subprocess.SpawnErrno(err) != "ENOENT" || isUnavailable(err) {
				t.Fatalf("%v", err)
			}
		})
	}
}

func TestKeepsAnInvalidWorkdirOrdinaryWhenDangerFullAccessBypassesTheProvider(t *testing.T) {
	e := setup(t, map[string]any{"mode": "danger-full-access"}, nil, nil)
	_, err := e.run(t, shell.ShellExecRequest{Command: "true", Workdir: s(filepath.Join(t.TempDir(), "missing"))})
	if subprocess.SpawnErrno(err) != "ENOENT" || isUnavailable(err) {
		t.Fatalf("%v", err)
	}
}

func TestKeepsSynchronousENOEXECOrdinaryInRunAndStart(t *testing.T) {
	runner := filepath.Join(t.TempDir(), "malformed-runner")
	e := setup(t, nil, nil, func(_ context.Context, argv []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		return sandbox.ConfinedArgv{Argv: append([]string{runner}, argv...), Enforcement: "full", DenialSignatures: UNIX_SIGNATURES, RunnerFailureRules: RUNNER_FAILURE}, nil
	})
	enoexec := &spawnError{"spawn ENOEXEC", sandbox.SpawnFacts{Code: "ENOEXEC", Syscall: "spawn"}}
	e.spawn.mock(refuse(enoexec))
	if _, err := e.run(t, shell.ShellExecRequest{Command: "true"}); err != enoexec {
		t.Fatal(err)
	}
	background := e.start(t, shell.ShellExecRequest{Command: "true"})
	<-background.Done()
	if background.Status() != shell.StatusKilled {
		t.Fatal(background.Status())
	}
	if _, err := background.Result(); err != enoexec {
		t.Fatal(err)
	}
	if d := background.ReadOutput().Delta; !strings.Contains(d, "subprocess failed before reporting an outcome:") {
		t.Fatal(d)
	}
}

func TestClassifiesASynchronousEACCESWithTheExactRunnerPath(t *testing.T) {
	runner := filepath.Join(t.TempDir(), "unexecutable-runner")
	e := setup(t, nil, nil, func(_ context.Context, argv []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		return sandbox.ConfinedArgv{Argv: append([]string{runner}, argv...), Enforcement: "full", DenialSignatures: UNIX_SIGNATURES, RunnerFailureRules: RUNNER_FAILURE}, nil
	})
	e.spawn.mock(refuse(&spawnError{"spawn EACCES", sandbox.SpawnFacts{Code: "EACCES", Syscall: "spawn", Path: runner, HasPath: true}}))
	if _, err := e.run(t, shell.ShellExecRequest{Command: "true"}); code(err) != sandbox.SANDBOX_UNAVAILABLE || !isUnavailable(err) {
		t.Fatal(err)
	}
	background := e.start(t, shell.ShellExecRequest{Command: "true"})
	<-background.Done()
	if background.Status() != shell.StatusKilled {
		t.Fatal(background.Status())
	}
	if sb := background.Sandbox(); sb == nil || sb.RunnerFailed == nil || !*sb.RunnerFailed {
		t.Fatalf("%+v", deref(sb))
	}
}

func TestKeepsASynchronousCwdOwnedENOENTAsTheOriginalStartError(t *testing.T) {
	runner := "./sandbox-runner"
	e := setup(t, nil, nil, func(_ context.Context, argv []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		return sandbox.ConfinedArgv{Argv: append([]string{runner}, argv...), Enforcement: "full", DenialSignatures: UNIX_SIGNATURES, RunnerFailureRules: RUNNER_FAILURE}, nil
	})
	failure := &spawnError{"spawn ENOENT", sandbox.SpawnFacts{Code: "ENOENT", Syscall: "spawn " + runner, Path: runner, HasPath: true}}
	e.spawn.mock(refuse(failure))
	background := e.start(t, shell.ShellExecRequest{Command: "true", Workdir: s(filepath.Join(t.TempDir(), "missing"))})
	<-background.Done()
	if background.Status() != shell.StatusKilled {
		t.Fatal(background.Status())
	}
	if _, err := background.Result(); err != failure {
		t.Fatal(err)
	}
}

// --- danger-full-access

func TestDangerFullAccessRunsUnwrapped(t *testing.T) {
	e := setup(t, map[string]any{"mode": "danger-full-access"}, nil, nil)
	result := e.mustRun(t, shell.ShellExecRequest{Command: "echo free"})
	if result.Stdout.Text != "free\n" {
		t.Fatal(result.Stdout.Text)
	}
	eqInfo(t, result.Sandbox, &shell.ShellSandboxInfo{Mode: "danger-full-access"})
	if len(e.fake.Calls()) != 0 {
		t.Fatal("provider consulted")
	}
}

func TestDangerFullAccessStartStampsNothing(t *testing.T) {
	e := setup(t, map[string]any{"mode": "danger-full-access"}, nil, nil)
	task := e.start(t, shell.ShellExecRequest{Command: "echo free-bg"})
	<-task.Done()
	if task.Sandbox() != nil {
		t.Fatal(task.Sandbox())
	}
	if d := task.ReadOutput().Delta; !strings.Contains(d, "free-bg") {
		t.Fatal(d)
	}
	if len(e.fake.Calls()) != 0 {
		t.Fatal("provider consulted")
	}
}

// --- per-call sandbox policy

func executionPolicy(mode, root string) *sandbox.SandboxExecutionPolicy {
	return &sandbox.SandboxExecutionPolicy{Mode: mode, WorkspaceRoot: root}
}

func TestExposesTheConfiguredDefaultAndResolveStampsIt(t *testing.T) {
	e := setup(t, nil, nil, nil)
	if e.bash.SandboxMode() != "read-only" {
		t.Fatal(e.bash.SandboxMode())
	}
	if got := e.resolve(t, shell.ShellExecRequest{Command: "true"}).SandboxPolicy; got.Mode != "read-only" || got.WorkspaceRoot != cwd(t) {
		t.Fatalf("%+v", got)
	}
}

func TestAnExplicitPolicyOutranksTheDefault(t *testing.T) {
	e := setup(t, nil, nil, nil)
	explicit := executionPolicy("workspace-write", "/session/project")
	if got := e.resolve(t, shell.ShellExecRequest{Command: "true", SandboxPolicy: explicit}).SandboxPolicy; !reflect.DeepEqual(got, explicit) {
		t.Fatalf("%+v", got)
	}
	e.mustRun(t, shell.ShellExecRequest{Command: "true", SandboxPolicy: explicit})
	e.mustRun(t, shell.ShellExecRequest{Command: "true"})
	calls := e.fake.Calls()
	if calls[0].policy.Mode != "workspace-write" || calls[0].policy.WorkspaceRoot != "/session/project" || calls[1].policy.Mode != "read-only" || calls[1].policy.WorkspaceRoot != cwd(t) {
		t.Fatalf("%+v", calls)
	}
}

func TestAnEscalatedRunReportsTheModeItActuallyRanUnder(t *testing.T) {
	e := setup(t, nil, nil, nil)
	result := e.mustRun(t, shell.ShellExecRequest{Command: "true", SandboxPolicy: executionPolicy("workspace-write", cwd(t))})
	eqInfo(t, result.Sandbox, info("workspace-write", false, "full"))
}

func TestEscalatingToDangerFullAccessBypassesTheProvider(t *testing.T) {
	e := setup(t, nil, nil, nil)
	result := e.mustRun(t, shell.ShellExecRequest{Command: "echo free", SandboxPolicy: executionPolicy("danger-full-access", cwd(t))})
	if result.Stdout.Text != "free\n" {
		t.Fatal(result.Stdout.Text)
	}
	eqInfo(t, result.Sandbox, &shell.ShellSandboxInfo{Mode: "danger-full-access"})
	if len(e.fake.Calls()) != 0 {
		t.Fatal("provider consulted")
	}
}

func TestOverlappingBackgroundJobsSettleWithTheirOwnModes(t *testing.T) {
	e := setup(t, nil, nil, nil)
	escalated := e.start(t, shell.ShellExecRequest{Command: `sleep 0.3; echo "x: Permission denied" >&2; exit 1`, SandboxPolicy: executionPolicy("workspace-write", cwd(t))})
	plain := e.start(t, shell.ShellExecRequest{Command: "true"})
	<-plain.Done()
	<-escalated.Done()
	eqInfo(t, escalated.Sandbox(), info("workspace-write", true, "full"))
	eqInfo(t, plain.Sandbox(), info("read-only", false, "full"))
}

func TestAnEscalatedDangerFullAccessBackgroundJobCarriesNoFacts(t *testing.T) {
	e := setup(t, nil, nil, nil)
	task := e.start(t, shell.ShellExecRequest{Command: "echo bg-free", SandboxPolicy: executionPolicy("danger-full-access", cwd(t))})
	<-task.Done()
	if task.Sandbox() != nil {
		t.Fatal(task.Sandbox())
	}
	if d := task.ReadOutput().Delta; !strings.Contains(d, "bg-free") {
		t.Fatal(d)
	}
	if len(e.fake.Calls()) != 0 {
		t.Fatal("provider consulted")
	}
}

// --- classifyDenial

func runResult(exitCode *int, stderr string) shell.ShellRunResult {
	return shell.ShellRunResult{ExitCode: exitCode, TimeoutMs: 1000, Stderr: shell.CollectedOutput{Text: stderr}}
}

func ip(v int) *int { return &v }

func TestClassifyDenial(t *testing.T) {
	cases := []struct {
		exit       *int
		stderr     string
		signatures []string
		want       bool
	}{
		{ip(0), "Permission denied", UNIX_SIGNATURES, false},
		{nil, "Permission denied", UNIX_SIGNATURES, false},
		{ip(1), "touch: cannot touch /x: Read-only file system", UNIX_SIGNATURES, true},
		{ip(1), "sh: /x: Permission denied", UNIX_SIGNATURES, true},
		{ip(1), "mount: Operation not permitted", UNIX_SIGNATURES, false},
		{ip(1), "No such file or directory", UNIX_SIGNATURES, false},
		{ip(1), "bash: /etc/x: Operation not permitted", []string{"operation not permitted"}, true},
		{ip(1), "sh: /x: Permission denied", []string{"read-only file system"}, false},
	}
	for _, c := range cases {
		if got := ClassifyDenial(runResult(c.exit, c.stderr), c.signatures); got != c.want {
			t.Errorf("%q %v: got %v", c.stderr, c.signatures, got)
		}
	}
}

// --- result facts

func TestKeepsASuccessfullyLaunchedWrappedChildExit126Or127Ordinary(t *testing.T) {
	for _, exitCode := range []int{126, 127} {
		e := setup(t, nil, nil, func(_ context.Context, argv []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
			return sandbox.ConfinedArgv{Argv: append([]string{"env"}, argv...), Enforcement: "full", DenialSignatures: UNIX_SIGNATURES, RunnerFailureRules: RUNNER_FAILURE}, nil
		})
		result := e.mustRun(t, shell.ShellExecRequest{Command: "exit " + itoa(exitCode)})
		if *result.ExitCode != exitCode {
			t.Fatal(*result.ExitCode)
		}
		eqInfo(t, result.Sandbox, info("read-only", false, "full"))
	}
}

func TestReportsARealPermissionFailureAsASandboxDenial(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses mode-0555 directory permissions")
	}
	e := setup(t, nil, nil, nil)
	locked := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0o755)
	result := e.mustRun(t, shell.ShellExecRequest{Command: "echo x > " + locked + "/f", Env: map[string]string{"LC_ALL": "C"}})
	if *result.ExitCode == 0 {
		t.Fatal("write succeeded")
	}
	eqInfo(t, result.Sandbox, info("read-only", true, "full"))
}

func TestCarriesThePartialEnforcementFactThrough(t *testing.T) {
	e := setup(t, nil, nil, func(_ context.Context, argv []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		return sandbox.ConfinedArgv{Argv: argv, Enforcement: "partial", DenialSignatures: UNIX_SIGNATURES, RunnerFailureRules: RUNNER_FAILURE}, nil
	})
	eqInfo(t, e.mustRun(t, shell.ShellExecRequest{Command: "true"}).Sandbox, info("read-only", false, "partial"))
}

// --- background sandbox facts

func TestKeepsAnInvalidWorkdirRejectionOrdinaryInTheBackground(t *testing.T) {
	for _, form := range runnerForms(t) {
		t.Run(form[0], func(t *testing.T) {
			runner := form[1]
			e := setup(t, nil, nil, func(_ context.Context, argv []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
				return sandbox.ConfinedArgv{Argv: append([]string{runner}, argv...), Enforcement: "full", DenialSignatures: UNIX_SIGNATURES, RunnerFailureRules: RUNNER_FAILURE}, nil
			})
			task := e.start(t, shell.ShellExecRequest{Command: "true", Workdir: s(filepath.Join(t.TempDir(), "missing"))})
			<-task.Done()
			if task.Status() != shell.StatusKilled {
				t.Fatal(task.Status())
			}
			if d := task.ReadOutput().Delta; !strings.Contains(d, "subprocess failed before reporting an outcome:") {
				t.Fatal(d)
			}
			eqInfo(t, task.Sandbox(), info("read-only", false, "full"))
			if n := e.bash.pendingFacts(); n != 0 {
				t.Fatal(n)
			}
		})
	}
}

func TestDoesNotInventRunnerEvidenceWhenAProviderRejectionHasNoStructuredReason(t *testing.T) {
	e := setup(t, nil, nil, nil)
	handle := &pendingHandle{done: make(chan struct{})}
	handle.settle(subprocess.Outcome{}, errors.New("undefined"))
	e.spawn.mock(func(subprocess.SpawnSpec) (subprocess.Handle, error) { return handle, nil })
	task := e.start(t, shell.ShellExecRequest{Command: "true"})
	<-task.Done()
	if d := task.ReadOutput().Delta; !strings.Contains(d, "subprocess failed before reporting an outcome: Error: undefined") {
		t.Fatal(d)
	}
	eqInfo(t, task.Sandbox(), info("read-only", false, "full"))
}

func TestStampsASettledDenial(t *testing.T) {
	e := setup(t, nil, nil, nil)
	task := e.start(t, shell.ShellExecRequest{Command: `echo "x: Permission denied" >&2; exit 1`})
	<-task.Done()
	eqInfo(t, task.Sandbox(), info("read-only", true, "full"))
}

func TestAForegroundRunnerFailureFailsClosed(t *testing.T) {
	e := setup(t, nil, nil, nil)
	_, err := e.run(t, shell.ShellExecRequest{Command: `echo "fake-runner: ruleset rejected" >&2; exit 125`})
	if code(err) != sandbox.SANDBOX_UNAVAILABLE || !strings.Contains(err.Error(), "fake-runner: ruleset rejected") {
		t.Fatal(err)
	}
}

func TestAForegroundRunnerFailureOutranksDenial(t *testing.T) {
	e := setup(t, nil, nil, nil)
	_, err := e.run(t, shell.ShellExecRequest{Command: `echo "fake-runner: cannot open rule path: /x: Permission denied" >&2; exit 125`})
	if code(err) != sandbox.SANDBOX_UNAVAILABLE {
		t.Fatal(err)
	}
}

func TestASettledBackgroundRunnerFailureStampsRunnerFailed(t *testing.T) {
	e := setup(t, nil, nil, nil)
	task := e.start(t, shell.ShellExecRequest{Command: `echo "fake-runner: cannot open rule path: /x: Permission denied" >&2; exit 125`})
	<-task.Done()
	yes := true
	eqInfo(t, task.Sandbox(), &shell.ShellSandboxInfo{Mode: "read-only", Denied: false, Enforcement: "full", RunnerFailed: &yes})
}

func TestOverlappingBackgroundJobsKeepTheirOwnWrapFacts(t *testing.T) {
	wraps := []sandbox.ConfinedArgv{
		{Enforcement: "partial", DenialSignatures: []string{"permission denied"}},
		{Enforcement: "full", DenialSignatures: []string{"read-only file system"}},
	}
	var mu sync.Mutex
	call := 0
	e := setup(t, nil, nil, func(_ context.Context, argv []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		mu.Lock()
		wrap := wraps[min(call, len(wraps)-1)]
		call++
		mu.Unlock()
		wrap.Argv, wrap.RunnerFailureRules = argv, RUNNER_FAILURE
		return wrap, nil
	})
	slow := e.start(t, shell.ShellExecRequest{Command: `sleep 0.4; echo "x: Permission denied" >&2; exit 1`})
	quick := e.start(t, shell.ShellExecRequest{Command: "true"})
	<-quick.Done()
	<-slow.Done()
	eqInfo(t, slow.Sandbox(), info("read-only", true, "partial"))
	eqInfo(t, quick.Sandbox(), info("read-only", false, "full"))
}

func TestASignalKilledTaskIsNeverADenial(t *testing.T) {
	e := setup(t, nil, nil, nil)
	task := e.start(t, shell.ShellExecRequest{Command: `echo "Permission denied" >&2; sleep 30`})
	deadline := time.Now().Add(5 * time.Second)
	for all := ""; !strings.Contains(all, "Permission denied"); all += task.ReadOutput().Delta {
		if time.Now().After(deadline) {
			t.Fatal("stderr never landed")
		}
		time.Sleep(20 * time.Millisecond)
	}
	task.Kill()
	<-task.Done()
	eqInfo(t, task.Sandbox(), info("read-only", false, "full"))
}

func TestDisposalKillsWrappedBackgroundJobs(t *testing.T) {
	e := setup(t, nil, nil, nil)
	task := e.start(t, shell.ShellExecRequest{Command: "sleep 30"})
	// DSH ctx.fiber.dispose(): the whole composition, including the
	// subprocess service that owns the process ranges.
	_ = e.root.DisposeAll()
	_ = e.sub.DisposeAll()
	select {
	case <-task.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("disposal did not settle the job")
	}
	if task.Status() != shell.StatusKilled {
		t.Fatal(task.Status())
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
