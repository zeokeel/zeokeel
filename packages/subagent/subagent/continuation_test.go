// Port of DSH packages/subagent/subagent/tests/continuation.spec.ts (5131 lines).
//
// The spec's ~150 cases describe the continuable activation contract: the
// shared capacity pool, reserved identities, cold resume, model selection,
// human steering, lifecycle observation, interruption, and the settlement
// delivery. Each case here runs the real composition (real agent loop, real
// JSONL persistence, real spawn/fork providers) with a scripted model, exactly
// like the spec's own fixture.

package subagent_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent-fork-in-process"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent-spawn-in-process"
)

// composeWith mounts the whole composition with an explicit subagent config.
func composeWith(t *testing.T, subagentConfig map[string]any) *host {
	t.Helper()
	return composeWithOptions(t, subagentConfig, true)
}

// composeWithOptions mounts the composition, optionally with the JSONL
// persistence row (a test then mounts it later to observe durability).
func composeWithOptions(t *testing.T, subagentConfig map[string]any, persistence bool) *host {
	t.Helper()
	workdir := t.TempDir()
	home := t.TempDir()
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })

	var persistenceRow *cordis.Fiber
	mountPersistence := func() {
		persistenceRow = mountFiber(t, ctx, sessionpersistencejsonl.Plugin{},
			map[string]any{"root": home + "/sessions", "compression": "none"})
	}
	if persistence {
		mountPersistence()
	}
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{session.Plugin{}, nil},
		{sp.Plugin{}, nil},
		{&agent.Plugin{}, nil},
		{llm.Plugin{}, nil},
		{&systemprompt.Plugin{}, nil},
		{&tools.Plugin{}, nil},
		{toolregistrynative.Plugin{}, nil},
		{fslocal.Plugin{}, nil},
		{&workingdirectory.Plugin{}, map[string]any{"defaultDirectory": workdir}},
		{provideSessionQuery{}, nil},
	} {
		mount(t, ctx, step.plugin, step.config)
	}
	loopRow := mountFiber(t, ctx, &agentloop.Plugin{}, map[string]any{"agents": []any{}})
	// The subagent row's own fiber is kept so a test can edit its live config.
	subagentRow := mountFiber(t, ctx, &subagent.Plugin{}, subagentConfig)
	mount(t, ctx, &subagentspawninprocess.Plugin{}, nil)
	_ = subagentRow
	h := &host{root: ctx, home: home, adapter: &scriptedAdapter{}, subagentRow: subagentRow, loopRow: loopRow,
		persistenceRow: persistenceRow}
	h.mountPersistence = mountPersistence
	h.sessions = mustGet(t, ctx, session.Key)
	h.agents = mustGet(t, ctx, agent.Key)
	h.llm = mustGet(t, ctx, llm.Key)
	h.tools = mustGet(t, ctx, tools.Key)
	h.projections = mustGet(t, ctx, sp.Key)
	h.runtime = mustGet(t, ctx, subagent.Key)
	if _, err := h.llm.RegisterAdapter(ctx, []string{"test"}, h.adapter); err != nil {
		t.Fatal(err)
	}
	return h
}

// isErrorCode reports whether err carries one subagent error code.
func isErrorCode(err error, code string) bool {
	var typed *subagent.SubagentError
	return errors.As(err, &typed) && typed.Code == code
}

// childSessionOf reads one live child agent's session.
func childSessionOf(t *testing.T, h *host, id session.SessionID) *session.Session {
	t.Helper()
	live, ok := h.agents.Get(id)
	if !ok {
		t.Fatalf("child %q is not live", id)
	}
	return live.Session()
}

