// Port of the remaining behaviour of DSH
// packages/subagent/subagent/tests/continuation.spec.ts that the other
// continuation suites do not cover: configuration validation, the persistence
// precondition, refusal capture, and the interrupt authority families.
//
// The spec's race-placement cases (spying on `agent.followup`, wrapping an
// activation's disposal, intercepting `internal/dispatch`, replacing an Agent
// object) have no Go counterpart; PARITY's 未移植用例 section lists each one
// with its reason and the case that now covers the same observable outcome.

package subagent_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// TestContinuationRejectsInvalidConfiguredCapacity proves the capacity schema
// refuses non-positive, fractional, and unsafe integers before the row
// activates.
func TestContinuationRejectsInvalidConfiguredCapacity(t *testing.T) {
	cases := []struct {
		label string
		value any
	}{
		{"zero", 0},
		{"negative", -1},
		{"fractional", 1.5},
		{"unsafe", float64(1 << 53)},
	}
	for _, test := range cases {
		t.Run(test.label, func(t *testing.T) {
			ctx := cordis.Root()
			t.Cleanup(func() { _ = ctx.DisposeAll() })
			mount(t, ctx, session.Plugin{}, nil)
			mount(t, ctx, sp.Plugin{}, nil)
			mount(t, ctx, fslocal.Plugin{}, nil)
			mount(t, ctx, &systemprompt.Plugin{}, nil)
			mount(t, ctx, &tools.Plugin{}, nil)
			mount(t, ctx, toolregistrynative.Plugin{}, nil)
			mount(t, ctx, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": t.TempDir()})
			fiber, err := ctx.Plugin(&subagent.Plugin{}, map[string]any{"maxActiveSubagents": test.value})
			if err == nil && fiber != nil && fiber.State() == cordis.Active && fiber.Error() == nil {
				t.Fatalf("capacity %v must be refused (state %v)", test.value, fiber.State())
			}
		})
	}
}

// TestContinuationRequiresPersistence proves a continuable child cannot start
// without a session persistence backend.
func TestContinuationRequiresPersistence(t *testing.T) {
	h := composeWithOptions(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4}, false)
	parent := h.createAgent(t, "session-cont-no-persistence", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("unused")}
	_, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if typed, ok := subagent.SubagentErrorOf(err); !ok || typed.Code != subagent.CodePersistenceUnavailable {
		t.Fatalf("start error = %v", err)
	}
	if !strings.Contains(err.Error(), "require session persistence") {
		t.Fatalf("error = %v", err)
	}
}

