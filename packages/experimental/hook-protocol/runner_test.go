// Port of DSH packages/experimental/hook-protocol/tests/runner.spec.ts.

package hookprotocol_test

import (
	"context"
	"errors"
	"testing"

	hookprotocol "github.com/zeokeel/zeokeel/packages/experimental/hook-protocol"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// stubReader is the inert observed-stream reader the spec's recording executor
// hands out.
type stubReader struct{}

func (stubReader) ReadFromByte(fromByte int64) subprocess.OutputRead {
	return subprocess.OutputRead{Text: "", NextOffset: fromByte}
}

// recordingShell is the spec's duck-typed ShellExecutor: it records the
// resolved spec and lets the test decide the run's outcome. The REAL executor
// is exercised end-to-end by the hook-bridge plugins that consume this library,
// not here.
type recordingShell struct {
	result func(spec shell.ShellExecSpec) (shell.ShellRunResult, error)
	specs  []shell.ShellExecSpec
}

func (r *recordingShell) Resolve(request shell.ShellExecRequest) (shell.ShellExecSpec, error) {
	// Carry the request through verbatim, defaulting the required spec fields —
	// exactly what the real executor's resolve does for the fields RunHook sets.
	spec := shell.ShellExecSpec{
		Command:        request.Command,
		Workdir:        "/stub",
		TimeoutMs:      0,
		OnExpiry:       shell.ExpiryKill,
		StdoutMaxBytes: 64_000,
		Signal:         request.Signal,
		Stdin:          request.Stdin,
		Env:            request.Env,
		SandboxPolicy:  request.SandboxPolicy,
	}
	if request.Workdir != nil {
		spec.Workdir = *request.Workdir
	}
	if request.TimeoutMs != nil {
		spec.TimeoutMs = *request.TimeoutMs
	}
	if request.OnExpiry != "" {
		spec.OnExpiry = request.OnExpiry
	}
	if request.StdoutMaxBytes != nil {
		spec.StdoutMaxBytes = *request.StdoutMaxBytes
	}
	return spec, nil
}

func (r *recordingShell) Execute(spec shell.ShellExecSpec) (shell.ShellExecution, error) {
	r.specs = append(r.specs, spec)
	return &recordingExecution{result: r.result, spec: spec}, nil
}

// recordingExecution is the inert live handle: only Result() is consulted.
type recordingExecution struct {
	result func(spec shell.ShellExecSpec) (shell.ShellRunResult, error)
	spec   shell.ShellExecSpec
}

func (*recordingExecution) Status() shell.ShellProcessStatus { return shell.StatusCompleted }
func (*recordingExecution) ExitCode() *int                   { return nil }
func (*recordingExecution) Signal() string                   { return "" }
func (*recordingExecution) Sandbox() *shell.ShellSandboxInfo { return nil }
func (*recordingExecution) ReadOutput() shell.ShellProcessRead {
	return shell.ShellProcessRead{}
}
func (*recordingExecution) Observed() shell.ShellObservedStreams {
	return shell.ShellObservedStreams{Stdout: stubReader{}, Stderr: stubReader{}}
}
func (*recordingExecution) Kill() bool { return false }
func (*recordingExecution) Done() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}
func (e *recordingExecution) Result() (shell.ShellRunResult, error) {
	return e.result(e.spec)
}

// shellResult builds a ShellRunResult with the spec's defaults.
func shellResult(over ...func(*shell.ShellRunResult)) shell.ShellRunResult {
	exit := 0
	result := shell.ShellRunResult{
		ExitCode:  &exit,
		TimeoutMs: 1000,
		Stdout:    subprocess.CollectedOutput{Text: ""},
		Stderr:    subprocess.CollectedOutput{Text: ""},
	}
	for _, apply := range over {
		apply(&result)
	}
	return result
}

func withExit(code int) func(*shell.ShellRunResult) {
	return func(result *shell.ShellRunResult) { result.ExitCode = &code }
}

func withSignalExit(signal string) func(*shell.ShellRunResult) {
	return func(result *shell.ShellRunResult) {
		result.ExitCode = nil
		result.Signal = signal
	}
}

func withStdout(text string) func(*shell.ShellRunResult) {
	return func(result *shell.ShellRunResult) { result.Stdout = subprocess.CollectedOutput{Text: text} }
}

func withStderr(text string) func(*shell.ShellRunResult) {
	return func(result *shell.ShellRunResult) { result.Stderr = subprocess.CollectedOutput{Text: text} }
}

// clock returns +5ms per call (DSH's `t += 5`), so a run reports 5ms.
func clock() func() float64 {
	now := 0.0
	return func() float64 {
		now += 5
		return now
	}
}

func testSignal() context.Context { return context.Background() }

func newRecordingShell(t *testing.T, run func(spec shell.ShellExecSpec) (shell.ShellRunResult, error)) *recordingShell {
	t.Helper()
	return &recordingShell{result: run}
}

