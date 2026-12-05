// Port of DSH packages/subagent/subagent/tests/continuation.spec.ts
// `continuable durability and teardown` (and the parts of `continuable review
// regressions` that observe the same boundaries).
//
// The spec places each race with `vi.spyOn(handle, 'dispose')`,
// `vi.spyOn(child, 'runMaintenance')` or a `session/flush` listener that holds
// the checkpoint open. The Go composition has the same seams without a test
// double: `session.OnFlush` is the awaited durability checkpoint every
// settlement passes through, `Session.AddAppendVeto` is DSH's
// `internal/dispatch` refusal, and the manager's own row owns teardown. Each
// case therefore drives the real host — real agent loop, real JSONL
// persistence, real spawn provider, scripted model — and asserts the
// observable contract (result, durable log, live registry, lifecycle edges)
// rather than the spec's spy counters.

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
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	subagentspawninprocess "github.com/zeokeel/zeokeel/packages/subagent/subagent-spawn-in-process"
)

// flushGate holds the first matching `session/flush` checkpoint open until the
// test releases it, and counts every checkpoint it saw. DSH's spec uses one
// `ctx.on('session/flush')` listener for exactly this.
type flushGate struct {
	matches func(*session.Session) bool
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	mu      sync.Mutex
	flushes int
}

// installFlushGate registers the gate on the composition.
func installFlushGate(t *testing.T, ctx cordis.Context, matches func(*session.Session) bool) *flushGate {
	t.Helper()
	gate := &flushGate{matches: matches, entered: make(chan struct{}), release: make(chan struct{})}
	if _, err := session.OnFlush(ctx, func(_ context.Context, target *session.Session) error {
		if gate.matches != nil && !gate.matches(target) {
			return nil
		}
		gate.mu.Lock()
		gate.flushes++
		first := gate.flushes == 1
		gate.mu.Unlock()
		if !first {
			return nil
		}
		gate.once.Do(func() { close(gate.entered) })
		<-gate.release
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gate.open)
	return gate
}

// wait blocks until the checkpoint is held.
func (g *flushGate) wait(t *testing.T) {
	t.Helper()
	select {
	case <-g.entered:
	case <-time.After(20 * time.Second):
		t.Fatal("the child never reached its durability checkpoint")
	}
}

// open releases the held checkpoint.
func (g *flushGate) open() {
	select {
	case <-g.release:
	default:
		close(g.release)
	}
}

// count reports how many checkpoints the gate observed.
func (g *flushGate) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.flushes
}

// childOfSession matches the durability checkpoint of any child session under
// one parent.
func childOfSession(parent agent.Agent) func(*session.Session) bool {
	return func(target *session.Session) bool {
		return target.Header().ParentSession == parent.ID()
	}
}

// hasAssistantText reports whether one log carries a model text answer.
func hasAssistantText(events []session.SessionEvent, text string) bool {
	for _, event := range events {
		if event.Type != session.EventAssistantMessage {
			continue
		}
		data, err := session.DecodeData[assistantMessagePayload](event)
		if err != nil {
			continue
		}
		for _, block := range data.Message.Content {
			if block.Type == llm.BlockText && block.Text == text {
				return true
			}
		}
	}
	return false
}

// assistantMessagePayload is the `assistant/message` payload this test reads.
type assistantMessagePayload struct {
	Message llm.Message `json:"message"`
}

// hasUserText reports whether one log carries one exact user text, from any
// source kind.
func hasUserText(events []session.SessionEvent, text string) bool {
	for _, event := range events {
		if event.Type != session.EventUserMessage {
			continue
		}
		data, err := session.DecodeData[userMessagePayload](event)
		if err != nil {
			continue
		}
		var builder strings.Builder
		for _, block := range data.Content {
			if block.Type == llm.BlockText {
				builder.WriteString(block.Text)
			}
		}
		if strings.Contains(builder.String(), text) {
			return true
		}
	}
	return false
}

