// Remaining DSH packages/subagent/subagent-acp/tests/subagent-acp.spec.ts cases
// that PARITY.md listed as not yet translated: child environment layering, the
// backend-owned teardown ladder's tiers and failure provenance, the allow
// policy's no-allow-option fallback, the non-message update matrix, and
// cross-run permission-diagnostic isolation. Each case runs against the real
// subprocess seam (a real child process) or a scripted `subprocess.Handle` for
// the ladder's provenance assertions (DSH scripts the handle's verbs too).

package subagentacp_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	subagentacp "github.com/zeokeel/zeokeel/packages/subagent/subagent-acp"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// echoEnvSpec builds a run spec whose child echoes the listed environment
// names back as part of its answer.
func echoEnvSpec(t *testing.T, service subprocess.Runtime, names []string, extra map[string]string) subagentacp.AcpRunSpec {
	t.Helper()
	runSpec := spec(t, service, "happy", subagentacp.PermissionReject)
	runSpec.Env["DSH_FAKE_ACP_ECHO_ENV"] = strings.Join(names, ",")
	for key, value := range extra {
		runSpec.Env[key] = value
	}
	return runSpec
}

// TestAcpChildEnvironmentLayering ports the spec's "child env layering" group:
// the explicit entries merge after the seam's scrub, so ambient
// credential-shaped names never reach the child while the child's own
// explicitly-forwarded key survives.
func TestAcpChildEnvironmentLayering(t *testing.T) {
	t.Run("drops credential-shaped ambient vars but keeps the explicit extras", func(t *testing.T) {
		t.Setenv("ACP_TEST_AMBIENT_SECRET_TOKEN", "leak-me")
		t.Setenv("DEEPSEEK_API_KEY", "ambient-key")
		service := spawnRuntime(t)
		run, err := subagentacp.StartAcpRun(request(t), echoEnvSpec(t, service,
			[]string{"ACP_TEST_AMBIENT_SECRET_TOKEN", "DEEPSEEK_API_KEY"},
			map[string]string{"DEEPSEEK_API_KEY": "explicit"}))
		if err != nil {
			t.Fatalf("start: %v", err)
		}
		defer run.Dispose()
		result, err := run.Result.Wait(waitCtx(t))
		if err != nil {
			t.Fatalf("result: %v", err)
		}
		echo := joined(result.Output)
		if !strings.Contains(echo, "ACP_TEST_AMBIENT_SECRET_TOKEN=absent") {
			t.Fatalf("an ambient credential-shaped name must be scrubbed: %q", echo)
		}
		if !strings.Contains(echo, "DEEPSEEK_API_KEY=explicit") {
			t.Fatalf("the explicit entry must win over the ambient one: %q", echo)
		}
	})

	t.Run("forwards explicit DSH_* config entries to the child", func(t *testing.T) {
		// The seam's scrub drops only the AMBIENT DSH_* namesakes; an explicit
		// config entry merges after it and the child must see the value.
		t.Setenv("DSH_ACP_AMBIENT_FACT", "must-not-leak")
		service := spawnRuntime(t)
		run, err := subagentacp.StartAcpRun(request(t), echoEnvSpec(t, service,
			[]string{"DSH_ACP_TEST_FACT", "DSH_ACP_AMBIENT_FACT"},
			map[string]string{"DSH_ACP_TEST_FACT": "managed"}))
		if err != nil {
			t.Fatalf("start: %v", err)
		}
		defer run.Dispose()
		result, err := run.Result.Wait(waitCtx(t))
		if err != nil {
			t.Fatalf("result: %v", err)
		}
		echo := joined(result.Output)
		if !strings.Contains(echo, "DSH_ACP_TEST_FACT=managed") {
			t.Fatalf("an explicit DSH_* entry must reach the child: %q", echo)
		}
		if !strings.Contains(echo, "DSH_ACP_AMBIENT_FACT=absent") {
			t.Fatalf("an ambient DSH_* name must be scrubbed: %q", echo)
		}
	})
}

// TestAcpConsumesANonMessageUpdateWithoutOutput ports "consumes a non-message
// update (a thought) without adding it to the output": the backend consumes the
// thought chunk and an unknown update kind but only message text becomes output.
func TestAcpConsumesANonMessageUpdateWithoutOutput(t *testing.T) {
	service := spawnRuntime(t)
	run, err := subagentacp.StartAcpRun(request(t), spec(t, service, "thought", subagentacp.PermissionReject))
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer run.Dispose()
	result, err := run.Result.Wait(waitCtx(t))
	if err != nil {
		t.Fatalf("result: %v", err)
	}
	if result.StopReason != subagent.StopCompleted {
		t.Fatalf("stop = %q", result.StopReason)
	}
	if text := joined(result.Output); text != "child answer" {
		t.Fatalf("only message text may be output: %q", text)
	}
}

