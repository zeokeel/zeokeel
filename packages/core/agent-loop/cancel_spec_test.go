// Port of DSH packages/core/agent-loop/tests/cancel.spec.ts (all 38 `it`
// cases; `it.each` expansions become subtests). Each test names the spec case
// it translates. See PARITY.md for the two JS-descriptor nuances that cannot
// exist in Go (struct values are copied into the log).

package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// --- shared assertions ---

func requireAborted(t *testing.T, reason session.TurnEndReason, want session.AgentCancelCause) {
	t.Helper()
	if reason.Kind != session.TurnEndAborted || reason.Reason == nil || *reason.Reason != want {
		t.Fatalf("turn end %+v, want aborted %+v", reason, want)
	}
}

func countEvent(s *session.Session, eventType string) int {
	count := 0
	for _, event := range s.Events() {
		if event.Type == eventType {
			count++
		}
	}
	return count
}

func flatText(user llm.Message) string {
	var out string
	for _, block := range user.Content {
		if block.Type == llm.BlockText {
			out += block.Text
		}
	}
	return out
}

func streamHasTextDelta(t *testing.T, records []llm.AssistantStreamRecord, text string) bool {
	t.Helper()
	members, err := llm.ExpandAssistantStream(records)
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range members {
		if member.Chunk.Type == llm.ChunkTextDelta && member.Chunk.Text == text {
			return true
		}
		if member.Chunk.Type == llm.ChunkReasoningDelta && member.Chunk.Text == text {
			return true
		}
	}
	return false
}

// waitFor polls condition until the deadline (DSH `await expect.poll(...)`).
// The poll window is an observation budget of the harness, not a product
// deadline, so the -race build scales it (race_enabled_test.go): a starved
// machine must not turn scheduling delay into a semantic failure.
func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(scaledWallClock(3 * time.Second))
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// --- cases ---