// TestDurabilityRechecksInboxWorkAcceptedDuringTheFinalFlush proves a
// follow-up accepted while the final flush is pending reopens the epoch: the
// child is not cancelled, the late answer is produced, and the durable log
// carries both turns.
func TestDurabilityRechecksInboxWorkAcceptedDuringTheFinalFlush(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-durable-inbox", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("first answer"), textChunks("late answer")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	child := childAgentOf(t, h, started.ChildID)
	gate := installFlushGate(t, h.root, childOfSession(parent))
	gate.wait(t)
	// The first turn is committed but the epoch has not settled: work accepted
	// now belongs to this epoch, not a discarded tail.
	if err := child.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("accepted during flush")},
		llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatalf("followup during the final flush: %v", err)
	}
	gate.open()
	result, err := started.Result.Wait(waitContext(t, 30*time.Second))
	if err != nil {
		t.Fatalf("settled result: %v", err)
	}
	if result.StopReason != subagent.StopCompleted {
		t.Fatalf("stop = %q, want completed (accepted work must not be cancelled)", result.StopReason)
	}
	if got := joinText(result.Output); got != "late answer" {
		t.Fatalf("output = %q, want the second turn's answer", got)
	}
	if gate.count() != 2 {
		t.Fatalf("durability checkpoints = %d, want 2 (retry after the late work)", gate.count())
	}
	_, events := h.openStored(t, started.ChildID)
	if !hasUserText(events, "accepted during flush") {
		t.Fatalf("the accepted follow-up is missing from the durable log: %v", eventTypesOf(events))
	}
	if !hasAssistantText(events, "late answer") {
		t.Fatal("the late answer is missing from the durable log")
	}
}

// TestDurabilityRetriesAfterSessionOnlyWorkDuringTheFinalFlush proves an event
// appended to the Session alone (no inbox claim) also reopens the epoch, so
// the final flush sees the final sequence.
func TestDurabilityRetriesAfterSessionOnlyWorkDuringTheFinalFlush(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-durable-detached", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("answer")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	child := childAgentOf(t, h, started.ChildID)
	gate := installFlushGate(t, h.root, childOfSession(parent))
	gate.wait(t)
	if _, err := child.Session().Append(session.EventUserMessage,
		llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("detached result")}, llm.MessageSource{Kind: llm.SourceUser}),
		&session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatalf("append during the final flush: %v", err)
	}
	gate.open()
	if _, err := started.Result.Wait(waitContext(t, 30*time.Second)); err != nil {
		t.Fatalf("settled result: %v", err)
	}
	if gate.count() != 2 {
		t.Fatalf("durability checkpoints = %d, want 2 (one retry after the detached append)", gate.count())
	}
	_, events := h.openStored(t, started.ChildID)
	if !hasUserText(events, "detached result") {
		t.Fatalf("the detached append did not reach the durable log: %v", eventTypesOf(events))
	}
}

// TestDurabilityExplicitDisposalWinsWhileTheFinalFlushIsPending proves an
// explicit teardown does not wait for a held natural final flush: the child is
// gone once the teardown resolves, whatever the flush later does.
func TestDurabilityExplicitDisposalWinsWhileTheFinalFlushIsPending(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-durable-disposal", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("answer")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	gate := installFlushGate(t, h.root, childOfSession(parent))
	gate.wait(t)
	disposed := make(chan error, 1)
	go func() { disposed <- started.Dispose() }()
	if !waitFor(t, 20*time.Second, func() bool {
		_, live := h.agents.Get(started.ChildID)
		return !live
	}) {
		t.Fatal("explicit disposal was held by the pending natural final flush")
	}
	gate.open()
	if err := <-disposed; err != nil {
		t.Fatalf("explicit disposal: %v", err)
	}
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatalf("a disposed activation still resolves its result: %v", err)
	}
}

// TestDurabilityRechecksMaintenanceClaimedDuringTheFinalFlush proves a
// maintenance task that already owns the idle phase is not cancelled by a
// settlement that observed quiescence first.
func TestDurabilityRechecksMaintenanceClaimedDuringTheFinalFlush(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-durable-maintenance", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("answer")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	child := childAgentOf(t, h, started.ChildID)
	gate := installFlushGate(t, h.root, childOfSession(parent))
	gate.wait(t)
	releaseMaintenance := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseMaintenance) }) }
	t.Cleanup(release)
	claimed := make(chan context.Context, 1)
	maintenanceDone := make(chan error, 1)
	go func() {
		_, err := child.RunMaintenance(func(signal context.Context) (any, error) {
			claimed <- signal
			<-releaseMaintenance
			return nil, nil
		})
		maintenanceDone <- err
	}()
	var maintenanceSignal context.Context
	select {
	case maintenanceSignal = <-claimed:
	case <-time.After(20 * time.Second):
		t.Fatal("the maintenance task never claimed the idle phase")
	}
	gate.open()
	// The settlement observer retries instead of tearing the child down.
	if !waitFor(t, 10*time.Second, func() bool {
		live, ok := h.agents.Get(started.ChildID)
		return ok && live == child
	}) {
		t.Fatal("the maintenance task's child was torn down by the settlement")
	}
	if maintenanceSignal.Err() != nil {
		t.Fatalf("the maintenance signal was cancelled: %v", maintenanceSignal.Err())
	}
	release()
	if err := <-maintenanceDone; err != nil {
		t.Fatalf("maintenance: %v", err)
	}
	if !waitFor(t, 20*time.Second, func() bool {
		_, live := h.agents.Get(started.ChildID)
		return !live
	}) {
		t.Fatal("the child never settled after the maintenance released the idle phase")
	}
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatalf("settled result: %v", err)
	}
}