func TestRunHookPayloadEnvAndStdinPlumbing(t *testing.T) {
	t.Run("serializes the payload to stdin (with trailing newline when requested)", func(t *testing.T) {
		bash := newRecordingShell(t, func(shell.ShellExecSpec) (shell.ShellRunResult, error) {
			return shellResult(), nil
		})
		hookprotocol.RunHook(bash, hookprotocol.CommandHook{Command: "my-hook.sh"}, hookprotocol.RunHookOptions{
			Payload:          map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash"},
			Signal:           testSignal(),
			DefaultTimeoutMs: 60000,
			TrailingNewline:  true,
		}, clock())
		want := `{"hook_event_name":"PreToolUse","tool_name":"Bash"}`
		if bash.specs[0].Stdin == nil || *bash.specs[0].Stdin != want+"\n" {
			t.Fatalf("stdin = %v", bash.specs[0].Stdin)
		}
		if bash.specs[0].Command != "my-hook.sh" {
			t.Fatalf("command = %q", bash.specs[0].Command)
		}
	})

	t.Run("omits the trailing newline when trailingNewline is false (Codex)", func(t *testing.T) {
		bash := newRecordingShell(t, func(shell.ShellExecSpec) (shell.ShellRunResult, error) {
			return shellResult(), nil
		})
		hookprotocol.RunHook(bash, hookprotocol.CommandHook{Command: "h"}, hookprotocol.RunHookOptions{
			Payload: map[string]any{"a": 1}, Signal: testSignal(), DefaultTimeoutMs: 1000,
		}, clock())
		if bash.specs[0].Stdin == nil || *bash.specs[0].Stdin != `{"a":1}` {
			t.Fatalf("stdin = %v", bash.specs[0].Stdin)
		}
	})

	t.Run("threads env and cwd into the request", func(t *testing.T) {
		bash := newRecordingShell(t, func(shell.ShellExecSpec) (shell.ShellRunResult, error) {
			return shellResult(), nil
		})
		workdir := "/work"
		hookprotocol.RunHook(bash, hookprotocol.CommandHook{Command: "h"}, hookprotocol.RunHookOptions{
			Payload: map[string]any{}, Env: map[string]string{"CLAUDE_PROJECT_DIR": "/proj"}, Cwd: &workdir,
			Signal: testSignal(), DefaultTimeoutMs: 1000, TrailingNewline: true,
		}, clock())
		if got := bash.specs[0].Env["CLAUDE_PROJECT_DIR"]; got != "/proj" {
			t.Fatalf("env = %v", bash.specs[0].Env)
		}
		if bash.specs[0].Workdir != "/work" {
			t.Fatalf("workdir = %q", bash.specs[0].Workdir)
		}
	})

	t.Run("a per-hook timeoutSec (seconds) overrides the default (ms)", func(t *testing.T) {
		bash := newRecordingShell(t, func(shell.ShellExecSpec) (shell.ShellRunResult, error) {
			return shellResult(), nil
		})
		timeoutSec := 3.0
		hookprotocol.RunHook(bash, hookprotocol.CommandHook{Command: "h", TimeoutSec: &timeoutSec}, hookprotocol.RunHookOptions{
			Payload: map[string]any{}, Signal: testSignal(), DefaultTimeoutMs: 60000, TrailingNewline: true,
		}, clock())
		if bash.specs[0].TimeoutMs != 3000 {
			t.Fatalf("timeoutMs = %v", bash.specs[0].TimeoutMs)
		}
	})

	t.Run("falls back to the default timeout when the hook sets none", func(t *testing.T) {
		bash := newRecordingShell(t, func(shell.ShellExecSpec) (shell.ShellRunResult, error) {
			return shellResult(), nil
		})
		hookprotocol.RunHook(bash, hookprotocol.CommandHook{Command: "h"}, hookprotocol.RunHookOptions{
			Payload: map[string]any{}, Signal: testSignal(), DefaultTimeoutMs: 60000, TrailingNewline: true,
		}, clock())
		if bash.specs[0].TimeoutMs != 60000 {
			t.Fatalf("timeoutMs = %v", bash.specs[0].TimeoutMs)
		}
		if hookprotocol.DefaultHookTimeoutMS != 600_000 {
			t.Fatalf("default = %d", hookprotocol.DefaultHookTimeoutMS)
		}
	})

	t.Run("passes the caller-owned signal through", func(t *testing.T) {
		bash := newRecordingShell(t, func(shell.ShellExecSpec) (shell.ShellRunResult, error) {
			return shellResult(), nil
		})
		signal := testSignal()
		hookprotocol.RunHook(bash, hookprotocol.CommandHook{Command: "h"}, hookprotocol.RunHookOptions{
			Payload: map[string]any{}, Signal: signal, DefaultTimeoutMs: 1000, TrailingNewline: true,
		}, clock())
		if bash.specs[0].Signal != signal {
			t.Fatalf("signal = %v", bash.specs[0].Signal)
		}
	})
}

