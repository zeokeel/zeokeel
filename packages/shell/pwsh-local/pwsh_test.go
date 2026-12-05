// Ports DSH packages/shell/pwsh-local/tests/executor.spec.ts and
// settings.spec.ts. The real-pwsh suites skip when no pwsh is on PATH; the
// pure and fake-backend suites run on every platform.

package pwshlocal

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

	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
)

func TestTrustsAnExplicitConfiguredPathVerbatim(t *testing.T) {
	if got := ResolvePwshPath(`C:\custom\pwsh.exe`, nil, ""); got != `C:\custom\pwsh.exe` {
		t.Fatal(got)
	}
	if got := ResolvePwshPath("pwsh", nil, ""); got != "pwsh" {
		t.Fatal(got)
	}
}

func TestFallsThroughAnEmptyConfiguredPath(t *testing.T) {
	got := ResolvePwshPath("", map[string]string{"PATH": `P:\Store`, "ProgramFiles": `P:\no-program-files`, "SystemRoot": `S:\no-windows`}, "win32")
	if got != "pwsh" {
		t.Fatal(got)
	}
}

func TestReturnsPwshOnNonWindowsPlatforms(t *testing.T) {
	if ResolvePwshPath("", map[string]string{"ProgramFiles": `P:\Program Files`}, "linux") != "pwsh" ||
		ResolvePwshPath("", map[string]string{"PATH": `P:\Store`}, "darwin") != "pwsh" {
		t.Fatal("non-windows")
	}
}

func TestUsesStableWindowsRootsWhenTheEnvironmentOmitsBoth(t *testing.T) {
	want := []string{
		filepath.Join(`C:\Program Files`, "PowerShell", "7", "pwsh.exe"),
		filepath.Join(`C:\Windows`, "System32", "WindowsPowerShell", "v1.0", "powershell.exe"),
	}
	if got := CandidatePwshPaths(map[string]string{}); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
}

