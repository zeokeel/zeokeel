// Port of DSH packages/extensions/creation-recommendations/tests/status-context.spec.ts
// (the cases that need the card → Creator → install round trip).
//
// DSH's fixture stubs the Creator activation (`startActivation`) and drives a
// real Agent; this port keeps that shape: the real Agent, action-cards and
// profile services and this plugin are composed for real, and only the
// Creator's result is controlled. The `agent/pre-step` waterfall is driven
// directly the way the loop drives it (the same approach as
// plugin-recommendations/status_context_test.go).

package creationrecommendations

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/action-cards"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// scriptedCreators is DSH's `startActivation` spy: it records the activation
// spec and its result future so the test decides when the Creator finishes.
type scriptedCreators struct {
	mu      sync.Mutex
	specs   []subagent.ActivationSpec
	futures []*subagent.ResultFuture
	entered chan int
}

func newScriptedCreators() *scriptedCreators {
	return &scriptedCreators{entered: make(chan int, 8)}
}

func (c *scriptedCreators) StartActivation(spec subagent.ActivationSpec) (*subagent.Activation, error) {
	future := subagent.NewResultFuture()
	c.mu.Lock()
	index := len(c.specs)
	c.specs = append(c.specs, spec)
	c.futures = append(c.futures, future)
	c.mu.Unlock()
	select {
	case c.entered <- index:
	default:
	}
	return &subagent.Activation{
		ChildID: spec.ChildID, Name: "creator", Result: future,
		Dispose: func() error {
			future.Resolve(subagent.Result{StopReason: subagent.StopAborted})
			return nil
		},
	}, nil
}

// next waits for the next activation and returns its spec and result future.
func (c *scriptedCreators) next(t *testing.T) (subagent.ActivationSpec, *subagent.ResultFuture) {
	t.Helper()
	select {
	case index := <-c.entered:
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.specs[index], c.futures[index]
	case <-time.After(10 * time.Second):
		t.Fatal("no Creator activation started")
		return subagent.ActivationSpec{}, nil
	}
}

func (c *scriptedCreators) activations() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.specs)
}

// fixtureWith mounts the host with a controlled Creator.
func fixtureWith(t *testing.T, manager *fakeManager, creators *scriptedCreators) *harness {
	t.Helper()
	h := hostOnlyWith(t, manager, creators)
	h.row = mustPlugin(t, h.root, &Plugin{}, nil)
	h.cards, _ = h.root.Get(actioncards.Key)
	h.skills, _ = h.root.Get(skill.Key)
	stub := agenttest.New(h.root, "pages", "")
	created, err := scope.CreateScope(h.root, stub, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.scope = created
	if agents, ok := h.root.Get(agent.Key); ok {
		detach, err := agents.Register(h.root, stub)
		if err != nil {
			t.Fatal(err)
		}
		h.detach = detach
	}
	h.agent = stub
	return h
}

// cardPhase reads one card's recorded phase and data.
func (h *harness) cardPhase(t *testing.T, cardID actioncards.ActionCardId) (string, PageData) {
	t.Helper()
	decision, ok := h.cards.View(h.agent.Session()).Decisions[string(cardID)]
	if !ok {
		t.Fatalf("card %s was never recorded", cardID)
	}
	var data PageData
	if len(decision.Data) > 0 {
		if err := json.Unmarshal(decision.Data, &data); err != nil {
			t.Fatal(err)
		}
	}
	return decision.Phase, data
}

// awaitPhase waits until the card's recorded phase is want.
func (h *harness) awaitPhase(t *testing.T, cardID actioncards.ActionCardId, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		phase, _ := h.cardPhase(t, cardID)
		if phase == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("card %s never reached %q (last %q)", cardID, want, phase)
		}
		time.Sleep(time.Millisecond)
	}
}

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

// enter commits guidance into the log, as the loop does.
func (h *harness) enter(t *testing.T, messages []llm.Message) {
	t.Helper()
	for _, message := range messages {
		if _, err := h.agent.Session().Append(session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: session.SurfaceOp{}}); err != nil {
			t.Fatal(err)
		}
	}
}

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

