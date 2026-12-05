// Port of DSH packages/subagent/subagent/tests/continuation.spec.ts
// `continuable model selection` — the maintenance-restoration and selection
// races.
//
// DSH places these with `vi.spyOn(ctx.llm, 'resolveCallConfig')`,
// `vi.spyOn(ctx.sessions, 'flush')` and `vi.spyOn(ctx.sessionPersistence,
// 'open')`. Two of the three have a Go counterpart with no test double: the
// capability/validation read is the adapter's own `ResolveModel`, and the
// durability barrier is the awaited `session/flush` checkpoint. The remaining
// one (a persistence handle that returns a rewritten log) has no seam and is
// listed in PARITY's 未移植 section.

package subagent_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// parkAgent keeps one agent's model calls out of the scripted step queue: its
// turns are rejected at the pre-step boundary, as DSH's `parkParent` does.
func parkAgent(t *testing.T, h *host, parked agent.Agent) {
	t.Helper()
	if _, err := coreagent.OnWaterfall(h.root, coreagent.EventPreStep,
		func(_ context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
			if payload.Agent != nil && payload.Agent == parked {
				return coreagent.PreStepDecision{Kind: coreagent.DecisionReject}, nil
			}
			return next()
		}); err != nil {
		t.Fatal(err)
	}
}

// selectionModels reads one durable log's recorded model selections.
func selectionModels(events []session.SessionEvent) []string {
	models := []string{}
	for _, event := range events {
		if event.Type != agent.EventModelSelection {
			continue
		}
		if data, err := session.DecodeData[agent.ModelSelection](event); err == nil {
			models = append(models, data.Model)
		}
	}
	return models
}

// selectionEvents filters the recorded selection events.
func selectionEvents(events []session.SessionEvent) []session.SessionEvent {
	kept := []session.SessionEvent{}
	for _, event := range events {
		if event.Type == agent.EventModelSelection {
			kept = append(kept, event)
		}
	}
	return kept
}

// TestMaintenanceColdChoiceRecordsWithoutInferenceOrLifecycle proves a model
// choice for a settled child is recorded through a maintenance restoration:
// the child never becomes resident for a turn, no lifecycle edge or capacity
// slot is consumed, and the next continuation runs on the recorded model.
func TestMaintenanceColdChoiceRecordsWithoutInferenceOrLifecycle(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 1})
	parent := h.createAgent(t, "session-maint-cold", t.TempDir())
	parkAgent(t, h, parent)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("first"), textChunks("continued")}
	target, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "target", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := target.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	_, before := h.openStored(t, target.ChildID)
	// Fill the single slot with an unrelated running child.
	releaseBusy := make(chan struct{})
	var releaseBusyOnce sync.Once
	release := func() { releaseBusyOnce.Do(func() { close(releaseBusy) }) }
	t.Cleanup(release)
	h.adapter.setCallGates(releaseBusy)
	busy, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "busy", Prompt: []llm.ContentBlock{llm.TextBlock("busy")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatalf("busy start: %v", err)
	}
	if !waitFor(t, 20*time.Second, func() bool { return h.adapter.Calls() == 2 }) {
		t.Fatal("the busy child never called the model")
	}
	var lifecycle []string
	var lifecycleMu sync.Mutex
	observe := func(key string) error {
		_, err := scope.On(h.root, key, func(args []cordis.Value) cordis.EventResult {
			if len(args) > 0 {
				switch payload := args[0].(type) {
				case subagent.RunInfo:
					lifecycleMu.Lock()
					lifecycle = append(lifecycle, key+" "+string(payload.ID))
					lifecycleMu.Unlock()
				case subagent.RunEndInfo:
					lifecycleMu.Lock()
					lifecycle = append(lifecycle, key+" "+string(payload.ID))
					lifecycleMu.Unlock()
				}
			}
			return cordis.Continue()
		})
		return err
	}
	for _, key := range []string{subagent.EventStart, subagent.EventEnd} {
		if err := observe(key); err != nil {
			t.Fatal(err)
		}
	}
	callsBefore := h.adapter.Calls()
	parentSeq := parent.Session().Seq()
	selection := agent.ModelSelection{Provider: "test", Model: "cold-selected"}
	selected, err := h.runtime.SelectModel(target.ChildID, selection, subagent.UserInterruptAuthority(),
		context.Background())
	if err != nil {
		t.Fatalf("cold selection: %v", err)
	}
	if selected.Model != "cold-selected" {
		t.Fatalf("selected = %+v", selected)
	}
	if _, live := h.agents.Get(target.ChildID); live {
		t.Fatal("a cold choice must not leave the child resident")
	}
	if h.adapter.Calls() != callsBefore {
		t.Fatal("a cold choice must not call the model")
	}
	if parent.Session().Seq() != parentSeq {
		t.Fatal("a cold choice must not append to the parent session")
	}
	capacity, err := h.runtime.CapacityOf(parent)
	if err != nil {
		t.Fatal(err)
	}
	if capacity.Limit != 1 || capacity.Running != 1 {
		t.Fatalf("capacity = %+v, want only the busy child", capacity)
	}
	lifecycleMu.Lock()
	collected := append([]string(nil), lifecycle...)
	lifecycleMu.Unlock()
	if len(collected) != 0 {
		t.Fatalf("maintenance restoration published lifecycle edges: %v", collected)
	}
	_, after := h.openStored(t, target.ChildID)
	tail := after[len(before):]
	if len(tail) != 2 {
		t.Fatalf("restoration appended %d events: %v", len(tail), eventTypesOf(tail))
	}
	if tail[0].Type != session.EventEndSeed || tail[1].Type != agent.EventModelSelection {
		t.Fatalf("restoration tail = %v", eventTypesOf(tail))
	}
	// The continuation runs on the recorded model.
	release()
	if _, err := busy.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := subagent.DeliverPromptForTest(h.runtime, target.ChildID,
		[]llm.ContentBlock{llm.TextBlock("continue on cold choice")}, subagent.DeliveryQueue,
		llm.MessageSource{Kind: llm.SourceUser}, context.Background()); err != nil {
		t.Fatalf("continue: %v", err)
	}
	if !waitFor(t, 20*time.Second, func() bool {
		_, live := h.agents.Get(target.ChildID)
		return !live
	}) {
		t.Fatal("the continued child never settled")
	}
	requests := h.adapter.snapshot()
	if len(requests) == 0 || requests[len(requests)-1].Model != "cold-selected" {
		t.Fatalf("the continuation ran on %q, want the cold choice", requests[len(requests)-1].Model)
	}
}

