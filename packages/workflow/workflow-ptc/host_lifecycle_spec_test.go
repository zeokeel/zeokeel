// Go tests for the remaining halves of DSH `tests/workflow-ptc.spec.ts`:
// "lifecycle: parse errors, cancellation, termination, disposal" (15 `it`s),
// "process failure and pending child cleanup" (3), and "service API" (4).
//
// PARITY.md maps all 42 spec `it`s onto these tests (and the ones in
// host_test.go, script_parse_test.go, meta_test.go and node_e2e_test.go).

package workflowptc_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/workflow/workflow"
	"github.com/zeokeel/zeokeel/packages/workflow/workflow-ptc"
)

// parked builds a body that parks until the run is cancelled and reports the
// cause, exactly as a long-running script ends under cancellation.
func parked(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
	<-spec.Signal.Done()
	return ptcruntime.PtcRunResult{}, spec.Signal.Err()
}

// waitEnds waits for the run's `workflow/end` emission (it is asynchronous:
// DSH emits it from a `then` on the result).
func waitEnds(t *testing.T, h *harness, want int) {
	t.Helper()
	if !waitFor(t, 5*time.Second, func() bool {
		h.eventsMu.Lock()
		defer h.eventsMu.Unlock()
		return len(h.ends) == want
	}) {
		t.Fatalf("workflow/end fired %d times, want %d", len(h.ends), want)
	}
}

// TestCancelAbortsInFlightChildrenAndSettlesAfterCleanup covers DSH "cancel()
// aborts in-flight children and settles after their cleanup".
func TestCancelAbortsInFlightChildrenAndSettlesAfterCleanup(t *testing.T) {
	provider := &specProvider{name: "spawn"}
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := callBinding(spec, "begin", `{}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if _, err := callBinding(spec, "startChild", `{"prompt":"long job"}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if _, err := callBinding(spec, "progress",
			`[{"type":"agent-start","info":{"seq":1,"label":"long","childId":"spec-child-1"}}]`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		// The guest awaits the child: the run stays live until it is
		// cancelled.
		if _, childErr := callBinding(spec, "childResult", `{"callId":1}`); childErr != nil {
			return ptcruntime.PtcRunResult{}, childErr
		}
		return completed(nil, 1), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: provider})
	run := scripted(t, h, "return 1")
	if !waitFor(t, 5*time.Second, func() bool {
		h.eventsMu.Lock()
		defer h.eventsMu.Unlock()
		return len(h.started) == 1
	}) {
		t.Fatal("the child start was never observed")
	}
	run.Cancel("user stopped it")
	result := run.Result()
	if result.StopReason != workflow.StopCancelled || !strings.Contains(result.Error, "user stopped it") {
		t.Fatalf("result = %+v", result)
	}
	waitEnds(t, h, 1)
	if !provider.run(0).wasDisposed() {
		t.Fatal("the cancelled child was not disposed")
	}
	h.eventsMu.Lock()
	defer h.eventsMu.Unlock()
	if len(h.ended) != 1 || h.ended[0].Seq != 1 || h.ended[0].Outcome != workflow.AgentCancelled {
		t.Fatalf("agent ends = %+v", h.ended)
	}
	// `workflow/end` is the observer's only death signal: it fires for a
	// cancelled run with the settled outcome data.
	want := workflow.WorkflowResultInfo{StopReason: workflow.StopCancelled, Error: result.Error,
		AgentsStarted: result.AgentsStarted}
	if len(h.ends) != 1 || h.ends[0] != want {
		t.Fatalf("run ends = %+v, want %+v", h.ends, want)
	}
}

