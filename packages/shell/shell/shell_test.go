// Ports DSH packages/shell/shell/tests/render.spec.ts and service.spec.ts.

package shell

import (
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

func code(n int) *int { return &n }

func eqStatus(t *testing.T, got ParsedExitStatus, body string, exit *int, signal string) {
	t.Helper()
	if got.Body != body || got.Signal != signal || (got.ExitCode == nil) != (exit == nil) || (exit != nil && *got.ExitCode != *exit) {
		t.Fatalf("got %+v (exit %v), want body %q exit %v signal %q", got, got.ExitCode, body, exit, signal)
	}
}

func TestParseExitStatusCleanExit(t *testing.T) {
	eqStatus(t, ParseExitStatus("hi\n\n"), "hi\n\n", code(0), "")
	eqStatus(t, ParseExitStatus(""), "", code(0), "")
}

func TestParseExitStatusNonZeroExit(t *testing.T) {
	eqStatus(t, ParseExitStatus("oops\n[exit code: 3]"), "oops", code(3), "")
	eqStatus(t, ParseExitStatus("[exit code: 5]"), "[exit code: 5]", code(0), "")
}

func TestParseExitStatusSignalKill(t *testing.T) {
	eqStatus(t, ParseExitStatus("gone\n[killed by signal: SIGKILL]"), "gone", nil, "SIGKILL")
	eqStatus(t, ParseExitStatus("[killed by signal: SIGKILL]"), "[killed by signal: SIGKILL]", code(0), "")
}

func TestParseExitStatusKeepsTimeoutMarkerInBody(t *testing.T) {
	eqStatus(t, ParseExitStatus("slow\n[timed out after 100ms]\n[exit code: 143]"), "slow\n[timed out after 100ms]", code(143), "")
}

type silentReader struct{}

func (silentReader) ReadFromByte(from int64) subprocess.OutputRead {
	return subprocess.OutputRead{NextOffset: from}
}

type stubProcess struct {
	mu     sync.Mutex
	status ShellProcessStatus
	done   chan struct{}
	spec   ShellExecSpec
}

func (p *stubProcess) Status() ShellProcessStatus { p.mu.Lock(); defer p.mu.Unlock(); return p.status }
func (p *stubProcess) ExitCode() *int             { return nil }
func (p *stubProcess) Signal() string             { return "" }
func (p *stubProcess) Done() <-chan struct{}      { return p.done }
func (p *stubProcess) Sandbox() *ShellSandboxInfo { return nil }
func (p *stubProcess) ReadOutput() ShellProcessRead {
	return ShellProcessRead{}
}
func (p *stubProcess) Observed() ShellObservedStreams {
	return ShellObservedStreams{Stdout: silentReader{}, Stderr: silentReader{}}
}
func (p *stubProcess) Kill() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.status != StatusRunning {
		return false
	}
	p.status = StatusKilled
	return true
}
func (p *stubProcess) Result() (ShellRunResult, error) {
	return ShellRunResult{ExitCode: code(0), TimeoutMs: p.spec.TimeoutMs, Stdout: CollectedOutput{Text: "ok"}}, nil
}

type stubExecutor struct{}

func (stubExecutor) SandboxMode() sandbox.SandboxMode { return "" }
func (stubExecutor) Resolve(r ShellExecRequest) (ShellExecSpec, error) {
	spec := ShellExecSpec{Command: r.Command, Workdir: "/stub", TimeoutMs: 1000, OnExpiry: r.OnExpiry, StdoutMaxBytes: 64_000, Signal: r.Signal, SandboxPolicy: r.SandboxPolicy}
	if r.Workdir != nil {
		spec.Workdir = *r.Workdir
	}
	if r.TimeoutMs != nil {
		spec.TimeoutMs = *r.TimeoutMs
	}
	if spec.OnExpiry == "" {
		spec.OnExpiry = ExpiryKill
	}
	if r.StdoutMaxBytes != nil {
		spec.StdoutMaxBytes = *r.StdoutMaxBytes
	}
	return spec, nil
}
func (stubExecutor) Execute(spec ShellExecSpec) (ShellExecution, error) {
	done := make(chan struct{})
	close(done)
	return &stubProcess{status: StatusRunning, done: done, spec: spec}, nil
}

type stubPlugin struct{}

func (stubPlugin) Name() string { return "StubExecutor" }
func (stubPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(Key, ShellExecutor(stubExecutor{}))
	return err
}

func mount(t *testing.T, root cordis.Context) error {
	t.Helper()
	fiber, err := root.Plugin(stubPlugin{}, nil)
	if err == nil {
		err = fiber.Error()
	}
	return err
}

func TestAConcreteExecutorRegistersAsCtxShellAndServesTheAbstractAPI(t *testing.T) {
	root := cordis.Root()
	defer root.DisposeAll()
	if err := mount(t, root); err != nil {
		t.Fatal(err)
	}
	executor, ok := cordis.Get(root, Key)
	if !ok {
		t.Fatal("ctx.shell missing")
	}
	spec, _ := executor.Resolve(ShellExecRequest{Command: "echo hi"})
	if spec.Command != "echo hi" || spec.Workdir != "/stub" || spec.TimeoutMs != 1000 || spec.OnExpiry != ExpiryKill || spec.StdoutMaxBytes != 64_000 || spec.SandboxPolicy != nil {
		t.Fatalf("spec %+v", spec)
	}
	ex, _ := executor.Execute(spec)
	result, err := ex.Result()
	if err != nil || *result.ExitCode != 0 || result.Stdout.Text != "ok" {
		t.Fatalf("result %+v %v", result, err)
	}
	spec.OnExpiry = ExpiryNone
	proc, _ := executor.Execute(spec)
	if proc.Status() != StatusRunning || proc.ReadOutput() != (ShellProcessRead{}) {
		t.Fatal("live handle")
	}
	if !proc.Kill() || proc.Kill() {
		t.Fatal("kill must succeed once")
	}
	<-proc.Done()
}

func TestReportsNoDefaultSandboxModeFromTheBaseSeam(t *testing.T) {
	root := cordis.Root()
	defer root.DisposeAll()
	if err := mount(t, root); err != nil {
		t.Fatal(err)
	}
	executor, _ := cordis.Get(root, Key)
	if executor.SandboxMode() != "" {
		t.Fatal("sandbox mode must be undefined")
	}
}

// The Go kernel words the duplicate-service error itself (DSH: `service
// "shell" has been registered`); the assertion pins only the service name.
func TestLoadingASecondImplementationFails(t *testing.T) {
	root := cordis.Root()
	defer root.DisposeAll()
	if err := mount(t, root); err != nil {
		t.Fatal(err)
	}
	err := mount(t, root)
	if err == nil || !strings.Contains(err.Error(), "shell") {
		t.Fatalf("duplicate: %v", err)
	}
}
