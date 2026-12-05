// Port of DSH packages/ptc-runtime/ptc-runtime-node/tests/timeout.spec.ts:
// deadline reporting before readiness and during execution, retention on
// interruption, revocation/recovery and duplicate replies — driven through
// the scripted child (fake_child_test.go). DSH advances fake timers; Go waits
// the real (short) budgets instead.

package ptcruntimenode

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// timeoutConfig is the deadline suite's deployment configuration.
func timeoutConfig(retained bool) map[string]any {
	return map[string]any{
		"executionMode": ExecutionVMScript, "scriptPersistence": retained,
		"timeoutMs": 100, "graceMs": 50, "stopGraceMs": 50,
	}
}

// deadlineRequest is a program that never finishes on its own.
func deadlineRequest(signal context.Context) ptcruntime.PtcRunRequest {
	return ptcruntime.PtcRunRequest{Program: "while (true) {}", StateOwner: &struct{ name string }{"owner"}, Signal: signal}
}

func retainedSuffix(retained bool) string {
	if retained {
		return "; retained variables were cleared"
	}
	return ""
}

func TestTimeoutExpiresDuringExecutableLookup(t *testing.T) {
	for _, retained := range []bool{false, true} {
		retained := retained
		t.Run(boolLabel(retained), func(t *testing.T) {
			h := mountFakeChild(t, timeoutConfig(retained), policyConfig{mode: sandbox.ModeDangerFullAccess, workspaceRoot: workspaceOf(t)})
			h.warmStripper()
			controller, cancel := context.WithCancelCause(context.Background())
			t.Cleanup(func() { cancel(errors.New("test cleanup")) })
			lookup := make(chan string, 1)
			h.mockResolveExecutable(func(context.Context) (string, error) { return <-lookup, nil })
			request := deadlineRequest(controller)
			pending := h.begin(request, noInitialFrame)
			time.Sleep(160 * time.Millisecond)
			select {
			case outcome := <-pending:
				t.Fatalf("settled before the blocked startup finished: %+v", outcome.result)
			default:
			}
			lookup <- "/fake/node"
			outcome := h.wait(pending)
			if outcome.err != nil {
				t.Fatal(outcome.err)
			}
			failure := requireFailure(t, outcome.result, "timeout")
			want := "execution timed out before code started (100ms)" + retainedSuffix(retained)
			if failure.Message != want {
				t.Fatalf("%q", failure.Message)
			}
			if len(outcome.result.Output) != 0 {
				t.Fatalf("%v", outcome.result.Output)
			}
			if h.spawnCalls() != 0 {
				t.Fatalf("spawns: %d", h.spawnCalls())
			}
		})
	}
}

func TestTimeoutExpiresBeforeReadiness(t *testing.T) {
	for _, retained := range []bool{false, true} {
		retained := retained
		t.Run(boolLabel(retained), func(t *testing.T) {
			h := mountFakeChild(t, timeoutConfig(retained), policyConfig{mode: sandbox.ModeDangerFullAccess, workspaceRoot: workspaceOf(t)})
			h.warmStripper()
			controller, cancel := context.WithCancelCause(context.Background())
			t.Cleanup(func() { cancel(errors.New("test cleanup")) })
			spawned := make(chan struct{})
			h.mockSpawn(func(subprocess.SpawnSpec) (subprocess.Handle, error) {
				close(spawned)
				return h.handle, nil
			})
			pending := h.begin(deadlineRequest(controller), noInitialFrame)
			<-spawned
			h.writeStderr("startup diagnostic")
			outcome := h.wait(pending)
			if outcome.err != nil {
				t.Fatal(outcome.err)
			}
			failure := requireFailure(t, outcome.result, "timeout")
			want := "execution timed out before code started (100ms)" + retainedSuffix(retained)
			if failure.Message != want {
				t.Fatalf("%q", failure.Message)
			}
			if !reflect.DeepEqual(texts(outcome.result), []string{"startup diagnostic"}) {
				t.Fatalf("%v", texts(outcome.result))
			}
			if h.countMessages("run") != 0 {
				t.Fatal("dispatched code after the deadline")
			}
			if h.terminateCalls() != 1 || h.waitCalls() != 1 {
				t.Fatalf("cleanup: terminate %d wait %d", h.terminateCalls(), h.waitCalls())
			}
		})
	}
}