// TestAnAlreadyAbortedSignalPreventsExecution covers DSH "an already-aborted
// request signal prevents script execution".
func TestAnAlreadyAbortedSignalPreventsExecution(t *testing.T) {
	provider := &specProvider{name: "spawn"}
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	var ran atomic.Bool
	stub.body = func(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		ran.Store(true)
		return completed(nil, 0), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: provider})
	signal, cancel := context.WithCancel(context.Background())
	cancel()
	run := scripted(t, h, "return 123", func(request *workflow.WorkflowStartRequest) {
		request.Signal = signal
	})
	result := run.Result()
	if result.StopReason != workflow.StopCancelled || result.Value != nil {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(result.Error, "workflow signal aborted") {
		t.Fatalf("error = %q", result.Error)
	}
	if ran.Load() {
		t.Fatal("the body ran under an already-aborted signal")
	}
	h.eventsMu.Lock()
	logs := len(h.logs)
	h.eventsMu.Unlock()
	if logs != 0 || provider.count() != 0 {
		t.Fatalf("narration/children = %d / %d", logs, provider.count())
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

// TestCancelWithoutAReasonUsesTheDefault covers the no-reason half of DSH
// "cancel() right after start() cancels before the body runs; the signal
// aborting mid-run cancels like cancel()" (the signal half is
// TestExternalCancellationSettlesCancelled).
func TestCancelWithoutAReasonUsesTheDefault(t *testing.T) {
	provider := &specProvider{name: "spawn"}
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = parked
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: provider})
	run := scripted(t, h, "return await agent('never')")
	run.Cancel("")
	result := run.Result()
	if result.StopReason != workflow.StopCancelled || !strings.Contains(result.Error, "workflow cancelled") {
		t.Fatalf("result = %+v", result)
	}
	if provider.count() != 0 {
		t.Fatalf("a cancelled run started %d children", provider.count())
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

// TestALateExternalAbortCannotChangeASettledRun covers DSH "removes the exact
// external abort callback on first settlement or teardown": the Go run watches
// the signal with a context watcher that ends at the first settlement (or
// teardown), so a late abort has no effect.
func TestALateExternalAbortCannotChangeASettledRun(t *testing.T) {
	var park atomic.Bool
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if park.Load() {
			<-spec.Signal.Done()
			return ptcruntime.PtcRunResult{}, spec.Signal.Err()
		}
		return completed(123.0, 0), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: &specProvider{name: "spawn"}})

	// Settlement: the watcher ends with the result, so a late abort is inert.
	settledController, abortSettled := context.WithCancel(context.Background())
	completedRun := scripted(t, h, "return 123", func(request *workflow.WorkflowStartRequest) {
		request.Signal = settledController
	})
	if result := completedRun.Result(); result.StopReason != workflow.StopCompleted || result.Value != 123.0 {
		t.Fatalf("result = %+v", result)
	}
	abortSettled()
	if again := completedRun.Result(); again.StopReason != workflow.StopCompleted || again.Value != 123.0 {
		t.Fatalf("a late abort changed the settled run: %+v", again)
	}
	if err := completedRun.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}

	// Teardown: disposal settles the run first; the late abort changes nothing.
	park.Store(true)
	teardownController, abortTeardown := context.WithCancel(context.Background())
	parkedRun := scripted(t, h, "await new Promise(() => {})", func(request *workflow.WorkflowStartRequest) {
		request.Signal = teardownController
	})
	if err := parkedRun.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	abortTeardown()
	settled := parkedRun.Result()
	if settled.StopReason != workflow.StopCancelled || !strings.Contains(settled.Error, "workflow disposed") {
		t.Fatalf("teardown result = %+v", settled)
	}
}

// TestAChildStartRacingTheCancelIsRefused covers DSH "a child-start racing the
// host cancel is refused: no child starts after cancellation".
func TestAChildStartRacingTheCancelIsRefused(t *testing.T) {
	provider := &specProvider{name: "spawn"}
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := callBinding(spec, "progress", `[{"type":"log","message":"mark"}]`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		<-spec.Signal.Done()
		if _, err := callBinding(spec, "startChild", `{"prompt":"late"}`); err == nil {
			return ptcruntime.PtcRunResult{}, errors.New("a child started after cancellation")
		}
		return ptcruntime.PtcRunResult{}, spec.Signal.Err()
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: provider})
	run := scripted(t, h, "log('mark')\nreturn await agent('late')")
	if !waitFor(t, 5*time.Second, func() bool {
		h.eventsMu.Lock()
		defer h.eventsMu.Unlock()
		return len(h.logs) == 1
	}) {
		t.Fatal("the body never narrated")
	}
	run.Cancel("cancelled from the log listener")
	result := run.Result()
	if result.StopReason != workflow.StopCancelled {
		t.Fatalf("result = %+v", result)
	}
	if provider.count() != 0 {
		t.Fatalf("%d children started after cancellation", provider.count())
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

// TestPostCancelNarrationIsSuppressed covers DSH "post-cancel narration is
// suppressed host-side, and completion racing a cancel reports cancelled".
func TestPostCancelNarrationIsSuppressed(t *testing.T) {
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := callBinding(spec, "progress", `[{"type":"log","message":"started"}]`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		<-spec.Signal.Done()
		if _, err := callBinding(spec, "progress",
			`[{"type":"phase","title":"late phase"},{"type":"log","message":"late log"}]`); err == nil {
			return ptcruntime.PtcRunResult{}, errors.New("post-cancel narration was accepted")
		}
		return ptcruntime.PtcRunResult{}, spec.Signal.Err()
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: &specProvider{name: "spawn"}})
	run := scripted(t, h, "log('started')\nawait new Promise(() => {})")
	if !waitFor(t, 5*time.Second, func() bool {
		h.eventsMu.Lock()
		defer h.eventsMu.Unlock()
		return len(h.logs) == 1
	}) {
		t.Fatal("the body never narrated")
	}
	run.Cancel("raced the completion")
	result := run.Result()
	if result.StopReason != workflow.StopCancelled || !strings.Contains(result.Error, "raced the completion") {
		t.Fatalf("result = %+v", result)
	}
	h.eventsMu.Lock()
	defer h.eventsMu.Unlock()
	if len(h.logs) != 1 || h.logs[0] != "started" || len(h.phases) != 0 {
		t.Fatalf("narration = %v / %v", h.logs, h.phases)
	}
}