// TestDurabilitySettlesWhenThePersistenceBackendIsDisposedMidRun proves a
// backend torn down under an open write path detaches its durability listener,
// so the final flush finds no participant and never pins the activation.
func TestDurabilitySettlesWhenThePersistenceBackendIsDisposedMidRun(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-durable-backend", t.TempDir())
	releaseResponse := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseResponse) }) }
	t.Cleanup(release)
	h.adapter.setCallGates(releaseResponse)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("unconfirmed answer")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool { return h.adapter.Calls() == 1 }) {
		t.Fatal("the child never called the model")
	}
	if h.persistenceRow == nil {
		t.Fatal("the composition must carry the JSONL row")
	}
	if err := h.persistenceRow.Dispose(); err != nil {
		t.Fatalf("dispose the persistence row: %v", err)
	}
	release()
	result, err := started.Result.Wait(waitContext(t, 30*time.Second))
	if err != nil {
		t.Fatalf("settled result: %v", err)
	}
	if result.StopReason != subagent.StopCompleted {
		t.Fatalf("stop = %q, want completed", result.StopReason)
	}
}

// TestDurabilityLogsAFailedFinalFlushWithoutFailingTheActivation proves one
// failing durability listener neither stops its peers nor fails the
// activation: every listener settles and the result is the ordinary one.
func TestDurabilityLogsAFailedFinalFlushWithoutFailingTheActivation(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-durable-flush-failure", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("answer")}
	var peerFlushed sync.WaitGroup
	peerFlushed.Add(1)
	var peerOnce sync.Once
	if _, err := session.OnFlush(h.root, func(_ context.Context, target *session.Session) error {
		if target.Header().ParentSession != parent.ID() {
			return nil
		}
		peerOnce.Do(peerFlushed.Done)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.OnFlush(h.root, func(_ context.Context, target *session.Session) error {
		if target.Header().ParentSession != parent.ID() {
			return nil
		}
		return errors.New("disk full")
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
	result, err := started.Result.Wait(waitContext(t, 30*time.Second))
	if err != nil {
		t.Fatalf("a failed final flush must not fail the activation: %v", err)
	}
	if result.StopReason != subagent.StopCompleted {
		t.Fatalf("stop = %q, want completed", result.StopReason)
	}
	finished := make(chan struct{})
	go func() { peerFlushed.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(20 * time.Second):
		t.Fatal("a failing durability listener stopped its peer")
	}
	endsMu.Lock()
	collected := append([]subagent.RunEndInfo(nil), ends...)
	endsMu.Unlock()
	if len(collected) == 0 || collected[len(collected)-1].StopReason != subagent.StopCompleted {
		t.Fatalf("end edges = %+v", collected)
	}
}

// TestDurabilitySettlesWithTheWholeEpochOutcome proves an outside teardown
// (the activation's own disposer, or the manager row unloading) settles the
// result from the whole epoch: the aborted turn's output and its stop reason.
func TestDurabilitySettlesWithTheWholeEpochOutcome(t *testing.T) {
	for _, teardown := range []string{"activation", "manager"} {
		t.Run(teardown, func(t *testing.T) {
			h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
			parent := h.createAgent(t, session.SessionID("session-durable-epoch-"+teardown), t.TempDir())
			releaseCall := make(chan struct{})
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(releaseCall) }) }
			t.Cleanup(release)
			h.adapter.setCallGates(releaseCall)
			h.adapter.steps = [][]llm.StreamChunk{textChunks("answer")}
			started, err := h.runtime.StartActivation(subagent.ActivationSpec{
				Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
				Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
			})
			if err != nil {
				t.Fatal(err)
			}
			if !waitFor(t, 20*time.Second, func() bool { return h.adapter.Calls() == 1 }) {
				t.Fatal("the child never called the model")
			}
			disposed := make(chan error, 1)
			if teardown == "activation" {
				go func() { disposed <- started.Dispose() }()
			} else {
				go func() { disposed <- h.subagentRow.Dispose() }()
			}
			// The teardown cancels the open call: the gate only keeps the call
			// observable until the abort reaches it (the cleanup release is the
			// safety net for a failed assertion below).
			if err := <-disposed; err != nil {
				t.Fatalf("teardown: %v", err)
			}
			result, err := started.Result.Wait(waitContext(t, 20*time.Second))
			if err != nil {
				t.Fatalf("settled result: %v", err)
			}
			if result.StopReason != subagent.StopAborted {
				t.Fatalf("stop = %q, want aborted", result.StopReason)
			}
			if len(result.Output) != 0 {
				t.Fatalf("output = %+v, want none (the turn never produced a block)", result.Output)
			}
		})
	}
}

// TestDurabilityRejectsTheResultWhenFoldingThrows proves a malformed event in
// the epoch rejects the result with the folding failure instead of reporting a
// silently truncated answer, and that the resulting teardown failure is
// reported through the log while the child is still released.
func TestDurabilityRejectsTheResultWhenFoldingThrows(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-durable-malformed", t.TempDir())
	releaseCall := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseCall) }) }
	t.Cleanup(release)
	h.adapter.setCallGates(releaseCall)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("answer")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	child := childAgentOf(t, h, started.ChildID)
	if !waitFor(t, 20*time.Second, func() bool { return h.adapter.Calls() == 1 }) {
		t.Fatal("the child never called the model")
	}
	// A payload the fold cannot decode: `turn` and `step` are strings where the
	// reader expects numbers, which is what a foreign writer's event looks like.
	if _, err := child.Session().Append(session.EventAssistantAttempt,
		map[string]any{"turn": "one", "step": "one"}, nil); err != nil {
		t.Fatalf("append the malformed attempt: %v", err)
	}
	release()
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err == nil {
		t.Fatal("a malformed epoch must reject the result")
	}
	if !waitFor(t, 20*time.Second, func() bool {
		_, live := h.agents.Get(started.ChildID)
		return !live
	}) {
		t.Fatal("a rejected settlement never released the child")
	}
	// The failure is reported after the release, so wait for the log line
	// rather than assuming the order.
	if !waitFor(t, 20*time.Second, func() bool { return loggedMessage(h.root, "activation teardown failed") }) {
		t.Fatal("a teardown failure reached through normal settlement must be reported in the log")
	}
}

