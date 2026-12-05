// Port of DSH packages/extensions/plugin-recommendations/tests/status-context.spec.ts
// (the two cases that do not depend on the package manager's install scripts).
//
// DSH drives the plugin through a real AgentLoop and reads the next request's
// pre-step decision; Go drives the same `agent/pre-step` waterfall directly on
// the same composed services (see PARITY 未移植 note), which is where the
// status guidance is injected.

package pluginrecommendations

import (
	"context"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// prepare runs the `agent/pre-step` waterfall the way the loop does and keeps
// only the action-cards guidance messages (DSH's `prepare`).
func (h *harness) prepare(t *testing.T) []llm.Message {
	t.Helper()
	payload := agent.PreStepPayload{Turn: 2, Step: 1, ModelSelection: agent.ModelSelection{Provider: "mock", Model: "mock"}}
	decision, err := agent.Waterfall(agent.AgentEvents(h.root, h.agent, nil), context.Background(), agent.EventPreStep, payload,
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

// guidanceText is DSH's `text(decision)`.
func guidanceText(messages []llm.Message) string {
	parts := []string{}
	for _, message := range messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockText {
				parts = append(parts, block.Text)
			}
		}
	}
	return strings.Join(parts, "\n")
}

// TestReportsTheCardOutcomeOnTheNextRequest is DSH's `reports the card outcome
// with the plugin guidance on the next request without waking the conversation`.
func TestReportsTheCardOutcomeOnTheNextRequest(t *testing.T) {
	h := fixture(t, &fakeManager{bundles: []pluginmanager.BundleInfo{officialSearch}})
	cardID := h.propose("card-plugin-1", "official-search")
	if got := h.prepare(t); len(got) != 0 {
		t.Fatalf("the first request already carries guidance: %+v", got)
	}
	h.manager.application = pluginmanager.ApplicationRestartRequired
	if _, err := h.cards.Act(nil, h.agent, cardID, "enable", nil); err != nil {
		t.Fatal(err)
	}
	if h.agent.Status() != agent.StatusIdle {
		t.Fatalf("agent status = %q", h.agent.Status())
	}
	messages := h.prepare(t)
	if len(messages) != 1 {
		t.Fatalf("guidance messages = %d", len(messages))
	}
	text := guidanceText(messages)
	for _, want := range []string{`"action":"enable_official_plugin"`, `"phase":"enabled"`, `"application":"restart-required"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("guidance lacks %s: %q", want, text)
		}
	}
	// Committing the guidance consumes it: the next request carries nothing.
	for _, message := range messages {
		if _, err := h.agent.Session().Append(session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: session.SurfaceOp{}}); err != nil {
			t.Fatal(err)
		}
	}
	if got := h.prepare(t); len(got) != 0 {
		t.Fatalf("the guidance repeated: %+v", got)
	}
}

// TestReportsARecordedDecisionAfterThePluginReloads is DSH's `reports a
// recorded decision after this plugin reloads`.
func TestReportsARecordedDecisionAfterThePluginReloads(t *testing.T) {
	h := fixture(t, &fakeManager{bundles: []pluginmanager.BundleInfo{officialSearch}})
	cardID := h.propose("card-plugin-1", "official-search")
	if _, err := h.cards.Act(nil, h.agent, cardID, "dismiss", nil); err != nil {
		t.Fatal(err)
	}
	if err := h.row.Dispose(); err != nil {
		t.Fatal(err)
	}
	if text := guidanceText(h.prepare(t)); !strings.Contains(text, `"phase":"dismissed"`) {
		t.Fatalf("guidance after unload = %q", text)
	}
	if _, err := h.root.Plugin(&Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if text := guidanceText(h.prepare(t)); !strings.Contains(text, "dismissed means the user declined it") {
		t.Fatalf("guidance after reload = %q", text)
	}
}