// TestContinuationSharesOneCapacityPoolPerTree proves siblings draw from one
// pool and a released slot becomes reusable.
func TestContinuationSharesOneCapacityPoolPerTree(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 1})
	parent := h.createAgent(t, "session-cont-capacity", t.TempDir())
	gate := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { h.adapter.setGate(nil); close(gate) }) }
	t.Cleanup(release)
	h.adapter.setGate(gate)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("first done"), textChunks("second done")}

	first, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "one", Prompt: []llm.ContentBlock{llm.TextBlock("work one")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatalf("first start: %v", err)
	}
	// The single slot is occupied: a sibling is refused.
	if _, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "two", Prompt: []llm.ContentBlock{llm.TextBlock("work two")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	}); err == nil || !isErrorCode(err, subagent.CodeActivationLimitReached) {
		t.Fatalf("a second concurrent child must be refused: %v", err)
	}
	capacity, err := h.runtime.CapacityOf(parent)
	if err != nil {
		t.Fatal(err)
	}
	if capacity.Limit != 1 || capacity.Running != 1 {
		t.Fatalf("capacity = %+v", capacity)
	}
	release()
	if _, err := first.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	// The slot returns after settlement.
	if !waitFor(t, 10*time.Second, func() bool {
		current, err := h.runtime.CapacityOf(parent)
		return err == nil && current.Running == 0
	}) {
		t.Fatalf("capacity never released: %+v", capacity)
	}
	third, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "three", Prompt: []llm.ContentBlock{llm.TextBlock("work three")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatalf("a released slot must be reusable: %v", err)
	}
	if _, err := third.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
}

// TestStartActivationReportsBothIdentities proves the receipt carries the
// accepted message and the name at inbox acceptance.
func TestStartActivationReportsBothIdentities(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-cont-identity", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Name: "worker", Prompt: []llm.ContentBlock{llm.TextBlock("do it")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if started.Name != "worker" || started.ChildID == "" || started.MessageID == "" {
		t.Fatalf("receipt = %+v", started)
	}
	if _, ok := h.agents.Get(started.ChildID); !ok {
		t.Fatal("the child is not live at acceptance")
	}
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
}

// TestReservedChildIDIsHonouredAndDuplicateRejected proves a caller-reserved
// identity is used verbatim and cannot be reserved twice.
func TestReservedChildIDIsHonouredAndDuplicateRejected(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-cont-reserved", t.TempDir())
	gate := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { h.adapter.setGate(nil); close(gate) }) }
	t.Cleanup(release)
	h.adapter.setGate(gate)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", ChildID: "reserved-child-id",
		Prompt: []llm.ContentBlock{llm.TextBlock("do it")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if started.ChildID != "reserved-child-id" {
		t.Fatalf("child id = %q", started.ChildID)
	}
	if _, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "again", ChildID: "reserved-child-id",
		Prompt: []llm.ContentBlock{llm.TextBlock("do it again")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	}); err == nil || !isErrorCode(err, subagent.CodeDuplicateChild) {
		t.Fatalf("a duplicate reservation must be rejected: %v", err)
	}
	release()
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
}

// externalStubProvider is an out-of-process style backend: it only implements
// start, so it cannot honour a reserved child identity.
type externalStubProvider struct{ name string }

// Name implements subagent.Provider.
func (p *externalStubProvider) Name() string { return p.name }

// Capabilities implements subagent.Provider.
func (*externalStubProvider) Capabilities() subagent.Capabilities {
	return subagent.NO_START_CAPABILITIES
}

// InheritsParentContext implements subagent.Provider.
func (*externalStubProvider) InheritsParentContext() bool { return false }

// Start implements subagent.ProviderStarter.
func (p *externalStubProvider) Start(subagent.ResolvedStartRequest) (*subagent.Run, error) {
	future := subagent.NewResultFuture()
	future.Resolve(subagent.Result{StopReason: subagent.StopCompleted})
	return &subagent.Run{ID: "stub-run", Result: future, Dispose: func() error { return nil }}, nil
}