// TestContinuationReportsADiscardedPromptAsRefusal proves a prompt a pre-step
// rejection discarded settles as a refusal and tells the parent so.
func TestContinuationReportsADiscardedPromptAsRefusal(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-cont-refusal", t.TempDir())
	// A UserPromptSubmit deny or a policy plugin: the child claims its prompt,
	// the rejection discards it, and no step ever runs.
	if _, err := coreagent.OnWaterfall(h.root, coreagent.EventPreStep,
		func(_ context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
			if payload.Agent != nil && payload.Agent == parent {
				return next()
			}
			return coreagent.PreStepDecision{Kind: coreagent.DecisionReject}, nil
		}); err != nil {
		t.Fatal(err)
	}
	var ends []subagent.RunEndInfo
	var endsMu sync.Mutex
	if _, err := scope.On(h.root, subagent.EventEnd, func(args []cordis.Value) cordis.EventResult {
		if len(args) > 0 {
			if info, ok := args[0].(subagent.RunEndInfo); ok {
				endsMu.Lock()
				ends = append(ends, info)
				endsMu.Unlock()
			}
		}
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool { _, live := h.agents.Get(started.ChildID); return !live }) {
		t.Fatal("the refused child never settled")
	}
	// The end edge follows the settlement notice on its own goroutine.
	if !waitFor(t, 20*time.Second, func() bool {
		endsMu.Lock()
		defer endsMu.Unlock()
		return len(ends) > 0
	}) {
		t.Fatal("no subagent/end edge")
	}
	endsMu.Lock()
	recorded := append([]subagent.RunEndInfo(nil), ends...)
	endsMu.Unlock()
	if len(recorded) != 1 || recorded[0].StopReason != subagent.StopRefusal {
		t.Fatalf("end edges = %+v", recorded)
	}
	if !waitFor(t, 10*time.Second, func() bool {
		return len(textsOf(parent.Session(), subagent.SourceSubagentSettled)) > 0
	}) {
		t.Fatal("no settlement notice")
	}
	notice := textsOf(parent.Session(), subagent.SourceSubagentSettled)[0]
	if !strings.Contains(notice, "declined the task") {
		t.Fatalf("notice = %q", notice)
	}
}

// TestContinuationInterruptAuthorityFamilies proves a trusted user interrupt
// works by id, an unrelated authority is refused, and an absent id is accepted.
func TestContinuationInterruptAuthorityFamilies(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-cont-interrupt-authority", t.TempDir())
	gate := make(chan struct{})
	h.adapter.setGate(gate)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("a"), textChunks("b")}
	closeGate := func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	}
	t.Cleanup(closeGate)
	target, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "target", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	sibling, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "sibling", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Both children are inside their model call, i.e. past the point where
	// an interrupt can cancel an accepted turn (DSH waits for the request too).
	if !waitFor(t, 10*time.Second, func() bool { return h.adapter.Calls() >= 2 }) {
		t.Fatalf("the children never reached the model (calls=%d)", h.adapter.Calls())
	}
	targetAgent, _ := h.agents.Get(target.ChildID)
	siblingAgent, _ := h.agents.Get(sibling.ChildID)
	stranger := h.createAgent(t, "session-cont-interrupt-stranger", t.TempDir())

	// A member cannot interrupt itself.
	if err := h.runtime.Interrupt(target.ChildID, subagent.AncestorInterruptAuthority(targetAgent)); err == nil ||
		!strings.Contains(err.Error(), "cannot interrupt itself") {
		t.Fatalf("self interrupt = %v", err)
	}
	// A sibling is not an ancestor.
	if err := h.runtime.Interrupt(target.ChildID, subagent.AncestorInterruptAuthority(siblingAgent)); err == nil ||
		!strings.Contains(err.Error(), "not a live descendant") {
		t.Fatalf("sibling interrupt = %v", err)
	}
	// An unrelated live Agent is not an ancestor either.
	if err := h.runtime.Interrupt(target.ChildID, subagent.AncestorInterruptAuthority(stranger)); err == nil ||
		!strings.Contains(err.Error(), "not a live descendant") {
		t.Fatalf("stranger interrupt = %v", err)
	}
	// An absent id is accepted as a no-op.
	if err := h.runtime.Interrupt("ghost", subagent.UserInterruptAuthority()); err != nil {
		t.Fatalf("an absent id must be accepted: %v", err)
	}
	// A trusted user interrupt reaches the target by id.
	if err := h.runtime.Interrupt(target.ChildID, subagent.UserInterruptAuthority()); err != nil {
		t.Fatalf("user interrupt: %v", err)
	}
	closeGate()
	if !waitFor(t, 30*time.Second, func() bool {
		_, liveA := h.agents.Get(target.ChildID)
		_, liveB := h.agents.Get(sibling.ChildID)
		return !liveA && !liveB
	}) {
		describe := func(id session.SessionID) string {
			live, ok := h.agents.Get(id)
			if !ok {
				return "settled"
			}
			events := []string{}
			if sess, ok := h.sessions.Get(id); ok {
				events = eventTypes(sess)
			}
			return fmt.Sprintf("%s(nextTurn=%d,nextStep=%d) %v", live.Status(),
				len(live.Inbox().NextTurn()), len(live.Inbox().NextStep()), events)
		}
		t.Fatalf("the children never settled (target=%s sibling=%s)", describe(target.ChildID), describe(sibling.ChildID))
	}
}

