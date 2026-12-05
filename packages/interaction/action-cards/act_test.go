// Port of DSH packages/interaction/action-cards/tests/act.spec.ts.

package actioncards

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
)

func dismissedJSON(cardID ActionCardId, data string) string {
	if data != "" {
		data = `,"data":` + data
	}
	return `{"status":"settled","decision":{"cardId":"` + string(cardID) + `","action":"test_action","phase":"dismissed"` + data + `}}`
}

var invalidDetails = map[string]any{"action": testAction, "title": "Counter", "brief": "Keep a counter visible.", "details": map[string]any{"value": 3}}

func TestRefusesUnknownCardsClosedOwnersRemovedKindsAndUndeclaredVerbs(t *testing.T) {
	w := newWorld(t, nil)
	mustJSON(t, w.act("missing", "start"), `{"status":"refused","reason":"unknown"}`)
	cardID := w.offer(nil, nil, 1)
	for _, id := range []ActionCardId{"toString", "constructor"} {
		mustJSON(t, w.act(id, "dismiss"), `{"status":"refused","reason":"unknown"}`)
	}
	for _, verb := range []string{"toString", "missing"} {
		mustJSON(t, w.act(cardID, verb), `{"status":"refused","reason":"unavailable"}`)
	}
	w.unregister(w.agent)
	mustJSON(t, w.act(cardID, "start"), `{"status":"refused","reason":"not-live-root"}`)
	w.register(w.agent)
	_ = w.kindFiber.Dispose()
	mustJSON(t, w.act(cardID, "start"), `{"status":"refused","reason":"unavailable"}`)
	service := w.cards
	_ = w.cardFiber.Dispose()
	result, _ := service.Act(nil, w.agent, cardID, "dismiss", nil)
	mustJSON(t, result, `{"status":"refused","reason":"closing"}`)
	if len(w.calls) != 0 {
		t.Fatal(w.calls)
	}
}