// TestReservedChildIDIsRejectedForAnExternalBackend proves the reservation is
// local-only.
func TestReservedChildIDIsRejectedForAnExternalBackend(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-cont-external", t.TempDir())
	if _, err := h.runtime.RegisterProvider(&externalStubProvider{name: "external"}); err != nil {
		t.Fatal(err)
	}
	_, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "external", Label: "task", ChildID: "reserved",
		Prompt: []llm.ContentBlock{llm.TextBlock("do it")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err == nil || !isErrorCode(err, subagent.CodeUnsupportedCapability) {
		t.Fatalf("a reserved id must be rejected before dispatch: %v", err)
	}
}

// TestColdResumeContinuesTheSameChildSession proves a message to a settled
// child resumes the SAME durable session with another turn.
func TestColdResumeContinuesTheSameChildSession(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-cont-resume", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("first done"), textChunks("second done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Name: "worker",
		Prompt: []llm.ContentBlock{llm.TextBlock("first task")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	// The child is released from the live store once it settles.
	if !waitFor(t, 10*time.Second, func() bool {
		_, live := h.agents.Get(started.ChildID)
		return !live
	}) {
		t.Fatal("the settled child was never released")
	}
	if _, err := h.runtime.SendMessage(parent, started.ChildID,
		[]llm.ContentBlock{llm.TextBlock("second task")}, subagent.SendMessageOptions{Signal: context.Background()}); err != nil {
		t.Fatalf("cold resume: %v", err)
	}
	// The same session gains a second completed turn.
	if !waitFor(t, 20*time.Second, func() bool {
		_, events := h.openStored(t, started.ChildID)
		turns := 0
		for _, event := range events {
			if event.Type == session.EventTurnEnd {
				turns++
			}
		}
		return turns >= 2
	}) {
		_, events := h.openStored(t, started.ChildID)
		t.Fatalf("the resumed child did not run a second turn: %v", eventTypesOf(events))
	}
	tasks := textsOfEvents(func() []session.SessionEvent { _, events := h.openStored(t, started.ChildID); return events }(), subagent.SourceAgentMessage)
	joined := strings.Join(tasks, "\n")
	if !strings.Contains(joined, "first task") || !strings.Contains(joined, "second task") {
		t.Fatalf("child tasks = %q", joined)
	}
	if h.adapter.Calls() < 2 {
		t.Fatalf("the resumed child never called the model (calls=%d)", h.adapter.Calls())
	}
}

// TestColdResumeReappliesTheRecordedModel proves a recorded selection drives
// the resumed epoch's route.
func TestColdResumeReappliesTheRecordedModel(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-cont-model", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("first done"), textChunks("second done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Name: "worker",
		Prompt: []llm.ContentBlock{llm.TextBlock("first task")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 10*time.Second, func() bool {
		_, live := h.agents.Get(started.ChildID)
		return !live
	}) {
		t.Fatal("the settled child was never released")
	}
	selection := agent.ModelSelection{Provider: "test", Model: "m2"}
	if _, err := h.runtime.SelectModel(started.ChildID, selection, subagent.UserInterruptAuthority(), context.Background()); err != nil {
		t.Fatalf("select model: %v", err)
	}
	if _, err := h.runtime.SendMessage(parent, started.ChildID,
		[]llm.ContentBlock{llm.TextBlock("second task")}, subagent.SendMessageOptions{Signal: context.Background()}); err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool {
		_, events := h.openStored(t, started.ChildID)
		turns := 0
		for _, event := range events {
			if event.Type == session.EventTurnEnd {
				turns++
			}
		}
		return turns >= 2
	}) {
		t.Fatal("the resumed child never finished")
	}
	// The resumed epoch applied the recorded selection: read the child's own
	// durable `model/selection` event (the in-memory request is mutated by the
	// loop, so the log is the race-free authority).
	_, events := h.openStored(t, started.ChildID)
	applied := agent.ModelSelection{}
	found := false
	for _, event := range events {
		if event.Type != agent.EventModelSelection {
			continue
		}
		data, err := session.DecodeData[agent.ModelSelection](event)
		if err != nil {
			continue
		}
		applied, found = data, true
	}
	if !found || applied.Provider != "test" || applied.Model != "m2" {
		t.Fatalf("applied selection = %+v (found=%v)", applied, found)
	}
}

// TestSendMessageRejectsTheRootAndUnknownTargets proves the target checks.
func TestSendMessageRejectsTheRootAndUnknownTargets(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-cont-targets", t.TempDir())
	if _, err := h.runtime.SendMessage(parent, parent.ID(),
		[]llm.ContentBlock{llm.TextBlock("hello")}, subagent.SendMessageOptions{Signal: context.Background()}); err == nil {
		t.Fatal("a subagent tree root is not a subagent target")
	}
	if _, err := h.runtime.SendMessage(parent, "ghost",
		[]llm.ContentBlock{llm.TextBlock("hello")}, subagent.SendMessageOptions{Signal: context.Background()}); err == nil {
		t.Fatal("an unknown child id must be rejected")
	}
}

// TestLifecyclePairsOneStartAndEndPerEpoch proves one paired edge per
// residency epoch, including a cold resume.
func TestLifecyclePairsOneStartAndEndPerEpoch(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-cont-lifecycle", t.TempDir())
	var mu sync.Mutex
	var starts []subagent.RunInfo
	var ends []subagent.RunEndInfo
	if _, err := scope.On(h.root, subagent.EventStart, func(args []cordis.Value) cordis.EventResult {
		if len(args) == 0 {
			return cordis.Continue()
		}
		info, ok := args[0].(subagent.RunInfo)
		if !ok {
			return cordis.Continue()
		}
		mu.Lock()
		starts = append(starts, info)
		mu.Unlock()
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := scope.On(h.root, subagent.EventEnd, func(args []cordis.Value) cordis.EventResult {
		if len(args) == 0 {
			return cordis.Continue()
		}
		info, ok := args[0].(subagent.RunEndInfo)
		if !ok {
			return cordis.Continue()
		}
		mu.Lock()
		ends = append(ends, info)
		mu.Unlock()
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	h.adapter.steps = [][]llm.StreamChunk{textChunks("answer")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Name: "worker",
		Prompt: []llm.ContentBlock{llm.TextBlock("do it")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(starts) != 1 || len(ends) != 1 {
		t.Fatalf("starts=%d ends=%d", len(starts), len(ends))
	}
	if starts[0].ID != started.ChildID || starts[0].ParentSessionID != parent.ID() ||
		starts[0].Provider != "spawn" || !starts[0].Local {
		t.Fatalf("start info = %+v", starts[0])
	}
	if ends[0].RunID != starts[0].RunID || ends[0].StopReason != subagent.StopCompleted {
		t.Fatalf("end info = %+v vs start %+v", ends[0], starts[0])
	}
	if len(ends[0].LastAssistantMessage) == 0 || ends[0].LastAssistantMessage[0].Text != "answer" {
		t.Fatalf("end output = %+v", ends[0].LastAssistantMessage)
	}
}

// TestInterruptAbortsTheRunningTurn proves an ancestor interrupt settles the
// epoch aborted.
func TestInterruptAbortsTheRunningTurn(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-cont-interrupt", t.TempDir())
	gate := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { h.adapter.setGate(nil); close(gate) }) }
	t.Cleanup(release)
	h.adapter.setGate(gate)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("never seen")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Name: "worker",
		Prompt: []llm.ContentBlock{llm.TextBlock("long work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 10*time.Second, func() bool {
		_, live := h.agents.Get(started.ChildID)
		return live
	}) {
		t.Fatal("the child never became resident")
	}
	// Interrupt only aborts a turn whose work was already claimed; wait until
	// the child's model call has started.
	if !waitFor(t, 10*time.Second, func() bool { return h.adapter.Calls() >= 1 }) {
		t.Fatal("the child never called the model")
	}
	if err := h.runtime.Interrupt(started.ChildID, subagent.AncestorInterruptAuthority(parent)); err != nil {
		t.Fatalf("interrupt: %v", err)
	}
	// The scripted model is gated on a channel, not on the request signal, so
	// the test releases it to let the aborted step unwind.
	release()
	result, err := started.Result.Wait(waitContext(t, 20*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if result.StopReason != subagent.StopAborted {
		t.Fatalf("stop = %q", result.StopReason)
	}
}

// TestInterruptRejectsAnUnrelatedAncestor proves the authority check.
func TestInterruptRejectsAnUnrelatedAncestor(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-cont-interrupt-a", t.TempDir())
	other := h.createAgent(t, "session-cont-interrupt-b", t.TempDir())
	gate := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { h.adapter.setGate(nil); close(gate) }) }
	t.Cleanup(release)
	h.adapter.setGate(gate)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	err = h.runtime.Interrupt(started.ChildID, subagent.AncestorInterruptAuthority(other))
	if err == nil || !isErrorCode(err, subagent.CodeUnauthorized) {
		t.Fatalf("an unrelated ancestor must not interrupt: %v", err)
	}
	release()
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
}

// TestInterruptOfASettledChildIsAccepted proves the trusted-user operation is a
// harmless no-op after natural completion.
func TestInterruptOfASettledChildIsAccepted(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-cont-interrupt-idle", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := h.runtime.Interrupt(started.ChildID, subagent.UserInterruptAuthority()); err != nil {
		t.Fatalf("an interrupt after completion is accepted: %v", err)
	}
}

// TestDuplicateChildNameIsRejected proves sibling names are unique.
func TestDuplicateChildNameIsRejected(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-cont-names", t.TempDir())
	gate := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { h.adapter.setGate(nil); close(gate) }) }
	t.Cleanup(release)
	h.adapter.setGate(gate)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
	first, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Name: "reviewer",
		Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Name: "reviewer",
		Prompt: []llm.ContentBlock{llm.TextBlock("more work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	}); err == nil || !isErrorCode(err, subagent.CodeDuplicateAgentName) {
		t.Fatalf("a duplicate name must be rejected: %v", err)
	}
	release()
	if _, err := first.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
}

// TestDepthCapRejectsAGrandchild proves the delegation depth cap is enforced at
// creation.
func TestDepthCapRejectsAGrandchild(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 1, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-cont-depth", t.TempDir())
	gate := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { h.adapter.setGate(nil); close(gate) }) }
	t.Cleanup(release)
	h.adapter.setGate(gate)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
	child, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	live, ok := h.agents.Get(child.ChildID)
	if !ok {
		t.Fatal("the child is not live")
	}
	cap := 1
	if _, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "nested", Prompt: []llm.ContentBlock{llm.TextBlock("nested work")},
		Parent: live, Signal: context.Background(), Delivery: subagent.DeliveryParent, MaxDepth: &cap,
	}); err == nil || !isErrorCode(err, subagent.CodeDepthExceeded) {
		t.Fatalf("a grandchild must exceed the depth cap: %v", err)
	}
	release()
	if _, err := child.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
}

