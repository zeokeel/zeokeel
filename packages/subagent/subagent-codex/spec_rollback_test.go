// Remaining startup-rollback cases of DSH
// packages/subagent/subagent-codex/tests/subagent-codex.spec.ts
// ("rejects before spawn when pre-aborted and rolls back startup failures",
// "rolls back an abort that wins immediately after thread creation").
//
// DSH drives these through `fakeChild()` (a scripted in-memory subprocess
// handle) and `vi.spyOn` on the child handle. The Go port drives the same
// lifecycle stages through the two seams it has: a real subprocess that
// re-executes this test binary as a fake `codex app-server`, and a scripted
// `subprocess.Handle` for the host-side spawn/cleanup failures that no real
// child can produce on demand.

package subagentcodex_test

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	subagentcodex "github.com/zeokeel/zeokeel/packages/subagent/subagent-codex"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// echoSecret marks a host failure that must never reach the caller.
const echoSecret = "SECRET_TOKEN"

// startupFacts returns the fixed facts of one startup rejection, digging
// through the aggregate shape a cleanup failure adds.
func startupFacts(t *testing.T, err error) subagentcodex.CodexFailureFacts {
	t.Helper()
	if err == nil {
		t.Fatal("startup must reject")
	}
	var failure *subagentcodex.CodexRunFailure
	if !errors.As(err, &failure) {
		t.Fatalf("rejection is not a run failure: %v", err)
	}
	return failure.Facts
}

// assertHidden asserts the rejection is exactly the fixed diagnostic.
func assertHidden(t *testing.T, err error, want string) {
	t.Helper()
	if !strings.Contains(err.Error(), "Product subagent failure ("+want+")") {
		t.Fatalf("error = %v, want fixed facts %q", err, want)
	}
	if strings.Contains(err.Error(), echoSecret) {
		t.Fatalf("the host failure leaked into the diagnosis: %v", err)
	}
}

// ---------------------------------------------------------- scripted handles

// nopWriteCloser is a discard stdin.
type nopWriteCloser struct{ io.Writer }

// Close implements io.Closer.
func (nopWriteCloser) Close() error { return nil }

// scriptedHandle is one scripted subprocess handle: the Go counterpart of DSH's
// `fakeChild()` for host-side failures that a real child cannot produce.
type scriptedHandle struct {
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	stderr  io.ReadCloser
	outcome subprocess.Outcome
	doneErr error
	waitErr error

	mu          sync.Mutex
	terminated  int
	waited      int
	onTerminate func()

	settled chan struct{}
	once    sync.Once
}

// Stdin implements subprocess.Handle.
func (h *scriptedHandle) Stdin() io.WriteCloser { return h.stdin }

// Stdout implements subprocess.Handle.
func (h *scriptedHandle) Stdout() io.ReadCloser { return h.stdout }

// Stderr implements subprocess.Handle.
func (h *scriptedHandle) Stderr() io.ReadCloser { return h.stderr }

// Control implements subprocess.Handle.
func (h *scriptedHandle) Control() io.ReadWriteCloser { return nil }

// Collected implements subprocess.Handle.
func (h *scriptedHandle) Collected() subprocess.CollectedOutputs {
	return subprocess.CollectedOutputs{}
}

// Done implements subprocess.Handle.
func (h *scriptedHandle) Done() (subprocess.Outcome, error) {
	h.once.Do(func() { close(h.settled) })
	return h.outcome, h.doneErr
}

// Settled implements subprocess.Handle.
func (h *scriptedHandle) Settled() <-chan struct{} { return h.settled }

// Terminate implements subprocess.Handle.
func (h *scriptedHandle) Terminate() {
	h.mu.Lock()
	h.terminated++
	terminate := h.onTerminate
	h.mu.Unlock()
	if terminate != nil {
		terminate()
	}
}

// WaitForExit implements subprocess.Handle.
func (h *scriptedHandle) WaitForExit(context.Context) (bool, error) {
	h.mu.Lock()
	h.waited++
	waitErr := h.waitErr
	h.mu.Unlock()
	if waitErr != nil {
		return false, waitErr
	}
	return true, nil
}

// newScriptedHandle builds a handle whose child already stopped writing: stdout
// is at EOF, so the handshake fails at the wire.
func newScriptedHandle() *scriptedHandle {
	reader, writer := io.Pipe()
	_ = writer.Close()
	return &scriptedHandle{
		stdin:   nopWriteCloser{io.Discard},
		stdout:  reader,
		settled: make(chan struct{}),
	}
}

