// Remaining DSH packages/subagent/subagent/tests/continuation.spec.ts cases:
// live capacity edits over resident children, the default capacity, the shared
// slot between delivery policies, cold-resume admission at capacity, and the
// model requirement before a local child is published.

package subagent_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
)

// updateVolatileConfig writes one live config value of the subagent row, the
// way a settings edit does.
func updateVolatileConfig(t *testing.T, h *host, path string, value any) {
	t.Helper()
	if h.subagentRow == nil {
		t.Fatal("the subagent row fiber is unavailable")
	}
	for _, entry := range cosmokit.VolatileEntries(h.subagentRow.Config()) {
		if strings.Join(entry.Path, ".") != path {
			continue
		}
		next, err := cosmokit.CreateVolatile(value)
		if err != nil {
			t.Fatal(err)
		}
		cosmokit.UpdateVolatile(entry.Ref, next)
		return
	}
	t.Fatalf("no volatile config member %q", path)
}

// capacityOf reads one tree's capacity or fails the test.
func capacityOf(t *testing.T, h *host, caller agent.Agent) subagent.Capacity {
	t.Helper()
	capacity, err := h.runtime.CapacityOf(caller)
	if err != nil {
		t.Fatal(err)
	}
	return capacity
}

// TestCapacityEditsApplyWithoutStoppingResidentChildren proves a live limit
// change takes effect immediately for new children while residents keep their
// slots.
func TestCapacityEditsApplyWithoutStoppingResidentChildren(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 1})
	parent := h.createAgent(t, "session-cap-edits", t.TempDir())
	gate := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { h.adapter.setGate(nil); close(gate) }) }
	t.Cleanup(release)
	h.adapter.setGate(gate)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("one"), textChunks("two"), textChunks("three")}

	start := func() (*subagent.Activation, error) {
		return h.runtime.StartActivation(subagent.ActivationSpec{
			Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
			Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
		})
	}
	if got := capacityOf(t, h, parent); got.Running != 0 || got.Limit != 1 {
		t.Fatalf("capacity = %+v", got)
	}
	first, err := start()
	if err != nil {
		t.Fatal(err)
	}
	if got := capacityOf(t, h, parent); got.Running != 1 || got.Limit != 1 {
		t.Fatalf("capacity = %+v", got)
	}
	if _, err := start(); !isSubagentCode(err, subagent.CodeActivationLimitReached) {
		t.Fatalf("second child = %v", err)
	}
	updateVolatileConfig(t, h, "maxActiveSubagents", 2)
	second, err := start()
	if err != nil {
		t.Fatalf("after raising the limit: %v", err)
	}
	if got := capacityOf(t, h, parent); got.Running != 2 || got.Limit != 2 {
		t.Fatalf("capacity = %+v", got)
	}
	// Lowering the limit below the running count never evicts a resident.
	updateVolatileConfig(t, h, "maxActiveSubagents", 1)
	if got := capacityOf(t, h, parent); got.Running != 2 || got.Limit != 1 {
		t.Fatalf("capacity after lowering = %+v", got)
	}
	if _, live := h.agents.Get(first.ChildID); !live {
		t.Fatal("the first child must stay live")
	}
	if _, live := h.agents.Get(second.ChildID); !live {
		t.Fatal("the second child must stay live")
	}
	if _, err := start(); !isSubagentCode(err, subagent.CodeActivationLimitReached) {
		t.Fatalf("third child under a lowered limit = %v", err)
	}
	updateVolatileConfig(t, h, "maxActiveSubagents", 3)
	third, err := start()
	if err != nil {
		t.Fatal(err)
	}
	if got := capacityOf(t, h, parent); got.Running != 3 || got.Limit != 3 {
		t.Fatalf("capacity = %+v", got)
	}
	release()
	if _, err := first.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := second.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := third.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 10*time.Second, func() bool { return capacityOf(t, h, parent).Running == 0 }) {
		t.Fatalf("capacity never released: %+v", capacityOf(t, h, parent))
	}
}

// TestCapacityDefaultsToEightLiveChildren proves the default limit and its
// reuse after settlement.
func TestCapacityDefaultsToEightLiveChildren(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3})
	parent := h.createAgent(t, "session-cap-default", t.TempDir())
	gate := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { h.adapter.setGate(nil); close(gate) }) }
	t.Cleanup(release)
	h.adapter.setGate(gate)
	steps := make([][]llm.StreamChunk, 9)
	for index := range steps {
		steps[index] = textChunks("done")
	}
	h.adapter.steps = steps
	start := func() (*subagent.Activation, error) {
		return h.runtime.StartActivation(subagent.ActivationSpec{
			Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
			Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
		})
	}
	started := make([]*subagent.Activation, 0, 8)
	for index := 0; index < 8; index++ {
		activation, err := start()
		if err != nil {
			t.Fatalf("child %d: %v", index, err)
		}
		started = append(started, activation)
	}
	if _, err := start(); !isSubagentCode(err, subagent.CodeActivationLimitReached) {
		t.Fatalf("ninth child = %v", err)
	}
	release()
	for _, activation := range started {
		if _, err := activation.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if !waitFor(t, 10*time.Second, func() bool { return capacityOf(t, h, parent).Running == 0 }) {
		t.Fatal("capacity never released after settlement")
	}
	replacement, err := start()
	if err != nil {
		t.Fatalf("a released slot must be reusable: %v", err)
	}
	if _, err := replacement.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
}