// loggedMessage reports whether the composition's log carries one line.
func loggedMessage(ctx cordis.Context, fragment string) bool {
	for _, record := range ctx.Logger().Service().Records() {
		if strings.Contains(record.Message, fragment) {
			return true
		}
	}
	return false
}

// TestDurabilityObservesAChildFromARegistryAboveItsOwnScope proves the manager
// settles a child whose Agent registry and loop live outside the scope the
// subagent row is mounted in: the manager's observations follow the event tree,
// not its own subtree.
func TestDurabilityObservesAChildFromARegistryAboveItsOwnScope(t *testing.T) {
	workdir := t.TempDir()
	home := t.TempDir()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	adapter := &scriptedAdapter{steps: [][]llm.StreamChunk{textChunks("answer")}}
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{session.Plugin{}, nil},
		{sp.Plugin{}, nil},
		{sessionpersistencejsonl.Plugin{}, map[string]any{"root": home + "/sessions", "compression": "none"}},
		{&agent.Plugin{}, nil},
		{llm.Plugin{}, nil},
		{&systemprompt.Plugin{}, nil},
		{&tools.Plugin{}, nil},
		{toolregistrynative.Plugin{}, nil},
		{fslocal.Plugin{}, nil},
		{&workingdirectory.Plugin{}, map[string]any{"defaultDirectory": workdir}},
		{provideSessionQuery{}, nil},
		{&agentloop.Plugin{}, map[string]any{"agents": []any{}}},
	} {
		mount(t, ctx, step.plugin, step.config)
	}
	llmService := mustGet(t, ctx, llm.Key)
	if _, err := llmService.RegisterAdapter(ctx, []string{"test"}, adapter); err != nil {
		t.Fatal(err)
	}
	agents := mustGet(t, ctx, agent.Key)
	depth := 0
	handle, err := agents.Create(ctx, agent.CreateAgentOptions{
		SessionID:    "session-durable-scoped",
		Meta:         &agent.CreateAgentMeta{Cwd: workdir, DelegationDepth: &depth},
		AgentOptions: &agent.AgentOptions{Provider: "test", Model: "m1"},
	})
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	// The subagent row is mounted inside its own scope; the Agent registry and
	// the loop stay at the root.
	scoped, err := scope.CreateScope(ctx, nil, nil)
	if err != nil {
		t.Fatalf("scope: %v", err)
	}
	mount(t, scoped.Ctx, &subagent.Plugin{}, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	mount(t, scoped.Ctx, &subagentspawninprocess.Plugin{}, nil)
	runtime, ok := cordis.Get(scoped.Ctx, subagent.Key)
	if !ok || runtime == nil {
		t.Fatal("the scoped row must publish its own service")
	}
	started, err := runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: handle.Agent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatalf("scoped start: %v", err)
	}
	result, err := started.Result.Wait(waitContext(t, 30*time.Second))
	if err != nil {
		t.Fatalf("settled result: %v", err)
	}
	if result.StopReason != subagent.StopCompleted || joinText(result.Output) != "answer" {
		t.Fatalf("result = %+v", result)
	}
	// Unloading the scope releases the activation it owns.
	if err := scoped.Dispose(); err != nil {
		t.Fatalf("dispose the scoped row: %v", err)
	}
	if _, live := agents.Get(started.ChildID); live {
		t.Fatal("the scoped row's unload left its child resident")
	}
}