func TestTimeoutRetainsOutputAndWaitsForSettlement(t *testing.T) {
	for _, retained := range []bool{false, true} {
		retained := retained
		t.Run(boolLabel(retained), func(t *testing.T) {
			h := mountFakeChild(t, timeoutConfig(retained), policyConfig{mode: sandbox.ModeDangerFullAccess, workspaceRoot: workspaceOf(t)})
			h.warmStripper()
			controller, cancel := context.WithCancelCause(context.Background())
			t.Cleanup(func() { cancel(errors.New("test cleanup")) })
			booted := make(chan struct{})
			exited := make(chan struct{})
			var exitOnce, releaseOnce sync.Once
			h.onBoot(func() {
				h.emit(map[string]any{"t": "q", "m": "log", "a": []any{"partial output"}})
				close(booted)
			})
			h.onWaitForExit(func() (bool, error) {
				// Only the temporary process is awaited on exit; a retained
				// evaluation completes through revocation.
				if !retained {
					exitOnce.Do(func() { <-exited })
				}
				return true, nil
			})
			pending := h.begin(deadlineRequest(controller))
			waitBooted(t, booted)
			suffix := ""
			if retained {
				// A retained evaluation is revoked and settled by the child.
				waitForMessage(t, h, "m", "revoke")
				if h.terminateCalls() != 0 {
					t.Fatalf("terminate calls: %d", h.terminateCalls())
				}
				suffix = "; retained variables were preserved"
				h.complete(map[string]any{})
			} else {
				waitUntil(t, "the process termination", func() bool { return h.terminateCalls() == 1 })
				select {
				case outcome := <-pending:
					t.Fatalf("settled before the process exit was observed: %+v", outcome.result)
				default:
				}
				releaseOnce.Do(func() { close(exited) })
			}
			outcome := h.wait(pending)
			if outcome.err != nil {
				t.Fatal(outcome.err)
			}
			failure := requireFailure(t, outcome.result, "timeout")
			want := "execution timed out during execution (100ms)" + suffix
			if failure.Message != want {
				t.Fatalf("%q", failure.Message)
			}
			if !reflect.DeepEqual(texts(outcome.result), []string{"partial output"}) {
				t.Fatalf("%v", texts(outcome.result))
			}
		})
	}
}

// retainedDeadlineChild is the config the retained interruption cases use.
func retainedDeadlineChild(t *testing.T) (*fakeChild, context.Context, context.CancelCauseFunc) {
	t.Helper()
	h := mountFakeChild(t, timeoutConfig(true), policyConfig{mode: sandbox.ModeDangerFullAccess, workspaceRoot: workspaceOf(t)})
	h.warmStripper()
	signal, cancel := context.WithCancelCause(context.Background())
	t.Cleanup(func() { cancel(errors.New("test cleanup")) })
	h.onBoot(func() {})
	return h, signal, cancel
}

// waitForMessage waits until the child received one frame.
func waitForMessage(t *testing.T, h *fakeChild, field string, value any) {
	t.Helper()
	waitUntil(t, "the child to receive "+value.(string), func() bool { return h.hasMessage(field, value) })
}

// deadlineFor keeps a deadline in the abort variants while leaving the
// cancellation far from it (DSH's synchronous abort listener always wins; the
// port's abort arrives on a goroutine).
func deadlineFor(action string) *float64 {
	if action == "abort" {
		return ms(2000)
	}
	return ms(100)
}