// scriptedSpec builds a run spec whose spawn returns the scripted handle. The
// argv seam still has to resolve, so it points at this test binary; no process
// is spawned.
func scriptedSpec(t *testing.T, handle subprocess.Handle) subagentcodex.CodexRunSpec {
	t.Helper()
	previous := subagentcodex.CodexAppServerArgv
	subagentcodex.CodexAppServerArgv = func() ([]string, error) {
		return []string{os.Args[0], "app-server", "--stdio"}, nil
	}
	t.Cleanup(func() { subagentcodex.CodexAppServerArgv = previous })
	return subagentcodex.CodexRunSpec{
		Cwd:            t.TempDir(),
		PermissionMode: subagentcodex.PermissionNever,
		DisposeGraceMs: 500,
		Spawn: func(subprocess.SpawnSpec) (subprocess.Handle, error) {
			return handle, nil
		},
	}
}

// ------------------------------------------------------- startup, per stage

// TestCodexStartupRollbackKeepsFixedFactsPerStage ports the staged startup
// matrix: every unpublished failure keeps the stage that failed and hides the
// host cause behind the fixed diagnostic.
func TestCodexStartupRollbackKeepsFixedFactsPerStage(t *testing.T) {
	t.Run("spawn failure is hidden behind initialize facts", func(t *testing.T) {
		service := spawnRuntime(t)
		runSpec := spec(t, service, "happy")
		runSpec.Spawn = func(subprocess.SpawnSpec) (subprocess.Handle, error) {
			return nil, errors.New(echoSecret + " spawn failure")
		}
		_, err := subagentcodex.StartCodexRun(request(t, llm.TextBlock("do it")), runSpec)
		assertHidden(t, err, "product: Codex; stage: initialize; category: unknown")
	})
	t.Run("missing subprocess service is hidden behind initialize facts", func(t *testing.T) {
		runSpec := subagentcodex.CodexRunSpec{
			Cwd:            t.TempDir(),
			PermissionMode: subagentcodex.PermissionNever,
			DisposeGraceMs: 500,
		}
		_, err := subagentcodex.StartCodexRun(request(t, llm.TextBlock("do it")), runSpec)
		assertHidden(t, err, "product: Codex; stage: initialize; category: unknown")
	})
	t.Run("initialize response shape fails at the initialize stage", func(t *testing.T) {
		service := spawnRuntime(t)
		_, err := subagentcodex.StartCodexRun(request(t, llm.TextBlock("do it")), spec(t, service, "init-invalid"))
		assertHidden(t, err, "product: Codex; stage: initialize; category: unknown")
		if strings.Contains(err.Error(), "invalid initialize response") {
			t.Fatalf("the wire detail must stay internal: %v", err)
		}
	})
	t.Run("thread/start rejects a non-ephemeral thread", func(t *testing.T) {
		service := spawnRuntime(t)
		_, err := subagentcodex.StartCodexRun(request(t, llm.TextBlock("do it")), spec(t, service, "bad-thread"))
		assertHidden(t, err, "product: Codex; stage: thread-start; category: unknown")
		if strings.Contains(err.Error(), "did not create an ephemeral thread") {
			t.Fatalf("the wire detail must stay internal: %v", err)
		}
	})
	t.Run("thread/start rejects an empty thread id", func(t *testing.T) {
		service := spawnRuntime(t)
		_, err := subagentcodex.StartCodexRun(request(t, llm.TextBlock("do it")), spec(t, service, "thread-invalid-id"))
		assertHidden(t, err, "product: Codex; stage: thread-start; category: unknown")
		if strings.Contains(err.Error(), "thread/start thread id") {
			t.Fatalf("the wire detail must stay internal: %v", err)
		}
	})
	t.Run("thread/start rejects a missing thread object", func(t *testing.T) {
		service := spawnRuntime(t)
		_, err := subagentcodex.StartCodexRun(request(t, llm.TextBlock("do it")), spec(t, service, "thread-missing"))
		assertHidden(t, err, "product: Codex; stage: thread-start; category: unknown")
		if strings.Contains(err.Error(), "thread/start thread") {
			t.Fatalf("the wire detail must stay internal: %v", err)
		}
	})
	t.Run("child exit during thread/start keeps the thread-start stage", func(t *testing.T) {
		service := spawnRuntime(t)
		_, err := subagentcodex.StartCodexRun(request(t, llm.TextBlock("do it")), spec(t, service, "thread-exit"))
		// The exit is observable (DSH attaches {exitCode: 23}); the wire detail
		// stays internal.
		assertHidden(t, err, "product: Codex; stage: thread-start; category: unknown; exit code: 23")
		if strings.Contains(err.Error(), "protocol stream closed") {
			t.Fatalf("the wire detail must stay internal: %v", err)
		}
		facts := startupFacts(t, err)
		if facts.Outcome == nil || facts.Outcome.ExitCode == nil || *facts.Outcome.ExitCode != 23 {
			t.Fatalf("outcome = %+v", facts.Outcome)
		}
	})
	t.Run("cleanup failure aggregates teardown facts", func(t *testing.T) {
		handle := newScriptedHandle()
		handle.waitErr = errors.New(echoSecret + " wait failure")
		_, err := subagentcodex.StartCodexRun(request(t, llm.TextBlock("do it")), scriptedSpec(t, handle))
		assertHidden(t, err, "product: Codex; stage: initialize; category: unknown")
		assertHidden(t, err, "product: Codex; stage: teardown; category: unknown")
		var aggregate interface{ Unwrap() []error }
		if !errors.As(err, &aggregate) || len(aggregate.Unwrap()) != 2 {
			t.Fatalf("a cleanup failure must keep both failures: %v", err)
		}
	})
	t.Run("abort during cleanup reports the publication boundary", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		handle := newScriptedHandle()
		handle.onTerminate = cancel
		start := subagent.StartRequest{Prompt: []llm.ContentBlock{llm.TextBlock("do it")}, Signal: ctx}
		_, err := subagentcodex.StartCodexRun(start, scriptedSpec(t, handle))
		if err == nil || !strings.Contains(err.Error(), "aborted before run publication") {
			t.Fatalf("error = %v", err)
		}
		if handle.terminated != 1 {
			t.Fatalf("terminate count = %d", handle.terminated)
		}
	})
}

