// Port of DSH packages/subagent/subagent/tests/continuation.spec.ts
// `continuable durability and teardown` — the scoped-root and drain family —
// plus the matching cases from `continuable review regressions`.
//
// DSH drives these through `ctx.subagents.drainDescendants([root])`, an
// activation's own disposer, and the package-private manager drain. All three
// have a public Go face: `Runtime.DrainDescendants`, `Activation.Dispose`, and
// the subagent row's own disposal. The one spec seam with no counterpart is
// `vi.spyOn(handle, 'dispose')`, used to make a disposal fail on purpose; the
// Go cases reach the same failure class with a corrupt epoch, whose capture
// failure is the natural teardown failure of this implementation.

package subagent_test

import (
	"context"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// gateEveryCall holds every model call open until the returned release runs
// (or a call is cancelled), which keeps a whole tree observably running.
func gateEveryCall(h *host, t *testing.T) func() {
	t.Helper()
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	h.adapter.setAllGate(gate)
	return release
}

// TestScopedDrainLeavesASiblingForestAlone proves a scoped drain stops every
// instance of the selected forest while a sibling root's forest keeps working,
// and that the closed root stays closed afterwards.
func TestScopedDrainLeavesASiblingForestAlone(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-scoped-target", t.TempDir())
	siblingParent := h.createAgent(t, "session-scoped-sibling", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{
		textChunks("target child"), textChunks("sibling child"), textChunks("target grandchild"),
	}
	release := gateEveryCall(h, t)
	target, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "target", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	sibling, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "sibling", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: siblingParent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	targetChild := childAgentOf(t, h, target.ChildID)
	grandchild, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "grandchild", Prompt: []llm.ContentBlock{llm.TextBlock("more")},
		Parent: targetChild, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool {
		_, childLive := h.agents.Get(target.ChildID)
		_, grandchildLive := h.agents.Get(grandchild.ChildID)
		siblingChild, siblingLive := h.agents.Get(sibling.ChildID)
		return childLive && grandchildLive && siblingLive && siblingChild != nil
	}) {
		t.Fatal("the forests never became resident")
	}
	drained := make(chan error, 1)
	go func() { drained <- h.runtime.DrainDescendants([]agent.Agent{parent}) }()
	if !waitFor(t, 20*time.Second, func() bool {
		_, childLive := h.agents.Get(target.ChildID)
		return !childLive
	}) {
		t.Fatal("the scoped drain never released the selected child")
	}
	// The sibling forest is untouched and still accepts work.
	if _, live := h.agents.Get(sibling.ChildID); !live {
		t.Fatal("the sibling forest was drained too")
	}
	if _, err := h.runtime.SendMessage(siblingParent, sibling.ChildID,
		[]llm.ContentBlock{llm.TextBlock("still live")},
		subagent.SendMessageOptions{Signal: context.Background()}); err != nil {
		t.Fatalf("the sibling child refused work: %v", err)
	}
	// The closed root admits nothing new until its host disposes it.
	if _, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "too late", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	}); !isErrorCode(err, subagent.CodeDraining) {
		t.Fatalf("a start below a closed root = %v", err)
	}
	if _, err := subagent.DeliverPromptForTest(h.runtime, target.ChildID,
		[]llm.ContentBlock{llm.TextBlock("too late")}, subagent.DeliveryQueue,
		llm.MessageSource{Kind: llm.SourceUser}, context.Background()); !isErrorCode(err, subagent.CodeDraining) {
		t.Fatalf("a delivery to a closed tree = %v", err)
	}
	release()
	if err := <-drained; err != nil {
		t.Fatalf("scoped drain: %v", err)
	}
	if !waitFor(t, 20*time.Second, func() bool {
		_, grandchildLive := h.agents.Get(grandchild.ChildID)
		return !grandchildLive
	}) {
		t.Fatal("the grandchild survived the scoped drain")
	}
	if _, err := startedResult(t, target); err != nil {
		t.Fatalf("target result: %v", err)
	}
	if _, err := startedResult(t, grandchild); err != nil {
		t.Fatalf("grandchild result: %v", err)
	}
	// The sibling forest settles on its own.
	if _, err := startedResult(t, sibling); err != nil {
		t.Fatalf("sibling result: %v", err)
	}
}

// startedResult waits for one activation's result.
func startedResult(t *testing.T, activation *subagent.Activation) (subagent.Result, error) {
	t.Helper()
	return activation.Result.Wait(waitContext(t, 30*time.Second))
}

