// Port of DSH packages/interaction/action-cards/tests/status.spec.ts: the
// status notice through the real `agent/pre-step` waterfall.

package actioncards

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// prepare runs one pre-step dispatch for the world's Agent and keeps only
// the card notices; admitted runs inside the innermost step.
func (w *world) prepare(c context.Context, admitted func()) coreagent.PreStepDecision {
	w.t.Helper()
	if c == nil {
		c = context.Background()
	}
	payload := coreagent.PreStepPayload{Messages: []llm.Message{}, Turn: 2, Step: 1, ModelSelection: coreagent.ModelSelection{Provider: "mock", Model: "mock"}}
	decision, err := coreagent.Waterfall(coreagent.AgentEvents(w.root, w.agent, nil), c, coreagent.EventPreStep, payload,
		func(context.Context) (coreagent.PreStepDecision, error) {
			if admitted != nil {
				admitted()
			}
			return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: []llm.Message{}}, nil
		})
	if err != nil {
		w.t.Fatal(err)
	}
	if decision.Kind == coreagent.DecisionReject {
		return decision
	}
	kept := []llm.Message{}
	for _, message := range decision.Messages {
		if message.Source.Kind == "action-cards" {
			kept = append(kept, message)
		}
	}
	decision.Messages = kept
	return decision
}

func entersNothing(t *testing.T, decision coreagent.PreStepDecision) {
	t.Helper()
	if decision.Kind != coreagent.DecisionEnter || len(decision.Messages) != 0 {
		t.Fatalf("%+v", decision)
	}
}

func TestReportsRecordedDecisionsOnceWithEachGuidanceOnceWithoutWakingTheConversation(t *testing.T) {
	w := newWorld(t, func(k *ActionCardKind) {
		k.StatusGuidance = "Failed runs can be retried from their card."
		k.StatusFields = []string{"reason"}
	})
	entersNothing(t, w.prepare(nil, nil))
	first := w.offer(nil, nil, 1)
	second := w.offer(map[string]any{"action": testAction, "title": "Second", "brief": "Another card.", "details": map[string]any{"value": "b"}}, nil, 2)
	entersNothing(t, w.prepare(nil, nil))
	_ = w.cards.Record(w.agent, ActionCardDecision{CardID: first, Action: testAction, Phase: "failed", Data: json.RawMessage(`{"reason":"timeout","internal":"x"}`)})
	_ = w.cards.Record(w.agent, ActionCardDecision{CardID: second, Action: testAction, Phase: "dismissed"})
	// A decision logged by a kind that is no longer registered is still reported.
	if _, err := w.agent.Session().Append(EventDecision, map[string]any{"cardId": "orphan", "action": "retired_action", "phase": "done"}, nil); err != nil {
		t.Fatal(err)
	}
	decision := w.prepare(nil, nil)
	if decision.Kind != coreagent.DecisionEnter || len(decision.Messages) != 1 {
		t.Fatalf("%+v", decision)
	}
	source, _ := json.Marshal(decision.Messages[0].Source)
	if !strings.Contains(string(source), `"form":"notice","summary":"Action card status updated"`) {
		t.Fatal(string(source))
	}
	want := "Latest status of action cards from user actions and background work. These are status facts, not a request to start or retry work. Use these receipts instead of the earlier proposal when describing progress. Failed runs can be retried from their card. Continue with the user’s current request.\n" +
		`[{"action":"test_action","title":"Counter","phase":"failed","data":{"reason":"timeout"}},{"action":"test_action","title":"Second","phase":"dismissed"},{"action":"retired_action","phase":"done"}]`
	if content := decision.Messages[0].Content; len(content) != 1 || content[0].Type != llm.BlockText || content[0].Text != want {
		t.Fatalf("\n got %+v\nwant %s", content, want)
	}
	// Entering the notice acknowledges every reported decision.
	if _, err := w.agent.Session().Append(session.EventUserMessage, decision.Messages[0], &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	entersNothing(t, w.prepare(nil, nil))
}

func TestKeepsUndeliveredStatusThroughRejectionCancellationAndPluginReload(t *testing.T) {
	w := newWorld(t, nil)
	cardID := w.offer(nil, nil, 1)
	if w.act(cardID, "dismiss").Status != "settled" {
		t.Fatal("dismiss")
	}
	cancelled, cancel := context.WithCancel(context.Background())
	defer cancel()
	entersNothing(t, w.prepare(cancelled, cancel))
	rejected, err := coreagent.OnPreStep(w.root, func(context.Context, coreagent.PreStepPayload, func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		return coreagent.PreStepDecision{Kind: coreagent.DecisionReject}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if w.prepare(nil, nil).Kind != coreagent.DecisionReject {
		t.Fatal("not rejected")
	}
	rejected.Dispose()
	entersNothing(t, w.prepare(nil, func() { _ = w.cardFiber.Dispose() }))
	w.cardFiber = mount(t, w.root, &Plugin{}, nil)
	decision := w.prepare(nil, nil)
	if decision.Kind != coreagent.DecisionEnter || len(decision.Messages) != 1 || !strings.Contains(decision.Messages[0].Content[0].Text, "dismissed") {
		t.Fatalf("%+v", decision)
	}
}

func TestAddsNothingWhenCancellationArrivesAfterDownstreamPreparation(t *testing.T) {
	w := newWorld(t, nil)
	cardID := w.offer(nil, nil, 1)
	if w.act(cardID, "dismiss").Status != "settled" {
		t.Fatal("dismiss")
	}
	_ = w.cardFiber.Dispose()
	cancelled, cancel := context.WithCancel(context.Background())
	defer cancel()
	// DSH prepends this listener before the card service returns, so it runs
	// right after the service's own; without prepend it is registered after
	// the service to take the same place in the chain.
	w.cardFiber = mount(t, w.root, &Plugin{}, nil)
	if _, err := coreagent.OnPreStep(w.root, func(_ context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		decision, err := next()
		cancel()
		return decision, err
	}); err != nil {
		t.Fatal(err)
	}
	entersNothing(t, w.prepare(cancelled, nil))
}