// TestMaintenanceSelectionAuthority proves a model switch needs either the
// trusted user authority or an exact live ancestor, for a live and a cold
// child alike.
func TestMaintenanceSelectionAuthority(t *testing.T) {
	for _, residency := range []string{"live", "cold"} {
		t.Run(residency, func(t *testing.T) {
			h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
			parent := h.createAgent(t, session.SessionID("session-maint-authority-"+residency), t.TempDir())
			parkAgent(t, h, parent)
			stranger := h.createAgent(t, session.SessionID("session-maint-stranger-"+residency), t.TempDir())
			parkAgent(t, h, stranger)
			h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
			delivery := subagent.DeliveryCaller
			if residency == "cold" {
				delivery = subagent.DeliveryParent
			}
			releaseCall := make(chan struct{})
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(releaseCall) }) }
			t.Cleanup(release)
			h.adapter.setCallGates(releaseCall)
			target, err := h.runtime.StartActivation(subagent.ActivationSpec{
				Provider: "spawn", Label: "target", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
				Parent: parent, Signal: context.Background(), Delivery: delivery,
			})
			if err != nil {
				t.Fatal(err)
			}
			if residency == "cold" {
				release()
				if _, err := target.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
					t.Fatal(err)
				}
			}
			selection := agent.ModelSelection{Provider: "test", Model: "chosen-by-parent"}
			if _, err := h.runtime.SelectModel(target.ChildID, selection,
				subagent.AncestorInterruptAuthority(stranger), context.Background()); !isErrorCode(err, subagent.CodeUnauthorized) {
				t.Fatalf("a stranger's switch = %v", err)
			}
			if _, err := h.runtime.SelectModel(parent.ID(), selection,
				subagent.AncestorInterruptAuthority(parent), context.Background()); !isErrorCode(err, subagent.CodeUnauthorized) {
				t.Fatalf("selecting the root itself = %v", err)
			}
			selected, err := h.runtime.SelectModel(target.ChildID, selection,
				subagent.AncestorInterruptAuthority(parent), context.Background())
			if err != nil {
				t.Fatalf("an exact ancestor's switch: %v", err)
			}
			if selected.Model != "chosen-by-parent" {
				t.Fatalf("selected = %+v", selected)
			}
			release()
			if _, err := target.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestMaintenanceSelectionValidationFailureLeavesTheChildUnchanged proves an
