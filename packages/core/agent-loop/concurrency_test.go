// Go-only concurrency regressions for the agent driver. DSH's driver is one
// async chain, so its specs cannot describe these interleavings; see
// PARITY.md, deviations 2 and 9.

package agentloop

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
)

// TestDeliversAWakeThatArrivesWhileTheDriverEndsItsTurn reproduces the window
// between the driver's last queue check and its idle commit: a followup
// delivered there used to be stranded in an idle agent. The pre-step listener
// is the synchronization point — the followup is delivered only while the
// driver is provably inside its turn — so the interleaving is exact, not timed.
func TestDeliversAWakeThatArrivesWhileTheDriverEndsItsTurn(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("answered")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "wake-converge", nil)

	entered := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	steps := 0
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		mu.Lock()
		steps++
		step := steps
		mu.Unlock()
		if step > 1 {
			return next()
		}
		close(entered)
		<-release
		// A rejected step ends the turn without a model call: the driver
		// converges while the followup below is already queued.
		return coreagent.PreStepDecision{Kind: coreagent.DecisionReject}, nil
	}); err != nil {
		t.Fatal(err)
	}

	first := send(t, a, "first")
	<-entered
	// Delivered while the driver is mid-turn, after it already drained the
	// queue it will look at next.
	second := send(t, a, "second")
	close(release)
	waitIdle(t, a)

	if got := userTexts(t, a.Session()); !slices.Equal(got, []string{"second"}) {
		t.Fatalf("lost wake: user messages %v, still queued %v", got, ids(a.Inbox().NextTurn()))
	}
	if got := ids(a.Inbox().NextTurn()); len(got) != 0 {
		t.Fatalf("next-turn %v", got)
	}
	// The latch replays exactly once: the rejected turn plus the turn that owns
	// the delivered followup.
	if starts := eventsOf(a.Session(), session.EventTurnStart); len(starts) != 2 {
		t.Fatalf("turn/start events %d (%v)", len(starts), eventTypes(a.Session()))
	}
	if first.ID == second.ID {
		t.Fatal("messages share an identity")
	}
}

// TestLatchesAWakeForAnAbortedActivity covers the other non-idle phase: input
// that wakes an aborted driver starts the next turn instead of being dropped
// with the activity it could not join.
func TestLatchesAWakeForAnAbortedActivity(t *testing.T) {
	adapter := newMockAdapter(hangEntry(), chunksEntry(textResponse("after abort")), chunksEntry(textResponse("second")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "wake-after-abort", nil)

	entered := make(chan struct{})
	var once sync.Once
	if _, err := coreagent.OnAssistantStream(h.root, func(_ coreagent.AssistantStreamPayload) error {
		once.Do(func() { close(entered) })
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	first := send(t, a, "first")
	<-entered
	// The activity is aborted before the wake is classified, so it cannot join
	// it: DSH starts the next turn with it.
	must(t, a.Cancel(session.AgentCancelCause{Kind: "user"}, &coreagent.CancelOptions{KeepInbox: true}))
	second := send(t, a, "second")
	waitIdle(t, a)

	var aborted bool
	for _, event := range eventsOf(a.Session(), session.EventTurnEnd) {
		if decode[session.TurnEndData](t, event).Reason.Kind == session.TurnEndAborted {
			aborted = true
		}
	}
	if !aborted {
		t.Fatalf("no aborted turn in %v", eventTypes(a.Session()))
	}
	// The aborted driver's claim comes back with the wake, and the replayed
	// driver is the one that runs both.
	if got := userTexts(t, a.Session()); !slices.Equal(got, []string{"first", "second"}) {
		t.Fatalf("user messages %v", got)
	}
	if len(a.Inbox().NextTurn()) != 0 || len(a.Inbox().NextStep()) != 0 {
		t.Fatalf("input left queued: %v %v", ids(a.Inbox().NextTurn()), ids(a.Inbox().NextStep()))
	}
	if first.ID == second.ID {
		t.Fatal("messages share an identity")
	}
}

// TestTurnAbortCommitsItsCauseWithTheCancellation pins the abort/observer
// ordering: no observer may read a recorded cause while the signal is still
// live, and the first cause wins.
func TestTurnAbortCommitsItsCauseWithTheCancellation(t *testing.T) {
	abort := newTurnAbort()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if abort.cancelCause() != nil && abort.ctx.Err() == nil {
				t.Error("cause recorded before the cancellation")
				return
			}
			if err := abort.err(); err == nil && abort.ctx.Err() != nil {
				t.Error("signal live after cancellation")
				return
			}
		}
	}()
	abort.abort(session.AgentCancelCause{Kind: "user"})
	close(stop)
	wg.Wait()
	cause := abort.cancelCause()
	if cause == nil || cause.Kind != "user" {
		t.Fatalf("cause %+v", cause)
	}
	abort.abort(session.AgentCancelCause{Kind: "parent"})
	if cause := abort.cancelCause(); cause.Kind != "user" {
		t.Fatalf("a late abort replaced the first cause: %+v", cause)
	}
	if got := abort.err(); got == nil {
		t.Fatal("aborted signal does not report its cause")
	}
}

// TestAssemblyCarriesTheStepSignal keeps DSH's `assembleContextFor(agent,
// signal)`: a text provider evaluating one assembly can observe the turn that
// requested it.
func TestAssemblyCarriesTheStepSignal(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("ok")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "assembly-signal", nil)
	var mu sync.Mutex
	var signals []context.Context
	if _, err := h.prompt.Section(h.root, systemprompt.PromptSection{
		Name:  "signal-probe",
		Order: 5,
		TextFunc: func(actx *systemprompt.AssembleContext) string {
			mu.Lock()
			signals = append(signals, actx.Signal)
			mu.Unlock()
			return "signal-probe"
		},
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "hi")
	waitIdle(t, a)
	mu.Lock()
	defer mu.Unlock()
	if len(signals) == 0 {
		t.Fatal("the section was never assembled")
	}
	for index, signal := range signals {
		if signal == nil {
			t.Fatalf("assembly %d lost the turn signal", index)
		}
	}
}

// TestDisposingFromInsideItsOwnTurnReturnsInsteadOfHanging pins the Go-only
// self-lock hazard: a listener that disposes the agent it is running inside
// blocks the driver it would otherwise wait for. Teardown reports that instead
// of waiting forever (the bound is shortened here).
func TestDisposingFromInsideItsOwnTurnReturnsInsteadOfHanging(t *testing.T) {
	previous := disposalQuiescenceTimeout
	disposalQuiescenceTimeout = 50 * time.Millisecond
	t.Cleanup(func() { disposalQuiescenceTimeout = previous })

	adapter := newMockAdapter(chunksEntry(textResponse("done")))
	h := newHarness(t, adapter, nil)
	handle, err := h.loop.CreateAgent(h.root, coreagent.CreateAgentOptions{
		SessionID:    "self-dispose",
		AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	a, ok := handle.Agent.(*ReactLoopAgent)
	if !ok {
		t.Fatalf("agent %T", handle.Agent)
	}
	// The followup opens the turn this listener runs in.
	disposed := make(chan error, 1)
	var once sync.Once
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, p coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		if p.Agent == coreagent.Agent(a) {
			once.Do(func() { disposed <- handle.Dispose() })
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	must(t, a.Followup(userMessage("hello")))
	select {
	case err := <-disposed:
		if err == nil || !strings.Contains(err.Error(), "did not reach quiescence") {
			t.Fatalf("disposal from the driver reported %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("teardown from the driver goroutine never returned")
	}
}