func TestAppliesTheReadOnlyCheckThenHandsTypedDetailsToTheKind(t *testing.T) {
	w := newWorld(t, nil)
	cardID := w.offer(nil, nil, 1)
	result, err := w.cards.Act(nil, w.agent, cardID, "start", json.RawMessage(`{"note":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	mustJSON(t, result, `{"status":"settled","decision":{"cardId":"`+string(cardID)+`","action":"test_action","phase":"start"}}`)
	call := w.calls[0]
	if call.card.Typed != (testDetails{Value: "a"}) || call.card.Turn != 1 || call.card.Title != "Counter" || string(call.payload) != `{"note":"x"}` {
		t.Fatalf("%+v", call)
	}
	// The owner (nil invocation) holds global access.
	if w.act(cardID, "publish").Status != "settled" {
		t.Fatal("publish refused for the owner")
	}
	mount(t, w.root, &sandboxpolicy.Plugin{}, map[string]any{"mode": "read-only"})
	mustJSON(t, w.act(cardID, "write"), `{"status":"refused","reason":"read-only"}`)
	if err := sandboxpolicy.SetSandboxMode(w.agent.Session(), "workspace-write"); err != nil {
		t.Fatal(err)
	}
	if w.act(cardID, "write").Status != "settled" {
		t.Fatal("write refused")
	}
	invalid := w.offer(invalidDetails, nil, 2)
	mustJSON(t, w.act(invalid, "start"), `{"status":"refused","reason":"unavailable"}`)
	if len(w.calls) != 3 {
		t.Fatal(len(w.calls))
	}
}

func TestRecordsDismissalWithKindDataAndSettlesStartedCards(t *testing.T) {
	w := newWorld(t, func(k *ActionCardKind) {
		k.OpenPhases = []string{"failed"}
		k.Dismissal = func(card ActionCardProposalOf, payload json.RawMessage) json.RawMessage {
			var choice struct {
				Choice *string `json:"choice"`
			}
			_ = json.Unmarshal(payload, &choice)
			value := card.Typed.(testDetails).Value
			if choice.Choice != nil {
				data, _ := json.Marshal(map[string]string{"value": value, "choice": *choice.Choice})
				return data
			}
			data, _ := json.Marshal(map[string]string{"value": value})
			return data
		}
	})
	cardID := w.offer(nil, nil, 1)
	result, _ := w.cards.Act(nil, w.agent, cardID, "dismiss", json.RawMessage(`{"choice":"later"}`))
	mustJSON(t, result, dismissedJSON(cardID, `{"choice":"later","value":"a"}`))
	if w.cards.View(w.agent.Session()).Decisions[string(cardID)].Phase != "dismissed" {
		t.Fatal("not recorded")
	}
	for _, verb := range []string{"dismiss", "start"} {
		mustJSON(t, w.act(cardID, verb), dismissedJSON(cardID, `{"choice":"later","value":"a"}`))
	}
	if err := w.cards.Record(w.agent, ActionCardDecision{CardID: cardID, Action: testAction, Phase: "failed"}); err != nil {
		t.Fatal(err)
	}
	mustJSON(t, w.act(cardID, "dismiss"), dismissedJSON(cardID, `{"value":"a"}`))
	_ = w.cards.Record(w.agent, ActionCardDecision{CardID: cardID, Action: testAction, Phase: "running", Data: json.RawMessage(`{"step":1}`)})
	mustJSON(t, w.act(cardID, "dismiss"), `{"status":"settled","decision":{"cardId":"`+string(cardID)+`","action":"test_action","phase":"running","data":{"step":1}}}`)
	invalid := w.offer(invalidDetails, nil, 2)
	mustJSON(t, w.act(invalid, "dismiss"), dismissedJSON(invalid, ""))
	if len(w.calls) != 0 {
		t.Fatal(w.calls)
	}
}

func TestSharesOneOperationAndDrainsItOnUnload(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	w := newWorld(t, func(k *ActionCardKind) {
		k.Act = func(context.Context, coreagent.Agent, ActionCardProposalOf, string, json.RawMessage) (ActionCardResult, error) {
			entered <- struct{}{}
			<-release
			return Accepted(), nil
		}
	})
	cardID := w.offer(nil, nil, 1)
	var wg sync.WaitGroup
	results := make([]ActionCardResult, 2)
	wg.Add(1)
	go func() { defer wg.Done(); results[0] = w.act(cardID, "start") }()
	<-entered
	wg.Add(1)
	go func() { defer wg.Done(); results[1] = w.act(cardID, "dismiss") }()
	disposed := make(chan struct{})
	time.Sleep(20 * time.Millisecond)
	go func() { _ = w.cardFiber.Dispose(); close(disposed) }()
	select {
	case <-disposed:
		t.Fatal("unload did not drain the running action")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	wg.Wait()
	<-disposed
	for _, r := range results {
		mustJSON(t, r, `{"status":"accepted"}`)
	}
}

func TestRejectsASecondKindAndReleasesThroughItsDisposer(t *testing.T) {
	w := newWorld(t, nil)
	kind := func(action string) ActionCardKind {
		return ActionCardKind{Action: action, Verbs: map[string]ActionCardVerb{"start": {}},
			Act: func(context.Context, coreagent.Agent, ActionCardProposalOf, string, json.RawMessage) (ActionCardResult, error) {
				return Accepted(), nil
			}}
	}
	_, err := w.cards.Register(w.root, kind(testAction))
	contains(t, err, `action-cards: action "test_action" is already registered`)
	unregister, err := w.cards.Register(w.root, kind("other_action"))
	if err != nil {
		t.Fatal(err)
	}
	other := w.offer(map[string]any{"action": "other_action", "title": "Other", "brief": "Other card.", "details": map[string]any{}}, nil, 1)
	mustJSON(t, w.act(other, "start"), `{"status":"accepted"}`)
	unregister()
	mustJSON(t, w.act(other, "start"), `{"status":"refused","reason":"unavailable"}`)
}

func TestReconcilesBeforeEveryActionAndRefusesWhenItFails(t *testing.T) {
	finished := false
	reconciles := 0
	var w *world
	w = newWorld(t, func(k *ActionCardKind) {
		k.OpenPhases = []string{"unconfirmed"}
		k.Reconcile = func(_ context.Context, agent coreagent.Agent, card ActionCardProposalOf) error {
			reconciles++
			if finished {
				return w.cards.Record(agent, ActionCardDecision{CardID: card.CardID, Action: testAction, Phase: "installed"})
			}
			return nil
		}
	})
	cardID := w.offer(nil, nil, 1)
	_ = w.cards.Record(w.agent, ActionCardDecision{CardID: cardID, Action: testAction, Phase: "unconfirmed"})
	finished = true
	mustJSON(t, w.act(cardID, "dismiss"), `{"status":"settled","decision":{"cardId":"`+string(cardID)+`","action":"test_action","phase":"installed"}}`)
	mustJSON(t, w.act(cardID, "start"), `{"status":"settled","decision":{"cardId":"`+string(cardID)+`","action":"test_action","phase":"start"}}`)
	if reconciles != 2 {
		t.Fatal(reconciles)
	}
	invalid := w.offer(invalidDetails, nil, 2)
	if w.act(invalid, "dismiss").Status != "settled" || reconciles != 2 {
		t.Fatal(reconciles)
	}

	failing := newWorld(t, func(k *ActionCardKind) {
		k.Reconcile = func(context.Context, coreagent.Agent, ActionCardProposalOf) error {
			return errors.New("profile read failed")
		}
	})
	card := failing.offer(nil, nil, 1)
	mustJSON(t, failing.act(card, "dismiss"), `{"status":"refused","reason":"unavailable"}`)
	mustJSON(t, failing.act(card, "start"), `{"status":"refused","reason":"unavailable"}`)
	if len(failing.cards.View(failing.agent.Session()).Decisions) != 0 {
		t.Fatal("decision recorded")
	}
}

func TestRefusesToRecordUnregisteredActionsAndKeepsRetiredOnes(t *testing.T) {
	w := newWorld(t, nil)
	cardID := w.offer(nil, nil, 1)
	contains(t, w.cards.Record(w.agent, ActionCardDecision{CardID: cardID, Action: "other_action", Phase: "done"}),
		`action-cards: cannot record a decision for unregistered action "other_action"`)
	_ = w.kindFiber.Dispose()
	if err := w.cards.Record(w.agent, ActionCardDecision{CardID: cardID, Action: testAction, Phase: "interrupted"}); err != nil {
		t.Fatal(err)
	}
	if w.cards.View(w.agent.Session()).Decisions[string(cardID)].Phase != "interrupted" {
		t.Fatal("not recorded")
	}
}

func TestDismissesAnUnstartedCardOfARemovedKindWithoutData(t *testing.T) {
	w := newWorld(t, func(k *ActionCardKind) {
		k.OpenPhases = []string{"failed"}
		k.Dismissal = func(ActionCardProposalOf, json.RawMessage) json.RawMessage {
			return json.RawMessage(`{"value":"kind data"}`)
		}
	})
	failed := w.offer(nil, nil, 1)
	_ = w.cards.Record(w.agent, ActionCardDecision{CardID: failed, Action: testAction, Phase: "failed"})
	done := w.offer(nil, nil, 2)
	_ = w.cards.Record(w.agent, ActionCardDecision{CardID: done, Action: testAction, Phase: "dismissed"})
	cardID := w.offer(nil, nil, 3)
	_ = w.kindFiber.Dispose()
	mustJSON(t, w.act(cardID, "dismiss"), dismissedJSON(cardID, ""))
	mustJSON(t, w.act(failed, "dismiss"), `{"status":"settled","decision":{"cardId":"`+string(failed)+`","action":"test_action","phase":"failed"}}`)
	mustJSON(t, w.act(done, "dismiss"), dismissedJSON(done, ""))
}