// TestAcpPermissionAllowWithoutAnAllowOptionFallsBackToCancelled ports "falls
// back to cancelled under the allow policy when the child offers no allow
// option": nothing is selectable, so the client answers cancelled.
func TestAcpPermissionAllowWithoutAnAllowOptionFallsBackToCancelled(t *testing.T) {
	service := spawnRuntime(t)
	run, err := subagentacp.StartAcpRun(request(t), spec(t, service, "permission-reject", subagentacp.PermissionAllow))
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer run.Dispose()
	result, err := run.Result.Wait(waitCtx(t))
	if err != nil {
		t.Fatalf("result: %v", err)
	}
	if result.StopReason != subagent.StopCompleted {
		t.Fatalf("stop = %q", result.StopReason)
	}
	if !strings.Contains(joined(result.Output), "[cancelled:]") {
		t.Fatalf("an allow policy with no allow option must answer cancelled: %+v", result.Output)
	}
}

// TestAcpPermissionDiagnosticsStayIsolatedAcrossConcurrentRuns ports "keeps
// permission diagnostics isolated across concurrent runs": two overlapping
// children hold separate permission facts, so neither run's diagnostic names
// the other's policy.
func TestAcpPermissionDiagnosticsStayIsolatedAcrossConcurrentRuns(t *testing.T) {
	service := spawnRuntime(t)
	start := func(permission subagentacp.PermissionPolicy, kind string) *subagent.Run {
		t.Helper()
		runSpec := spec(t, service, "happy", permission)
		runSpec.Env["DSH_FAKE_ACP_PERMISSION"] = "1"
		runSpec.Env["DSH_FAKE_ACP_TOOL_KIND"] = kind
		runSpec.Env["DSH_FAKE_ACP_STOP"] = "max_turn_requests"
		run, err := subagentacp.StartAcpRun(request(t), runSpec)
		if err != nil {
			t.Fatalf("start: %v", err)
		}
		return run
	}
	allowed := start(subagentacp.PermissionAllow, "execute")
	denied := start(subagentacp.PermissionReject, "edit")
	allowedResult, err := allowed.Result.Wait(waitCtx(t))
	if err != nil {
		t.Fatalf("allowed result: %v", err)
	}
	deniedResult, err := denied.Result.Wait(waitCtx(t))
	if err != nil {
		t.Fatalf("denied result: %v", err)
	}
	if !strings.Contains(allowedResult.Diagnostic, "policy: allow; request: execute; decision: allowed") {
		t.Fatalf("allowed diagnostic = %q", allowedResult.Diagnostic)
	}
	if strings.Contains(allowedResult.Diagnostic, "policy: reject") {
		t.Fatalf("allowed diagnostic leaked the other run: %q", allowedResult.Diagnostic)
	}
	if !strings.Contains(deniedResult.Diagnostic, "policy: reject; request: edit; decision: denied") {
		t.Fatalf("denied diagnostic = %q", deniedResult.Diagnostic)
	}
	if strings.Contains(deniedResult.Diagnostic, "policy: allow") {
		t.Fatalf("denied diagnostic leaked the other run: %q", deniedResult.Diagnostic)
	}
	if err := allowed.Dispose(); err != nil {
		t.Fatalf("dispose allowed: %v", err)
	}
	if err := denied.Dispose(); err != nil {
		t.Fatalf("dispose denied: %v", err)
	}
}

// shellHandle spawns one real shell command through the subprocess seam.
func shellHandle(t *testing.T, service subprocess.Runtime, source string, stdinPipe bool) subprocess.Handle {
	t.Helper()
	stdin := subprocess.StdinMode{Kind: subprocess.StdinIgnore}
	if stdinPipe {
		stdin = subprocess.StdinMode{Kind: subprocess.StdinPipe}
	}
	handle, err := service.Spawn(subprocess.SpawnSpec{
		Argv: []string{"/bin/sh", "-c", source},
		Cwd:  t.TempDir(),
		Stdio: subprocess.Stdio{
			Stdin:  stdin,
			Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: 4096}),
			Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 4096}),
		},
		GraceMs: 100,
	})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	return handle
}