func TestListsPowerShell7PathEntriesThenWindowsPowerShell(t *testing.T) {
	got := CandidatePwshPaths(map[string]string{"ProgramFiles": `P:\Program Files`, "SystemRoot": `S:\Windows`, "PATH": `;"Q:\quoted store";;`})
	want := []string{
		filepath.Join(`P:\Program Files`, "PowerShell", "7", "pwsh.exe"),
		filepath.Join(`Q:\quoted store`, "pwsh.exe"),
		filepath.Join(`S:\Windows`, "System32", "WindowsPowerShell", "v1.0", "powershell.exe"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	got = CandidatePwshPaths(map[string]string{"ProgramFiles": `P:\Program Files`, "SystemRoot": `S:\Windows`})
	if !reflect.DeepEqual(got, []string{want[0], want[2]}) {
		t.Fatal(got)
	}
}

func TestReturnsTheFirstExistingWin32Candidate(t *testing.T) {
	dir := t.TempDir()
	store := filepath.Join(dir, "store")
	os.MkdirAll(store, 0o755)
	os.WriteFile(filepath.Join(store, "pwsh.exe"), nil, 0o644)
	if got := ResolvePwshPath("", map[string]string{"ProgramFiles": filepath.Join(dir, "missing"), "PATH": store}, "win32"); got != filepath.Join(store, "pwsh.exe") {
		t.Fatal(got)
	}
	if got := ResolvePwshPath("", map[string]string{"ProgramFiles": filepath.Join(dir, "missing"), "PATH": filepath.Join(dir, "empty"), "SystemRoot": filepath.Join(dir, "no-windows")}, "win32"); got != "pwsh" {
		t.Fatal(got)
	}
}

func TestAcceptsALinkShapedCandidateWhoseTargetCannotBeStated(t *testing.T) {
	dir := t.TempDir()
	store := filepath.Join(dir, "store")
	os.MkdirAll(store, 0o755)
	link := filepath.Join(store, "pwsh.exe")
	if err := os.Symlink(filepath.Join(dir, "no-such-target.exe"), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if got := ResolvePwshPath("", map[string]string{"ProgramFiles": filepath.Join(dir, "missing"), "PATH": store}, "win32"); got != link {
		t.Fatal(got)
	}
}

func TestSkipsADirectoryCandidate(t *testing.T) {
	dir := t.TempDir()
	store := filepath.Join(dir, "store")
	os.MkdirAll(filepath.Join(store, "pwsh.exe"), 0o755)
	if got := ResolvePwshPath("", map[string]string{"ProgramFiles": filepath.Join(dir, "missing"), "PATH": store, "SystemRoot": filepath.Join(dir, "no-windows")}, "win32"); got != "pwsh" {
		t.Fatal(got)
	}
}

// --- fake backends

type textReader struct {
	mu   *sync.Mutex
	text *string
}

func (r textReader) ReadFromByte(from int64) subprocess.OutputRead {
	r.mu.Lock()
	defer r.mu.Unlock()
	text := *r.text
	from = min(from, int64(len(text)))
	return subprocess.OutputRead{Text: text[from:], NextOffset: int64(len(text))}
}

type fakeHandle struct {
	stdout, stderr subprocess.OutputReader
	done           chan struct{}
	outcome        subprocess.Outcome
	err            error
}

func (h *fakeHandle) settle(outcome subprocess.Outcome, err error) {
	h.outcome, h.err = outcome, err
	close(h.done)
}
func (*fakeHandle) Stdin() io.WriteCloser                     { return nil }
func (*fakeHandle) Stdout() io.ReadCloser                     { return nil }
func (*fakeHandle) Stderr() io.ReadCloser                     { return nil }
func (*fakeHandle) Control() io.ReadWriteCloser               { return nil }
func (h *fakeHandle) Settled() <-chan struct{}                { return h.done }
func (h *fakeHandle) Done() (subprocess.Outcome, error)       { <-h.done; return h.outcome, h.err }
func (*fakeHandle) Terminate()                                {}
func (*fakeHandle) WaitForExit(context.Context) (bool, error) { return true, nil }
func (h *fakeHandle) Collected() subprocess.CollectedOutputs {
	return subprocess.CollectedOutputs{Stdout: h.stdout, Stderr: h.stderr}
}

// capturingRuntime records spawn specs; each spawn returns the next handle
// (settled immediately with exit 0 unless the test supplies one).
type capturingRuntime struct {
	subprocess.Runtime
	mu       sync.Mutex
	specs    []subprocess.SpawnSpec
	stderr   string
	next     *fakeHandle
	spawnErr error
}

func (r *capturingRuntime) Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.specs = append(r.specs, spec)
	if r.spawnErr != nil {
		return nil, r.spawnErr
	}
	h := r.next
	r.next = nil
	if h == nil {
		h = r.handle()
		h.settle(subprocess.Outcome{ExitCode: new(int)}, nil)
	}
	return h, nil
}

func (r *capturingRuntime) handle() *fakeHandle {
	empty := ""
	return &fakeHandle{stdout: textReader{&r.mu, &empty}, stderr: textReader{&r.mu, &r.stderr}, done: make(chan struct{})}
}

type runtimePlugin struct{ runtime subprocess.Runtime }

func (runtimePlugin) Name() string { return "FakeSubprocessRuntime" }
func (p runtimePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(subprocess.Key, p.runtime)
	return err
}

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

func bench(t *testing.T, runtime subprocess.Runtime, cfg map[string]any) *PwshLocalExecutor {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { root.DisposeAll() })
	mount(t, root, runtimePlugin{runtime}, nil)
	p := &Plugin{}
	var value any
	if cfg != nil {
		value = cfg
	}
	mount(t, root, p, value)
	return p.Executor
}

func execute(t *testing.T, e *PwshLocalExecutor, r shell.ShellExecRequest) shell.ShellExecution {
	t.Helper()
	spec, err := e.Resolve(r)
	if err != nil {
		t.Fatal(err)
	}
	ex, err := e.Execute(spec)
	if err != nil {
		t.Fatal(err)
	}
	return ex
}

func TestRunsEveryCommandAsOneArgvElementUnderTheEncodingPreamble(t *testing.T) {
	runtime := &capturingRuntime{}
	e := bench(t, runtime, nil)
	if _, err := execute(t, e, shell.ShellExecRequest{Command: "Write-Output 你好"}).Result(); err != nil {
		t.Fatal(err)
	}
	if len(runtime.specs) != 1 {
		t.Fatal(len(runtime.specs))
	}
	argv := runtime.specs[0].Argv
	if !reflect.DeepEqual(argv[1:5], []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command"}) || argv[5] != ENCODING_PREAMBLE+"Write-Output 你好" || len(argv) != 6 {
		t.Fatal(argv)
	}
	if !strings.Contains(ENCODING_PREAMBLE, "[Console]::OutputEncoding") || !strings.Contains(ENCODING_PREAMBLE, "$OutputEncoding") {
		t.Fatal("preamble")
	}
	env := runtime.specs[0].Env
	if *env["NO_COLOR"] != "1" || *env["PAGER"] != "cat" || *env["GIT_PAGER"] != "cat" || env["TERM"] != nil {
		t.Fatal(env)
	}
}

func TestReportsUnreadStderrAndAProviderRejectionExactlyOnce(t *testing.T) {
	runtime := &capturingRuntime{stderr: "target stderr"}
	h := runtime.handle()
	runtime.next = h
	e := bench(t, runtime, nil)
	proc := execute(t, e, shell.ShellExecRequest{Command: "Write-Output maybe-ran", OnExpiry: shell.ExpiryNone})
	h.settle(subprocess.Outcome{}, errors.New("provider lost the direct outcome"))
	<-proc.Done()
	out := proc.ReadOutput().Delta
	if proc.Status() != shell.StatusKilled || !strings.Contains(out, "target stderr") || !strings.Contains(out, "subprocess failed before reporting an outcome:") || strings.Contains(out, "spawn failed:") || proc.ReadOutput().Delta != "" {
		t.Fatal(out)
	}
}

type unprintable struct{}

func (unprintable) Error() string { panic("provider formatting must not escape") }

func TestSettlesAnUnprintableProviderRejection(t *testing.T) {
	runtime := &capturingRuntime{}
	h := runtime.handle()
	runtime.next = h
	e := bench(t, runtime, nil)
	proc := execute(t, e, shell.ShellExecRequest{Command: "Write-Output maybe-ran", OnExpiry: shell.ExpiryNone})
	h.settle(subprocess.Outcome{}, unprintable{})
	<-proc.Done()
	if proc.Status() != shell.StatusKilled || !strings.Contains(proc.ReadOutput().Delta, "unprintable provider failure") || proc.ReadOutput().Delta != "" {
		t.Fatal(proc.Status())
	}
}

func TestRejectionsAfterAbortOrKillAreTerminalOutcomes(t *testing.T) {
	runtime := &capturingRuntime{}
	e := bench(t, runtime, nil)
	h := runtime.handle()
	runtime.next = h
	ctx, cancel := context.WithCancel(context.Background())
	ex := execute(t, e, shell.ShellExecRequest{Command: "x", OnExpiry: shell.ExpiryNone, Signal: ctx})
	cancel()
	h.settle(subprocess.Outcome{}, context.Cause(ctx))
	<-ex.Done()
	if r, err := ex.Result(); err != nil || ex.Status() != shell.StatusKilled || !r.Aborted || r.TimedOut || r.ExitCode != nil || ex.ReadOutput().Delta != "" {
		t.Fatalf("%+v %v", r, err)
	}
	h = runtime.handle()
	runtime.next = h
	ex = execute(t, e, shell.ShellExecRequest{Command: "x", OnExpiry: shell.ExpiryNone})
	if !ex.Kill() {
		t.Fatal("kill")
	}
	h.settle(subprocess.Outcome{}, errors.New("subprocess terminated before target start"))
	<-ex.Done()
	if r, err := ex.Result(); err != nil || ex.Status() != shell.StatusKilled || r.Aborted || r.TimedOut || r.ExitCode != nil {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestPreservesAnExplicitKillStampAndMapsAnAbortedDirectOutcomeToKilled(t *testing.T) {
	runtime := &capturingRuntime{}
	e := bench(t, runtime, nil)
	h := runtime.handle()
	runtime.next = h
	killed := execute(t, e, shell.ShellExecRequest{Command: "x", OnExpiry: shell.ExpiryNone})
	killed.Kill()
	h.settle(subprocess.Outcome{ExitCode: new(int)}, nil)
	<-killed.Done()
	if killed.Status() != shell.StatusKilled || *killed.ExitCode() != 0 {
		t.Fatal(killed.Status())
	}
	h = runtime.handle()
	runtime.next = h
	ctx, cancel := context.WithCancel(context.Background())
	aborted := execute(t, e, shell.ShellExecRequest{Command: "x", OnExpiry: shell.ExpiryNone, Signal: ctx})
	cancel()
	h.settle(subprocess.Outcome{ExitCode: new(int)}, nil)
	<-aborted.Done()
	if aborted.Status() != shell.StatusKilled {
		t.Fatal(aborted.Status())
	}
}

func TestBackgroundSpawnFailureServesTheNoteAsTheWholeObservedStderr(t *testing.T) {
	runtime := &capturingRuntime{}
	h := runtime.handle()
	h.settle(subprocess.Outcome{}, errors.New("spawn pwsh ENOENT"))
	runtime.next = h
	e := bench(t, runtime, nil)
	proc := execute(t, e, shell.ShellExecRequest{Command: "Write-Output hi", OnExpiry: shell.ExpiryNone})
	<-proc.Done()
	note := "subprocess failed before reporting an outcome: Error: spawn pwsh ENOENT"
	n := int64(len(note))
	if proc.Status() != shell.StatusKilled ||
		proc.Observed().Stderr.ReadFromByte(0) != (subprocess.OutputRead{Text: note, NextOffset: n}) ||
		proc.Observed().Stderr.ReadFromByte(n) != (subprocess.OutputRead{NextOffset: n}) ||
		proc.Observed().Stdout.ReadFromByte(0).Text != "" ||
		proc.ReadOutput().Delta != "[stderr]\n"+note || proc.ReadOutput().Delta != "" {
		t.Fatal(proc.Observed().Stderr.ReadFromByte(0))
	}
}

func TestASynchronousSpawnThrowIsContained(t *testing.T) {
	runtime := &capturingRuntime{spawnErr: errors.New("sync spawn boom")}
	e := bench(t, runtime, nil)
	proc := execute(t, e, shell.ShellExecRequest{Command: "Write-Output never", OnExpiry: shell.ExpiryNone})
	<-proc.Done()
	note := "subprocess failed before reporting an outcome: Error: sync spawn boom"
	n := int64(len(note))
	if proc.Status() != shell.StatusKilled ||
		proc.Observed().Stderr.ReadFromByte(0) != (subprocess.OutputRead{Text: note, NextOffset: n}) ||
		proc.Observed().Stdout.ReadFromByte(0) != (subprocess.OutputRead{}) ||
		proc.ReadOutput().Delta != "[stderr]\n"+note || proc.ReadOutput().Delta != "" {
		t.Fatal(proc.Status())
	}
	if _, err := proc.Result(); err == nil || err.Error() != "sync spawn boom" {
		t.Fatal(err)
	}
}

func TestHangingBackendAbortClassification(t *testing.T) {
	// Already-aborted caller signal: aborted.
	runtime := &capturingRuntime{}
	e := bench(t, runtime, nil)
	h := runtime.handle()
	runtime.next = h
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	timeoutMs := 20.0
	ex := execute(t, e, shell.ShellExecRequest{Command: "Start-Sleep 30", TimeoutMs: &timeoutMs, Signal: ctx})
	h.settle(subprocess.Outcome{Signal: "SIGTERM"}, nil)
	if r, _ := ex.Result(); ex.Status() != shell.StatusKilled || !r.Aborted || r.TimedOut {
		t.Fatalf("%+v", r)
	}
	// Caller abort before the deadline stays the first cause.
	h = runtime.handle()
	runtime.next = h
	ctx, cancel = context.WithCancel(context.Background())
	ex = execute(t, e, shell.ShellExecRequest{Command: "Start-Sleep 30", TimeoutMs: &timeoutMs, Signal: ctx})
	cancel()
	time.Sleep(40 * time.Millisecond)
	h.settle(subprocess.Outcome{Signal: "SIGTERM"}, nil)
	if r, _ := ex.Result(); !r.Aborted || r.TimedOut {
		t.Fatalf("%+v", r)
	}
}

func TestResolveUsesPwshLocalPrefix(t *testing.T) {
	e := bench(t, &capturingRuntime{}, map[string]any{"graceMs": 0})
	if _, err := e.Resolve(shell.ShellExecRequest{Command: "x"}); err == nil || err.Error() != "pwsh-local: graceMs must be a positive finite number" {
		t.Fatal(err)
	}
}

// settings.spec.ts (volatile references updated directly; the Go loader does
// not hot-update volatiles without remount).
func update(t *testing.T, v *cosmokit.Volatile, value any) {
	t.Helper()
	next, err := cosmokit.CreateVolatile(value)
	if err != nil {
		t.Fatal(err)
	}
	cosmokit.UpdateVolatile(v, next)
}

func TestUsesChangedBudgetsForLaterCommandsWithoutRemounting(t *testing.T) {
	e := bench(t, &capturingRuntime{}, map[string]any{"timeoutMs": 60_000})
	update(t, e.Config.TimeoutMs, 5_000.0)
	update(t, e.Config.MaxOutputBytes, 1_024.0)
	if spec, _ := e.Resolve(shell.ShellExecRequest{Command: "echo ok"}); spec.TimeoutMs != 5_000 || spec.StdoutMaxBytes != 1_024 {
		t.Fatalf("%+v", spec)
	}
	update(t, e.Config.TimeoutMs, 0.0)
	if _, err := e.Resolve(shell.ShellExecRequest{Command: "echo ok"}); err == nil || !strings.Contains(err.Error(), "timeoutMs must be a positive finite number") {
		t.Fatal(err)
	}
}

func TestResolvesAChangedPwshPathWithoutRemounting(t *testing.T) {
	e := bench(t, &capturingRuntime{}, nil)
	initial := e.PwshPath()
	update(t, e.Config.PwshPath, "/opt/pwsh/pwsh")
	if e.PwshPath() != "/opt/pwsh/pwsh" {
		t.Fatal(e.PwshPath())
	}
	update(t, e.Config.PwshPath, nil)
	if e.PwshPath() != initial {
		t.Fatal(e.PwshPath())
	}
}

// --- real pwsh (skipped when absent, as DSH's describe.skipIf(!hasPwsh))

func TestRealPwshRun(t *testing.T) {
	if _, err := exec.LookPath("pwsh"); err != nil {
		t.Skip("pwsh is not installed on this host; DSH skips its real-pwsh suites the same way")
	}
	root := cordis.Root()
	t.Cleanup(func() { root.DisposeAll() })
	mount(t, root, subprocesslocal.Plugin{}, nil)
	p := &Plugin{}
	mount(t, root, p, map[string]any{"timeoutMs": 10_000, "graceMs": 200})
	r, err := execute(t, p.Executor, shell.ShellExecRequest{Command: "Write-Output hi"}).Result()
	if err != nil || *r.ExitCode != 0 || strings.ReplaceAll(r.Stdout.Text, "\r\n", "\n") != "hi\n" || r.TimeoutMs != 10_000 {
		t.Fatalf("%+v %v", r, err)
	}
}
