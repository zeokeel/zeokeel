// Port of DSH packages/experimental/auto-review/tests/auto-review.spec.ts
// (describe 'cancellation and integration teardown').

package autoreview

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	permissionpresets "github.com/zeokeel/zeokeel/packages/interaction/permission-presets"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// gate is a once-closable signal (the spec's Promise.withResolvers).
type gate struct {
	once sync.Once
	ch   chan struct{}
}

func newGate() *gate                  { return &gate{ch: make(chan struct{})} }
func (g *gate) open()                 { g.once.Do(func() { close(g.ch) }) }
func (g *gate) done() <-chan struct{} { return g.ch }

// controlledReview is a review stream that reports entry, observes its
// cancellation, waits for release, then fails or yields one decision.
func controlledReview(entered, cancelled, release *gate, outcome, failure string) reviewScript {
	return streamed(func(options *llm.GenerateOptions) llm.ChunkStream {
		return func(yield func(llm.StreamChunk, error) bool) {
			if cancelled != nil && options.Signal != nil {
				stop := context.AfterFunc(options.Signal, cancelled.open)
				defer stop()
			}
			entered.open()
			<-release.done()
			if outcome == "failure" {
				yield(llm.StreamChunk{}, errors.New(failure))
				return
			}
			for _, chunk := range decisionChunks(fmt.Sprintf(`{"risk":"medium","decision":"%s"}`, outcome)) {
				if !yield(chunk, nil) {
					return
				}
			}
		}
	})
}

// executeAsync runs one call on its own goroutine.
func (h *harness) executeAsync(c call) <-chan tools.ToolExecutionResult {
	out := make(chan tools.ToolExecutionResult, 1)
	go func() {
		result, err := h.tryExecute(c)
		if err != nil {
			result = tools.ToolExecutionResult{IsError: true, Error: &tools.ToolFailure{Message: err.Error()}}
		}
		out <- result
	}()
	return out
}

func receive(t *testing.T, ch <-chan tools.ToolExecutionResult) tools.ToolExecutionResult {
	t.Helper()
	done := make(chan struct{})
	var result tools.ToolExecutionResult
	go func() {
		result = <-ch
		close(done)
	}()
	await(t, done, "the tool result")
	return result
}

// disposeAsync disposes a fiber on its own goroutine.
func disposeAsync(fiber *cordis.Fiber) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		_ = fiber.Dispose()
		close(done)
	}()
	return done
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func requestAborted(h *harness) bool {
	requests := h.adapter.recorded()
	return len(requests) > 0 && requests[0].Signal != nil && requests[0].Signal.Err() != nil
}

func TestMigratesLiveAutoSessionsWhenTheIntegrationRestartsUnderAnActiveRoot(t *testing.T) {
	h := newHarness(t, nil)
	s, _ := h.autoSession("restart-auto")

	if err := h.auto.Restart(); err != nil {
		t.Fatal(err)
	}

	if h.root.Fiber().State() != cordis.Active {
		t.Fatalf("root state = %v", h.root.Fiber().State())
	}
	if h.current(s) != "danger-full-access" || !slices.Contains(h.presets.Names(), permissionpresets.AUTO_PRESET) {
		t.Fatalf("current = %s, names = %v", h.current(s), h.presets.Names())
	}
	var last *userapproval.PolicyData
	for _, event := range s.Events() {
		if event.Type == userapproval.EventPolicy {
			data, err := session.DecodeData[userapproval.PolicyData](event)
			if err != nil {
				t.Fatal(err)
			}
			last = &data
		}
	}
	if last == nil || last.Policy != userapproval.PolicyNever {
		t.Fatalf("last approval policy = %+v", last)
	}
}