// TestScopedDrainIgnoresAnOrdinaryMember proves draining a non-root member is
// a no-op, and that closing an ordinary member releases only that member while
// its descendants stay owned by the tree root.
func TestScopedDrainIgnoresAnOrdinaryMember(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-scoped-member", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("creator"), textChunks("leaf")}
	release := gateEveryCall(h, t)
	creator, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "creator", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	child := childAgentOf(t, h, creator.ChildID)
	leaf, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "leaf", Prompt: []llm.ContentBlock{llm.TextBlock("more")},
		Parent: child, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	leafAgent := childAgentOf(t, h, leaf.ChildID)
	if err := h.runtime.DrainDescendants([]agent.Agent{child}); err != nil {
		t.Fatalf("draining an ordinary member: %v", err)
	}
	if _, live := h.agents.Get(leaf.ChildID); !live {
		t.Fatal("draining an ordinary member released its descendant")
	}
	if err := creator.Dispose(); err != nil {
		t.Fatalf("dispose the creator: %v", err)
	}
	if _, live := h.agents.Get(creator.ChildID); live {
		t.Fatal("the disposed creator stayed live")
	}
	if _, live := h.agents.Get(leaf.ChildID); !live || leafAgent == nil {
		t.Fatal("a closed ordinary member released its descendant")
	}
	// The tree root still owns the descendant.
	if err := h.runtime.DrainDescendants([]agent.Agent{parent}); err != nil {
		t.Fatalf("draining the tree root: %v", err)
	}
	release()
	if !waitFor(t, 20*time.Second, func() bool {
		_, live := h.agents.Get(leaf.ChildID)
		return !live
	}) {
		t.Fatal("the tree root's drain left the descendant live")
	}
}

// TestActivationDisposeReleasesOnlyItself proves an activation's disposer is
// idempotent and scoped: siblings and descendants keep running.
func TestActivationDisposeReleasesOnlyItself(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-scoped-single", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("target"), textChunks("sibling"), textChunks("grandchild")}
	release := gateEveryCall(h, t)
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
	targetChild := childAgentOf(t, h, target.ChildID)
	grandchild, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "grandchild", Prompt: []llm.ContentBlock{llm.TextBlock("more")},
		Parent: targetChild, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool { return h.adapter.Calls() == 3 }) {
		t.Fatal("the tree never reached three calls")
	}
	// Both calls address the same activation; the second one shares the first
	// close.
	disposed := make(chan error, 2)
	go func() { disposed <- target.Dispose() }()
	go func() { disposed <- target.Dispose() }()
	for i := 0; i < 2; i++ {
		if err := <-disposed; err != nil {
			t.Fatalf("activation disposal: %v", err)
		}
	}
	if _, live := h.agents.Get(target.ChildID); live {
		t.Fatal("the disposed activation stayed live")
	}
	if _, live := h.agents.Get(sibling.ChildID); !live {
		t.Fatal("disposing one activation released its sibling")
	}
	if _, live := h.agents.Get(grandchild.ChildID); !live {
		t.Fatal("disposing one activation released its descendant")
	}
	release()
	if _, err := startedResult(t, target); err != nil {
		t.Fatalf("target result: %v", err)
	}
	if _, err := startedResult(t, sibling); err != nil {
		t.Fatalf("sibling result: %v", err)
	}
	if _, err := startedResult(t, grandchild); err != nil {
		t.Fatalf("grandchild result: %v", err)
	}
}

// TestScopedDrainCoversADescendantOfADepartedCreator proves the root's drain
// still reaches a descendant whose intermediate creator already left the
// registry.
func TestScopedDrainCoversADescendantOfADepartedCreator(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 4, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-scoped-departed", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("intermediate"), textChunks("descendant")}
	release := gateEveryCall(h, t)
	handle, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "intermediate", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	intermediate := childAgentOf(t, h, handle.ChildID)
	descendant, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "descendant", Prompt: []llm.ContentBlock{llm.TextBlock("more")},
		Parent: intermediate, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool { return h.adapter.Calls() == 2 }) {
		t.Fatal("the descendant never called the model")
	}
	disposedIntermediate := make(chan error, 1)
	go func() { disposedIntermediate <- handle.Dispose() }()
	if !waitFor(t, 20*time.Second, func() bool {
		_, live := h.agents.Get(handle.ChildID)
		return !live
	}) {
		t.Fatal("the intermediate creator never left the registry")
	}
	if err := <-disposedIntermediate; err != nil {
		t.Fatalf("dispose the intermediate: %v", err)
	}
	if _, live := h.agents.Get(descendant.ChildID); !live {
		t.Fatal("disposing the creator released the continuable descendant")
	}
	drained := make(chan error, 1)
	go func() { drained <- h.runtime.DrainDescendants([]agent.Agent{parent}) }()
	if !waitFor(t, 20*time.Second, func() bool {
		_, live := h.agents.Get(descendant.ChildID)
		return !live
	}) {
		t.Fatal("the root's drain did not reach the orphaned descendant")
	}
	release()
	if err := <-drained; err != nil {
		t.Fatalf("scoped drain: %v", err)
	}
	if _, err := startedResult(t, descendant); err != nil {
		t.Fatalf("descendant result: %v", err)
	}
}