// unknown route is refused before anything is recorded.
func TestMaintenanceSelectionValidationFailureLeavesTheChildUnchanged(t *testing.T) {
	for _, residency := range []string{"live", "cold"} {
		t.Run(residency, func(t *testing.T) {
			h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
			parent := h.createAgent(t, session.SessionID("session-maint-invalid-"+residency), t.TempDir())
			parkAgent(t, h, parent)
			h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
			releaseCall := make(chan struct{})
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(releaseCall) }) }
			t.Cleanup(release)
			h.adapter.setCallGates(releaseCall)
			delivery := subagent.DeliveryCaller
			if residency == "cold" {
				delivery = subagent.DeliveryParent
			}
			target, err := h.runtime.StartActivation(subagent.ActivationSpec{
				Provider: "spawn", Label: "target", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
				Parent: parent, Signal: context.Background(), Delivery: delivery,
			})
			if err != nil {
				t.Fatal(err)
			}
			if residency == "cold" {
				release()
				if _, err := target.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
					t.Fatal(err)
				}
			}
			before := durableEvents(t, h, target.ChildID)
			_, err = h.runtime.SelectModel(target.ChildID, agent.ModelSelection{Provider: "missing-provider", Model: "unavailable"},
				subagent.UserInterruptAuthority(), context.Background())
			if err == nil {
				t.Fatal("an unregistered provider must be refused")
			}
			after := durableEvents(t, h, target.ChildID)
			if len(selectionEvents(after)) != len(selectionEvents(before)) {
				t.Fatalf("a refused switch recorded a selection: %v", selectionModels(after))
			}
			release()
			if _, err := target.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestMaintenanceSelectionRejectsASwitchWhenTheRootDrainsDuringValidation
// proves the switch is re-checked after the asynchronous validation: a root
// that starts draining meanwhile wins, and no selection is recorded.
func TestMaintenanceSelectionRejectsASwitchWhenTheRootDrainsDuringValidation(t *testing.T) {
	for _, residency := range []string{"live", "cold"} {
		t.Run(residency, func(t *testing.T) {
			h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
			parent := h.createAgent(t, session.SessionID("session-maint-drain-"+residency), t.TempDir())
			parkAgent(t, h, parent)
			h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
			releaseCall := make(chan struct{})
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(releaseCall) }) }
			t.Cleanup(release)
			h.adapter.setCallGates(releaseCall)
			delivery := subagent.DeliveryCaller
			if residency == "cold" {
				delivery = subagent.DeliveryParent
			}
			target, err := h.runtime.StartActivation(subagent.ActivationSpec{
				Provider: "spawn", Label: "target", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
				Parent: parent, Signal: context.Background(), Delivery: delivery,
			})
			if err != nil {
				t.Fatal(err)
			}
			if residency == "cold" {
				release()
				if _, err := target.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
					t.Fatal(err)
				}
			}
			// Hold the validation read of the new route open.
			read := newCapabilityRead()
			read.holdAnswer(t, h, "too-late")
			selected := make(chan error, 1)
			go func() {
				_, err := h.runtime.SelectModel(target.ChildID, agent.ModelSelection{Provider: "test", Model: "too-late"},
					subagent.UserInterruptAuthority(), context.Background())
				selected <- err
			}()
			read.wait(t)
			drained := make(chan error, 1)
			go func() { drained <- h.runtime.DrainDescendants([]agent.Agent{parent}) }()
			time.Sleep(50 * time.Millisecond)
			release()
			read.open()
			if err := <-selected; err == nil {
				t.Fatal("a switch whose root drained during validation must be refused")
			}
			if err := <-drained; err != nil {
				t.Fatalf("drain: %v", err)
			}
			events := durableEvents(t, h, target.ChildID)
			if models := selectionModels(events); len(models) != 1 || models[0] != "m1" {
				t.Fatalf("recorded selections = %v, want only the creation route", models)
			}
		})
	}
}