// TestDisposeAcpChildTiers ports "disposeAcpChild (the backend-owned teardown
// ladder over seam verbs)" tiers 1-3: the cooperative EOF exit, the EOF-deaf
// child that reaches the host terminate outcome, and the TERM-trapping child
// that reaches force termination.
func TestDisposeAcpChildTiers(t *testing.T) {
	t.Run("tier 1: a cooperative child exits on stdin EOF without any signal", func(t *testing.T) {
		service := spawnRuntime(t)
		// `cat` exits at EOF on stdin, so no signal is needed.
		handle := shellHandle(t, service, "exec cat >/dev/null", true)
		if err := subagentacp.DisposeAcpChild(handle, 5_000); err != nil {
			t.Fatalf("dispose: %v", err)
		}
		outcome, err := handle.Done()
		if err != nil {
			t.Fatalf("done: %v", err)
		}
		if outcome.ExitCode == nil || *outcome.ExitCode != 0 {
			t.Fatalf("tier 1 must exit 0 on its own: %+v", outcome)
		}
		if outcome.Signal != "" {
			t.Fatalf("tier 1 must not be signalled: %+v", outcome)
		}
	})

	t.Run("tier 2: an EOF-deaf child reaches the host terminate outcome", func(t *testing.T) {
		service := spawnRuntime(t)
		handle := shellHandle(t, service, "exec /bin/sleep 60", true)
		if err := subagentacp.DisposeAcpChild(handle, 100); err != nil {
			t.Fatalf("dispose: %v", err)
		}
		outcome, err := handle.Done()
		if err != nil {
			t.Fatalf("done: %v", err)
		}
		if outcome.Signal != "SIGTERM" {
			t.Fatalf("tier 2 must reach the terminate outcome: %+v", outcome)
		}
	})

	t.Run("tier 3: a TERM-trapping child reaches the host force-termination outcome", func(t *testing.T) {
		service := spawnRuntime(t)
		// Ignore SIGTERM, then prove the ladder escalates to SIGKILL.
		handle := shellHandle(t, service, "trap '' TERM; echo armed; while :; do sleep 0.05; done", true)
		deadline := time.Now().Add(5 * time.Second)
		for {
			if reader := handle.Collected().Stdout; reader != nil {
				if strings.Contains(reader.ReadFromByte(0).Text, "armed") {
					break
				}
			}
			if time.Now().After(deadline) {
				t.Fatal("the child never armed its TERM trap")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err := subagentacp.DisposeAcpChild(handle, 50); err != nil {
			t.Fatalf("dispose: %v", err)
		}
		outcome, err := handle.Done()
		if err != nil {
			t.Fatalf("done: %v", err)
		}
		if outcome.Signal != "SIGKILL" {
			t.Fatalf("tier 3 must reach the force-termination outcome: %+v", outcome)
		}
	})

	t.Run("observes a settled child and returns without a process to reap", func(t *testing.T) {
		service := spawnRuntime(t)
		// A child that already exited has nothing to reap: the ladder resolves
		// without signalling it.
		handle := shellHandle(t, service, "exit 0", true)
		if _, err := handle.Done(); err != nil {
			t.Fatalf("done: %v", err)
		}
		if err := subagentacp.DisposeAcpChild(handle, 1_000); err != nil {
			t.Fatalf("dispose: %v", err)
		}
	})
}

// scriptedWait is one scripted WaitForExit outcome.
type scriptedWait struct {
	exited  bool
	err     error
	holds   bool
	release <-chan struct{}
}

// scriptedHandle is the Go analogue of the spec's scripted `SubprocessHandle`:
// it scripts the two observation verbs the ladder uses, in call order.
type scriptedHandle struct {
	mu        sync.Mutex
	stdin     io.WriteCloser
	exits     []scriptedWait
	calls     []string
	terminate int
}

func (h *scriptedHandle) Stdin() io.WriteCloser       { return h.stdin }
func (h *scriptedHandle) Stdout() io.ReadCloser       { return nil }
func (h *scriptedHandle) Stderr() io.ReadCloser       { return nil }
func (h *scriptedHandle) Control() io.ReadWriteCloser { return nil }
func (h *scriptedHandle) Collected() subprocess.CollectedOutputs {
	return subprocess.CollectedOutputs{}
}
func (h *scriptedHandle) Done() (subprocess.Outcome, error) { return subprocess.Outcome{}, nil }
func (h *scriptedHandle) Settled() <-chan struct{} {
	closed := make(chan struct{})
	close(closed)
	return closed
}
func (h *scriptedHandle) Terminate() {
	h.mu.Lock()
	h.terminate++
	h.calls = append(h.calls, "terminate")
	h.mu.Unlock()
}

// snapshotCalls copies the observed verb sequence.
func (h *scriptedHandle) snapshotCalls() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.calls...)
}