// TestCancelStopsAParkedScript covers DSH "cancel() stops a script parked on a
// promise no hook owns".
func TestCancelStopsAParkedScript(t *testing.T) {
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = parked
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: &specProvider{name: "spawn"}})
	run := scripted(t, h, "await new Promise(() => {})\nreturn 'unreachable'")
	run.Cancel("user aborted")
	result := run.Result()
	if result.StopReason != workflow.StopCancelled || !strings.Contains(result.Error, "user aborted") {
		t.Fatalf("result = %+v", result)
	}
	waitEnds(t, h, 1)
	h.eventsMu.Lock()
	defer h.eventsMu.Unlock()
	want := workflow.WorkflowResultInfo{StopReason: workflow.StopCancelled, Error: result.Error, AgentsStarted: 0}
	if len(h.ends) != 1 || h.ends[0] != want {
		t.Fatalf("run ends = %+v, want %+v", h.ends, want)
	}
}

// TestDisposeStopsAStuckScript covers DSH "dispose() stops a stuck script and
// waits for cancellation".
func TestDisposeStopsAStuckScript(t *testing.T) {
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = parked
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: &specProvider{name: "spawn"}})
	run := scripted(t, h, "await new Promise(() => {})\nreturn 'unreachable'")
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if result := run.Result(); result.StopReason != workflow.StopCancelled {
		t.Fatalf("result = %+v", result)
	}
}

// TestDisposeIsIdempotentAfterCompletion covers DSH "dispose() is idempotent
// and settles cleanly after a completed run".
func TestDisposeIsIdempotentAfterCompletion(t *testing.T) {
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		return completed(1.0, 0), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: &specProvider{name: "spawn"}})
	run := scripted(t, h, "return 1")
	if result := run.Result(); result.StopReason != workflow.StopCompleted || result.Value != 1.0 {
		t.Fatalf("result = %+v", result)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("first dispose: %v", err)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("second dispose: %v", err)
	}
	if result := run.Result(); result.StopReason != workflow.StopCompleted {
		t.Fatalf("dispose changed the settled run: %+v", result)
	}
}

// TestStraysAreAbortedWhenTheScriptSettles covers DSH "strays: children fired
// without await are aborted once the script settles, and dispose() waits for
// their disposal".
func TestStraysAreAbortedWhenTheScriptSettles(t *testing.T) {
	provider := &specProvider{name: "spawn", disposeWait: 40 * time.Millisecond}
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := callBinding(spec, "begin", `{}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if _, err := callBinding(spec, "startChild", `{"prompt":"stray"}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		return completed("done without awaiting", 1), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: provider})
	run := scripted(t, h, "agent('stray')\nreturn 'done without awaiting'")
	result := run.Result()
	if result.StopReason != workflow.StopCompleted {
		t.Fatalf("result = %+v", result)
	}
	// By the time the result settled, the reap finished the slow disposal:
	// no polling here, or the assertion loses its meaning.
	if !provider.run(0).wasDisposed() {
		t.Fatal("the stray child was still live when the run settled")
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if disposals := provider.run(0).disposals(); disposals != 1 {
		t.Fatalf("disposals = %d", disposals)
	}
}