func TestPreservesAutoWhileApplicationShutdownDrainsALateReviewer(t *testing.T) {
	for _, outcome := range []string{"allow", "deny", "failure"} {
		t.Run(outcome, func(t *testing.T) {
			entered, cancelled, releaseReview := newGate(), newGate(), newGate()
			h := newHarness(t, []reviewScript{controlledReview(entered, cancelled, releaseReview, outcome, "provider failed during application shutdown")})
			probe := h.registerProbe("probe")
			// The Session is entered without an owning effect, so it outlives the
			// integration's drain (DSH's dependent plugin that holds it until
			// releaseSession).
			s, err := h.sessions.Prepare(session.SessionID("shutdown-"+outcome), &session.CreateSessionOptions{
				Meta: &session.SessionHeaderMeta{Cwd: h.workspace},
			})
			if err != nil {
				t.Fatal(err)
			}
			detach, err := h.sessions.Enter(s)
			if err != nil {
				t.Fatal(err)
			}
			var detachOnce sync.Once
			releaseSession := func() { detachOnce.Do(detach) }
			defer releaseSession()
			if err := h.sessions.Announce(s); err != nil {
				t.Fatal(err)
			}
			h.setAuto(s)
			agent := h.agentFor(s)
			appendHeader(t, s, []llm.ToolSchema{probeSchema()})
			probeCallChain(t, s, "shutdown-"+outcome+"-call")
			pending := h.executeAsync(call{callID: "shutdown-" + outcome + "-call", arguments: map[string]any{}, agent: agent})
			await(t, entered.done(), "review entry")
			before := eventsJSON(t, s)

			disposal := disposeAsync(h.root.Fiber())
			func() {
				defer releaseReview.open()
				await(t, cancelled.done(), "review cancellation")
				if state := h.root.Fiber().State(); state != cordis.Unloading {
					t.Errorf("root state = %v", state)
				}
				if !slices.Contains(h.sessions.List(), s) {
					t.Error("session left the store before the review settled")
				}
				if isClosed(disposal) {
					t.Error("root disposed before the review settled")
				}
				if eventsJSON(t, s) != before {
					t.Error("application shutdown changed the Session log")
				}
				releaseSession()
				if slices.Contains(h.sessions.List(), s) {
					t.Error("session still listed after its owner detached it")
				}
				if isClosed(disposal) {
					t.Error("root disposed before the review settled")
				}
				if !slices.Contains(h.presets.Names(), permissionpresets.AUTO_PRESET) {
					t.Error("Auto withdrawn before the review settled")
				}
			}()
			await(t, disposal, "root disposal")

			expectAbortedBeforeDispatch(t, receive(t, pending))
			if probe.count() != 0 {
				t.Fatal("probe ran")
			}
			if eventsJSON(t, s) != before {
				t.Fatal("application shutdown changed the Session log")
			}
			if slices.Contains(h.sessions.List(), s) {
				t.Fatal("session still listed after shutdown")
			}
		})
	}
}

func TestPreservesCallerCancellationPriorityAfterALateOutcome(t *testing.T) {
	for _, item := range []struct {
		outcome string
		message string
	}{
		{"allow", ""},
		{"deny", ""},
		{"failure", failurePrefix + "auto-review: reviewer ended with aborted UNKNOWN: provider failed after cancellation"},
	} {
		t.Run(item.outcome, func(t *testing.T) {
			entered, release := newGate(), newGate()
			h := newHarness(t, []reviewScript{controlledReview(entered, nil, release, item.outcome, "provider failed after cancellation")})
			probe := h.registerProbe("probe")
			s, agent := h.autoSession("caller-cancel-" + item.outcome)
			appendHeader(t, s, []llm.ToolSchema{probeSchema()})
			appendTurnStart(t, s, 1)
			callID := "caller-cancel-" + item.outcome + "-call"
			probeCallChain(t, s, callID)
			signal, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)

			pending := h.executeAsync(call{callID: callID, arguments: map[string]any{}, agent: agent, signal: signal})
			await(t, entered.done(), "review entry")
			cancel(errors.New("caller stopped"))
			until(t, func() bool { return requestAborted(h) })
			release.open()
			result := receive(t, pending)

			if probe.count() != 0 {
				t.Fatal("probe ran")
			}
			if item.message == "" {
				expectAbortedBeforeDispatch(t, result)
			} else if !result.IsError || errorMessage(result) != item.message {
				t.Fatalf("result = %+v (%s)", result, errorMessage(result))
			}
		})
	}
}