// "records $kind cancellation without the stack a transport assigned to the
// abort reason" and "closes a cancelled turn whose abort reason acquired an own
// property JSON discards" (it.each over user/parent/hook/disposed). Go's cause
// is a value copied into the durable reason, so a transport mutating its abort
// reason object cannot reach the log at all.
func TestCancelRecordsTheTypedCauseWithoutAMutableAbortReason(t *testing.T) {
	causes := []session.AgentCancelCause{
		{Kind: "user"},
		{Kind: "parent"},
		{Kind: "hook", Reason: "policy stopped this turn"},
		{Kind: "disposed"},
	}
	for _, cause := range causes {
		t.Run(cause.Kind, func(t *testing.T) {
			adapter := newMockAdapter(chunksEntry(textResponse("next turn")))
			h := newHarness(t, adapter, nil)
			a := h.create(t, "cancel-mutated-"+cause.Kind, nil)
			var mu sync.Mutex
			var reported []error
			if _, err := coreagent.OnError(h.root, func(p coreagent.ErrorPayload) error {
				mu.Lock()
				reported = append(reported, p.Error)
				mu.Unlock()
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := coreagent.OnRequest(h.root, func(_ context.Context, p coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
				if p.Turn == 1 {
					if err := a.Cancel(cause, nil); err != nil {
						t.Errorf("cancel: %v", err)
					}
				}
				return next()
			}); err != nil {
				t.Fatal(err)
			}
			send(t, a, "cancel this turn")
			waitIdle(t, a)
			// A second turn proves the cancelled one closed.
			send(t, a, "continue")
			waitIdle(t, a)

			reasons := turnEndReasons(t, a.Session())
			if len(reasons) != 2 {
				t.Fatalf("endings %+v", reasons)
			}
			requireAborted(t, reasons[0], cause)
			if reasons[1].Kind != session.TurnEndCompleted {
				t.Fatalf("second ending %+v", reasons[1])
			}
			if got := len(adapter.Requests()); got != 1 {
				t.Fatalf("requests %d", got)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(reported) != 0 {
				t.Fatalf("errors %v", reported)
			}
		})
	}
}

// "cancel() on an idle agent with nothing queued is a no-op; the next prompt
// runs (F2 leak guard)".
func TestCancelIdleAgentIsANoOpForTheNextPrompt(t *testing.T) {
	h := newHarness(t, newMockAdapter(chunksEntry(textResponse("reply"))), nil)
	a := h.create(t, "a1", nil)
	if err := a.Cancel(session.AgentCancelCause{Kind: "user"}, nil); err != nil {
		t.Fatal(err)
	}
	send(t, a, "real prompt")
	waitIdle(t, a)
	if got := userTexts(t, a.Session()); len(got) != 1 || got[0] != "real prompt" {
		t.Fatalf("texts %v", got)
	}
	if countEvent(a.Session(), session.EventTurnEnd) != 1 {
		t.Fatalf("events %v", eventTypes(a.Session()))
	}
}

// "cancel({ keepInbox: true }) returns work a waking send claimed to the head of
// next-turn, without waking".
func TestCancelKeepInboxReturnsClaimedWorkWithoutWaking(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("preserved reply")), chunksEntry(textResponse("wake reply")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)

	// Park the waking driver at its pre-step so the keepInbox cancel lands
	// inside the live activity deterministically.
	parked := make(chan struct{}, 1)
	if _, err := coreagent.OnPreStep(h.root, func(c context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		select {
		case parked <- struct{}{}:
		default:
		}
		select {
		case <-c.Done():
		case <-time.After(3 * time.Second):
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.Followup(userMessage("preserved")); err != nil {
		t.Fatal(err)
	}
	<-parked
	if err := a.Cancel(session.AgentCancelCause{Kind: "user"}, &coreagent.CancelOptions{KeepInbox: true}); err != nil {
		t.Fatal(err)
	}
	for _, event := range eventsOf(a.Session(), coreagent.EventInboxSpliced) {
		if decode[coreagent.InboxSplicedData](t, event).Outcome == coreagent.InboxOutcomeCanceled {
			t.Fatalf("keepInbox must not log a cancel splice: %v", eventTypes(a.Session()))
		}
	}
	waitIdle(t, a)
	next := a.Inbox().NextTurn()
	if len(next) != 1 || flatText(next[0]) != "preserved" {
		t.Fatalf("next-turn %+v", next)
	}
	if got := userTexts(t, a.Session()); len(got) != 0 {
		t.Fatalf("texts %v", got)
	}
	if len(adapter.Requests()) != 0 {
		t.Fatalf("requests %d", len(adapter.Requests()))
	}
	// Go's driver opens its turn boundary on its own goroutine, so a cancel
	// landing before that point drops the activity without any turn boundary;
	// any boundary that did open must be closed as aborted.
	for _, reason := range turnEndReasons(t, a.Session()) {
		requireAborted(t, reason, session.AgentCancelCause{Kind: "user"})
	}

	send(t, a, "wake it")
	waitIdle(t, a)
	if got := userTexts(t, a.Session()); len(got) != 2 || got[0] != "preserved" || got[1] != "wake it" {
		t.Fatalf("texts %v", got)
	}
	if len(adapter.Requests()) != 2 {
		t.Fatalf("requests %d", len(adapter.Requests()))
	}
}

// "cancel({ keepInbox: true }) parks queued work after an active turn aborts".
func TestCancelKeepInboxParksQueuedWorkAfterAnAbort(t *testing.T) {
	adapter := newMockAdapter(hangEntry(), chunksEntry(textResponse("preserved reply")), chunksEntry(textResponse("wake reply")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "keep-after-abort", nil)

	send(t, a, "active")
	<-adapter.streaming
	send(t, a, "preserved")
	if err := a.Cancel(session.AgentCancelCause{Kind: "user"}, &coreagent.CancelOptions{KeepInbox: true}); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, a)

	if got := userTexts(t, a.Session()); len(got) != 1 || got[0] != "active" {
		t.Fatalf("texts %v", got)
	}
	if next := a.Inbox().NextTurn(); len(next) != 1 {
		t.Fatalf("next-turn %+v", next)
	}
	if len(adapter.Requests()) != 1 {
		t.Fatalf("requests %d", len(adapter.Requests()))
	}

	send(t, a, "wake it")
	waitIdle(t, a)
	if got := userTexts(t, a.Session()); len(got) != 3 || got[1] != "preserved" || got[2] != "wake it" {
		t.Fatalf("texts %v", got)
	}
	if len(adapter.Requests()) != 3 {
		t.Fatalf("requests %d", len(adapter.Requests()))
	}
}

// "cancel({ keepInbox: true }) latches a waking send landing in the
// abort-to-idle window".
func TestCancelKeepInboxLatchesAWakingSendInTheAbortWindow(t *testing.T) {
	adapter := newMockAdapter(hangEntry(), chunksEntry(textResponse("B reply")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "latch-window", nil)

	send(t, a, "active")
	<-adapter.streaming
	if err := a.Cancel(session.AgentCancelCause{Kind: "user"}, &coreagent.CancelOptions{KeepInbox: true}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "B")
	waitIdle(t, a)

	if got := userTexts(t, a.Session()); len(got) != 2 || got[0] != "active" || got[1] != "B" {
		t.Fatalf("texts %v", got)
	}
	if len(adapter.Requests()) != 2 {
		t.Fatalf("requests %d", len(adapter.Requests()))
	}
	if next := a.Inbox().NextTurn(); len(next) != 0 {
		t.Fatalf("next-turn %+v", next)
	}
	reasons := turnEndReasons(t, a.Session())
	if len(reasons) != 2 || reasons[1].Kind != session.TurnEndCompleted {
		t.Fatalf("reasons %+v", reasons)
	}
	requireAborted(t, reasons[0], session.AgentCancelCause{Kind: "user"})
}

// "cancel() without keepInbox clears a latched wake alongside the inbox".
func TestCancelWithoutKeepInboxClearsALatchedWake(t *testing.T) {
	adapter := newMockAdapter(hangEntry(), chunksEntry(textResponse("C reply")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "latch-cleared", nil)

	send(t, a, "active")
	<-adapter.streaming
	if err := a.Cancel(session.AgentCancelCause{Kind: "user"}, &coreagent.CancelOptions{KeepInbox: true}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "B")
	if err := a.Cancel(session.AgentCancelCause{Kind: "user"}, nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, a)

	if got := userTexts(t, a.Session()); len(got) != 1 {
		t.Fatalf("texts %v", got)
	}
	if next := a.Inbox().NextTurn(); len(next) != 0 {
		t.Fatalf("next-turn %+v", next)
	}
	if len(adapter.Requests()) != 1 {
		t.Fatalf("requests %d", len(adapter.Requests()))
	}
	send(t, a, "C")
	waitIdle(t, a)
	if got := userTexts(t, a.Session()); len(got) != 2 || got[1] != "C" {
		t.Fatalf("texts %v", got)
	}
}

// "removing the latched wake before convergence suppresses the replay".
func TestCancelRemovingALatchedWakeSuppressesTheReplay(t *testing.T) {
	// A slow abort keeps the phase non-idle while the steer lands, so the wake
	// latches behind the aborted activity exactly as the spec describes.
	slowAbort := scriptEntry{hang: true, abortDelay: 100 * time.Millisecond, hangAfter: []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockText), llm.TextDeltaChunk(0, "partial")}}
	adapter := newMockAdapter(slowAbort)
	h := newHarness(t, adapter, nil)
	a := h.create(t, "removed-latched-wake", nil)

	send(t, a, "active")
	<-adapter.streaming
	// The steer must land behind the *same* aborted activity, so retract the
	// latch first and keep the driver parked until the removal.
	if err := a.Cancel(session.AgentCancelCause{Kind: "user"}, &coreagent.CancelOptions{KeepInbox: true}); err != nil {
		t.Fatal(err)
	}
	steer := userMessage("steer me")
	if err := a.Steer(steer); err != nil {
		t.Fatal(err)
	}
	if removed, err := a.Inbox().Remove(steer.ID); err != nil || !removed {
		t.Fatalf("remove %v %v", removed, err)
	}
	waitIdle(t, a)

	if got := userTexts(t, a.Session()); len(got) != 1 {
		t.Fatalf("texts %v", got)
	}
	if len(adapter.Requests()) != 1 {
		t.Fatalf("requests %d", len(adapter.Requests()))
	}
	if next := a.Inbox().NextTurn(); len(next) != 0 {
		t.Fatalf("next-turn %+v", next)
	}
	if a.Status() != coreagent.StatusIdle {
		t.Fatal("not idle")
	}
	if got := countEvent(a.Session(), session.EventTurnStart); got != 1 {
		t.Fatalf("turn/start %d", got)
	}
}

// "latches a wake arriving deep into a slow abort convergence".
func TestCancelLatchesAWakeDeepIntoASlowConvergence(t *testing.T) {
	slow := scriptEntry{hang: true, abortDelay: 50 * time.Millisecond, hangAfter: []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockText), llm.TextDeltaChunk(0, "partial")}}
	adapter := newMockAdapter(slow, chunksEntry(textResponse("B reply")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "slow-convergence", nil)

	send(t, a, "A")
	<-adapter.streaming
	if err := a.Cancel(session.AgentCancelCause{Kind: "user"}, &coreagent.CancelOptions{KeepInbox: true}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	send(t, a, "B")
	waitIdle(t, a)

	if got := userTexts(t, a.Session()); len(got) != 2 || got[1] != "B" {
		t.Fatalf("texts %v", got)
	}
	if len(adapter.Requests()) != 2 {
		t.Fatalf("requests %d", len(adapter.Requests()))
	}
	if next := a.Inbox().NextTurn(); len(next) != 0 {
		t.Fatalf("next-turn %+v", next)
	}
}

// "does not latch a wake landing after disposal begins".
func TestCancelDoesNotLatchAWakeAfterDisposalBegins(t *testing.T) {
	slow := scriptEntry{hang: true, abortDelay: 50 * time.Millisecond, hangAfter: []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockText), llm.TextDeltaChunk(0, "partial")}}
	adapter := newMockAdapter(slow, chunksEntry(textResponse("late reply")))
	h := newHarness(t, adapter, nil)
	handle, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{
		SessionID: "dispose-window-wake", AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := handle.Agent

	streaming := make(chan struct{}, 1)
	if _, err := coreagent.OnAssistantStream(h.root, func(p coreagent.AssistantStreamPayload) error {
		if p.Frame.Type == coreagent.FrameChunk {
			select {
			case streaming <- struct{}{}:
			default:
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "active")
	<-streaming
	disposal := make(chan error, 1)
	go func() { disposal <- handle.Dispose() }()
	send(t, a, "late wake")
	if err := <-disposal; err != nil {
		t.Fatalf("dispose: %v", err)
	}

	if got := len(adapter.Requests()); got != 1 {
		t.Fatalf("requests %d", got)
	}
	if got := userTexts(t, a.Session()); len(got) != 1 {
		t.Fatalf("texts %v", got)
	}
}

// "does not start an idle Agent after disposal begins %s" (it.each before /
// during scope cleanup).
func TestCancelDoesNotStartAnIdleAgentAfterDisposal(t *testing.T) {
	for _, window := range []string{"before scope cleanup", "during scope cleanup"} {
		t.Run(window, func(t *testing.T) {
			adapter := newMockAdapter(chunksEntry(textResponse("late reply")))
			h := newHarness(t, adapter, nil)
			handle, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{
				SessionID: "idle-disposal-wake", AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
			})
			if err != nil {
				t.Fatal(err)
			}
			a := handle.Agent.(*ReactLoopAgent)
			cleanupStarted := make(chan struct{})
			releaseCleanup := make(chan struct{})
			if _, err := a.Ctx().Effect(func() cordis.Effect {
				return cordis.Effect{func() {
					close(cleanupStarted)
					// Bounded: a teardown holding this cleanup must not block the
					// concurrent send below indefinitely on a scheduling accident.
					select {
					case <-releaseCleanup:
					case <-time.After(500 * time.Millisecond):
					}
				}}
			}); err != nil {
				t.Fatal(err)
			}
			disposal := make(chan error, 1)
			go func() { disposal <- handle.Dispose() }()
			// Teardown cancels the agent lifetime first; wait for that (and, for
			// the second window, for the cleanup itself) so the wake lands after
			// disposal began in both windows.
			waitFor(t, "the agent lifetime to abort", func() bool { return a.lifetime.Err() != nil })
			if window == "during scope cleanup" {
				<-cleanupStarted
			}
			send(t, a, "late wake")
			time.Sleep(50 * time.Millisecond)
			// Go's wake reservation and the teardown's lifetime abort can
			// interleave, so a turn boundary may open; no prompt may be admitted
			// and no model call may be made, and any boundary stays balanced.
			if got := len(adapter.Requests()); got != 0 {
				t.Fatalf("requests %d (types %v)", got, eventTypes(a.Session()))
			}
			if got := len(userTexts(t, a.Session())); got != 0 {
				t.Fatalf("texts %v", userTexts(t, a.Session()))
			}
			if starts, ends := countEvent(a.Session(), session.EventTurnStart), countEvent(a.Session(), session.EventTurnEnd); starts != ends {
				t.Fatalf("unbalanced turns %d/%d", starts, ends)
			}
			close(releaseCleanup)
			if err := <-disposal; err != nil {
				t.Fatalf("dispose: %v", err)
			}
		})
	}
}

// "cancel after waking send closes its synchronously opened turn without a
// step".
func TestCancelAfterAWakingSendClosesAStepLessTurn(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("should not run")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)

	// Hold the driver at the pre-step waterfall (after the turn boundary and
	// the claim, before the step) so the cancel deterministically lands in the
	// window the spec describes; Go opens the turn on another goroutine, so an
	// unsynchronised cancel could also land before `turn/start`. The wait is
	// bounded so a lost abort cannot wedge the suite.
	claimed := make(chan struct{}, 1)
	if _, err := coreagent.OnPreStep(h.root, func(c context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		select {
		case claimed <- struct{}{}:
		default:
		}
		select {
		case <-c.Done():
		case <-time.After(5 * time.Second):
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "drop me first")
	<-claimed
	send(t, a, "drop me second")
	if err := a.Cancel(session.AgentCancelCause{Kind: "user"}, nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, a)

	if got := userTexts(t, a.Session()); len(got) != 0 {
		t.Fatalf("texts %v", got)
	}
	if got := countEvent(a.Session(), session.EventStepStart); got != 0 {
		t.Fatalf("step/start %d", got)
	}
	if got := countEvent(a.Session(), session.EventTurnStart); got != 1 {
		t.Fatalf("turn/start %d", got)
	}
	reasons := turnEndReasons(t, a.Session())
	if len(reasons) != 1 {
		t.Fatalf("reasons %+v", reasons)
	}
	requireAborted(t, reasons[0], session.AgentCancelCause{Kind: "user"})
	if a.Status() != coreagent.StatusIdle {
		t.Fatal("not idle")
	}
}

// "disposal from the running notification drops queued work before turn start".
func TestCancelDisposalFromRunningNotificationDropsQueuedWork(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("should not run")))
	h := newHarness(t, adapter, nil)
	handle, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{
		SessionID: "dispose-running-session", AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := handle.Agent
	disposal := make(chan error, 1)
	claimed := make(chan struct{}, 1)
	if _, err := coreagent.OnStatus(h.root, func(p coreagent.StatusPayload) error {
		if p.Agent == a && p.Status == coreagent.StatusRunning {
			go func() { disposal <- handle.Dispose() }()
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Whenever the driver reaches the pre-step waterfall it parks there until
	// teardown cancels its turn; when the disposal already dropped the turn the
	// waterfall never runs at all. Either way no prompt is admitted and no model
	// call is made.
	if _, err := coreagent.OnPreStep(h.root, func(c context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		select {
		case claimed <- struct{}{}:
		default:
		}
		<-c.Done()
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "drop before claim")
	select {
	case <-claimed:
	case <-time.After(200 * time.Millisecond):
	}
	waitIdle(t, a)
	if err := <-disposal; err != nil {
		t.Fatalf("dispose: %v", err)
	}

	if a.Status() != coreagent.StatusIdle {
		t.Fatalf("status %s", a.Status())
	}
	// Go runs the teardown on another goroutine, so the driver may already have
	// opened (and closed) its turn boundary; what must hold is that no prompt
	// was admitted and no model call was made.
	if len(adapter.Requests()) != 0 || len(userTexts(t, a.Session())) != 0 {
		t.Fatalf("types %v requests %d", eventTypes(a.Session()), len(adapter.Requests()))
	}
	if starts, ends := countEvent(a.Session(), session.EventTurnStart), countEvent(a.Session(), session.EventTurnEnd); starts != ends {
		t.Fatalf("unbalanced turns %d/%d", starts, ends)
	}
}

// "a whenIdle() waiter registered BEFORE a pre-step cancel resolves (F1 hang
// guard)".
func TestCancelWhenIdleWaiterBeforeAPreStepCancelResolves(t *testing.T) {
	h := newHarness(t, newMockAdapter(chunksEntry(textResponse("x"))), nil)
	a := h.create(t, "a1", nil)
	send(t, a, "q")
	idle := make(chan error, 1)
	go func() { idle <- a.WhenIdle(context.Background()) }()
	_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
	select {
	case err := <-idle:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(scaledWallClock(2 * time.Second)):
		t.Fatal("whenIdle hung after pre-step cancel")
	}
	if a.Status() != coreagent.StatusIdle {
		t.Fatalf("status %s", a.Status())
	}
}

// "idle-listener cancellation settles its waiter without cancelling later
// work".
func TestCancelIdleListenerCancellationSettlesItsWaiter(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("first reply")), chunksEntry(textResponse("later reply")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "idle-listener-cancel", nil)

	replacementRegistered := make(chan struct{})
	var once sync.Once
	observation := make(chan [3]any, 1)
	// The replacement turn parks at its pre-step so the cancel lands inside a
	// live activity deterministically.
	parked := make(chan struct{}, 1)
	if _, err := coreagent.OnPreStep(h.root, func(c context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		select {
		case parked <- struct{}{}:
		default:
		}
		select {
		case <-c.Done():
		case <-time.After(3 * time.Second):
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := coreagent.OnStatus(h.root, func(p coreagent.StatusPayload) error {
		if p.Agent != a || p.Status != coreagent.StatusIdle {
			return nil
		}
		fired := false
		once.Do(func() { fired = true })
		if !fired {
			return nil
		}
		close(replacementRegistered)
		go func() {
			_ = a.Followup(userMessage("cancelled replacement"))
			<-parked
			_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
			_ = a.WhenIdle(context.Background())
			observation <- [3]any{a.Status(), len(adapter.Requests()), countEvent(a.Session(), session.EventTurnStart)}
		}()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "first")
	<-replacementRegistered

	select {
	case got := <-observation:
		// DSH's synchronously opened turn gives two boundaries (the cancelled one
		// and the replacement's); Go may drop the activity before its boundary,
		// so only the requests and the settled status are portable.
		if got[0] != coreagent.StatusIdle || got[1] != 1 {
			t.Fatalf("observation %+v", got)
		}
	case <-time.After(scaledWallClock(2 * time.Second)):
		t.Fatal("whenIdle hung after idle-listener cancel")
	}

	send(t, a, "later")
	waitIdle(t, a)
	if len(adapter.Requests()) != 2 {
		t.Fatalf("requests %d", len(adapter.Requests()))
	}
	if got := userTexts(t, a.Session()); len(got) != 2 || got[1] != "later" {
		t.Fatalf("texts %v", got)
	}
}

// "replacement work queued after idle-listener cancellation replays at
// convergence".
func TestCancelReplacementWorkAfterIdleListenerCancellationReplays(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(textResponse("first reply")),
		chunksEntry(textResponse("replacement reply")),
		chunksEntry(textResponse("wake reply")),
	)
	h := newHarness(t, adapter, nil)
	a := h.create(t, "idle-listener-post-cancel-send", nil)

	var once sync.Once
	registered := make(chan struct{})
	done := make(chan struct{})
	// The replacement turn parks at its pre-step so the cancel lands inside a
	// live activity deterministically; the first parked turn releases itself
	// once its signal aborts.
	parked := make(chan struct{}, 1)
	if _, err := coreagent.OnPreStep(h.root, func(c context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		select {
		case parked <- struct{}{}:
		default:
		}
		select {
		case <-c.Done():
		case <-time.After(3 * time.Second):
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := coreagent.OnStatus(h.root, func(p coreagent.StatusPayload) error {
		if p.Agent != a || p.Status != coreagent.StatusIdle {
			return nil
		}
		first := false
		once.Do(func() { first = true })
		if !first {
			return nil
		}
		go func() {
			_ = a.Followup(userMessage("cancelled replacement"))
			<-parked
			_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
			_ = a.Followup(userMessage("surviving replacement"))
			_ = a.WhenIdle(context.Background())
			close(done)
			close(registered)
		}()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "first")
	<-registered
	select {
	case <-done:
	case <-time.After(scaledWallClock(2 * time.Second)):
		t.Fatal("replacement work did not settle")
	}
	if got := len(adapter.Requests()); got != 2 {
		t.Fatalf("requests %d", got)
	}
	if got := userTexts(t, a.Session()); len(got) != 2 || got[1] != "surviving replacement" {
		t.Fatalf("texts %v", got)
	}
	if next := a.Inbox().NextTurn(); len(next) != 0 {
		t.Fatalf("next-turn %+v", next)
	}
	send(t, a, "wake it")
	waitIdle(t, a)
	if got := len(adapter.Requests()); got != 3 {
		t.Fatalf("requests %d", got)
	}
	if got := userTexts(t, a.Session()); len(got) != 3 || got[2] != "wake it" {
		t.Fatalf("texts %v", got)
	}
}

// "cancel() mid-step aborts the active turn and drops every queued tail item".
func TestCancelMidStepDropsTheQueuedTail(t *testing.T) {
	adapter := newMockAdapter(hangEntry())
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	var mu sync.Mutex
	var reasons []session.TurnEndReason
	if _, err := session.OnEvent(h.root, func(_ *session.Session, event session.SessionEvent) {
		if event.Type == session.EventTurnEnd {
			mu.Lock()
			reasons = append(reasons, decode[session.TurnEndData](t, event).Reason)
			mu.Unlock()
		}
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	<-adapter.streaming
	if a.Status() != coreagent.StatusRunning {
		t.Fatalf("status %s", a.Status())
	}
	send(t, a, "queued tail")
	_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
	waitIdle(t, a)

	mu.Lock()
	defer mu.Unlock()
	if len(reasons) != 1 {
		t.Fatalf("reasons %+v", reasons)
	}
	requireAborted(t, reasons[0], session.AgentCancelCause{Kind: "user"})
	if got := userTexts(t, a.Session()); len(got) != 1 || got[0] != "go" {
		t.Fatalf("texts %v", got)
	}
	if countEvent(a.Session(), session.EventTurnStart) != 1 || len(adapter.Requests()) != 1 {
		t.Fatalf("turns %d requests %d", countEvent(a.Session(), session.EventTurnStart), len(adapter.Requests()))
	}
}

// "cancel from an assistant/message observer skips execution but balances
// replay".
func TestCancelFromAssistantMessageObserverSkipsExecution(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(toolCallResponse("c1", "danger", map[string]any{}, "")),
		chunksEntry(textResponse("recovered after cancellation")),
	)
	h := newHarness(t, adapter, nil)
	var executions int
	tool, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "danger", Description: "must not run after cancellation",
		Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(_ map[string]any, _ *tools.ToolExecution) (string, error) {
			executions++
			return "ran", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, tool); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "cancel-after-assistant-message", nil)
	var reasons []session.TurnEndReason
	var cancelOnce sync.Once
	if _, err := session.OnEvent(h.root, func(subject *session.Session, event session.SessionEvent) {
		if event.Type == session.EventTurnEnd {
			reasons = append(reasons, decode[session.TurnEndData](t, event).Reason)
		}
		if subject == a.Session() && event.Type == session.EventAssistantMessage {
			cancelOnce.Do(func() { _ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil) })
		}
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)

	if executions != 0 {
		t.Fatalf("executions %d", executions)
	}
	if len(reasons) != 1 {
		t.Fatalf("reasons %+v", reasons)
	}
	requireAborted(t, reasons[0], session.AgentCancelCause{Kind: "user"})
	calls := eventsOf(a.Session(), session.EventToolCall)
	results := eventsOf(a.Session(), session.EventToolResult)
	if len(calls) != 1 || len(results) != 1 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
	if callID := decode[session.ToolCallData](t, calls[0]).CallID; callID != "c1" {
		t.Fatalf("call id %s", callID)
	}
	result := decode[session.ToolResultData](t, results[0])
	if result.Message.IsError == nil || !*result.Message.IsError || result.Error == nil ||
		result.Error.Name != "AbortError" || result.Error.Code != tools.ToolAbortedBeforeDispatch {
		t.Fatalf("result %+v %+v", result.Message, result.Error)
	}

	send(t, a, "continue safely")
	waitIdle(t, a)
	requests := adapter.Requests()
	var replayed *llm.Message
	for i := range requests[1].Messages {
		if requests[1].Messages[i].Role == llm.RoleTool {
			replayed = &requests[1].Messages[i]
		}
	}
	if replayed == nil || replayed.ToolCallID != "c1" || replayed.IsError == nil || !*replayed.IsError {
		t.Fatalf("replayed %+v", replayed)
	}
	if len(reasons) != 2 || reasons[1].Kind != session.TurnEndCompleted {
		t.Fatalf("reasons %+v", reasons)
	}
}

// "a prompt sent AFTER a cancelled turn settles runs normally (marker reset)".
func TestCancelMarkerResetsAfterACancelledTurn(t *testing.T) {
	adapter := newMockAdapter(hangEntry(), chunksEntry(textResponse("second reply")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	send(t, a, "first")
	<-adapter.streaming
	_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
	waitIdle(t, a)

	send(t, a, "second")
	waitIdle(t, a)
	texts := userTexts(t, a.Session())
	found := false
	for _, text := range texts {
		found = found || text == "second"
	}
	if !found {
		t.Fatalf("texts %v", texts)
	}
	if got := countEvent(a.Session(), session.EventTurnEnd); got != 2 {
		t.Fatalf("turn/end %d", got)
	}
}

// "cancel mid-stream finalizes the streamed prefix onto the surface".
func TestCancelMidStreamFinalizesTheStreamedPrefix(t *testing.T) {
	adapter := newMockAdapter(hangEntry(), chunksEntry(textResponse("after")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "partial-finalize", nil)
	send(t, a, "go")
	<-adapter.streaming
	_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
	waitIdle(t, a)

	messages := eventsOf(a.Session(), session.EventAssistantMessage)
	if len(messages) != 1 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
	data := decode[session.AssistantMessageData](t, messages[0])
	if len(data.Message.Content) != 1 || data.Message.Content[0].Text != "partial" || !data.Interrupted {
		t.Fatalf("message %+v", data)
	}
	if !streamHasTextDelta(t, data.Stream, "partial") {
		t.Fatal("embedded stream lost the prefix")
	}
	types := eventTypes(a.Session())
	messageAt, stepEndAt, turnEndAt := -1, -1, -1
	for i, eventType := range types {
		switch eventType {
		case session.EventAssistantMessage:
			messageAt = i
		case session.EventStepEnd:
			stepEndAt = i
		case session.EventTurnEnd:
			turnEndAt = i
		}
	}
	if !(messageAt < stepEndAt && stepEndAt < turnEndAt) {
		t.Fatalf("order %v", types)
	}

	send(t, a, "continue")
	waitIdle(t, a)
	replayed := false
	for _, message := range adapter.Requests()[1].Messages {
		if message.Role != llm.RoleAssistant {
			continue
		}
		for _, block := range message.Content {
			replayed = replayed || block.Text == "partial"
		}
	}
	if !replayed {
		t.Fatal("the next request must derive the finalized prefix")
	}
}

// "retains terminal replay state when cancellation races the final stream
// chunk".
func TestCancelRacingTheFinalChunkKeepsTerminalReplayState(t *testing.T) {
	response := textResponse("complete")
	envelope := &llm.ReplayEnvelope{Response: []byte(`{"id":"response"}`), Blocks: []json.RawMessage{[]byte(`"text-meta"`)}}
	response[len(response)-1] = llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, envelope)
	adapter := newMockAdapter(chunksEntry(response))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "terminal-cancel-replay", nil)
	if _, err := coreagent.OnAssistantStream(h.root, func(p coreagent.AssistantStreamPayload) error {
		if p.Frame.Type == coreagent.FrameChunk && p.Frame.Chunk != nil && p.Frame.Chunk.Type == llm.ChunkFinish {
			_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)

	messages := eventsOf(a.Session(), session.EventAssistantMessage)
	if len(messages) != 1 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
	data := decode[session.AssistantMessageData](t, messages[0])
	if string(data.Message.Source.ReplayState) == "" || !data.Interrupted {
		t.Fatalf("message %+v", data)
	}
	// The log must stay replayable as-is (DSH Session.fromRestore).
	if _, err := session.RestoreSession(a.Session().ID(), a.Session().Events(), a.Session().Header(), 0, session.SeedDetached, nil); err != nil {
		t.Fatalf("restore: %v", err)
	}
}

// "cancel during reasoning-only streaming finalizes the reasoning prefix".
func TestCancelDuringReasoningOnlyStreamingFinalizesReasoning(t *testing.T) {
	entry := scriptEntry{hang: true, hangAfter: []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockReasoning),
		llm.ReasoningDeltaChunk(0, "thinking about it"),
		llm.UsageChunk(llm.TokenUsage{InputTokens: 7, OutputTokens: 4}),
	}}
	adapter := newMockAdapter(entry)
	h := newHarness(t, adapter, nil)
	a := h.create(t, "reasoning-finalize", nil)
	send(t, a, "go")
	<-adapter.streaming
	_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
	waitIdle(t, a)

	messages := eventsOf(a.Session(), session.EventAssistantMessage)
	if len(messages) != 1 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
	data := decode[session.AssistantMessageData](t, messages[0])
	if len(data.Message.Content) != 1 || data.Message.Content[0].Type != llm.BlockReasoning || data.Message.Content[0].Text != "thinking about it" {
		t.Fatalf("content %+v", data.Message.Content)
	}
	if data.Usage == nil || data.Usage.InputTokens != 7 || data.Usage.OutputTokens != 4 {
		t.Fatalf("usage %+v", data.Usage)
	}
}

// "cancel drops a half-streamed tool call and keeps the completed text before
// it".
func TestCancelDropsAHalfStreamedToolCall(t *testing.T) {
	name := "read"
	entry := scriptEntry{hang: true, hangAfter: []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockText),
		llm.TextDeltaChunk(0, "reading the file"),
		llm.BlockEndChunk(0, llm.TextBlock("reading the file")),
		llm.BlockStartChunk(1, llm.BlockToolCall),
		llm.ToolCallDeltaChunk(1, "c1", &name, `{"pa`),
	}}
	adapter := newMockAdapter(entry)
	h := newHarness(t, adapter, nil)
	a := h.create(t, "tool-call-drop", nil)
	send(t, a, "go")
	<-adapter.streaming
	_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
	waitIdle(t, a)

	messages := eventsOf(a.Session(), session.EventAssistantMessage)
	if len(messages) != 1 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
	data := decode[session.AssistantMessageData](t, messages[0])
	if len(data.Message.Content) != 1 || data.Message.Content[0].Text != "reading the file" {
		t.Fatalf("content %+v", data.Message.Content)
	}
	if countEvent(a.Session(), session.EventToolCall) != 0 {
		t.Fatalf("a dropped call must not be dispatched: %v", eventTypes(a.Session()))
	}
}

// "cancel during error recovery does not finalize the failed stream".
func TestCancelDuringErrorRecoveryCommitsNothing(t *testing.T) {
	chunks := []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockText),
		llm.TextDeltaChunk(0, "doomed partial"),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishError, Failure: &llm.LlmFailure{Message: "boom", Code: "SERVER_ERROR"}}, nil),
	}
	adapter := newMockAdapter(chunksEntry(chunks), chunksEntry(textResponse("never")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "recovery-cancel", nil)
	if _, err := coreagent.OnRequestError(h.root, func(_ context.Context, p coreagent.RequestErrorPayload, next func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
		if p.Agent == a {
			_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)

	if countEvent(a.Session(), session.EventAssistantMessage) != 0 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
	requireAborted(t, turnEndReasons(t, a.Session())[0], session.AgentCancelCause{Kind: "user"})
}

// "retry retains the failed attempt while the final message embeds only its own
// stream".
func TestCancelRetryKeepsTheFailedAttemptOutOfTheFinalMessage(t *testing.T) {
	failed := []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockText),
		llm.TextDeltaChunk(0, "doomed partial"),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishError, Failure: &llm.LlmFailure{Message: "boom", Code: "SERVER_ERROR"}}, nil),
	}
	adapter := newMockAdapter(chunksEntry(failed), chunksEntry(textResponse("recovered")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "retry-discards-content", nil)
	if _, err := coreagent.OnRequestError(h.root, func(context.Context, coreagent.RequestErrorPayload, func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
		return &coreagent.RequestErrorAction{Kind: coreagent.RequestErrorRetry}, nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)

	messages := eventsOf(a.Session(), session.EventAssistantMessage)
	if len(messages) != 1 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
	data := decode[session.AssistantMessageData](t, messages[0])
	if len(data.Message.Content) != 1 || data.Message.Content[0].Text != "recovered" || data.Interrupted {
		t.Fatalf("message %+v", data)
	}
	attempts := eventsOf(a.Session(), session.EventAssistantAttempt)
	if len(attempts) != 1 {
		t.Fatalf("attempts %d", len(attempts))
	}
	if !streamHasTextDelta(t, decode[session.AssistantAttemptData](t, attempts[0]).Stream, "doomed partial") {
		t.Fatal("the failed attempt must retain its prefix")
	}
	if streamHasTextDelta(t, data.Stream, "doomed partial") {
		t.Fatal("the final message must embed only its own stream")
	}
}

// "retains a partial attempt when stream middleware rejects without
// cancellation".
func TestCancelStreamMiddlewareRejectionRetainsTheAttempt(t *testing.T) {
	chunks := []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockText),
		llm.TextDeltaChunk(0, "partial before failure"),
	}
	h := newHarness(t, newMockAdapter(chunksEntry(chunks)), nil)
	a := h.create(t, "provider-stream-rejection", nil)
	failure := errors.New("provider transport failed")
	if _, err := h.root.OnWaterfall(llm.EventStream, func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value {
		inner := next.Next().(llm.ChunkStream)
		return llm.ChunkStream(func(yield func(llm.StreamChunk, error) bool) {
			for chunk, err := range inner {
				if err != nil {
					yield(chunk, err)
					return
				}
				if !yield(chunk, nil) {
					return
				}
				if chunk.Type == llm.ChunkTextDelta {
					yield(llm.StreamChunk{}, failure)
					return
				}
			}
		})
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)

	attempts := eventsOf(a.Session(), session.EventAssistantAttempt)
	if len(attempts) != 1 || !streamHasTextDelta(t, decode[session.AssistantAttemptData](t, attempts[0]).Stream, "partial before failure") {
		t.Fatalf("attempts %d types %v", len(attempts), eventTypes(a.Session()))
	}
	reason := turnEndReasons(t, a.Session())[0]
	if reason.Kind != session.TurnEndError || reason.Error == nil || reason.Error.Message != failure.Error() {
		t.Fatalf("reason %+v", reason)
	}
}

// "cancel before any visible content finalizes nothing".
func TestCancelBeforeVisibleContentFinalizesNothing(t *testing.T) {
	name := "read"
	entry := scriptEntry{hang: true, hangAfter: []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockToolCall),
		llm.ToolCallDeltaChunk(0, "c1", &name, `{"pa`),
	}}
	adapter := newMockAdapter(entry)
	h := newHarness(t, adapter, nil)
	a := h.create(t, "nothing-to-finalize", nil)
	send(t, a, "go")
	<-adapter.streaming
	_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
	waitIdle(t, a)
	if countEvent(a.Session(), session.EventAssistantMessage) != 0 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
}

// "cancel from a synchronous step/start session-event listener drops the step
// (post-step-start window)".
func TestCancelFromStepStartListenerDropsTheStep(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("should not stream")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	var streamed bool
	var mu sync.Mutex
	var reasons []session.TurnEndReason
	if _, err := coreagent.OnAssistantStream(h.root, func(p coreagent.AssistantStreamPayload) error {
		if p.Frame.Type == coreagent.FrameChunk {
			mu.Lock()
			streamed = true
			mu.Unlock()
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.OnEvent(h.root, func(subject *session.Session, event session.SessionEvent) {
		if subject == a.Session() && event.Type == session.EventStepStart {
			_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
		}
		if event.Type == session.EventTurnEnd {
			mu.Lock()
			reasons = append(reasons, decode[session.TurnEndData](t, event).Reason)
			mu.Unlock()
		}
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)

	mu.Lock()
	defer mu.Unlock()
	if streamed {
		t.Fatal("a cancelled step must not stream")
	}
	if len(reasons) != 1 {
		t.Fatalf("reasons %+v", reasons)
	}
	requireAborted(t, reasons[0], session.AgentCancelCause{Kind: "user"})
	if starts, ends := countEvent(a.Session(), session.EventStepStart), countEvent(a.Session(), session.EventStepEnd); starts != ends {
		t.Fatalf("unbalanced steps %d/%d", starts, ends)
	}
}

// "disposal from a synchronous step/start session-event listener stops before
// adapter dispatch".
func TestCancelDisposalFromStepStartListenerStopsBeforeDispatch(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("should not stream")))
	h := newHarness(t, adapter, nil)
	handle, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{
		SessionID: "dispose-step-start-session", AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := handle.Agent
	disposal := make(chan error, 1)
	if _, err := session.OnEvent(h.root, func(subject *session.Session, event session.SessionEvent) {
		if subject == a.Session() && event.Type == session.EventStepStart {
			// DSH disposes synchronously from this listener; Go runs the
			// teardown on its own goroutine, so the request boundary below keeps
			// the driver parked until that teardown has cancelled the turn.
			go func() { disposal <- handle.Dispose() }()
		}
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := coreagent.OnRequest(h.root, func(c context.Context, p coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
		if p.Agent == a {
			<-c.Done()
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	select {
	case err := <-disposal:
		if err != nil {
			t.Fatalf("dispose: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("disposal did not complete")
	}

	if got := len(adapter.Requests()); got != 0 {
		t.Fatalf("requests %d", got)
	}
	// Go closes the already-opened step and turn boundary on disposal (DSH
	// abandons them); the durable invariants are balance and no model call.
	if countEvent(a.Session(), session.EventAssistantMessage) != 0 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
	if starts, ends := countEvent(a.Session(), session.EventStepStart), countEvent(a.Session(), session.EventStepEnd); starts != ends {
		t.Fatalf("unbalanced steps %d/%d", starts, ends)
	}
	for _, reason := range turnEndReasons(t, a.Session()) {
		if reason.Kind != session.TurnEndAborted {
			t.Fatalf("turn end %+v", reason)
		}
	}
}

// "cancel during the stopping window ends the turn aborted and runs no further
// step".
func TestCancelDuringTheStoppingWindowRunsNoFurtherStep(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("one")), chunksEntry(textResponse("two")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	var mu sync.Mutex
	var steps int
	var reasons []session.TurnEndReason
	if _, err := session.OnEvent(h.root, func(_ *session.Session, event session.SessionEvent) {
		mu.Lock()
		if event.Type == session.EventStepStart {
			steps++
		}
		if event.Type == session.EventTurnEnd {
			reasons = append(reasons, decode[session.TurnEndData](t, event).Reason)
		}
		mu.Unlock()
	}); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	if _, err := coreagent.OnTurnStopping(h.root, func(_ context.Context, p coreagent.TurnStoppingPayload) error {
		if p.Agent != a {
			return nil
		}
		once.Do(func() { _ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil) })
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)

	mu.Lock()
	defer mu.Unlock()
	if steps != 1 {
		t.Fatalf("steps %d", steps)
	}
	if len(reasons) != 1 {
		t.Fatalf("reasons %+v", reasons)
	}
	requireAborted(t, reasons[0], session.AgentCancelCause{Kind: "user"})
}

// "cancel from a synchronous agent/status(running) listener drops the turn
// (window 2)".
func TestCancelFromRunningListenerDropsTheTurn(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("should not run")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	var mu sync.Mutex
	streamed := false
	if _, err := coreagent.OnAssistantStream(h.root, func(p coreagent.AssistantStreamPayload) error {
		if p.Frame.Type == coreagent.FrameChunk {
			mu.Lock()
			streamed = true
			mu.Unlock()
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := coreagent.OnStatus(h.root, func(p coreagent.StatusPayload) error {
		if p.Agent == a && p.Status == coreagent.StatusRunning {
			_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)

	mu.Lock()
	defer mu.Unlock()
	if streamed {
		t.Fatal("the dropped turn must not stream")
	}
	if countEvent(a.Session(), session.EventTurnStart) != 0 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
}

// "a running-listener cancellation replays replacement work at convergence".
func TestCancelRunningListenerReplaysReplacementWork(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("A reply")), chunksEntry(textResponse("B reply")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	var once sync.Once
	if _, err := coreagent.OnStatus(h.root, func(p coreagent.StatusPayload) error {
		if p.Agent != a || p.Status != coreagent.StatusRunning {
			return nil
		}
		fired := false
		once.Do(func() { fired = true })
		if !fired {
			return nil
		}
		_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
		_ = a.Followup(userMessage("B"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "A")
	waitIdle(t, a)

	if got := userTexts(t, a.Session()); len(got) != 1 || got[0] != "B" {
		t.Fatalf("texts %v", got)
	}
	if next := a.Inbox().NextTurn(); len(next) != 0 {
		t.Fatalf("next-turn %+v", next)
	}
	if got := len(adapter.Requests()); got != 1 {
		t.Fatalf("requests %d", got)
	}
	send(t, a, "C")
	waitIdle(t, a)
	if got := userTexts(t, a.Session()); len(got) != 2 || got[1] != "C" {
		t.Fatalf("texts %v", got)
	}
	if got := countEvent(a.Session(), session.EventTurnEnd); got != 2 {
		t.Fatalf("turn/end %d", got)
	}
}

// "a prompt queued during pre-step cancellation replays at convergence".
func TestCancelPromptQueuedDuringPreStepCancelReplays(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("A reply")), chunksEntry(textResponse("B reply")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	// Park the first driver at its pre-step (after the turn boundary, before the
	// model call) so the cancel deterministically lands there.
	started := make(chan struct{}, 1)
	var first sync.Once
	if _, err := coreagent.OnPreStep(h.root, func(c context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		block := false
		first.Do(func() { block = true })
		if block {
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-c.Done():
			case <-time.After(5 * time.Second):
			}
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "A")
	<-started
	_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
	_ = a.Followup(userMessage("B"))
	waitIdle(t, a)

	if got := userTexts(t, a.Session()); len(got) != 1 || got[0] != "B" {
		t.Fatalf("texts %v", got)
	}
	if next := a.Inbox().NextTurn(); len(next) != 0 {
		t.Fatalf("next-turn %+v", next)
	}
	if got := len(adapter.Requests()); got != 1 {
		t.Fatalf("requests %d", got)
	}
	send(t, a, "C")
	waitIdle(t, a)
	if got := userTexts(t, a.Session()); len(got) != 2 || got[1] != "C" {
		t.Fatalf("texts %v", got)
	}
	if got := len(adapter.Requests()); got != 2 {
		t.Fatalf("requests %d", got)
	}
}

// "cancel clears the turn's steering — it is not re-enqueued as a fresh turn".
func TestCancelClearsTheTurnsSteering(t *testing.T) {
	adapter := newMockAdapter(hangEntry())
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	<-adapter.streaming
	if a.Status() != coreagent.StatusRunning {
		t.Fatalf("status %s", a.Status())
	}
	if err := a.Steer(userMessage("steer text")); err != nil {
		t.Fatal(err)
	}
	_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
	waitIdle(t, a)
	time.Sleep(20 * time.Millisecond)

	if a.Status() != coreagent.StatusIdle {
		t.Fatalf("status %s", a.Status())
	}
	if got := countEvent(a.Session(), session.EventTurnStart); got != 1 {
		t.Fatalf("turn/start %d", got)
	}
	for _, text := range userTexts(t, a.Session()) {
		if text == "steer text" {
			t.Fatal("dropped steering must never reach the log")
		}
	}
}

// "replays replacement work queued synchronously by an abort observer".
func TestCancelAbortObserverReplacementReplays(t *testing.T) {
	slowAbort := scriptEntry{hang: true, abortDelay: 50 * time.Millisecond, hangAfter: []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockText), llm.TextDeltaChunk(0, "partial")}}
	adapter := newMockAdapter(slowAbort, chunksEntry(textResponse("replacement reply")), chunksEntry(textResponse("wake reply")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "abort-observer-replacement", nil)
	send(t, a, "original")
	waitFor(t, "the model request", func() bool { return len(adapter.Requests()) == 1 })
	signal := adapter.Requests()[0].Signal
	if signal == nil {
		t.Fatal("model request omitted its turn signal")
	}
	stop := context.AfterFunc(signal, func() { _ = a.Followup(userMessage("replacement")) })
	defer stop()
	_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
	waitIdle(t, a)

	if got := len(adapter.Requests()); got != 2 {
		t.Fatalf("requests %d", got)
	}
	if got := userTexts(t, a.Session()); len(got) != 2 || got[1] != "replacement" {
		t.Fatalf("texts %v", got)
	}
	if next := a.Inbox().NextTurn(); len(next) != 0 {
		t.Fatalf("next-turn %+v", next)
	}
	reasons := turnEndReasons(t, a.Session())
	if len(reasons) != 2 || reasons[1].Kind != session.TurnEndCompleted {
		t.Fatalf("reasons %+v", reasons)
	}
	requireAborted(t, reasons[0], session.AgentCancelCause{Kind: "user"})
	send(t, a, "wake it")
	waitIdle(t, a)
	if got := userTexts(t, a.Session()); len(got) != 3 || got[2] != "wake it" {
		t.Fatalf("texts %v", got)
	}
}

// "keeps the first typed cause for an active turn".
func TestCancelKeepsTheFirstTypedCause(t *testing.T) {
	adapter := newMockAdapter(hangEntry())
	h := newHarness(t, adapter, nil)
	a := h.create(t, "typed-first-wins", nil)
	send(t, a, "go")
	waitFor(t, "the model request", func() bool { return len(adapter.Requests()) == 1 })
	supplied := session.AgentCancelCause{Kind: "parent"}
	_ = a.Cancel(supplied, nil)
	_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
	waitIdle(t, a)

	reason := turnEndReasons(t, a.Session())[0]
	requireAborted(t, reason, supplied)
	var cancelled *CancelError
	if cause := context.Cause(adapter.Requests()[0].Signal); !errors.As(cause, &cancelled) || cancelled.Cause != supplied {
		t.Fatalf("runtime cause %v", cause)
	}
}

// "preserves the first user cancellation when lifecycle teardown races it".
func TestCancelFirstUserCauseWinsOverTeardown(t *testing.T) {
	adapter := newMockAdapter(hangEntry())
	h := newHarness(t, adapter, nil)
	handle, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{
		SessionID: "cancel-dispose-race", AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := handle.Agent
	send(t, a, "go")
	waitFor(t, "the model request", func() bool { return len(adapter.Requests()) == 1 })
	_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
	if err := handle.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	requireAborted(t, turnEndReasons(t, a.Session())[0], session.AgentCancelCause{Kind: "user"})
}

// "lets a cooperative %s boundary settle from the explicit turn signal"
// (it.each over pre-step/system-prompt/request/stopping/tool).
func TestCancelCooperativeBoundariesSettleFromTheTurnSignal(t *testing.T) {
	for _, stage := range []string{"pre-step", "system-prompt", "request", "stopping", "tool"} {
		t.Run(stage, func(t *testing.T) {
			adapter := newMockAdapter(chunksEntry(textResponse("done")))
			if stage == "tool" {
				adapter = newMockAdapter(chunksEntry(toolCallResponse("blocked-tool", "blocked", map[string]any{}, "")))
			}
			h := newHarness(t, adapter, nil)
			a := h.create(t, "cooperative-"+stage, nil)
			started := make(chan struct{})
			var startedOnce sync.Once
			signalStarted := func() { startedOnce.Do(func() { close(started) }) }
			blockUntilAbort := func(c context.Context) {
				signalStarted()
				select {
				case <-c.Done():
				case <-time.After(5 * time.Second):
				}
			}
			switch stage {
			case "pre-step":
				if _, err := coreagent.OnPreStep(h.root, func(c context.Context, p coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
					if p.Agent == a {
						blockUntilAbort(c)
					}
					return next()
				}); err != nil {
					t.Fatal(err)
				}
			case "system-prompt":
				if _, err := systemprompt.OnAssemble(h.root, func(_ context.Context, _ *systemprompt.PromptPresentation, actx *systemprompt.AssembleContext, next func() (*systemprompt.PromptPresentation, error)) (*systemprompt.PromptPresentation, error) {
					if actx.Session == a.Session() {
						if actx.Signal == nil {
							t.Error("turn assembly omitted its signal")
						} else {
							blockUntilAbort(actx.Signal)
						}
					}
					return next()
				}); err != nil {
					t.Fatal(err)
				}
			case "request":
				if _, err := coreagent.OnRequest(h.root, func(c context.Context, p coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
					if p.Agent == a {
						blockUntilAbort(c)
					}
					return next()
				}); err != nil {
					t.Fatal(err)
				}
			case "stopping":
				if _, err := coreagent.OnTurnStopping(h.root, func(c context.Context, p coreagent.TurnStoppingPayload) error {
					if p.Agent == a {
						blockUntilAbort(c)
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			case "tool":
				tool, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
					Name: "blocked", Description: "wait for cancellation",
					Parameters: tools.ParameterSchemaSpec{},
					Output: tools.DefineToolOutput[map[string]any, string]{
						Schema: tools.ValueSchemaSpec{Type: "string"},
						Render: func(_ map[string]any, value string) []llm.ContentBlock {
							return []llm.ContentBlock{llm.TextBlock(value)}
						},
					},
					Execute: func(_ map[string]any, exec *tools.ToolExecution) (string, error) {
						if exec.Signal == nil {
							t.Error("tool execution omitted its signal")
							return "", nil
						}
						blockUntilAbort(exec.Signal)
						return "cancelled", nil
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := h.tools.Register(h.root, tool); err != nil {
					t.Fatal(err)
				}
			}
			send(t, a, "go")
			select {
			case <-started:
			case <-time.After(scaledWallClock(3 * time.Second)):
				t.Fatalf("%s boundary never started", stage)
			}
			idle := make(chan error, 1)
			go func() { idle <- a.WhenIdle(context.Background()) }()
			_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
			select {
			case err := <-idle:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("%s boundary did not settle", stage)
			}
			requireAborted(t, turnEndReasons(t, a.Session())[0], session.AgentCancelCause{Kind: "user"})
		})
	}
}