// TestContinuationDeepAncestorInterruptsADescendant proves the tree root may
// interrupt a grandchild with the parent cause.
func TestContinuationDeepAncestorInterruptsADescendant(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 4, "maxActiveSubagents": 8})
	parent := h.createAgent(t, "session-cont-deep-interrupt", t.TempDir())
	gate := make(chan struct{})
	h.adapter.setGate(gate)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("child"), textChunks("grandchild")}
	closeGate := func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	}
	t.Cleanup(closeGate)
	child, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "child", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	childAgent, ok := h.agents.Get(child.ChildID)
	if !ok {
		t.Fatal("the child must be live")
	}
	grandchild, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "grandchild", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: childAgent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 10*time.Second, func() bool { return h.adapter.Calls() >= 2 }) {
		t.Fatalf("the children never reached the model (calls=%d)", h.adapter.Calls())
	}
	if err := h.runtime.Interrupt(grandchild.ChildID, subagent.AncestorInterruptAuthority(parent)); err != nil {
		t.Fatalf("deep ancestor interrupt: %v", err)
	}
	if err := h.runtime.Interrupt(child.ChildID, subagent.AncestorInterruptAuthority(parent)); err != nil {
		t.Fatalf("direct ancestor interrupt: %v", err)
	}
	closeGate()
	if !waitFor(t, 30*time.Second, func() bool {
		_, liveChild := h.agents.Get(child.ChildID)
		_, liveGrandchild := h.agents.Get(grandchild.ChildID)
		return !liveChild && !liveGrandchild
	}) {
		t.Fatal("the children never settled")
	}
}

// TestContinuationKeepsAnAcceptedTurnAfterTheCallerAborts proves the caller's
// signal owns delivery only: an accepted message survives a later abort.
func TestContinuationKeepsAnAcceptedTurnAfterTheCallerAborts(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-cont-caller-abort", t.TempDir())
	gate := make(chan struct{})
	h.adapter.setGate(gate)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("first"), textChunks("second")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	signal, cancel := context.WithCancel(context.Background())
	if _, err := h.runtime.SendMessage(parent, started.ChildID,
		[]llm.ContentBlock{llm.TextBlock("survives")}, subagent.SendMessageOptions{Signal: signal}); err != nil {
		t.Fatalf("delivery: %v", err)
	}
	cancel()
	select {
	case <-gate:
	default:
		close(gate)
	}
	if !waitFor(t, 30*time.Second, func() bool { _, live := h.agents.Get(started.ChildID); return !live }) {
		t.Fatal("the child never settled")
	}
	_, events := h.openStored(t, started.ChildID)
	joined := strings.Join(textsOfEvents(events, subagent.SourceAgentMessage), "\n")
	if !strings.Contains(joined, "survives") {
		t.Fatalf("the accepted message must survive the caller's abort: %q", joined)
	}
}

// TestContinuationCallerAbortBeforeAcceptanceDoesNotDeliver proves an aborted
// caller signal refuses the delivery without logging it.
func TestContinuationCallerAbortBeforeAcceptanceDoesNotDeliver(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-cont-caller-early-abort", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("answer")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	aborted, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.runtime.SendMessage(parent, started.ChildID,
		[]llm.ContentBlock{llm.TextBlock("aborted")}, subagent.SendMessageOptions{Signal: aborted}); err == nil {
		t.Fatal("an aborted caller signal must refuse the delivery")
	}
	if !waitFor(t, 30*time.Second, func() bool { _, live := h.agents.Get(started.ChildID); return !live }) {
		t.Fatal("the child never settled")
	}
	_, events := h.openStored(t, started.ChildID)
	if strings.Contains(strings.Join(textsOfEvents(events, subagent.SourceAgentMessage), "\n"), "aborted") {
		t.Fatal("a refused delivery must leave no message in the child's log")
	}
}