func TestMigratesLiveSessionsToFullAccessAndCancelsALateLifecycleOutcomeBeforeRemoval(t *testing.T) {
	for _, outcome := range []string{"allow", "deny", "failure"} {
		t.Run(outcome, func(t *testing.T) {
			entered, release := newGate(), newGate()
			h := newHarness(t, []reviewScript{controlledReview(entered, nil, release, outcome, "provider failed during disposal")})
			probe := h.registerProbe("probe")
			s, agent := h.autoSession("dispose-live-" + outcome)
			appendHeader(t, s, []llm.ToolSchema{probeSchema()})
			probeCallChain(t, s, "dispose-"+outcome+"-call")
			pending := h.executeAsync(call{callID: "dispose-" + outcome + "-call", arguments: map[string]any{}, agent: agent})
			await(t, entered.done(), "review entry")

			disposal := disposeAsync(h.auto)
			func() {
				defer release.open()
				until(t, func() bool { return requestAborted(h) })
				if h.current(s) != "danger-full-access" || !slices.Contains(h.presets.Names(), permissionpresets.AUTO_PRESET) {
					t.Fatalf("current = %s, names = %v", h.current(s), h.presets.Names())
				}
				afterClose := h.execute(call{callID: "after-close-" + outcome, arguments: map[string]any{}, agent: agent})
				if afterClose.IsError || len(h.adapter.recorded()) != 1 {
					t.Fatalf("after close = %+v, requests = %d", afterClose.Error, len(h.adapter.recorded()))
				}
			}()
			result := receive(t, pending)
			await(t, disposal, "integration disposal")

			if probe.count() != 1 {
				t.Fatalf("runs = %d", probe.count())
			}
			expectAbortedBeforeDispatch(t, result)
			if slices.Contains(h.presets.Names(), permissionpresets.AUTO_PRESET) {
				t.Fatal("Auto still advertised")
			}
		})
	}
}

func TestClosesAutoAdmissionBeforeMigrationObserversCanStartAnotherReview(t *testing.T) {
	h := newHarness(t, []reviewScript{chunks(decisionChunks(`{"risk":"low","decision":"allow"}`))})
	probe := h.registerProbe("probe")
	first, _ := h.autoSession("dispose-migration-first")
	second, secondAgent := h.autoSession("dispose-migration-second")
	appendHeader(t, second, []llm.ToolSchema{probeSchema()})
	probeCallChain(t, second, "dispose-migration-call")
	var observedPreset string
	var selectionFailure error
	var competing *tools.ToolExecutionResult
	if _, err := session.OnEvent(h.root, func(subject *session.Session, event session.SessionEvent) {
		if subject != first || event.Type != permissionpresets.EventPreset || competing != nil {
			return
		}
		data, err := session.DecodeData[permissionpresets.PresetData](event)
		if err != nil || data.Preset != "danger-full-access" {
			return
		}
		observedPreset = h.current(second)
		selectionFailure = h.presets.Set(second, permissionpresets.AUTO_PRESET)
		result := h.execute(call{callID: "dispose-migration-call", arguments: map[string]any{}, agent: secondAgent})
		competing = &result
	}); err != nil {
		t.Fatal(err)
	}

	if err := h.auto.Dispose(); err != nil {
		t.Fatal(err)
	}

	if observedPreset != permissionpresets.AUTO_PRESET {
		t.Fatalf("observed preset = %s", observedPreset)
	}
	if selectionFailure == nil || selectionFailure.Error() != "auto-review: integration is closing" {
		t.Fatalf("selection failure = %v", selectionFailure)
	}
	if competing == nil {
		t.Fatal("no competing call")
	}
	expectAbortedBeforeDispatch(t, *competing)
	if len(h.adapter.recorded()) != 0 || probe.count() != 0 {
		t.Fatalf("requests = %d, runs = %d", len(h.adapter.recorded()), probe.count())
	}
	if h.current(first) != "danger-full-access" || h.current(second) != "danger-full-access" ||
		slices.Contains(h.presets.Names(), permissionpresets.AUTO_PRESET) {
		t.Fatalf("first = %s, second = %s, names = %v", h.current(first), h.current(second), h.presets.Names())
	}
}