// action runs one card verb with a chosen location.
func (h *harness) action(t *testing.T, cardID actioncards.ActionCardId, verb, slot string) actioncards.ActionCardResult {
	t.Helper()
	var payload json.RawMessage
	if verb == "create" || verb == "dismiss" {
		encoded, _ := json.Marshal(map[string]any{"slot": slot})
		payload = encoded
	}
	result, err := h.cards.Act(nil, h.agent, cardID, verb, payload)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// completeCreator writes the bundle the Creator would have produced into its
// source directory and settles the run as `{"ready":true}`.
func (h *harness) completeCreator(t *testing.T, creators *scriptedCreators, cardID actioncards.ActionCardId) {
	t.Helper()
	spec, future := creators.next(t)
	_, data := h.cardPhase(t, cardID)
	if data.BundleName == nil {
		t.Fatal("the reserved bundle name was not recorded")
	}
	writeBundle(t, spec.Cwd, *data.BundleName)
	future.Resolve(subagent.Result{StopReason: subagent.StopCompleted, HasStructured: true,
		Structured: map[string]any{"ready": true}})
}

// writeBundle writes one valid generated bundle under directory.
func writeBundle(t *testing.T, directory, name string) {
	t.Helper()
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := map[string]any{
		"name": name, "version": "1.0.0", "main": "./index.js",
		"dsh": map[string]any{"bundle": map[string]any{"patch": "./cordis.patch.yml"}},
	}
	encoded, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(directory, "package.json"), encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	patch := "- insert:\n    - id: " + strconvQuote(name+":page") + "\n      name: " + strconvQuote(name) + "\n"
	if err := os.WriteFile(filepath.Join(directory, "cordis.patch.yml"), []byte(patch), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "index.js"), []byte("export default () => {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestReportsTheLatestCardStatusOnTheNextRequest is DSH's `reports the latest
// card status on the next request without waking the conversation`.
func TestReportsTheLatestCardStatusOnTheNextRequest(t *testing.T) {
	creators := newScriptedCreators()
	h := fixtureWith(t, &fakeManager{}, creators)
	cardID := h.propose("card-creation-1", SlotPage, map[string]any{"slot": SlotPage})
	if got := h.prepare(t); len(got) != 0 {
		t.Fatalf("the first request already carries guidance: %+v", got)
	}
	if result := h.action(t, cardID, "create", SlotPage); result.Status != "accepted" {
		t.Fatalf("create: %+v", result)
	}
	creators.next(t)
	h.action(t, cardID, "cancel", SlotPage)
	h.awaitPhase(t, cardID, PhaseCancelled)
	if status := h.agent.Status(); status != agent.StatusIdle {
		t.Fatalf("agent status = %q", status)
	}
	messages := h.prepare(t)
	if len(messages) != 1 {
		t.Fatalf("guidance messages = %d", len(messages))
	}
	if text := guidanceText(messages); !strings.Contains(text, "cancelled") {
		t.Fatalf("guidance = %q", text)
	}
	h.enter(t, messages)
	if got := h.prepare(t); len(got) != 0 {
		t.Fatalf("the guidance repeated: %+v", got)
	}
}

// TestKeepsALaterStateUpdatePendingWhenAnEarlierStatusEntersTheLog is DSH's
// `keeps a later state update pending when an earlier status message enters
// the log`.
func TestKeepsALaterStateUpdatePendingWhenAnEarlierStatusEntersTheLog(t *testing.T) {
	creators := newScriptedCreators()
	h := fixtureWith(t, &fakeManager{}, creators)
	cardID := h.propose("card-creation-1", SlotPage, map[string]any{"slot": SlotPage})
	if result := h.action(t, cardID, "create", SlotPage); result.Status != "accepted" {
		t.Fatalf("create: %+v", result)
	}
	creators.next(t)
	creating := h.prepare(t)
	h.action(t, cardID, "cancel", SlotPage)
	h.awaitPhase(t, cardID, PhaseCancelled)
	cancelled := h.prepare(t)
	if len(creating) != 1 || len(cancelled) != 1 {
		t.Fatalf("creating = %d, cancelled = %d", len(creating), len(cancelled))
	}
	if text := guidanceText(creating); !strings.Contains(text, "creating") {
		t.Fatalf("creating guidance = %q", text)
	}
	if text := guidanceText(cancelled); !strings.Contains(text, "cancelled") {
		t.Fatalf("cancelled guidance = %q", text)
	}
	// Committing the later update first must not replay the earlier one.
	h.enter(t, cancelled)
	h.enter(t, creating)
	if got := h.prepare(t); len(got) != 0 {
		t.Fatalf("a stale update was replayed: %+v", got)
	}
}

// TestReportsInstalledAndRemovedOutcomesWithoutStartingAnotherCreator is
// DSH's `reports installed and removed outcomes, including application
// errors, without starting another Creator`.
func TestReportsInstalledAndRemovedOutcomesWithoutStartingAnotherCreator(t *testing.T) {
	creators := newScriptedCreators()
	manager := &fakeManager{applies: true}
	h := fixtureWith(t, manager, creators)
	cardID := h.propose("card-creation-1", SlotPage, map[string]any{"slot": SlotPage})
	if result := h.action(t, cardID, "create", SlotPage); result.Status != "accepted" {
		t.Fatalf("create: %+v", result)
	}
	h.completeCreator(t, creators, cardID)
	h.awaitPhase(t, cardID, PhaseInstalled)

	installed := h.prepare(t)
	if len(installed) != 1 {
		t.Fatalf("installed guidance = %d", len(installed))
	}
	if text := guidanceText(installed); !strings.Contains(text, "installed") {
		t.Fatalf("installed guidance = %q", text)
	}
	h.enter(t, installed)

	if result := h.action(t, cardID, "undo", SlotPage); result.Status != "settled" {
		t.Fatalf("undo: %+v", result)
	}
	h.awaitPhase(t, cardID, PhaseRemoved)
	removed := h.prepare(t)
	if text := guidanceText(removed); !strings.Contains(text, "removed") {
		t.Fatalf("removed guidance = %q", text)
	}
	h.enter(t, removed)

	// A recorded older card whose application failed is reported as failed and
	// is not named by its card id.
	failed := ReservedPrefix + "older"
	h.cards.Record(h.agent, actioncards.ActionCardDecision{
		CardID: "older-card", Action: Action, Phase: PhaseInstalled,
		Data: mustData(t, PageData{Slot: SlotPage, BundleName: &failed, Application: "failed"}),
	})
	failedGuidance := h.prepare(t)
	if len(failedGuidance) != 1 {
		t.Fatalf("failed guidance = %d", len(failedGuidance))
	}
	text := guidanceText(failedGuidance)
	if !strings.Contains(text, "failed") {
		t.Fatalf("failed guidance = %q", text)
	}
	if strings.Contains(text, "older-card") {
		t.Fatalf("the failed guidance names its card: %q", text)
	}
	if got := creators.activations(); got != 1 {
		t.Fatalf("Creator activations = %d", got)
	}
}

// TestKeepsAcceptedWorkAndItsRetryAcrossLaterUserMessages is DSH's `keeps
// accepted work and its retry available across later user messages`.
func TestKeepsAcceptedWorkAndItsRetryAcrossLaterUserMessages(t *testing.T) {
	creators := newScriptedCreators()
	h := fixtureWith(t, &fakeManager{}, creators)
	cardID := h.propose("card-creation-1", SlotPage, map[string]any{"slot": SlotPage})
	if result := h.action(t, cardID, "create", SlotPage); result.Status != "accepted" {
		t.Fatalf("create: %+v", result)
	}
	creators.next(t)
	if phase, _ := h.cardPhase(t, cardID); phase != PhaseCreating {
		t.Fatalf("phase = %q", phase)
	}
	message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("What is next?")}, llm.MessageSource{Kind: llm.SourceUser})
	if _, err := h.agent.Session().Append(agent.EventInboxSpliced, map[string]any{
		"target": "next-turn", "start": 0, "inserted": []llm.Message{message},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if phase, _ := h.cardPhase(t, cardID); phase != PhaseCreating {
		t.Fatalf("a spliced input changed the phase: %q", phase)
	}
	h.action(t, cardID, "cancel", SlotPage)
	if _, err := h.agent.Session().Append(session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: session.SurfaceOp{}}); err != nil {
		t.Fatal(err)
	}
	h.awaitPhase(t, cardID, PhaseCancelled)
	if result := h.action(t, cardID, "create", SlotPage); result.Status != "accepted" {
		t.Fatalf("retry: %+v", result)
	}
	deadline := time.Now().Add(10 * time.Second)
	for creators.activations() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("retry activations = %d", creators.activations())
		}
		time.Sleep(time.Millisecond)
	}
}