func TestRunHookOutcomeDecodingAndDuration(t *testing.T) {
	t.Run("decodes a clean exit with structured stdout and reports a duration", func(t *testing.T) {
		bash := newRecordingShell(t, func(shell.ShellExecSpec) (shell.ShellRunResult, error) {
			return shellResult(withStdout(`{"decision":"block","reason":"no"}`)), nil
		})
		got := hookprotocol.RunHook(bash, hookprotocol.CommandHook{Command: "h"}, hookprotocol.RunHookOptions{
			Payload: map[string]any{}, Signal: testSignal(), DefaultTimeoutMs: 1000, TrailingNewline: true,
		}, clock())
		if got.Output.Decision != hookprotocol.DecisionBlock {
			t.Fatalf("decision = %q", got.Output.Decision)
		}
		if got.Output.Reason != "no" {
			t.Fatalf("reason = %q", got.Output.Reason)
		}
		if got.DurationMs != 5 {
			t.Fatalf("durationMs = %v", got.DurationMs)
		}
	})

	t.Run("a signal death (no exit code) decodes as absent exit (non-blocking error)", func(t *testing.T) {
		bash := newRecordingShell(t, func(shell.ShellExecSpec) (shell.ShellRunResult, error) {
			return shellResult(withSignalExit("SIGKILL"), withStderr("killed")), nil
		})
		got := hookprotocol.RunHook(bash, hookprotocol.CommandHook{Command: "h"}, hookprotocol.RunHookOptions{
			Payload: map[string]any{}, Signal: testSignal(), DefaultTimeoutMs: 1000, TrailingNewline: true,
		}, clock())
		if got.Output.ExitCode != nil {
			t.Fatalf("exitCode = %v", *got.Output.ExitCode)
		}
		if got.Output.Decision != "" {
			t.Fatalf("decision = %q", got.Output.Decision)
		}
		if got.Output.Stderr != "killed" {
			t.Fatalf("stderr = %q", got.Output.Stderr)
		}
	})

	t.Run("an execution rejection (infra fault) becomes a non-blocking error, never panics", func(t *testing.T) {
		bash := newRecordingShell(t, func(shell.ShellExecSpec) (shell.ShellRunResult, error) {
			return shell.ShellRunResult{}, errors.New("bad workdir: ENOENT")
		})
		got := hookprotocol.RunHook(bash, hookprotocol.CommandHook{Command: "h"}, hookprotocol.RunHookOptions{
			Payload: map[string]any{}, Signal: testSignal(), DefaultTimeoutMs: 1000, TrailingNewline: true,
		}, clock())
		if got.Output.ExitCode != nil {
			t.Fatalf("exitCode = %v", *got.Output.ExitCode)
		}
		if got.Output.Stderr != "bad workdir: ENOENT" {
			t.Fatalf("stderr = %q", got.Output.Stderr)
		}
		if got.Output.Decision != "" {
			t.Fatalf("decision = %q", got.Output.Decision)
		}
	})

	t.Run("an executor resolve rejection is the same non-blocking error", func(t *testing.T) {
		bash := &failingResolveShell{err: errors.New("missing shell")}
		got := hookprotocol.RunHook(bash, hookprotocol.CommandHook{Command: "h"}, hookprotocol.RunHookOptions{
			Payload: map[string]any{}, Signal: testSignal(), DefaultTimeoutMs: 1000, TrailingNewline: true,
		}, clock())
		if got.Output.Stderr != "missing shell" || got.Output.Decision != "" {
			t.Fatalf("output = %#v", got.Output)
		}
	})

	t.Run("threads expectedEventName so a mismatched hookSpecificOutput block is discarded", func(t *testing.T) {
		bash := newRecordingShell(t, func(shell.ShellExecSpec) (shell.ShellRunResult, error) {
			return shellResult(withStdout(`{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny"}}`)), nil
		})
		expected := "Stop"
		got := hookprotocol.RunHook(bash, hookprotocol.CommandHook{Command: "h"}, hookprotocol.RunHookOptions{
			Payload: map[string]any{}, Signal: testSignal(), DefaultTimeoutMs: 1000, TrailingNewline: true,
			ExpectedEventName: &expected,
		}, clock())
		// A PreToolUse block on a Stop hook is malformed → its decision is
		// discarded.
		if got.Output.HookEventName != "PreToolUse" {
			t.Fatalf("hookEventName = %q", got.Output.HookEventName)
		}
		if got.Output.Decision != "" {
			t.Fatalf("decision = %q", got.Output.Decision)
		}
	})
}

// failingResolveShell rejects in Resolve (an unusable workdir, missing shell).
type failingResolveShell struct{ err error }

func (f *failingResolveShell) Resolve(shell.ShellExecRequest) (shell.ShellExecSpec, error) {
	return shell.ShellExecSpec{}, f.err
}

func (*failingResolveShell) Execute(shell.ShellExecSpec) (shell.ShellExecution, error) {
	return nil, errors.New("unreachable")
}