func TestCancelsAnAllowedReviewWhenDisposalStartsDuringADownstreamGuard(t *testing.T) {
	downstreamEntered, releaseDownstream := newGate(), newGate()
	h := newHarness(t, []reviewScript{chunks(decisionChunks(`{"risk":"medium","decision":"allow"}`))})
	probe := h.registerProbe("probe")
	if _, err := tools.OnPreExecute(h.root, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
		if exec.Name != "probe" {
			return next()
		}
		downstreamEntered.open()
		<-releaseDownstream.done()
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	s, agent := h.autoSession("dispose-downstream")
	appendHeader(t, s, []llm.ToolSchema{probeSchema()})
	probeCallChain(t, s, "dispose-downstream-call")
	pending := h.executeAsync(call{callID: "dispose-downstream-call", arguments: map[string]any{}, agent: agent})
	await(t, downstreamEntered.done(), "downstream entry")

	disposal := disposeAsync(h.auto)
	func() {
		defer releaseDownstream.open()
		until(t, func() bool { return h.current(s) == "danger-full-access" })
	}()

	expectAbortedBeforeDispatch(t, receive(t, pending))
	await(t, disposal, "integration disposal")
	if probe.count() != 0 {
		t.Fatal("probe ran")
	}
}

func TestCleansAnAdmittedCallThatCallerCancellationFinalizesWithoutDispatch(t *testing.T) {
	signal, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	h := newHarness(t, []reviewScript{chunks(decisionChunks(`{"risk":"medium","decision":"allow"}`))})
	probe := h.registerProbe("probe")
	if _, err := tools.OnPreExecute(h.root, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
		decision, err := next()
		if exec.Name == "probe" {
			cancel(errors.New("caller stopped before dispatch"))
		}
		return decision, err
	}); err != nil {
		t.Fatal(err)
	}
	s, agent := h.autoSession("caller-cancel-no-dispatch")
	appendHeader(t, s, []llm.ToolSchema{probeSchema()})
	probeCallChain(t, s, "caller-cancel-no-dispatch-call")

	expectAbortedBeforeDispatch(t, h.execute(call{callID: "caller-cancel-no-dispatch-call", arguments: map[string]any{}, agent: agent, signal: signal}))
	if probe.count() != 0 {
		t.Fatal("probe ran")
	}
	if err := h.auto.Dispose(); err != nil {
		t.Fatal(err)
	}
}

func TestReinstallRestoresAutoAvailabilityWithoutReEnablingAMigratedSession(t *testing.T) {
	h := newHarness(t, nil)
	s, _ := h.autoSession("reinstall-after-dispose")

	if err := h.auto.Dispose(); err != nil {
		t.Fatal(err)
	}
	if h.current(s) != "danger-full-access" || slices.Contains(h.presets.Names(), permissionpresets.AUTO_PRESET) {
		t.Fatalf("current = %s, names = %v", h.current(s), h.presets.Names())
	}

	reinstalled := mount(t, h.root, &Plugin{}, nil)
	if !slices.Contains(h.presets.Names(), permissionpresets.AUTO_PRESET) || h.current(s) != "danger-full-access" {
		t.Fatalf("current = %s, names = %v", h.current(s), h.presets.Names())
	}
	if err := reinstalled.Dispose(); err != nil {
		t.Fatal(err)
	}
}

func TestPublishesAutoWithoutValidatingThePresetTableAtLoad(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mountDependencies(t, root, t.TempDir())
	mount(t, root, &userapproval.Plugin{}, map[string]any{"policy": "ask"})
	mount(t, root, &permissionpresets.Plugin{}, map[string]any{})
	auto := mount(t, root, &Plugin{}, nil)
	if names := service(t, root, permissionpresets.Key).Names(); !slices.Contains(names, permissionpresets.AUTO_PRESET) {
		t.Fatalf("names = %v", names)
	}
	if err := auto.Dispose(); err != nil {
		t.Fatal(err)
	}
}
