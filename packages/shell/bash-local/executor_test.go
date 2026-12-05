// Ports DSH packages/shell/bash-local/tests/executor.spec.ts and
// settings.spec.ts. Commands run for real through subprocess-local.

package bashlocal

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
)

func f(v float64) *float64 { return &v }
func s(v string) *string   { return &v }

func mount(t *testing.T, root cordis.Context, p cordis.Plugin, cfg any) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(p, cfg)
	if err == nil {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	return fiber
}

// setup mounts subprocess-local (private spill dir) and the executor with a
// short kill grace through the real config path.
func setup(t *testing.T, config map[string]any) (cordis.Context, *LocalBashExecutor) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { root.DisposeAll() })
	mount(t, root, subprocesslocal.Plugin{}, nil)
	runtime, _ := cordis.Get(root, subprocess.Key)
	runtime.(*subprocesslocal.LocalSubprocessRuntime).Internals.SpillDir = t.TempDir()
	cfg := map[string]any{"graceMs": 200}
	for k, v := range config {
		cfg[k] = v
	}
	p := &Plugin{}
	mount(t, root, p, cfg)
	return root, p.Executor
}

func resolve(t *testing.T, bash *LocalBashExecutor, r shell.ShellExecRequest) shell.ShellExecSpec {
	t.Helper()
	spec, err := bash.Resolve(r)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func run(t *testing.T, bash *LocalBashExecutor, spec shell.ShellExecSpec) (shell.ShellRunResult, error) {
	t.Helper()
	ex, err := bash.Execute(spec)
	if err != nil {
		t.Fatal(err)
	}
	return ex.Result()
}

func mustRun(t *testing.T, bash *LocalBashExecutor, r shell.ShellExecRequest) shell.ShellRunResult {
	t.Helper()
	result, err := run(t, bash, resolve(t, bash, r))
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func start(t *testing.T, bash *LocalBashExecutor, r shell.ShellExecRequest) shell.ShellExecution {
	t.Helper()
	r.OnExpiry = shell.ExpiryNone
	ex, err := bash.Execute(resolve(t, bash, r))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ex.Kill(); <-ex.Done() })
	return ex
}