// staleAgent is one live Agent's value behind a different interface identity:
// the registry's exact-identity checks must not accept it.
type staleAgent struct{ agent.Agent }

// TestScopedDrainIgnoresAStaleRoot proves a same-id Agent that is not the live
// instance cannot close a root.
func TestScopedDrainIgnoresAStaleRoot(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-scoped-stale", t.TempDir())
	if err := h.runtime.DrainDescendants([]agent.Agent{staleAgent{Agent: parent}}); err != nil {
		t.Fatalf("a stale root: %v", err)
	}
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatalf("a stale root closed the live root: %v", err)
	}
	if _, err := startedResult(t, started); err != nil {
		t.Fatalf("result: %v", err)
	}
}

// TestScopedDrainRefusesNewWorkAfterwards proves a manager-wide drain closes
// both materialization and delivery admission for good.
func TestScopedDrainRefusesNewWorkAfterwards(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-scoped-closed", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := startedResult(t, started); err != nil {
		t.Fatal(err)
	}
	if err := h.subagentRow.Dispose(); err != nil {
		t.Fatalf("manager unload: %v", err)
	}
	if _, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	}); err == nil {
		t.Fatal("an unloaded manager admitted a new child")
	}
	if _, err := subagent.DeliverPromptForTest(h.runtime, started.ChildID,
		[]llm.ContentBlock{llm.TextBlock("too late")}, subagent.DeliveryQueue,
		llm.MessageSource{Kind: llm.SourceUser}, context.Background()); err == nil {
		t.Fatal("an unloaded manager admitted a delivery")
	}
}

// TestScopedDrainFromAStartListenerLeavesNothingLive proves a drain that
// begins as the child is published never leaves a live child behind: the start
// is rolled back when admission has already closed, and the initial prompt
// never opens a turn the drain would have to cancel.
func TestScopedDrainFromAStartListenerLeavesNothingLive(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-scoped-start-listener", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("unused")}
	drains := make(chan error, 1)
	if _, err := scope.On(h.root, subagent.EventStart, func([]cordis.Value) cordis.EventResult {
		go func() { drains <- h.runtime.DrainDescendants([]agent.Agent{parent}) }()
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	select {
	case drainErr := <-drains:
		if drainErr != nil {
			t.Fatalf("drain: %v", drainErr)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the listener's drain never finished")
	}
	if started != nil && err == nil {
		// The drain began after publication: the child is released anyway.
		if _, err := started.Result.Wait(waitContext(t, 30*time.Second)); err != nil {
			t.Fatalf("the published child never settled: %v", err)
		}
	}
	rows, err := h.runtime.ListDescendants(parent.ID(), context.Background())
	if err != nil {
		t.Fatalf("descendants: %v", err)
	}
	for _, row := range rows {
		if row.Activity == "running" {
			t.Fatalf("a child published under a starting drain is still running: %+v", row)
		}
	}
	if _, live := h.agents.Get(parent.ID()); !live {
		t.Fatal("the drain released the tree root itself")
	}
	// The root stays closed afterwards.
	if _, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "too late", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	}); !isErrorCode(err, subagent.CodeDraining) {
		t.Fatalf("a start below a closed root = %v", err)
	}
}

// TestScopedDrainReportsATeardownFailureAfterReleasing proves a branch whose
// capture fails is released and reported as a teardown failure.
func TestScopedDrainReportsATeardownFailureAfterReleasing(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-scoped-failure", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
	release := gateEveryCall(h, t)
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	child := childAgentOf(t, h, started.ChildID)
	// A corrupt epoch: the result cannot be folded, which is this
	// implementation's natural teardown failure.
	if _, err := child.Session().Append(session.EventAssistantAttempt,
		map[string]any{"turn": "one", "step": "one"}, nil); err != nil {
		t.Fatal(err)
	}
	drained := make(chan error, 1)
	go func() { drained <- h.runtime.DrainDescendants([]agent.Agent{parent}) }()
	release()
	select {
	case drainErr := <-drained:
		if !isErrorCode(drainErr, subagent.CodeActivationTeardownFailed) {
			t.Fatalf("scoped teardown failure = %v", drainErr)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the scoped drain never resolved")
	}
	if _, live := h.agents.Get(started.ChildID); live {
		t.Fatal("the failed branch was not released")
	}
	if _, err := startedResult(t, started); err == nil {
		t.Fatal("a corrupt epoch must reject its result")
	}
}