// terminateCount reports how often Terminate was called.
func (h *scriptedHandle) terminateCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.terminate
}

// WaitForExit replays the scripted outcomes in observation order. A holding
// step blocks until its release channel closes (bounded waits also unblock on
// their own context, which the ladder uses for the EOF grace).
func (h *scriptedHandle) WaitForExit(ctx context.Context) (bool, error) {
	label := "wait for exit"
	if ctx != nil {
		label = "wait for EOF"
	}
	h.mu.Lock()
	h.calls = append(h.calls, label)
	h.mu.Unlock()
	h.mu.Lock()
	exits := h.exits
	if len(exits) == 0 {
		h.mu.Unlock()
		if ctx != nil {
			<-ctx.Done()
			return false, nil
		}
		return true, nil
	}
	next := exits[0]
	h.exits = h.exits[1:]
	h.mu.Unlock()
	if next.holds {
		if ctx != nil {
			<-ctx.Done()
			return false, nil
		}
		<-next.release
	}
	return next.exited, next.err
}

// newScriptedHandle builds one scripted handle whose stdin is a closed pipe.
func newScriptedHandle(exits ...scriptedWait) *scriptedHandle {
	_, writer := io.Pipe()
	return &scriptedHandle{stdin: writer, exits: exits}
}

// TestDisposeAcpChildProvenance ports the ladder's provenance cases: the final
// wait is authoritative (no clock can stand in for the owner's exit proof), and
// both observation failures are preserved in order.
func TestDisposeAcpChildProvenance(t *testing.T) {
	t.Run("waits for observed tree exit after the EOF grace and termination request", func(t *testing.T) {
		// The EOF observation is bounded (it times out), the final one is not:
		// resolving requires the process owner's exit proof.
		release := make(chan struct{})
		handle := newScriptedHandle(
			scriptedWait{holds: true},
			scriptedWait{holds: true, exited: true, release: release},
		)
		done := make(chan error, 1)
		go func() { done <- subagentacp.DisposeAcpChild(handle, 30) }()
		deadline := time.After(2 * time.Second)
		for {
			if len(handle.snapshotCalls()) >= 3 {
				break
			}
			select {
			case err := <-done:
				t.Fatalf("dispose resolved before the exit proof: %v", err)
			case <-deadline:
				t.Fatalf("calls = %v", handle.snapshotCalls())
			case <-time.After(5 * time.Millisecond):
			}
		}
		select {
		case err := <-done:
			t.Fatalf("dispose resolved before the exit proof: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatalf("dispose: %v", err)
		}
		want := []string{"wait for EOF", "terminate", "wait for exit"}
		if calls := handle.snapshotCalls(); strings.Join(calls, ",") != strings.Join(want, ",") {
			t.Fatalf("calls = %v, want %v", calls, want)
		}
	})

	t.Run("still terminates and performs the final wait when the EOF wait rejects", func(t *testing.T) {
		initialFailure := errors.New("initial range observation failed")
		handle := newScriptedHandle(scriptedWait{err: initialFailure}, scriptedWait{exited: true})
		err := subagentacp.DisposeAcpChild(handle, 1_000)
		if !errors.Is(err, initialFailure) {
			t.Fatalf("error = %v", err)
		}
		if handle.terminateCount() != 1 {
			t.Fatalf("terminate count = %d", handle.terminateCount())
		}
		want := []string{"wait for EOF", "terminate", "wait for exit"}
		if calls := handle.snapshotCalls(); strings.Join(calls, ",") != strings.Join(want, ",") {
			t.Fatalf("calls = %v", calls)
		}
	})

	t.Run("preserves both wait failures in observation order", func(t *testing.T) {
		initialFailure := errors.New("initial range observation failed")
		finalFailure := errors.New("final range observation failed")
		handle := newScriptedHandle(scriptedWait{err: initialFailure}, scriptedWait{err: finalFailure})
		err := subagentacp.DisposeAcpChild(handle, 1_000)
		if err == nil {
			t.Fatal("both failures must surface")
		}
		aggregate, ok := err.(interface{ Unwrap() []error })
		if !ok {
			t.Fatalf("error must aggregate both failures: %v", err)
		}
		causes := aggregate.Unwrap()
		if len(causes) != 2 || !errors.Is(causes[0], initialFailure) || !errors.Is(causes[1], finalFailure) {
			t.Fatalf("causes = %v", causes)
		}
	})
}

// compile-time check that the scripted handle is a seam handle.
var _ subprocess.Handle = (*scriptedHandle)(nil)