func readUntil(t *testing.T, proc shell.ShellProcess, expected string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	all := ""
	for time.Now().Before(deadline) {
		all += proc.ReadOutput().Delta
		if strings.Contains(all, expected) {
			return all
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("process output did not include %q; accumulated %q", expected, all)
	return ""
}

func TestRunResolvesWithOutputAndTheEffectiveTimeout(t *testing.T) {
	_, bash := setup(t, map[string]any{"timeoutMs": 5_000})
	result := mustRun(t, bash, shell.ShellExecRequest{Command: "echo hi"})
	if *result.ExitCode != 0 || result.Stdout.Text != "hi\n" || result.TimeoutMs != 5_000 {
		t.Fatalf("%+v", result)
	}
}

func TestRunUsesConfigCwdOverridablePerCall(t *testing.T) {
	_, bash := setup(t, map[string]any{"cwd": "/tmp"})
	if out := strings.TrimSpace(mustRun(t, bash, shell.ShellExecRequest{Command: "pwd"}).Stdout.Text); !strings.HasSuffix(out, "/tmp") {
		t.Fatal(out)
	}
	if out := strings.TrimSpace(mustRun(t, bash, shell.ShellExecRequest{Command: "pwd", Workdir: s("/")}).Stdout.Text); out != "/" {
		t.Fatal(out)
	}
}

func TestRunDefaultsCwdToProcessCwd(t *testing.T) {
	_, bash := setup(t, nil)
	cwd, _ := os.Getwd()
	if out := strings.TrimSpace(mustRun(t, bash, shell.ShellExecRequest{Command: "pwd"}).Stdout.Text); out != cwd {
		t.Fatal(out, cwd)
	}
}

func TestRunCapsPerCallTimeoutsAtMaxTimeoutMs(t *testing.T) {
	_, bash := setup(t, map[string]any{"timeoutMs": 1_000, "maxTimeoutMs": 2_000})
	if r := mustRun(t, bash, shell.ShellExecRequest{Command: "true", TimeoutMs: f(99_999)}); r.TimeoutMs != 2_000 {
		t.Fatal(r.TimeoutMs)
	}
}

func TestRejectsUnusableNumericConfigAndInvalidOverrides(t *testing.T) {
	// NaN is not JSON-configurable in Go; the live NaN case is covered by the
	// volatile-update test below.
	for _, c := range []struct {
		config map[string]any
		want   string
	}{
		{map[string]any{"maxTimeoutMs": 0}, "maxTimeoutMs"},
		{map[string]any{"maxOutputBytes": -1}, "maxOutputBytes"},
		{map[string]any{"maxSpillBytes": 0}, "maxSpillBytes"},
		{map[string]any{"graceMs": 0}, "graceMs"},
		{map[string]any{"graceMs": timeout.MaxTimerDelayMs + 1}, "graceMs must be no greater than " + strconv.Itoa(timeout.MaxTimerDelayMs)},
	} {
		_, bash := setup(t, c.config)
		if _, err := bash.Resolve(shell.ShellExecRequest{Command: "true"}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%v: %v", c.config, err)
		}
	}
	_, bash := setup(t, nil)
	nan := f(0)
	*nan = func() float64 { z := 0.0; return z / z }()
	for _, r := range []shell.ShellExecRequest{
		{Command: "true", TimeoutMs: nan}, {Command: "true", TimeoutMs: f(-1)},
	} {
		if _, err := bash.Resolve(r); err == nil || !strings.Contains(err.Error(), "request.timeoutMs") {
			t.Fatal(err)
		}
	}
	for _, r := range []shell.ShellExecRequest{
		{Command: "true", StdoutMaxBytes: nan}, {Command: "true", StdoutMaxBytes: f(-1)},
	} {
		if _, err := bash.Resolve(r); err == nil || err.Error() != "bash-local: request.stdoutMaxBytes must be a positive finite number" {
			t.Fatal(err)
		}
	}
}

func TestStdoutMaxBytesDefaultsToMaxOutputBytesAndForegroundCanRaiseStdoutOnly(t *testing.T) {
	_, bash := setup(t, map[string]any{"maxOutputBytes": 100})
	if spec := resolve(t, bash, shell.ShellExecRequest{Command: "true"}); spec.StdoutMaxBytes != 100 {
		t.Fatal(spec.StdoutMaxBytes)
	}
	result := mustRun(t, bash, shell.ShellExecRequest{
		Command:        `printf "%.0sx" $(seq 1 500); printf "%.0se" $(seq 1 500) >&2`,
		StdoutMaxBytes: f(500),
	})
	if result.Stdout.Truncated || result.Stdout.Text != strings.Repeat("x", 500) || !result.Stderr.Truncated || len(result.Stderr.Text) > 100 {
		t.Fatalf("%+v", result)
	}
}

func TestPerCallTimeoutKillsOnExpiry(t *testing.T) {
	_, bash := setup(t, map[string]any{"timeoutMs": 60_000})
	r := mustRun(t, bash, shell.ShellExecRequest{Command: "sleep 60", TimeoutMs: f(100)})
	if !r.TimedOut || r.Aborted || r.TimeoutMs != 100 {
		t.Fatalf("%+v", r)
	}
}

func TestPropagatesAbortSignals(t *testing.T) {
	_, bash := setup(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	r := mustRun(t, bash, shell.ShellExecRequest{Command: "sleep 60", Signal: ctx})
	if !r.Aborted || r.TimedOut {
		t.Fatalf("%+v", r)
	}
}

func TestSelfKilledCommandIsNeitherTimedOutNorAborted(t *testing.T) {
	_, bash := setup(t, map[string]any{"timeoutMs": 60_000})
	r := mustRun(t, bash, shell.ShellExecRequest{Command: "kill -TERM $$"})
	if r.Signal != "SIGTERM" || r.TimedOut || r.Aborted {
		t.Fatalf("%+v", r)
	}
}

func TestRejectsOnSpawnFailureBadWorkdir(t *testing.T) {
	_, bash := setup(t, nil)
	_, err := run(t, bash, resolve(t, bash, shell.ShellExecRequest{Command: "true", Workdir: s("/nonexistent-dsh")}))
	// subprocess-local rejects with Go's spawn error; DSH's message carries
	// Node's `ENOENT`, so the errno is asserted through the seam's mapping.
	if err == nil || subprocess.SpawnErrno(err) != "ENOENT" {
		t.Fatal(err)
	}
}

func TestResolveCarriesStdinEnvDshEnvAndRunThreadsThem(t *testing.T) {
	_, bash := setup(t, nil)
	spec := resolve(t, bash, shell.ShellExecRequest{
		Command: `cat; echo "[$SEAM_VAR][$DSH_SEAM_VAR]"`,
		Stdin:   s("piped\n"),
		Env:     map[string]string{"SEAM_VAR": "env-ok"},
		DshEnv:  map[string]string{"DSH_SEAM_VAR": "dsh-ok"},
	})
	if *spec.Stdin != "piped\n" || spec.Env["SEAM_VAR"] != "env-ok" || spec.DshEnv["DSH_SEAM_VAR"] != "dsh-ok" {
		t.Fatalf("%+v", spec)
	}
	r, err := run(t, bash, spec)
	if err != nil || r.Stdout.Text != "piped\n[env-ok][dsh-ok]\n" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestResolveOmitsStdinEnvDshEnvWhenAbsent(t *testing.T) {
	_, bash := setup(t, nil)
	spec := resolve(t, bash, shell.ShellExecRequest{Command: "true"})
	if spec.Stdin != nil || spec.Env != nil || spec.DshEnv != nil {
		t.Fatalf("%+v", spec)
	}
}

func TestModelFriendlyEnvOverridesReachTheCommand(t *testing.T) {
	_, bash := setup(t, nil)
	r := mustRun(t, bash, shell.ShellExecRequest{Command: `printf %s "$NO_COLOR,$TERM,$PAGER,$GIT_PAGER"`})
	if r.Stdout.Text != "1,dumb,cat,cat" {
		t.Fatal(r.Stdout.Text)
	}
	r = mustRun(t, bash, shell.ShellExecRequest{Command: `printf %s "$TERM"`, Env: map[string]string{"TERM": "xterm"}})
	if r.Stdout.Text != "xterm" {
		t.Fatal(r.Stdout.Text)
	}
}

func TestStartReturnsARunningHandleBeforeTheChildFinishes(t *testing.T) {
	_, bash := setup(t, nil)
	dir := t.TempDir()
	proc := start(t, bash, shell.ShellExecRequest{Command: "echo ready; while [ ! -f release ]; do sleep 0.02; done; echo done", Workdir: &dir})
	readUntil(t, proc, "ready\n")
	if proc.Status() != shell.StatusRunning {
		t.Fatal(proc.Status())
	}
	os.WriteFile(filepath.Join(dir, "release"), nil, 0o600)
	<-proc.Done()
	if proc.Status() != shell.StatusCompleted || *proc.ExitCode() != 0 || proc.ReadOutput().Delta != "done\n" {
		t.Fatal(proc.Status())
	}
}

func TestThreadsStdinAndEnvIntoABackgroundProcess(t *testing.T) {
	_, bash := setup(t, nil)
	proc := start(t, bash, shell.ShellExecRequest{
		Command: `cat; echo "[$BG_VAR][$DSH_BG_VAR]"`, Stdin: s("bg-stdin\n"),
		Env: map[string]string{"BG_VAR": "bg-env"}, DshEnv: map[string]string{"DSH_BG_VAR": "bg-dsh-env"},
	})
	if out := readUntil(t, proc, "[bg-env][bg-dsh-env]"); !strings.Contains(out, "bg-stdin") {
		t.Fatal(out)
	}
	<-proc.Done()
	if *proc.ExitCode() != 0 {
		t.Fatal(*proc.ExitCode())
	}
}

func TestReadOutputIsConsumingAndValidAfterExit(t *testing.T) {
	_, bash := setup(t, nil)
	proc := start(t, bash, shell.ShellExecRequest{Command: "echo first; sleep 1; echo second"})
	if first := readUntil(t, proc, "first\n"); first != "first\n" {
		t.Fatal(first)
	}
	<-proc.Done()
	second := proc.ReadOutput()
	if second.Delta != "second\n" || second.Lossy || proc.ReadOutput().Delta != "" {
		t.Fatalf("%+v", second)
	}
}

func TestReadOutputStderrSections(t *testing.T) {
	_, bash := setup(t, nil)
	for command, want := range map[string]string{
		"echo out; echo err >&2":   "out\n[stderr]\nerr\n",
		"echo err >&2":             "[stderr]\nerr\n",
		"printf out; echo err >&2": "out\n[stderr]\nerr\n",
	} {
		proc := start(t, bash, shell.ShellExecRequest{Command: command})
		<-proc.Done()
		if got := proc.ReadOutput().Delta; got != want {
			t.Fatalf("%q: %q", command, got)
		}
	}
}

func TestReadOutputFlagsLossyReadsAndSpillPaths(t *testing.T) {
	_, bash := setup(t, map[string]any{"maxOutputBytes": 100})
	proc := start(t, bash, shell.ShellExecRequest{Command: `for i in $(seq 1 100); do printf "line-%04d\n" $i; done`})
	<-proc.Done()
	if read := proc.ReadOutput(); !read.Lossy || read.StdoutSpillPath == "" {
		t.Fatalf("%+v", read)
	}
	proc = start(t, bash, shell.ShellExecRequest{Command: `for i in $(seq 1 100); do printf "line-%04d\n" $i >&2; done`})
	<-proc.Done()
	if read := proc.ReadOutput(); !read.Lossy || read.StderrSpillPath == "" || !strings.Contains(read.Delta, "[stderr]") {
		t.Fatalf("%+v", read)
	}
}

func TestKillTerminatesOnceAndNotAfterSettlement(t *testing.T) {
	_, bash := setup(t, nil)
	proc := start(t, bash, shell.ShellExecRequest{Command: "sleep 60"})
	if !proc.Kill() {
		t.Fatal("kill")
	}
	<-proc.Done()
	if proc.Status() != shell.StatusKilled || proc.Signal() != "SIGTERM" || proc.Kill() {
		t.Fatal(proc.Status(), proc.Signal())
	}
	done := start(t, bash, shell.ShellExecRequest{Command: "true"})
	<-done.Done()
	if done.Status() != shell.StatusCompleted || done.Kill() {
		t.Fatal(done.Status())
	}
}

func TestKillEscalationUsesConfiguredGrace(t *testing.T) {
	_, bash := setup(t, nil)
	proc := start(t, bash, shell.ShellExecRequest{Command: "trap '' TERM; echo armed; sleep 60"})
	readUntil(t, proc, "armed")
	proc.Kill()
	<-proc.Done()
	if proc.Status() != shell.StatusKilled || proc.Signal() != "SIGKILL" {
		t.Fatal(proc.Status(), proc.Signal())
	}
}

func TestSignalAbortAndSelfSignalSettleAsKilled(t *testing.T) {
	_, bash := setup(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	proc := start(t, bash, shell.ShellExecRequest{Command: "sleep 60", Signal: ctx})
	cancel()
	<-proc.Done()
	if proc.Status() != shell.StatusKilled || proc.Signal() != "SIGTERM" {
		t.Fatal(proc.Status(), proc.Signal())
	}
	self := start(t, bash, shell.ShellExecRequest{Command: "kill -TERM $$"})
	<-self.Done()
	if self.Status() != shell.StatusKilled || self.ExitCode() != nil || self.Signal() != "SIGTERM" {
		t.Fatal(self.Status())
	}
}

func TestObservedReadersDelegateToCollectors(t *testing.T) {
	_, bash := setup(t, nil)
	proc := start(t, bash, shell.ShellExecRequest{Command: "echo err 1>&2"})
	<-proc.Done()
	if proc.Observed().Stderr.ReadFromByte(0).Text != "err\n" || proc.Observed().Stdout.ReadFromByte(0).Text != "" {
		t.Fatal("observed")
	}
}

func TestAsynchronousCreationFailureSettlesKilledWithAStageNeutralNote(t *testing.T) {
	_, bash := setup(t, nil)
	proc := start(t, bash, shell.ShellExecRequest{Command: "true", Workdir: s("/nonexistent-dsh")})
	<-proc.Done()
	if proc.Status() != shell.StatusKilled {
		t.Fatal(proc.Status())
	}
	first := proc.Observed().Stderr.ReadFromByte(0)
	if !strings.HasPrefix(first.Text, "subprocess failed before reporting an outcome: ") || first.NextOffset != int64(len(first.Text)) || first.Lossy {
		t.Fatalf("%+v", first)
	}
	if again := proc.Observed().Stderr.ReadFromByte(first.NextOffset); again != (subprocess.OutputRead{NextOffset: first.NextOffset}) {
		t.Fatalf("%+v", again)
	}
	if proc.Observed().Stdout.ReadFromByte(0).Text != "" {
		t.Fatal("stdout")
	}
	if d := proc.ReadOutput().Delta; d != "[stderr]\n"+first.Text {
		t.Fatal(d)
	}
	if proc.ReadOutput().Delta != "" {
		t.Fatal("note re-delivered")
	}
}

// --- fake providers (DSH vi.spyOn(ctx.subprocess, 'spawn') / HangingSubprocessRuntime)

type textReader string

func (r textReader) ReadFromByte(from int64) subprocess.OutputRead {
	text := string(r)
	from = min(from, int64(len(text)))
	return subprocess.OutputRead{Text: text[from:], NextOffset: int64(len(text))}
}

type fakeHandle struct {
	stdout, stderr subprocess.OutputReader
	done           chan struct{}
	outcome        subprocess.Outcome
	err            error
	terminated     bool
	mu             sync.Mutex
}

func newFakeHandle(stderr string) *fakeHandle {
	return &fakeHandle{stdout: textReader(""), stderr: textReader(stderr), done: make(chan struct{})}
}
func (h *fakeHandle) settle(outcome subprocess.Outcome, err error) {
	h.outcome, h.err = outcome, err
	close(h.done)
}
func (*fakeHandle) Stdin() io.WriteCloser                       { return nil }
func (*fakeHandle) Stdout() io.ReadCloser                       { return nil }
func (*fakeHandle) Stderr() io.ReadCloser                       { return nil }
func (*fakeHandle) Control() io.ReadWriteCloser                 { return nil }
func (h *fakeHandle) Settled() <-chan struct{}                  { return h.done }
func (h *fakeHandle) Done() (subprocess.Outcome, error)         { <-h.done; return h.outcome, h.err }
func (h *fakeHandle) Terminate()                                { h.mu.Lock(); h.terminated = true; h.mu.Unlock() }
func (h *fakeHandle) WaitForExit(context.Context) (bool, error) { return true, nil }
func (h *fakeHandle) Collected() subprocess.CollectedOutputs {
	return subprocess.CollectedOutputs{Stdout: h.stdout, Stderr: h.stderr}
}

type fakeRuntime struct {
	subprocess.Runtime
	handle *fakeHandle
}

func (r *fakeRuntime) Spawn(subprocess.SpawnSpec) (subprocess.Handle, error) { return r.handle, nil }

type fakeRuntimePlugin struct{ runtime *fakeRuntime }

func (fakeRuntimePlugin) Name() string { return "FakeSubprocessRuntime" }
func (p fakeRuntimePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(subprocess.Key, subprocess.Runtime(p.runtime))
	return err
}

func fakeSetup(t *testing.T, handle *fakeHandle) *LocalBashExecutor {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { root.DisposeAll() })
	mount(t, root, fakeRuntimePlugin{&fakeRuntime{handle: handle}}, nil)
	p := &Plugin{}
	mount(t, root, p, nil)
	return p.Executor
}

func startFake(t *testing.T, bash *LocalBashExecutor, r shell.ShellExecRequest) shell.ShellExecution {
	t.Helper()
	r.OnExpiry = shell.ExpiryNone
	ex, err := bash.Execute(resolve(t, bash, r))
	if err != nil {
		t.Fatal(err)
	}
	return ex
}

func TestReportsUnreadStderrAndAProviderRejectionExactlyOnce(t *testing.T) {
	handle := newFakeHandle("target stderr")
	bash := fakeSetup(t, handle)
	proc := startFake(t, bash, shell.ShellExecRequest{Command: "true"})
	handle.settle(subprocess.Outcome{}, errors.New("provider lost the direct outcome"))
	<-proc.Done()
	if proc.Status() != shell.StatusKilled {
		t.Fatal(proc.Status())
	}
	out := proc.ReadOutput().Delta
	if !strings.Contains(out, "target stderr") || !strings.Contains(out, "subprocess failed before reporting an outcome: Error: provider lost the direct outcome") || strings.Contains(out, "spawn failed:") {
		t.Fatal(out)
	}
	if proc.ReadOutput().Delta != "" {
		t.Fatal("re-delivered")
	}
	if _, err := proc.Result(); err == nil || err.Error() != "provider lost the direct outcome" {
		t.Fatal(err)
	}
}

func TestARejectionAfterItsOwnAbortIsTheAbortedOutcome(t *testing.T) {
	handle := newFakeHandle("")
	bash := fakeSetup(t, handle)
	ctx, cancel := context.WithCancel(context.Background())
	ex := startFake(t, bash, shell.ShellExecRequest{Command: "true", Signal: ctx})
	cancel()
	handle.settle(subprocess.Outcome{}, context.Cause(ctx))
	<-ex.Done()
	r, err := ex.Result()
	if ex.Status() != shell.StatusKilled || err != nil || !r.Aborted || r.TimedOut || r.ExitCode != nil || ex.ReadOutput().Delta != "" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestARejectionAfterKillIsTheKilledOutcome(t *testing.T) {
	handle := newFakeHandle("")
	bash := fakeSetup(t, handle)
	ex := startFake(t, bash, shell.ShellExecRequest{Command: "true"})
	if !ex.Kill() {
		t.Fatal("kill")
	}
	handle.settle(subprocess.Outcome{}, errors.New("subprocess terminated before target start"))
	<-ex.Done()
	r, err := ex.Result()
	if ex.Status() != shell.StatusKilled || err != nil || r.Aborted || r.TimedOut || r.ExitCode != nil || ex.ReadOutput().Delta != "" || !handle.terminated {
		t.Fatalf("%+v %v", r, err)
	}
}

type unprintable struct{}

func (unprintable) Error() string { panic("provider formatting must not escape") }

func TestSettlesAnUnprintableProviderRejection(t *testing.T) {
	handle := newFakeHandle("")
	bash := fakeSetup(t, handle)
	proc := startFake(t, bash, shell.ShellExecRequest{Command: "true"})
	handle.settle(subprocess.Outcome{}, unprintable{})
	<-proc.Done()
	if proc.Status() != shell.StatusKilled || !strings.Contains(proc.ReadOutput().Delta, "unprintable provider failure") || proc.ReadOutput().Delta != "" {
		t.Fatal(proc.Status())
	}
}

func TestACallerAbortBeforeTheDeadlineStaysTheFirstCause(t *testing.T) {
	handle := newFakeHandle("")
	bash := fakeSetup(t, handle)
	ctx, cancel := context.WithCancel(context.Background())
	ex, err := bash.Execute(resolve(t, bash, shell.ShellExecRequest{Command: "sleep 30", TimeoutMs: f(20), Signal: ctx}))
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	time.Sleep(40 * time.Millisecond)
	handle.settle(subprocess.Outcome{Signal: "SIGTERM"}, nil)
	r, _ := ex.Result()
	if !r.Aborted || r.TimedOut {
		t.Fatalf("%+v", r)
	}
}

func TestNonePolicyProjections(t *testing.T) {
	_, bash := setup(t, nil)
	clean := start(t, bash, shell.ShellExecRequest{Command: "echo bg"})
	<-clean.Done()
	if r, _ := clean.Result(); *r.ExitCode != 0 || r.TimedOut || r.Aborted {
		t.Fatalf("%+v", r)
	}
	ctx, cancel := context.WithCancel(context.Background())
	killed := start(t, bash, shell.ShellExecRequest{Command: "sleep 30", Signal: ctx})
	cancel()
	<-killed.Done()
	if r, _ := killed.Result(); r.TimedOut || !r.Aborted {
		t.Fatalf("%+v", r)
	}
}

// settings.spec.ts: later commands read changed budgets without remounting.
// The Go loader does not hot-update volatiles, so the update is applied to
// the executor's volatile references directly (the same objects the loader
// would write).
func TestUsesChangedBudgetsForLaterCommandsWithoutRemounting(t *testing.T) {
	_, bash := setup(t, map[string]any{"timeoutMs": 60_000})
	update := func(v *cosmokit.Volatile, value any) {
		next, err := cosmokit.CreateVolatile(value)
		if err != nil {
			t.Fatal(err)
		}
		cosmokit.UpdateVolatile(v, next)
	}
	update(bash.Config.TimeoutMs, 5_000.0)
	update(bash.Config.MaxOutputBytes, 1_024.0)
	if spec := resolve(t, bash, shell.ShellExecRequest{Command: "echo ok"}); spec.TimeoutMs != 5_000 || spec.StdoutMaxBytes != 1_024 {
		t.Fatalf("%+v", spec)
	}
	update(bash.Config.TimeoutMs, 0.0)
	if _, err := bash.Resolve(shell.ShellExecRequest{Command: "echo ok"}); err == nil || !strings.Contains(err.Error(), "timeoutMs must be a positive finite number") {
		t.Fatal(err)
	}
	update(bash.Config.TimeoutMs, 5_000.0)
	update(bash.Config.GraceMs, 9007199254740991.0)
	if _, err := bash.Resolve(shell.ShellExecRequest{Command: "echo ok"}); err == nil || !strings.Contains(err.Error(), "graceMs must be no greater") {
		t.Fatal(err)
	}
	update(bash.Config.GraceMs, 200.0)
	if spec := resolve(t, bash, shell.ShellExecRequest{Command: "echo ok"}); spec.TimeoutMs != 5_000 {
		t.Fatal(spec.TimeoutMs)
	}
}