// TestDurabilityHasNoAutomaticReplayForAnUnloggedMessage proves an accepted
// but unclaimed message is not replayed after teardown: only what reached the
// log is reconstructable.
func TestDurabilityHasNoAutomaticReplayForAnUnloggedMessage(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-durable-unlogged", t.TempDir())
	releaseCall := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseCall) }) }
	t.Cleanup(release)
	h.adapter.setCallGates(releaseCall)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("first")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool { return h.adapter.Calls() == 1 }) {
		t.Fatal("the child never called the model")
	}
	// Accepted into the inbox for a later turn that never opens.
	if _, err := subagent.DeliverPromptForTest(h.runtime, started.ChildID,
		[]llm.ContentBlock{llm.TextBlock("never logged")}, subagent.DeliveryQueue,
		llm.MessageSource{Kind: llm.SourceUser}, context.Background()); err != nil {
		t.Fatalf("queue the message: %v", err)
	}
	disposed := make(chan error, 1)
	go func() { disposed <- h.subagentRow.Dispose() }()
	// Teardown cancels the open call (the cleanup release is the safety net).
	if err := <-disposed; err != nil {
		t.Fatalf("manager teardown: %v", err)
	}
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatalf("settled result: %v", err)
	}
	_, events := h.openStored(t, started.ChildID)
	if hasUserText(events, "never logged") {
		t.Fatal("an unclaimed message must not be replayed into the durable log")
	}
}

// TestDurabilityTeardownDisposesEveryTreeInstance proves a manager unload
// disposes the whole tree (child and grandchild) while their durable sessions
// survive process-local teardown.
func TestDurabilityTeardownDisposesEveryTreeInstance(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	parent := h.createAgent(t, "session-durable-tree", t.TempDir())
	releaseCall := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseCall) }) }
	t.Cleanup(release)
	// Both calls are held: an ungated child call could finish first and
	// deliver to the parent, whose wake-up call would then take a slot.
	h.adapter.setCallGates(releaseCall, releaseCall)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("child done"), textChunks("grandchild")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "child", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	child := childAgentOf(t, h, started.ChildID)
	grandchild, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "grandchild", Prompt: []llm.ContentBlock{llm.TextBlock("more")},
		Parent: child, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatalf("grandchild start: %v", err)
	}
	if !waitFor(t, 20*time.Second, func() bool { return h.adapter.Calls() == 2 }) {
		t.Fatal("the grandchild never called the model")
	}
	unloaded := make(chan error, 1)
	go func() { unloaded <- h.subagentRow.Dispose() }()
	release()
	if err := <-unloaded; err != nil {
		t.Fatalf("manager unload: %v", err)
	}
	if !waitFor(t, 20*time.Second, func() bool {
		_, childLive := h.agents.Get(started.ChildID)
		_, grandchildLive := h.agents.Get(grandchild.ChildID)
		return !childLive && !grandchildLive
	}) {
		t.Fatal("a manager unload left tree instances live")
	}
	// Each instance settled through its own activation contract.
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatalf("the child's result did not settle: %v", err)
	}
	if _, err := grandchild.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatalf("the grandchild's result did not settle: %v", err)
	}
	// Durable sessions survive process-local teardown.
	header, events := h.openStored(t, started.ChildID)
	if header.ID != started.ChildID || len(events) == 0 {
		t.Fatalf("the durable child log did not survive: %+v", header)
	}
}

var _ = sp.Key