// TestTheSettleReapFiresTheRequestSignal covers DSH "the settle-reap fires the
// request signal too: a provider honoring ONLY the signal winds its stray down
// promptly". The Go activation seam hands providers a startup-scoped signal,
// so the assertion is made where DSH's provider would observe it: the run's
// own controller (the `signal` every child startup derives from) fires as the
// result settles, with the "workflow settled" cause.
func TestTheSettleReapFiresTheRequestSignal(t *testing.T) {
	provider := &signalOnlyProvider{}
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	settled := make(chan string, 1)
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := callBinding(spec, "begin", `{}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if _, err := callBinding(spec, "startChild", `{"prompt":"stray"}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		go func() {
			<-spec.Signal.Done()
			settled <- context.Cause(spec.Signal).Error()
		}()
		return completed("done", 1), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: provider,
		Config: map[string]any{"provider": "signal-only"}})
	run := scripted(t, h, "agent('stray, never awaited')\nreturn 'done'")
	if result := run.Result(); result.StopReason != workflow.StopCompleted {
		t.Fatalf("result = %+v", result)
	}
	select {
	case cause := <-settled:
		if cause != "workflow settled" {
			t.Fatalf("settle cause = %q", cause)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the settle-reap did not fire the run controller")
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

// TestTheSettleReapAbortsAPendingStartBeforeEnd covers DSH "the settle-reap
// aborts a pending provider start before workflow/end".
func TestTheSettleReapAbortsAPendingStartBeforeEnd(t *testing.T) {
	provider := &specProvider{name: "spawn", hold: true}
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := callBinding(spec, "begin", `{}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		// The guest fires the stray without awaiting it.
		go func() { _, _ = callBinding(spec, "startChild", `{"prompt":"start-pending stray"}`) }()
		if !waitFor(t, 5*time.Second, func() bool { return provider.count() == 1 }) {
			return ptcruntime.PtcRunResult{}, errors.New("the stray start never reached the provider")
		}
		return completed("done", 0), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: provider})
	run := scripted(t, h, "agent('start-pending stray')\nreturn 'done'")
	result := run.Result()
	if result.StopReason != workflow.StopCompleted {
		t.Fatalf("result = %+v", result)
	}
	child := provider.run(0)
	if child.reason() != "workflow settled" {
		t.Fatalf("the settle-reap did not abort the pending start: %q", child.reason())
	}
	if !waitFor(t, 5*time.Second, func() bool {
		h.eventsMu.Lock()
		defer h.eventsMu.Unlock()
		return len(h.ends) == 1
	}) {
		t.Fatal("workflow/end never fired")
	}
	h.eventsMu.Lock()
	defer h.eventsMu.Unlock()
	if len(h.started) != 0 || len(h.ended) != 0 {
		t.Fatalf("lifecycle = %+v / %+v", h.started, h.ended)
	}
	if len(h.ends) != 1 {
		t.Fatalf("workflow/end fired %d times", len(h.ends))
	}
	if disposals := child.disposals(); disposals != 1 {
		t.Fatalf("the refused start was disposed %d times", disposals)
	}
}

// TestConcurrentCleanupAndDisposalDisposeEachChildOnce covers DSH "concurrent
// child cleanup and handle disposal dispose each child once".
func TestConcurrentCleanupAndDisposalDisposeEachChildOnce(t *testing.T) {
	provider := &specProvider{name: "spawn"}
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := callBinding(spec, "begin", `{}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if _, err := callBinding(spec, "startChild", `{"prompt":"long child"}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if _, err := callBinding(spec, "childResult", `{"callId":1}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		return completed(nil, 1), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: provider})
	run := scripted(t, h, "await agent('long child')\nreturn 'unreachable'")
	if !waitFor(t, 5*time.Second, func() bool { return provider.count() == 1 }) {
		t.Fatal("the child never started")
	}
	// The reap and the handle disposal race for the same child.
	disposal := make(chan error, 1)
	go func() { disposal <- run.Dispose() }()
	result := run.Result()
	if result.StopReason != workflow.StopCancelled || !strings.Contains(result.Error, "workflow disposed") {
		t.Fatalf("result = %+v", result)
	}
	if err := <-disposal; err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if !provider.run(0).wasDisposed() {
		t.Fatal("the child was not disposed")
	}
	if disposals := provider.run(0).disposals(); disposals != 1 {
		t.Fatalf("disposals = %d", disposals)
	}
}

// TestCancellationEndsEveryObservedChildOnceBeforeEnd covers DSH "cancellation
// emits exactly one agent-end per observed start before workflow/end".
func TestCancellationEndsEveryObservedChildOnceBeforeEnd(t *testing.T) {
	provider := &specProvider{name: "spawn"}
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := callBinding(spec, "begin", `{}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if _, err := callBinding(spec, "startChild", `{"prompt":"a"}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if _, err := callBinding(spec, "startChild", `{"prompt":"b"}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if _, err := callBinding(spec, "progress",
			`[{"type":"agent-start","info":{"seq":1,"label":"a","childId":"spec-child-1"}},`+
				`{"type":"agent-start","info":{"seq":2,"label":"b","childId":"spec-child-2"}}]`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		<-spec.Signal.Done()
		return ptcruntime.PtcRunResult{}, spec.Signal.Err()
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: provider})
	var mu sync.Mutex
	var order []string
	if _, err := h.ctx.On(workflow.EventAgentEnd, func([]any) cordis.EventResult {
		mu.Lock()
		order = append(order, "child-end")
		mu.Unlock()
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ctx.On(workflow.EventEnd, func([]any) cordis.EventResult {
		mu.Lock()
		order = append(order, "run-end")
		mu.Unlock()
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	run := scripted(t, h, "await parallel([() => agent('a'), () => agent('b')])\nreturn 'unreachable'")
	if !waitFor(t, 5*time.Second, func() bool {
		h.eventsMu.Lock()
		defer h.eventsMu.Unlock()
		return len(h.started) == 2
	}) {
		t.Fatal("the two starts were never observed")
	}
	run.Cancel("user stop")
	result := run.Result()
	if result.StopReason != workflow.StopCancelled {
		t.Fatalf("result = %+v", result)
	}
	h.eventsMu.Lock()
	ended := append([]workflow.WorkflowAgentEndInfo{}, h.ended...)
	h.eventsMu.Unlock()
	if len(ended) != 2 || ended[0].Outcome != workflow.AgentCancelled || ended[1].Outcome != workflow.AgentCancelled {
		t.Fatalf("agent ends = %+v", ended)
	}
	if ended[0].Seq == ended[1].Seq {
		t.Fatalf("agent ends repeat one sequence: %+v", ended)
	}
	waitEnds(t, h, 1)
	mu.Lock()
	defer mu.Unlock()
	if len(order) == 0 || order[len(order)-1] != "run-end" {
		t.Fatalf("event order = %v", order)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

// latePublicationProvider publishes only after the test releases it, writing a
// file the disposal must remove. `published`/`disposed` are set at the two
// points a settlement must order itself after, so a case can assert the causal
// chain instead of sampling a window.
type latePublicationProvider struct {
	release   chan struct{}
	path      string
	requested chan subagent.ResolvedStartRequest
	disposals atomic.Int32
	published atomic.Bool
	disposed  atomic.Bool
}

// Name implements subagent.Provider.
func (*latePublicationProvider) Name() string { return "late-publication" }

// Capabilities implements subagent.Provider.
func (*latePublicationProvider) Capabilities() subagent.Capabilities { return subagent.Capabilities{} }

// InheritsParentContext implements subagent.Provider.
func (*latePublicationProvider) InheritsParentContext() bool { return false }

// Start implements subagent.Provider.
func (p *latePublicationProvider) Start(request subagent.ResolvedStartRequest) (*subagent.Run, error) {
	select {
	case p.requested <- request:
	default:
	}
	<-p.release
	if err := os.WriteFile(p.path, []byte("owned"), 0o600); err != nil {
		return nil, err
	}
	p.published.Store(true)
	future := subagent.NewResultFuture()
	future.Resolve(subagent.Result{StopReason: subagent.StopAborted})
	return &subagent.Run{ID: "late-published-child", Result: future, Dispose: func() error {
		p.disposals.Add(1)
		err := os.Remove(p.path)
		p.disposed.Store(true)
		return err
	}}, nil
}

// latePublication is one mounted run whose first child stays pending inside
// the provider's `start`. `release` publishes it exactly once and is also
// registered as a cleanup: a case that fails before releasing would otherwise
// leave the startup pending, and the subagent manager's drain (the mount's own
// cleanup) would then wait on a start that never settles — the failure would be
// reported as a 2m30s timeout instead of the assertion that actually failed.
type latePublication struct {
	h        *harness
	provider *latePublicationProvider
	run      workflow.WorkflowRun
	request  subagent.ResolvedStartRequest
	release  func()
}

// mountLatePublication runs `return await agent('pending')` against the
// late-publication provider and returns once the provider is inside `start`.
func mountLatePublication(t *testing.T) *latePublication {
	t.Helper()
	provider := &latePublicationProvider{
		release:   make(chan struct{}),
		requested: make(chan subagent.ResolvedStartRequest, 1),
		path:      filepath.Join(t.TempDir(), "provider-resource.txt"),
	}
	var once sync.Once
	release := func() { once.Do(func() { close(provider.release) }) }
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := callBinding(spec, "begin", `{}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if _, err := callBinding(spec, "startChild", `{"prompt":"pending"}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		return completed(nil, 1), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: provider,
		Config: map[string]any{"provider": "late-publication"}})
	run := scripted(t, h, "return await agent('pending')")
	var request subagent.ResolvedStartRequest
	select {
	case request = <-provider.requested:
	case <-time.After(10 * time.Second):
		t.Fatal("the provider was never asked to start")
	}
	// Registered here, after the mount: cleanups run in reverse order, and the
	// release has to happen before the mount's own cleanup drains the subagent
	// manager — the drain waits for this startup to settle, so releasing in a
	// later cleanup would deadlock the failure report.
	t.Cleanup(release)
	if request.Signal == nil {
		t.Fatal("the pending start carries no signal")
	}
	return &latePublication{h: h, provider: provider, run: run, request: request, release: release}
}

// awaitPendingStartAbort waits for the pending start's signal to fire.
//
// The Go subagent seam hands a provider the startup-scoped context the run
// controller derives from, and DSH's `AbortSignal` listener is reproduced by a
// `context.AfterFunc`, so the abort reaches the provider through one context
// hop: sampling `Err()` right after `cancel()` returns loses that hop every
// time. `Done()` is the promise the seam makes, so wait on it instead.
func awaitPendingStartAbort(t *testing.T, late *latePublication) {
	t.Helper()
	select {
	case <-late.request.Signal.Done():
	case <-time.After(10 * time.Second):
		t.Fatalf("the pending start's signal never aborted (err=%v)", late.request.Signal.Err())
	}
	if cause := context.Cause(late.request.Signal); cause == nil {
		t.Fatal("the pending start aborted without a cause")
	}
}

// TestCancellationWaitsForALateProviderPublication covers DSH "waits for a
// late provider publication to release its file after cancellation".
func TestCancellationWaitsForALateProviderPublication(t *testing.T) {
	late := mountLatePublication(t)
	late.run.Cancel("cancel pending startup")
	awaitPendingStartAbort(t, late)
	if cause := context.Cause(late.request.Signal).Error(); cause != "cancel pending startup" {
		t.Fatalf("the pending start's abort cause = %q", cause)
	}
	settled := make(chan workflow.WorkflowResult, 1)
	go func() { settled <- late.run.Result() }()
	select {
	case result := <-settled:
		t.Fatalf("the run settled before the late publication: %+v", result)
	case <-time.After(50 * time.Millisecond):
	}
	late.release()
	var result workflow.WorkflowResult
	select {
	case result = <-settled:
	case <-time.After(10 * time.Second):
		t.Fatal("the run never settled after the late publication")
	}
	if result.StopReason != workflow.StopCancelled {
		t.Fatalf("result = %+v", result)
	}
	if late.provider.disposals.Load() != 1 {
		t.Fatalf("disposals = %d", late.provider.disposals.Load())
	}
	if _, err := os.ReadFile(late.provider.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the provider resource survived the cancellation: %v", err)
	}
	late.h.eventsMu.Lock()
	defer late.h.eventsMu.Unlock()
	if len(late.h.started) != 0 || len(late.h.ended) != 0 {
		t.Fatalf("lifecycle = %+v / %+v", late.h.started, late.h.ended)
	}
}

// TestTheSettlementAwaitsTheLatePublicationAndItsDisposal pins the causal chain
// a cancellation owes a pending provider start (the semantics behind DSH's
// "waits for a late provider publication to release its file"): the abort
// reaches the pending start's signal, and the run settles only after that start
// has published and its publication has been disposed. Every assertion reads a
// flag the provider sets at those two points, so no part of the case can pass
// by sampling a window — a regression that settles the run on the late
// publication's behalf fails on `published`/`disposed`, and one that never
// delivers the abort fails on `Done()`.
func TestTheSettlementAwaitsTheLatePublicationAndItsDisposal(t *testing.T) {
	late := mountLatePublication(t)
	late.run.Cancel("cancel during startup")
	awaitPendingStartAbort(t, late)
	if late.provider.published.Load() || late.provider.disposed.Load() {
		t.Fatal("the blocked start published or was disposed before it was released")
	}
	late.release()
	settled := make(chan workflow.WorkflowResult, 1)
	go func() { settled <- late.run.Result() }()
	var result workflow.WorkflowResult
	select {
	case result = <-settled:
	case <-time.After(10 * time.Second):
		t.Fatal("the run never settled after the late publication")
	}
	if result.StopReason != workflow.StopCancelled {
		t.Fatalf("result = %+v", result)
	}
	// The settlement observed below had to wait for the publication it had not
	// seen at cancel() time, and for that publication's disposal.
	if !late.provider.published.Load() {
		t.Fatal("the run settled before the late publication")
	}
	if disposals := late.provider.disposals.Load(); disposals != 1 || !late.provider.disposed.Load() {
		t.Fatalf("the run settled before the late publication was disposed: disposals=%d disposed=%v",
			disposals, late.provider.disposed.Load())
	}
	if _, err := os.ReadFile(late.provider.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the provider resource survived the cancellation: %v", err)
	}
	late.h.eventsMu.Lock()
	defer late.h.eventsMu.Unlock()
	if len(late.h.started) != 0 || len(late.h.ended) != 0 {
		t.Fatalf("lifecycle = %+v / %+v", late.h.started, late.h.ended)
	}
}

// TestAWorkerFailureClosesObservedChildLifecycles covers DSH "a process exit
// closes observed child lifecycles and awaits their disposal" and "reports an
// uncaught Node callback exception as a workflow error": the runtime reports
// the process failure as `worker-exit`, and the host closes every observed
// child before `workflow/end`.
func TestAWorkerFailureClosesObservedChildLifecycles(t *testing.T) {
	for _, test := range []struct{ name, message string }{
		{"process exit", "worker exited with code 17"},
		{"uncaught exception", "uncaught exception: workflow process failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			provider := &specProvider{name: "spawn"}
			stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
			stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
				if _, err := callBinding(spec, "begin", `{}`); err != nil {
					return ptcruntime.PtcRunResult{}, err
				}
				for index, prompt := range []string{"slow", "release"} {
					if _, err := callBinding(spec, "startChild", fmt.Sprintf(`{"prompt":%q}`, prompt)); err != nil {
						return ptcruntime.PtcRunResult{}, err
					}
					if _, err := callBinding(spec, "progress",
						fmt.Sprintf(`[{"type":"agent-start","info":{"seq":%d,"label":%q,"childId":"spec-child-%d"}}]`,
							index+1, prompt, index+1)); err != nil {
						return ptcruntime.PtcRunResult{}, err
					}
				}
				// The worker dies while two children are live.
				return ptcruntime.PtcRunResult{Error: &ptcruntime.PtcRunFailure{
					Kind: "worker-exit", Message: test.message}}, nil
			}
			h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: provider})
			var mu sync.Mutex
			var order []string
			if _, err := h.ctx.On(workflow.EventAgentEnd, func([]any) cordis.EventResult {
				mu.Lock()
				order = append(order, "child-end")
				mu.Unlock()
				return cordis.Continue()
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.ctx.On(workflow.EventEnd, func([]any) cordis.EventResult {
				mu.Lock()
				order = append(order, "workflow-end")
				mu.Unlock()
				return cordis.Continue()
			}); err != nil {
				t.Fatal(err)
			}
			run := scripted(t, h, "agent('slow')\nawait agent('release')")
			result := run.Result()
			if result.StopReason != workflow.StopError || !strings.Contains(result.Error, "worker-exit") {
				t.Fatalf("result = %+v", result)
			}
			h.eventsMu.Lock()
			started := append([]workflow.WorkflowAgentInfo{}, h.started...)
			ended := append([]workflow.WorkflowAgentEndInfo{}, h.ended...)
			h.eventsMu.Unlock()
			if len(started) != 2 || len(ended) != 2 {
				t.Fatalf("lifecycle = %+v / %+v", started, ended)
			}
			for _, end := range ended {
				if end.Outcome != workflow.AgentCancelled {
					t.Fatalf("agent end = %+v", end)
				}
			}
			for index := 0; index < 2; index++ {
				if !provider.run(index).wasDisposed() || provider.run(index).disposals() != 1 {
					t.Fatalf("child %d: disposed=%v disposals=%d", index,
						provider.run(index).wasDisposed(), provider.run(index).disposals())
				}
			}
			if !waitFor(t, 5*time.Second, func() bool {
				h.eventsMu.Lock()
				defer h.eventsMu.Unlock()
				return len(h.ends) == 1
			}) {
				t.Fatal("workflow/end never fired")
			}
			mu.Lock()
			defer mu.Unlock()
			if len(order) == 0 || order[len(order)-1] != "workflow-end" {
				t.Fatalf("event order = %v", order)
			}
			if err := run.Dispose(); err != nil {
				t.Fatalf("dispose: %v", err)
			}
		})
	}
}

// TestRunIDsAreUniqueAndMetaIsTheRunsOwn covers DSH "run ids are unique and
// lifecycle meta is the run's borrowed immutable value".
func TestRunIDsAreUniqueAndMetaIsTheRunsOwn(t *testing.T) {
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	var calls atomic.Int32
	stub.body = func(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		return completed(float64(calls.Add(1)), 0), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: &specProvider{name: "spawn"}})
	var mu sync.Mutex
	var infos []workflow.WorkflowRunInfo
	if _, err := h.ctx.On(workflow.EventStart, func(values []any) cordis.EventResult {
		mu.Lock()
		if info, ok := values[0].(workflow.WorkflowRunInfo); ok {
			infos = append(infos, info)
		}
		mu.Unlock()
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	// Each run executes on its own goroutine, so the order two concurrent
	// runs reach the runtime is not part of the contract (DSH's counter stub
	// relied on JS's in-order microtasks); settle the first before starting
	// the second so the counter names each run.
	first := scripted(t, h, "return 1")
	if result := first.Result(); result.Value != 1.0 {
		t.Fatalf("first result = %+v", result)
	}
	second := scripted(t, h, "return 2")
	if first.ID() == second.ID() {
		t.Fatalf("run ids repeat: %q", first.ID())
	}
	if second.Meta().Name != "test-flow" {
		t.Fatalf("meta = %+v", second.Meta())
	}
	if result := second.Result(); result.Value != 2.0 {
		t.Fatalf("second result = %+v", result)
	}
	if calls.Load() != 2 {
		t.Fatalf("runtime calls = %d", calls.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(infos) != 2 {
		t.Fatalf("start events = %+v", infos)
	}
	if infos[1].ID != second.ID() || !reflect.DeepEqual(infos[1].Meta, second.Meta()) {
		t.Fatalf("event info = %+v, run = %q %+v", infos[1], second.ID(), second.Meta())
	}
	if err := first.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if err := second.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

// TestTheEngineUnregistersWhenItsFiberIsDisposed covers DSH "unregisters
// ctx.workflowEngine when the engine fiber is disposed (HMR safety)".
func TestTheEngineUnregistersWhenItsFiberIsDisposed(t *testing.T) {
	h, fiber := mountSpec(t, specMountOptions{Provider: &specProvider{name: "spawn"}})
	if _, ok := cordis.Get(h.ctx, workflow.Key); !ok {
		t.Fatal("the engine service is missing before disposal")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatalf("dispose fiber: %v", err)
	}
	if _, ok := cordis.Get(h.ctx, workflow.Key); ok {
		t.Fatal("the engine service survived its fiber")
	}
}

// TestAHolderOwnedRunSurvivesEngineUnload covers DSH "keeps a holder-owned run
// usable when the engine unloads before its child starts".
func TestAHolderOwnedRunSurvivesEngineUnload(t *testing.T) {
	provider := &specProvider{name: "spawn", reply: func(int) subagent.Result {
		return subagent.Result{Output: []llm.ContentBlock{llmText("survived reload")}, StopReason: subagent.StopCompleted}
	}}
	gate := make(chan struct{})
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := callBinding(spec, "begin", `{}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		// The child starts only after the engine is gone.
		<-gate
		if _, err := callBinding(spec, "startChild", `{"prompt":"after reload"}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		value, err := callBinding(spec, "childResult", `{"callId":1}`)
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		child, _ := value.(map[string]any)
		if _, err := callBinding(spec, "disposeChild", `{"callId":1}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		return completed(child["output"], 1), nil
	}
	h, fiber := mountSpec(t, specMountOptions{Runtime: stub, Provider: provider})
	run := scripted(t, h, "return await agent('after reload')")
	if provider.count() != 0 {
		t.Fatal("the child started before the unload")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatalf("dispose fiber: %v", err)
	}
	if _, ok := cordis.Get(h.ctx, workflow.Key); ok {
		t.Fatal("the engine service survived its fiber")
	}
	close(gate)
	result := run.Result()
	if result.StopReason != workflow.StopCompleted || result.AgentsStarted != 1 {
		t.Fatalf("result = %+v", result)
	}
	output, _ := result.Value.([]any)
	if len(output) != 1 {
		t.Fatalf("value = %#v", result.Value)
	}
	if provider.count() != 1 {
		t.Fatalf("children = %d", provider.count())
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

// TestThePluginRowIsTheEngineExport covers DSH "has the class-plugin export
// shape (default = the engine service class)": the Go row is the engine plugin,
// registered under DSH's package name.
func TestThePluginRowIsTheEngineExport(t *testing.T) {
	if workflowptc.PackageName != "@deepseek-ai/dsh-workflow-ptc" {
		t.Fatalf("package name = %q", workflowptc.PackageName)
	}
	if workflowptc.Name != "workflow-ptc" || (&workflowptc.Plugin{}).Name() != "workflow-ptc" {
		t.Fatalf("plugin name = %q", (&workflowptc.Plugin{}).Name())
	}
	factory, ok := registry.Lookup(workflowptc.PackageName)
	if !ok {
		t.Fatalf("no row registered for %q", workflowptc.PackageName)
	}
	plugin := factory()
	if plugin.Name() != "workflow-ptc" {
		t.Fatalf("row plugin = %q", plugin.Name())
	}
	injector, ok := plugin.(cordis.PluginInjector)
	if !ok {
		t.Fatal("the row must declare its service dependencies")
	}
	injects := injector.Inject()
	want := []string{"subagents", "ptcRuntime", "sandboxPolicy", "workingDirectory"}
	if len(injects) != len(want) {
		t.Fatalf("inject = %v", injects)
	}
	for index, name := range want {
		if injects[index] != name {
			t.Fatalf("inject = %v", injects)
		}
	}
	if _, ok := plugin.(*workflowptc.Plugin); !ok {
		t.Fatal("the row must build the engine plugin")
	}
}

// llmText is a small alias so the test reads like DSH's `text()` helper.
func llmText(value string) llm.ContentBlock { return llm.TextBlock(value) }