func TestRetainedDeadlineContinuesAfterOutputOverflow(t *testing.T) {
	for _, action := range []string{"timeout", "abort"} {
		action := action
		t.Run(action, func(t *testing.T) {
			h := mountFakeChild(t, map[string]any{
				"executionMode": ExecutionVMScript, "scriptPersistence": true,
				"timeoutMs": 100, "graceMs": 50, "stopGraceMs": 50, "maxOutputBytes": 128,
			}, policyConfig{mode: sandbox.ModeDangerFullAccess, workspaceRoot: workspaceOf(t)})
			h.warmStripper()
			signal, cancel := context.WithCancelCause(context.Background())
			t.Cleanup(func() { cancel(errors.New("test cleanup")) })
			h.onWaitForExit(func() (bool, error) { return true, nil })
			h.onBoot(func() {})
			booted := make(chan struct{})
			h.onBoot(func() { close(booted) })
			request := ptcruntime.PtcRunRequest{Program: "while (true) {}", StateOwner: &struct{ name string }{"owner"}, TimeoutMs: deadlineFor(action), Signal: signal}
			pending := h.begin(request)
			waitBooted(t, booted)
			h.emit(map[string]any{"t": "q", "m": "log", "a": []any{strings.Repeat("x", 1024)}})
			time.Sleep(20 * time.Millisecond)
			if !h.hasMessage("m", "discardOutput") {
				t.Fatalf("no output-discard notification: %v", h.messages())
			}
			if h.hasMessage("m", "revoke") {
				t.Fatal("revoked before the stop condition")
			}
			if h.terminateCalls() != 0 {
				t.Fatalf("terminate calls: %d", h.terminateCalls())
			}
			if action == "timeout" {
				waitForMessage(t, h, "m", "revoke")
			} else {
				cancel(errors.New("stop"))
				waitForMessage(t, h, "m", "revoke")
			}
			h.complete(map[string]any{})
			outcome := h.wait(pending)
			if outcome.err != nil {
				t.Fatal(outcome.err)
			}
			failure := requireFailure(t, outcome.result, action)
			requireContains(t, failure.Message, "retained variables were preserved")
			if !outcome.result.OutputTruncated {
				t.Fatal("output was not truncated")
			}
			if h.terminateCalls() != 0 {
				t.Fatalf("terminate calls: %d", h.terminateCalls())
			}
		})
	}
}