// TestMaintenanceSelectionReportsAnUnconfirmedBarrier proves a durability
// barrier failure is reported as unconfirmed (not as success and not as "no
// change"), and that a later attempt succeeds once the barrier holds again.
func TestMaintenanceSelectionReportsAnUnconfirmedBarrier(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-maint-barrier", t.TempDir())
	parkAgent(t, h, parent)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
	releaseCall := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseCall) }) }
	t.Cleanup(release)
	h.adapter.setCallGates(releaseCall)
	target, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "target", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool { return h.adapter.Calls() == 1 }) {
		t.Fatal("the child never called the model")
	}
	var failing atomic.Bool
	failing.Store(true)
	if _, err := session.OnFlush(h.root, func(_ context.Context, target *session.Session) error {
		if target.Header().ParentSession != parent.ID() {
			return nil
		}
		if failing.Load() {
			return errors.New("model selection flush failed")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, err = h.runtime.SelectModel(target.ChildID, agent.ModelSelection{Provider: "test", Model: "possibly-saved"},
		subagent.UserInterruptAuthority(), context.Background())
	if !isErrorCode(err, subagent.CodePersistenceUnconfirmed) {
		t.Fatalf("unconfirmed selection = %v", err)
	}
	failing.Store(false)
	selected, err := h.runtime.SelectModel(target.ChildID, agent.ModelSelection{Provider: "test", Model: "confirmed"},
		subagent.UserInterruptAuthority(), context.Background())
	if err != nil {
		t.Fatalf("confirmed selection: %v", err)
	}
	if selected.Model != "confirmed" {
		t.Fatalf("selected = %+v", selected)
	}
	release()
	if _, err := target.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
}

// TestMaintenanceSelectionConfirmsARepeatedChoice proves repeating the same
// selection confirms it without appending another event.
func TestMaintenanceSelectionConfirmsARepeatedChoice(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-maint-repeated", t.TempDir())
	parkAgent(t, h, parent)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
	releaseCall := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseCall) }) }
	t.Cleanup(release)
	h.adapter.setCallGates(releaseCall)
	target, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "target", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool { return h.adapter.Calls() == 1 }) {
		t.Fatal("the child never called the model")
	}
	selection := agent.ModelSelection{Provider: "test", Model: "repeated"}
	if _, err := h.runtime.SelectModel(target.ChildID, selection, subagent.UserInterruptAuthority(),
		context.Background()); err != nil {
		t.Fatalf("first selection: %v", err)
	}
	_, before := h.openStored(t, target.ChildID)
	if selected, err := h.runtime.SelectModel(target.ChildID, selection, subagent.UserInterruptAuthority(),
		context.Background()); err != nil || selected.Model != "repeated" {
		t.Fatalf("repeated selection = %+v, %v", selected, err)
	}
	_, after := h.openStored(t, target.ChildID)
	if len(selectionEvents(after)) != len(selectionEvents(before)) {
		t.Fatalf("a repeated choice appended another event: %v", selectionModels(after))
	}
	release()
	if _, err := target.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
}

// TestMaintenanceColdChoiceReportsAnUnconfirmedRestoration proves a durability
// failure during a cold restoration is reported as unconfirmed and releases
// the restoration instead of leaving a resident child behind.
func TestMaintenanceColdChoiceReportsAnUnconfirmedRestoration(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-maint-cold-barrier", t.TempDir())
	parkAgent(t, h, parent)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
	target, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "target", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := target.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := session.OnFlush(h.root, func(_ context.Context, checkpoint *session.Session) error {
		if checkpoint.Header().ParentSession != parent.ID() {
			return nil
		}
		return errors.New("durable selection write failed")
	}); err != nil {
		t.Fatal(err)
	}
	_, err = h.runtime.SelectModel(target.ChildID, agent.ModelSelection{Provider: "test", Model: "unverified"},
		subagent.UserInterruptAuthority(), context.Background())
	if !isErrorCode(err, subagent.CodePersistenceUnconfirmed) {
		t.Fatalf("unconfirmed cold choice = %v", err)
	}
	if !waitFor(t, 20*time.Second, func() bool {
		_, live := h.agents.Get(target.ChildID)
		return !live
	}) {
		t.Fatal("an unconfirmed cold choice left its restoration resident")
	}
}

// durableEvents reads one child's log whether it is still resident or already
// settled (a settled child is only reachable through persistence).
func durableEvents(t *testing.T, h *host, id session.SessionID) []session.SessionEvent {
	t.Helper()
	if live, ok := h.agents.Get(id); ok && live != nil {
		liveSession := live.Session()
		return liveSession.SnapshotEvents(0, liveSession.Seq())
	}
	_, events := h.openStored(t, id)
	return events
}