// TestHumanSteeringReachesAResidentChild proves a message to a resident child
// becomes its next step instead of a new activation.
func TestHumanSteeringReachesAResidentChild(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-cont-steering", t.TempDir())
	gate := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { h.adapter.setGate(nil); close(gate) }) }
	t.Cleanup(release)
	h.adapter.setGate(gate)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("first answer"), textChunks("second answer")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Name: "worker",
		Prompt: []llm.ContentBlock{llm.TextBlock("first task")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 10*time.Second, func() bool {
		_, live := h.agents.Get(started.ChildID)
		return live
	}) {
		t.Fatal("the child never became resident")
	}
	messageID, err := h.runtime.SendMessage(parent, started.ChildID,
		[]llm.ContentBlock{llm.TextBlock("steering note")}, subagent.SendMessageOptions{Signal: context.Background()})
	if err != nil {
		t.Fatalf("steering: %v", err)
	}
	if messageID == "" {
		t.Fatal("steering reports the accepted id")
	}
	release()
	result, err := started.Result.Wait(waitContext(t, 30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if result.StopReason != subagent.StopCompleted {
		t.Fatalf("stop = %q", result.StopReason)
	}
	_, events := h.openStored(t, started.ChildID)
	joined := strings.Join(textsOfEvents(events, subagent.SourceAgentMessage), "\n")
	if !strings.Contains(joined, "steering note") {
		t.Fatalf("the child never received the steering note: %q", joined)
	}
	// The note was admitted while the turn was running, so it was committed to
	// the log BEFORE the request header the step logged: the model therefore
	// saw it in that step.
	// The note is committed before the assistant message of the step that
	// consumed it (a delivered note is either folded into the in-flight step or
	// becomes the next step; both show the answer after it).
	noteAt, answeredAt := -1, -1
	for index, event := range events {
		if event.Type == session.EventUserMessage {
			data, err := session.DecodeData[userMessagePayload](event)
			if err != nil {
				continue
			}
			for _, block := range data.Content {
				if block.Type == llm.BlockText && strings.Contains(block.Text, "steering note") {
					noteAt = index
				}
			}
		}
		if event.Type == session.EventAssistantMessage && noteAt >= 0 && index > noteAt {
			answeredAt = index
		}
	}
	if noteAt < 0 || answeredAt < 0 {
		t.Fatalf("the steering note was not consumed by a step (note=%d answered=%d, events=%v)", noteAt, answeredAt, eventTypesOf(events))
	}
}

// TestNestedChildIsVisibleToDiscovery proves a grandchild (within the cap) is
// listed under the root's tree.
func TestNestedChildIsVisibleToDiscovery(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-cont-nested", t.TempDir())
	gate := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { h.adapter.setGate(nil); close(gate) }) }
	t.Cleanup(release)
	h.adapter.setGate(gate)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done"), textChunks("nested done")}
	child, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Name: "child",
		Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	live, _ := h.agents.Get(child.ChildID)
	nested, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "nested", Name: "grandchild",
		Prompt: []llm.ContentBlock{llm.TextBlock("nested work")},
		Parent: live, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatalf("nested start: %v", err)
	}
	if !strings.Contains(nested.Name, "grandchild") {
		t.Fatalf("nested name = %q", nested.Name)
	}
	rows, err := h.runtime.ListDescendants(parent.ID(), context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("descendants = %+v", rows)
	}
	paths := []string{}
	for _, row := range rows {
		if row.Path != nil {
			paths = append(paths, *row.Path)
		}
	}
	joined := strings.Join(paths, ",")
	if !strings.Contains(joined, "grandchild") {
		t.Fatalf("paths = %q", joined)
	}
	release()
	if _, err := child.Result.Wait(waitContext(t, 30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := nested.Result.Wait(waitContext(t, 30*time.Second)); err != nil {
		t.Fatal(err)
	}
}

// forkProvider is mounted lazily by the fork test.
var forkProvider = &subagentforkinprocess.Plugin{}

// TestForkEpochSeedsAndContinues proves the fork provider's seeded child runs
// from the parent's completed prefix.
func TestForkEpochSeedsAndContinues(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	mount(t, h.root, forkProvider, nil)
	parent := h.createAgent(t, "session-cont-fork", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("parent turn")}
	if err := parent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("hello")},
		llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool {
		return contains(eventTypes(parent.Session()), session.EventTurnEnd)
	}) {
		t.Fatal("the parent never finished its turn")
	}
	h.adapter.steps = [][]llm.StreamChunk{textChunks("forked answer")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "fork", Label: "fork work", Prompt: []llm.ContentBlock{llm.TextBlock("continue")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatalf("fork start: %v", err)
	}
	result, err := started.Result.Wait(waitContext(t, 20*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if result.StopReason != subagent.StopCompleted {
		t.Fatalf("stop = %q", result.StopReason)
	}
	header, events := h.openStored(t, started.ChildID)
	if !header.IsSeeded {
		t.Fatalf("the fork child was not seeded: %+v", header)
	}
	turns := 0
	for _, event := range events {
		if event.Type == session.EventTurnEnd {
			turns++
		}
	}
	if turns < 2 {
		t.Fatalf("the inherited prefix and the new turn must both be present: %v", eventTypesOf(events))
	}
}