func TestRetainedDeadlineTerminatesAfterAFailedRevocation(t *testing.T) {
	for _, action := range []string{"timeout", "abort"} {
		for _, failure := range []string{"missing completion", "rejection", "malformed completion"} {
			action, failure := action, failure
			t.Run(action+"/"+failure, func(t *testing.T) {
				h, signal, cancel := retainedDeadlineChild(t)
				booted := make(chan struct{})
				h.onBoot(func() { close(booted) })
				request := ptcruntime.PtcRunRequest{Program: "while (true) {}", StateOwner: &struct{ name string }{"owner"}, TimeoutMs: deadlineFor(action), Signal: signal}
				pending := h.begin(request)
				waitBooted(t, booted)
				if action == "timeout" {
					waitForMessage(t, h, "m", "revoke")
				} else {
					cancel(errors.New("stop"))
					waitForMessage(t, h, "m", "revoke")
				}
				runID := h.requestID("run")
				if h.terminateCalls() != 0 {
					t.Fatalf("terminated before the stop grace elapsed: %d", h.terminateCalls())
				}
				switch failure {
				case "rejection":
					h.emit(map[string]any{"t": "s", "i": runID, "e": map[string]any{"message": "stop failed"}})
				case "malformed completion":
					h.complete(nil)
				case "missing completion":
					// The stop grace elapses without a settlement.
					waitUntil(t, "the process termination", func() bool { return h.terminateCalls() == 1 })
				}
				outcome := h.wait(pending)
				if outcome.err != nil {
					t.Fatal(outcome.err)
				}
				failureResult := requireFailure(t, outcome.result, action)
				requireContains(t, failureResult.Message, "retained variables were cleared")
				if h.terminateCalls() != 1 || h.waitCalls() != 1 {
					t.Fatalf("cleanup: terminate %d wait %d", h.terminateCalls(), h.waitCalls())
				}
				replacement := h.replacement()
				replacement.onBoot(func() { replacement.complete(map[string]any{}) })
				next := ptcruntime.PtcRunRequest{Program: "while (true) {}", StateOwner: &struct{ name string }{"owner"}, TimeoutMs: ms(100)}
				if result := replacement.start(next); result.Error != nil {
					t.Fatalf("%+v", result.Error)
				}
				if replacement.spawnCalls() != 2 {
					t.Fatalf("spawns: %d", replacement.spawnCalls())
				}
				if err := h.runtime.Release(context.Background(), request.StateOwner); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestRetainedDeadlineRejectsQueuedActivityAfterRevocation(t *testing.T) {
	for _, action := range []string{"timeout", "abort"} {
		action := action
		t.Run(action, func(t *testing.T) {
			h, signal, cancel := retainedDeadlineChild(t)
			booted := make(chan struct{})
			h.onBoot(func() { close(booted) })
			var called atomic.Bool
			request := ptcruntime.PtcRunRequest{
				Program: "while (true) {}", StateOwner: &struct{ name string }{"owner"}, TimeoutMs: deadlineFor(action), Signal: signal,
				Bindings: tools(map[string]ptcruntime.PtcBindingFunction{
					"test": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
						called.Store(true)
						return 42.0, nil
					},
				}),
			}
			pending := h.begin(request)
			waitBooted(t, booted)
			if action == "timeout" {
				waitForMessage(t, h, "m", "revoke")
			} else {
				cancel(errors.New("stop"))
				waitForMessage(t, h, "m", "revoke")
			}
			h.emit(map[string]any{"t": "q", "m": "log", "a": []any{"queued output"}})
			h.emit(map[string]any{"t": "q", "i": "queued", "m": "invoke", "a": []any{"tools", "test", wireValue(nil)}})
			waitUntil(t, "the queued binding to be refused", func() bool {
				for _, message := range h.messages() {
					if object, ok := message.(map[string]any); ok && object["t"] == "s" && object["i"] == "queued" {
						envelope, _ := object["e"].(map[string]any)
						return envelope["message"] == "PTC evaluation ended before the binding completed"
					}
				}
				return false
			})
			if called.Load() {
				t.Fatal("invoked a queued binding")
			}
			h.complete(map[string]any{})
			outcome := h.wait(pending)
			if outcome.err != nil {
				t.Fatal(outcome.err)
			}
			failure := requireFailure(t, outcome.result, action)
			requireContains(t, failure.Message, "retained variables were preserved")
			if len(texts(outcome.result)) != 0 {
				t.Fatalf("%v", texts(outcome.result))
			}
			time.Sleep(120 * time.Millisecond)
			if h.terminateCalls() != 0 {
				t.Fatalf("terminate calls: %d", h.terminateCalls())
			}
			if err := h.runtime.Release(context.Background(), request.StateOwner); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRetainedDeadlineRejectsOverlappingRunsUntilCleanupCompletes(t *testing.T) {
	h, signal, cancel := retainedDeadlineChild(t)
	defer cancel(errors.New("test cleanup"))
	exited := make(chan struct{})
	var exitOnce, releaseOnce sync.Once
	h.onWaitForExit(func() (bool, error) {
		exitOnce.Do(func() { <-exited })
		return true, nil
	})
	booted := make(chan struct{})
	h.onBoot(func() { close(booted) })
	request := ptcruntime.PtcRunRequest{Program: "while (true) {}", StateOwner: &struct{ name string }{"owner"}, TimeoutMs: ms(100), Signal: signal}
	pending := h.begin(request)
	waitBooted(t, booted)
	waitUntil(t, "the fallback termination", func() bool { return h.terminateCalls() == 1 })
	select {
	case outcome := <-pending:
		t.Fatalf("settled before cleanup: %+v", outcome.result)
	default:
	}
	spec, err := h.runtime.Resolve(request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.runtime.Run(spec); err == nil || !strings.Contains(err.Error(), "concurrent runs") {
		t.Fatalf("overlap: %v", err)
	}
	if h.spawnCalls() != 1 {
		t.Fatalf("spawns: %d", h.spawnCalls())
	}
	releaseOnce.Do(func() { close(exited) })
	outcome := h.wait(pending)
	if outcome.err != nil {
		t.Fatal(outcome.err)
	}
	requireFailure(t, outcome.result, "timeout")
	replacement := h.replacement()
	replacement.onBoot(func() { replacement.complete(map[string]any{}) })
	if result := replacement.start(request); result.Error != nil {
		t.Fatalf("%+v", result.Error)
	}
	if replacement.spawnCalls() != 2 {
		t.Fatalf("spawns: %d", replacement.spawnCalls())
	}
	if err := replacement.runtime.Release(context.Background(), request.StateOwner); err != nil {
		t.Fatal(err)
	}
}

func TestRetainedDeadlineBlocksReuseAfterFailedFallbackCleanup(t *testing.T) {
	h, signal, cancel := retainedDeadlineChild(t)
	defer cancel(errors.New("test cleanup"))
	var failing atomic.Bool
	failing.Store(true)
	h.onWaitForExit(func() (bool, error) {
		if failing.CompareAndSwap(true, false) {
			return false, errors.New("exit not confirmed")
		}
		return true, nil
	})
	booted := make(chan struct{})
	h.onBoot(func() { close(booted) })
	request := ptcruntime.PtcRunRequest{Program: "while (true) {}", StateOwner: &struct{ name string }{"owner"}, TimeoutMs: ms(100), Signal: signal}
	pending := h.begin(request)
	waitBooted(t, booted)
	outcome := h.wait(pending)
	if outcome.err != nil {
		t.Fatal(outcome.err)
	}
	requireFailureContaining(t, outcome.result, "worker-exit", "managed process cleanup failed: exit not confirmed")
	spec, err := h.runtime.Resolve(request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.runtime.Run(spec); err == nil || !strings.Contains(err.Error(), "cleanup is incomplete") {
		t.Fatalf("reuse after failed cleanup: %v", err)
	}
	if err := h.runtime.Release(context.Background(), request.StateOwner); err != nil {
		t.Fatal(err)
	}
	replacement := h.replacement()
	replacement.onBoot(func() { replacement.complete(map[string]any{}) })
	if result := replacement.start(request); result.Error != nil {
		t.Fatalf("%+v", result.Error)
	}
	if err := replacement.runtime.Release(context.Background(), request.StateOwner); err != nil {
		t.Fatal(err)
	}
}

func TestRetainedDeadlineReleaseTerminatesAwaitingSettlement(t *testing.T) {
	h, signal, cancel := retainedDeadlineChild(t)
	defer cancel(errors.New("test cleanup"))
	booted := make(chan struct{})
	h.onBoot(func() { close(booted) })
	request := ptcruntime.PtcRunRequest{Program: "while (true) {}", StateOwner: &struct{ name string }{"owner"}, TimeoutMs: ms(100), Signal: signal}
	pending := h.begin(request)
	waitBooted(t, booted)
	waitForMessage(t, h, "m", "revoke")
	if err := h.runtime.Release(context.Background(), request.StateOwner); err != nil {
		t.Fatal(err)
	}
	outcome := h.wait(pending)
	if outcome.err != nil {
		t.Fatal(outcome.err)
	}
	failure := requireFailure(t, outcome.result, "timeout")
	requireContains(t, failure.Message, "retained variables were cleared")
	if h.terminateCalls() != 1 {
		t.Fatalf("terminate calls: %d", h.terminateCalls())
	}
}

func TestRetainedDeadlineTerminatesWhenCancellationFollowsControlClosure(t *testing.T) {
	h, signal, cancel := retainedDeadlineChild(t)
	defer cancel(errors.New("test cleanup"))
	booted := make(chan struct{})
	h.onBoot(func() { close(booted) })
	request := ptcruntime.PtcRunRequest{Program: "while (true) {}", StateOwner: &struct{ name string }{"owner"}, NoTimeout: true, Signal: signal}
	pending := h.begin(request)
	waitBooted(t, booted)
	// DSH closes the channel and cancels in one event-loop turn, where the
	// synchronous abort listener wins. Here the abort reaches the worker on a
	// goroutine, so request it first and let the closure race the settlement.
	cancel(errors.New("stop"))
	waitUntil(t, "the canceled evaluation to terminate its process", func() bool { return h.terminateCalls() >= 1 })
	if !h.controlDestroyed() {
		h.endControl()
	}
	outcome := h.wait(pending)
	if outcome.err != nil {
		t.Fatal(outcome.err)
	}
	failure := requireFailure(t, outcome.result, "abort")
	if failure.Message != "execution canceled; retained variables were cleared" {
		t.Fatalf("%q", failure.Message)
	}
	if h.terminateCalls() != 1 || h.waitCalls() != 1 {
		t.Fatalf("cleanup: terminate %d wait %d", h.terminateCalls(), h.waitCalls())
	}
	if err := h.runtime.Release(context.Background(), request.StateOwner); err != nil {
		t.Fatal(err)
	}
}

func TestRetainedDeadlinePreservesKindWhenItsDiagnosticIsTruncated(t *testing.T) {
	h := mountFakeChild(t, map[string]any{
		"executionMode": ExecutionVMScript, "scriptPersistence": true, "timeoutMs": 100, "graceMs": 50, "stopGraceMs": 50,
		"maxOutputBytes": 70,
	}, policyConfig{mode: sandbox.ModeDangerFullAccess, workspaceRoot: workspaceOf(t)})
	h.warmStripper()
	signal, cancel := context.WithCancelCause(context.Background())
	t.Cleanup(func() { cancel(errors.New("test cleanup")) })
	booted := make(chan struct{})
	h.onBoot(func() { close(booted) })
	request := ptcruntime.PtcRunRequest{Program: "while (true) {}", StateOwner: &struct{ name string }{"owner"}, TimeoutMs: ms(100), Signal: signal}
	pending := h.begin(request)
	waitBooted(t, booted)
	waitForMessage(t, h, "m", "revoke")
	h.complete(map[string]any{})
	outcome := h.wait(pending)
	if outcome.err != nil {
		t.Fatal(outcome.err)
	}
	requireFailure(t, outcome.result, "timeout")
	if !outcome.result.OutputTruncated {
		t.Fatal("output was not truncated")
	}
	if h.terminateCalls() != 0 {
		t.Fatalf("terminate calls: %d", h.terminateCalls())
	}
	if err := h.runtime.Release(context.Background(), request.StateOwner); err != nil {
		t.Fatal(err)
	}
}

func TestRetainedDeadlineKeepsTimeoutOutcomeAndIgnoresDuplicateReplies(t *testing.T) {
	h, signal, cancel := retainedDeadlineChild(t)
	defer cancel(errors.New("test cleanup"))
	booted := make(chan struct{})
	h.onBoot(func() { close(booted) })
	request := ptcruntime.PtcRunRequest{Program: "while (true) {}", StateOwner: &struct{ name string }{"owner"}, TimeoutMs: ms(100), Signal: signal}
	pending := h.begin(request)
	waitBooted(t, booted)
	firstID := h.requestID("run")
	waitForMessage(t, h, "m", "revoke")
	nextBooted := make(chan struct{})
	h.onBoot(func() { close(nextBooted) })
	spec, err := h.runtime.Resolve(ptcruntime.PtcRunRequest{Program: "42", StateOwner: request.StateOwner, TimeoutMs: ms(100)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.runtime.Run(spec); err == nil || !strings.Contains(err.Error(), "concurrent runs") {
		t.Fatalf("overlap: %v", err)
	}
	if h.countMessages("run") != 1 {
		t.Fatalf("run requests: %d", h.countMessages("run"))
	}
	h.complete(map[string]any{"error": map[string]any{"kind": "exception", "message": "late completion"}})
	first := h.wait(pending)
	if first.err != nil {
		t.Fatal(first.err)
	}
	requireFailure(t, first.result, "timeout")

	next := h.begin(ptcruntime.PtcRunRequest{Program: "42", StateOwner: request.StateOwner, TimeoutMs: ms(100)}, noInitialFrame)
	<-nextBooted
	select {
	case outcome := <-next:
		t.Fatalf("duplicate reply settled the next run: %+v", outcome.result)
	case <-time.After(20 * time.Millisecond):
	}
	h.emit(map[string]any{"t": "s", "i": firstID, "r": map[string]any{"error": map[string]any{"kind": "exception", "message": "duplicate completion"}}})
	time.Sleep(20 * time.Millisecond)
	h.complete(map[string]any{})
	outcome := h.wait(next)
	if outcome.err != nil {
		t.Fatal(outcome.err)
	}
	if outcome.result.Error != nil || len(outcome.result.Output) != 0 {
		t.Fatalf("%+v", outcome.result)
	}
	if h.spawnCalls() != 1 {
		t.Fatalf("spawns: %d", h.spawnCalls())
	}
	if h.terminateCalls() != 0 {
		t.Fatalf("terminate calls: %d", h.terminateCalls())
	}
	if err := h.runtime.Release(context.Background(), request.StateOwner); err != nil {
		t.Fatal(err)
	}
}

func TestRetainedDeadlineDoesNotInterruptACompletedEvaluation(t *testing.T) {
	h, signal, cancel := retainedDeadlineChild(t)
	defer cancel(errors.New("test cleanup"))
	h.onBoot(func() { h.complete(map[string]any{}) })
	request := ptcruntime.PtcRunRequest{Program: "while (true) {}", StateOwner: &struct{ name string }{"owner"}, TimeoutMs: ms(100), Signal: signal}
	if result := h.start(request); result.Error != nil {
		t.Fatalf("%+v", result.Error)
	}
	time.Sleep(150 * time.Millisecond)
	if h.hasMessage("m", "revoke") {
		t.Fatal("revoked a completed evaluation")
	}
	if h.terminateCalls() != 0 {
		t.Fatalf("terminate calls: %d", h.terminateCalls())
	}
	if err := h.runtime.Release(context.Background(), request.StateOwner); err != nil {
		t.Fatal(err)
	}
}