// TestCallerAndParentDeliveredRunsShareOneSlot proves both delivery policies
// draw from the same slot budget.
func TestCallerAndParentDeliveredRunsShareOneSlot(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 1})
	parent := h.createAgent(t, "session-cap-delivery", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("parent-delivered"), textChunks("caller-awaited")}
	start := func(delivery string) (*subagent.Activation, error) {
		return h.runtime.StartActivation(subagent.ActivationSpec{
			Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
			Parent: parent, Signal: context.Background(), Delivery: delivery,
		})
	}
	// The child is busy while it is running; a second child is refused.
	firstGate := make(chan struct{})
	var firstOnce sync.Once
	releaseFirst := func() { firstOnce.Do(func() { h.adapter.setGate(nil); close(firstGate) }) }
	t.Cleanup(releaseFirst)
	h.adapter.setGate(firstGate)
	first, err := start(subagent.DeliveryParent)
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool { return childRunning(h, first.ChildID) }) {
		t.Fatal("the parent-delivered child never started running")
	}
	if _, err := start(subagent.DeliveryCaller); !isSubagentCode(err, subagent.CodeActivationLimitReached) {
		t.Fatalf("caller run beside a parent-delivered child = %v", err)
	}
	releaseFirst()
	if _, err := first.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 10*time.Second, func() bool { return capacityOf(t, h, parent).Running == 0 }) {
		t.Fatal("the first slot was never released")
	}
	// The same slot admits the caller-awaited policy, and a parent-delivered
	// run is refused while it is occupied.
	secondGate := make(chan struct{})
	var secondOnce sync.Once
	releaseSecond := func() { secondOnce.Do(func() { h.adapter.setGate(nil); close(secondGate) }) }
	t.Cleanup(releaseSecond)
	h.adapter.setGate(secondGate)
	caller, err := start(subagent.DeliveryCaller)
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool { return childRunning(h, caller.ChildID) }) {
		t.Fatal("the caller-awaited run never started")
	}
	if _, err := start(subagent.DeliveryParent); !isSubagentCode(err, subagent.CodeActivationLimitReached) {
		t.Fatalf("parent-delivered run beside a caller run = %v", err)
	}
	releaseSecond()
	if _, err := caller.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := caller.Dispose(); err != nil {
		t.Fatal(err)
	}
}

// childRunning reports whether one child agent is mid-turn.
func childRunning(h *host, id session.SessionID) bool {
	live, ok := h.agents.Get(id)
	return ok && live != nil && live.Status() == agent.StatusRunning
}

// TestColdResumeChecksCapacityWhileAResidentChildAcceptsMessages proves cold
// resume consumes a slot but a queued message to a resident child does not.
func TestColdResumeChecksCapacityWhileAResidentChildAcceptsMessages(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 1})
	parent := h.createAgent(t, "session-cap-cold", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("first"), textChunks("busy"), textChunks("queued"), textChunks("resumed")}
	old, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "child task", Prompt: []llm.ContentBlock{llm.TextBlock("child task")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	settle(t, old)
	if !waitFor(t, 10*time.Second, func() bool { return capacityOf(t, h, parent).Running == 0 }) {
		t.Fatal("the first child never released its slot")
	}
	gate := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { h.adapter.setGate(nil); close(gate) }) }
	t.Cleanup(release)
	h.adapter.setGate(gate)
	busy, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "busy", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool { return childRunning(h, busy.ChildID) }) {
		t.Fatal("the busy child never started its turn")
	}
	// The released child is cold now: resuming it would need the occupied slot.
	if _, err := h.runtime.SendMessage(parent, old.ChildID, []llm.ContentBlock{llm.TextBlock("resume")},
		subagent.SendMessageOptions{Signal: context.Background()}); !isSubagentCode(err, subagent.CodeActivationLimitReached) {
		t.Fatalf("cold resume at capacity = %v", err)
	}
	// The resident child is already inside the slot, so steering it is admitted.
	if _, err := h.runtime.SendMessage(parent, busy.ChildID, []llm.ContentBlock{llm.TextBlock("queue at capacity")},
		subagent.SendMessageOptions{Signal: context.Background()}); err != nil {
		t.Fatalf("resident message = %v", err)
	}
	release()
	if _, err := busy.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 10*time.Second, func() bool { return capacityOf(t, h, parent).Running == 0 }) {
		t.Fatal("the busy slot was never released")
	}
	if _, err := h.runtime.SendMessage(parent, old.ChildID, []llm.ContentBlock{llm.TextBlock("resume")},
		subagent.SendMessageOptions{Signal: context.Background()}); err != nil {
		t.Fatalf("cold resume after release = %v", err)
	}
	if !waitFor(t, 20*time.Second, func() bool {
		live, ok := h.agents.Get(old.ChildID)
		return !ok || live == nil
	}) {
		t.Fatal("the resumed child never settled")
	}
}

// TestLocalChildStartRequiresACompleteModel proves a local child is refused
// before publication when the resolved route is incomplete.
func TestLocalChildStartRequiresACompleteModel(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	depth := 0
	handle, err := h.agents.Create(h.root, agent.CreateAgentOptions{
		SessionID: "session-no-model", Meta: &agent.CreateAgentMeta{Cwd: t.TempDir(), DelegationDepth: &depth},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "child", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: handle.Agent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	}); !isSubagentCode(err, subagent.CodeModelUnavailable) {
		t.Fatalf("incomplete model = %v", err)
	}
	for _, event := range handle.Agent.Session().Events() {
		if event.Type == subagent.EventCatalog {
			t.Fatalf("no child may be published: %+v", event)
		}
	}
	if h.adapter.Calls() != 0 {
		t.Fatal("no model request may be issued")
	}
}