// TestCodexStartupAbortDuringThreadCreationRollsBack ports "rolls back an
// abort that wins immediately after thread creation": the caller aborts while
// the created-thread reply is still in flight, so the run is reaped and
// rejected at the publication boundary instead of being published.
func TestCodexStartupAbortDuringThreadCreationRollsBack(t *testing.T) {
	peer, childInput, childOutput := newWirePeer()
	handle := &scriptedHandle{
		stdin:   childOutput,
		stdout:  childInput,
		settled: make(chan struct{}),
	}
	t.Cleanup(func() {
		_ = childInput.Close()
		_ = childOutput.Close()
	})

	runSpec := scriptedSpec(t, handle)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	start := subagent.StartRequest{Prompt: []llm.ContentBlock{llm.TextBlock("do it")}, Signal: ctx}
	done := make(chan error, 1)
	go func() {
		_, err := subagentcodex.StartCodexRun(start, runSpec)
		done <- err
	}()

	initialize := peer.awaitMethod(t, "initialize")
	peer.send(t, map[string]any{"jsonrpc": "2.0", "id": initialize["id"], "result": map[string]any{}})
	peer.awaitMethod(t, "initialized")
	threadStart := peer.awaitMethod(t, "thread/start")
	if params, ok := threadStart["params"].(map[string]any); !ok || params["ephemeral"] != true {
		t.Fatalf("thread/start params = %v", threadStart["params"])
	}
	// Abort while the thread/start reply is outstanding: the reply carries a
	// usable thread, but the cancellation still wins before publication.
	cancel()

	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "aborted before run publication") {
			t.Fatalf("error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the startup rollback never settled")
	}
	if handle.terminated != 1 {
		t.Fatalf("terminate count = %d", handle.terminated)
	}
}

// TestCodexStderrClosingDuringStartupDoesNotChangeSettlement ports the startup
// half of the DSH stderr cases: the diagnostic stream can die during the
// handshake without becoming a failure authority or delaying publication.
func TestCodexStderrClosingDuringStartupDoesNotChangeSettlement(t *testing.T) {
	service := spawnRuntime(t)
	run, err := subagentcodex.StartCodexRun(request(t, llm.TextBlock("do it")), spec(t, service, "stderr-closed"))
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	result, err := run.Result.Wait(waitCtx(t))
	if err != nil {
		t.Fatalf("result: %v", err)
	}
	if result.StopReason != subagent.StopCompleted || len(result.Output) != 1 || result.Output[0].Text != "child done" {
		t.Fatalf("result = %+v", result)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}
