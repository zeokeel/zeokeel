// Port of DSH packages/extensions/creation-recommendations/tests/status-context.spec.ts
// `restores an open proposal and a later dismissal across a plugin reload and
// Session reopen`.
//
// DSH disposes the row, mounts it again, disposes the Agent handle and reopens
// the Session from its seed events. The Go peer does the same: the row is
// disposed and re-mounted, and the Agent is rebuilt over a Session created from
// the recorded events, which is exactly the state a reopened window observes.

package creationrecommendations

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/action-cards"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// prepareFor runs the `agent/pre-step` waterfall for one exact Agent.
func (h *harness) prepareFor(t *testing.T, target agent.Agent) []llm.Message {
	t.Helper()
	payload := agent.PreStepPayload{Turn: 2, Step: 1, ModelSelection: agent.ModelSelection{Provider: "mock", Model: "mock"}}
	decision, err := agent.Waterfall(agent.AgentEvents(h.root, target, nil), context.Background(), agent.EventPreStep, payload,
		func(context.Context) (agent.PreStepDecision, error) {
			return agent.PreStepDecision{Kind: agent.DecisionEnter}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if decision.Kind != agent.DecisionEnter {
		t.Fatalf("the request was rejected: %+v", decision)
	}
	out := []llm.Message{}
	for _, message := range decision.Messages {
		if message.Source.Kind == "action-cards" {
			out = append(out, message)
		}
	}
	return out
}

// enterFor commits guidance into one Agent's log, as the loop does.
func (h *harness) enterFor(t *testing.T, target agent.Agent, messages []llm.Message) {
	t.Helper()
	for _, message := range messages {
		if _, err := target.Session().Append(session.EventUserMessage, message,
			&session.SurfaceIntent{SurfaceOp: session.SurfaceOp{}}); err != nil {
			t.Fatal(err)
		}
	}
}

// actionFor runs one card verb for one exact Agent.
func (h *harness) actionFor(t *testing.T, target agent.Agent, cardID actioncards.ActionCardId, verb, slot string) actioncards.ActionCardResult {
	t.Helper()
	var payload json.RawMessage
	if verb == "create" || verb == "dismiss" {
		encoded, _ := json.Marshal(map[string]any{"slot": slot})
		payload = encoded
	}
	result, err := h.cards.Act(nil, target, cardID, verb, payload)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// phaseFor reads one card's phase for one exact Agent.
func (h *harness) phaseFor(t *testing.T, target agent.Agent, cardID actioncards.ActionCardId) string {
	t.Helper()
	decision, ok := h.cards.View(target.Session()).Decisions[string(cardID)]
	if !ok {
		t.Fatalf("card %s was never recorded", cardID)
	}
	return decision.Phase
}

// TestRestoresAnOpenProposalAndALaterDismissalAcrossAReloadAndReopen is DSH's
// `restores an open proposal and a later dismissal across a plugin reload and
// Session reopen`.
func TestRestoresAnOpenProposalAndALaterDismissalAcrossAReloadAndReopen(t *testing.T) {
	creators := newScriptedCreators()
	h := fixtureWith(t, &fakeManager{}, creators)
	h.proposeModel(t, "card-creation-1", SlotPage)
	if _, err := h.agent.Session().Append(session.EventTurnStart, session.TurnStartData{Turn: 2}, nil); err != nil {
		t.Fatal(err)
	}
	h.turns = 1
	later := h.proposeModel(t, "card-creation-2", SlotPage)
	if dismissed := h.action(t, later, "dismiss", SlotPage); dismissed.Status == "refused" {
		t.Fatalf("dismissal = %+v", dismissed)
	}

	// Reload the row: the decisions live in the Session, so both survive.
	if err := h.row.Dispose(); err != nil {
		t.Fatal(err)
	}
	h.row = mustPlugin(t, h.root, &Plugin{}, nil)

	// Reopen the Session from its recorded events, as a restarted window does.
	stored := h.agent.Session()
	seed := stored.SnapshotEvents(0, session.SessionLogOffset(stored.Seq()))
	header := stored.Header()
	live, err := session.NewSession(stored.ID(), seed, &header, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	reopened := agenttest.WithSession(h.root, live)
	if h.detach != nil {
		h.detach()
	}
	agents, _ := h.root.Get(agent.Key)
	if _, err := agents.Register(h.root, reopened); err != nil {
		t.Fatal(err)
	}
	h.agent = reopened

	messages := h.prepareFor(t, reopened)
	if len(messages) == 0 || !containsText(messages, "dismissed") {
		t.Fatalf("the reopened Session lost the dismissal: %q", guidanceText(messages))
	}
	h.enterFor(t, reopened, messages)
	if again := h.prepareFor(t, reopened); len(again) != 0 {
		t.Fatalf("the consumed status was reported twice: %q", guidanceText(again))
	}
	// DSH's `act` defaults to the first proposed card, which the reopened
	// Session restored as an open proposal.
	first := actioncards.ActionCardId("card-creation-1")
	if created := h.actionFor(t, reopened, first, "create", SlotPage); created.Status != "accepted" {
		t.Fatalf("create after reopen = %+v", created)
	}
	_, _ = creators.next(t)
	if cancelled := h.actionFor(t, reopened, first, "cancel", SlotPage); cancelled.Status != "accepted" {
		t.Fatalf("cancel = %+v", cancelled)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if phase := h.phaseFor(t, reopened, first); phase == PhaseCancelled {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the cancelled card never reached cancelled (last %q)", h.phaseFor(t, reopened, first))
		}
		time.Sleep(time.Millisecond)
	}
	// The later card's dismissal survived both the reload and the reopen.
	if phase := h.phaseFor(t, reopened, later); phase != "dismissed" {
		t.Fatalf("the later dismissal = %q", phase)
	}
	_ = subagent.ActivationSpec{}
}

// proposeModel logs one assistant answer that ends with a page card, with the
// model source a restored Session requires.
func (h *harness) proposeModel(t *testing.T, cardID, slot string) actioncards.ActionCardId {
	t.Helper()
	proposal := map[string]any{"action": Action, "title": "Reading list",
		"brief": "Keep a page of what you asked me to remember.", "details": map[string]any{"slot": slot}}
	body, err := json.Marshal(proposal)
	if err != nil {
		t.Fatal(err)
	}
	answer := "Here is a page for that.\n\n```action-card\n" + string(body) + "\n```\n"
	h.turns++
	if _, err := h.agent.Session().Append(session.EventAssistantMessage, session.AssistantMessageData{
		Turn: h.turns, Step: 1, Stream: []llm.AssistantStreamRecord{},
		Message: llm.Message{ID: llm.MessageID(cardID), Role: "assistant",
			Content: []llm.ContentBlock{llm.TextBlock(answer)},
			Source:  llm.MessageSource{Kind: llm.SourceModel, Provider: "mock", Model: "mock"}},
	}, &session.SurfaceIntent{SurfaceOp: session.SurfaceOp{}}); err != nil {
		t.Fatal(err)
	}
	return actioncards.ActionCardId(cardID)
}

// containsText reports whether any message block carries text.
func containsText(messages []llm.Message, want string) bool {
	for _, message := range messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockText && block.Text != "" {
				if len(want) == 0 {
					return true
				}
				if contains(block.Text, want) {
					return true
				}
			}
		}
	}
	return false
}

// contains is a small substring helper.
func contains(haystack, needle string) bool {
	return len(needle) == 0 || len(haystack) >= len(needle) && indexOf(haystack, needle) >= 0
}

// indexOf returns the first index of needle in haystack.
func indexOf(haystack, needle string) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}
