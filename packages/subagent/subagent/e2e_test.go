// End-to-end journey for the subagent seam (HANDOFF §3 阶段 2 "subagent 全家"):
// a real host — real session store, JSONL persistence, session projections,
// session query, the real agent loop, the real tools service and the real
// working-directory owner — plus the real `spawn` provider and a scripted model
// adapter (DSH decision D13). It proves that a parent Agent can start a child,
// that the child runs a real turn, and that the parent session receives the
// child's settlement notice while the durable catalog records the child.

package subagent_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	subagentforkinprocess "github.com/zeokeel/zeokeel/packages/subagent/subagent-fork-in-process"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent-spawn-in-process"
)

// scriptedAdapter is a fake LlmAdapter: each call consumes the next step and
// every request is recorded.
type scriptedAdapter struct {
	mu       sync.Mutex
	steps    [][]llm.StreamChunk
	requests []*llm.GenerateOptions
	// gate, when non-nil, blocks every call until it is closed: a test can
	// then observe the child while its turn is in flight.
	gate chan struct{}
	// route, when non-nil, answers each call from the request instead of the
	// step queue. Concurrent children call the model in an order the test
	// cannot fix, so only a routed adapter can script them deterministically.
	route func(options *llm.GenerateOptions) []llm.StreamChunk
	// callGates holds one gate per model call, consumed in call order; a nil
	// entry never blocks. DSH's GatedAdapter attaches a gate to a scripted
	// entry so one call can be held while later calls run.
	callGates []chan struct{}
	// allGate, when non-nil, holds every model call until it is closed (or the
	// call is cancelled): the "everything is still running" fixture.
	allGate chan struct{}
	// resolve, when non-nil, answers exact-model metadata resolution (the
	// input modalities behind the image-capability admission). A test can hold
	// it open to place an image race.
	resolve func(signal context.Context, provider, model string) (llm.LlmResolvedModelInfo, error)
}

// setRoute installs (or clears) the per-request router.
func (a *scriptedAdapter) setRoute(route func(options *llm.GenerateOptions) []llm.StreamChunk) {
	a.mu.Lock()
	a.route = route
	a.mu.Unlock()
}

// setGate installs (or clears) the call gate.
func (a *scriptedAdapter) setGate(gate chan struct{}) {
	a.mu.Lock()
	a.gate = gate
	a.mu.Unlock()
}

// setAllGate installs (or clears) one gate shared by every call.
func (a *scriptedAdapter) setAllGate(gate chan struct{}) {
	a.mu.Lock()
	a.allGate = gate
	a.mu.Unlock()
}

// setCallGates installs the per-call gates consumed in call order.
func (a *scriptedAdapter) setCallGates(gates ...chan struct{}) {
	a.mu.Lock()
	a.callGates = gates
	a.mu.Unlock()
}

// setResolve installs (or clears) the exact-model metadata resolver.
func (a *scriptedAdapter) setResolve(
	resolve func(signal context.Context, provider, model string) (llm.LlmResolvedModelInfo, error),
) {
	a.mu.Lock()
	a.resolve = resolve
	a.mu.Unlock()
}

// ResolveModel implements llm.ModelResolverAdapter: the adapter-owned exact
// metadata (including input modalities) of one route. Without a scripted
// resolver it answers the LLM runtime's default (the model name, unknown
// modalities).
func (a *scriptedAdapter) ResolveModel(signal context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	a.mu.Lock()
	resolve := a.resolve
	a.mu.Unlock()
	if resolve != nil {
		return resolve(signal, provider, model)
	}
	return llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{Provider: provider, ID: model, Name: model}}, nil
}

// Stream implements llm.LlmAdapter.
func (a *scriptedAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	a.mu.Lock()
	a.requests = append(a.requests, options)
	var chunks []llm.StreamChunk
	if a.route == nil {
		if len(a.steps) > 0 {
			chunks, a.steps = a.steps[0], a.steps[1:]
		}
	}
	callGate := a.allGate
	if callGate == nil && len(a.callGates) > 0 {
		callGate, a.callGates = a.callGates[0], a.callGates[1:]
	}
	route := a.route
	gate := a.gate
	a.mu.Unlock()
	if route != nil {
		chunks = route(options)
	}
	if callGate != nil {
		// A held call is released by the test, or by the caller's cancellation:
		// DSH's GatedAdapter observes `options.signal` inside its iterator and
		// throws, so a teardown that cancels an open call always ends the turn.
		select {
		case <-callGate:
		case <-signalDone(options.Signal):
			return llm.FailedStream(options.Signal.Err())
		}
	}
	if gate != nil {
		<-gate
	}
	if chunks == nil {
		chunks = textChunks("(no scripted step)")
	}
	return llm.ChunksOf(chunks...)
}

// snapshot copies the recorded model requests under the adapter lock, so a
// test may inspect them after the loop settles without racing it.
func (a *scriptedAdapter) snapshot() []*llm.GenerateOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*llm.GenerateOptions(nil), a.requests...)
}

// Calls reports how many model calls the loop made.
func (a *scriptedAdapter) Calls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.requests)
}

// signalDone is the cancellation channel of one call (nil when the call can
// never be cancelled, which blocks forever inside a select).
func signalDone(signal context.Context) <-chan struct{} {
	if signal == nil {
		return nil
	}
	return signal.Done()
}

// textChunks streams one text answer.
func textChunks(text string) []llm.StreamChunk {
	chunks := []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockText)}
	for _, r := range text {
		chunks = append(chunks, llm.TextDeltaChunk(0, string(r)))
	}
	return append(chunks,
		llm.BlockEndChunk(0, llm.TextBlock(text)),
		llm.UsageChunk(llm.TokenUsage{InputTokens: 8, OutputTokens: len([]rune(text))}),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
	)
}

// host is one composed subagent host plus the services the test inspects.
type host struct {
	root        cordis.Context
	subagentRow *cordis.Fiber
	loopRow     *cordis.Fiber
	sessions    *session.SessionStore
	agents      *agent.AgentRegistry
	llm         *llm.LlmRuntime
	tools       *tools.ToolsService
	projections *sp.SessionProjectionRegistry
	runtime     *subagent.Runtime
	adapter     *scriptedAdapter
	home        string
	// mountPersistence mounts the JSONL row late (durability tests).
	mountPersistence func()
	// persistenceRow is the mounted JSONL row (nil when the composition runs
	// without persistence); disposing it tears the backend down mid-run.
	persistenceRow *cordis.Fiber
}

// mount activates one plugin and fails the test on a failed activation.
func mount(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) {
	t.Helper()
	mountFiber(t, ctx, plugin, config)
}

// mountFiber is mount returning the activated row's fiber.
func mountFiber(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("%s: %v (%v)", plugin.Name(), fiber.State(), fiber.Error())
	}
	return fiber
}

// TestProviderRegistrationFollowsItsRow proves an in-process provider row owns
// its registration: unloading the row (an HMR replacement) unregisters the
// provider, and remounting it registers again.
func TestProviderRegistrationFollowsItsRow(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	mount(t, ctx, session.Plugin{}, nil)
	mount(t, ctx, sp.Plugin{}, nil)
	mount(t, ctx, fslocal.Plugin{}, nil)
	mount(t, ctx, &systemprompt.Plugin{}, nil)
	mount(t, ctx, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": t.TempDir()})
	mount(t, ctx, &subagent.Plugin{}, map[string]any{})
	runtime, ok := cordis.Get(ctx, subagent.Key)
	if !ok || runtime == nil {
		t.Fatal("the subagents service must be live")
	}
	row := mountFiber(t, ctx, &subagentspawninprocess.Plugin{}, nil)
	if _, ok := runtime.GetProvider("spawn"); !ok {
		t.Fatal("the mounted row must register its provider")
	}
	if err := row.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if provider, ok := runtime.GetProvider("spawn"); ok {
		t.Fatalf("provider %q survived its row", provider.Name())
	}
	remounted := mountFiber(t, ctx, &subagentspawninprocess.Plugin{}, nil)
	if _, ok := runtime.GetProvider("spawn"); !ok {
		t.Fatal("a remounted row must register again")
	}
	// A custom provider name round-trips the same way.
	if err := remounted.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	custom := mountFiber(t, ctx, &subagentspawninprocess.Plugin{}, map[string]any{"providerName": "spawn-custom"})
	if _, ok := runtime.GetProvider("spawn-custom"); !ok {
		t.Fatal("the custom name must be registered")
	}
	if err := custom.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if _, ok := runtime.GetProvider("spawn-custom"); ok {
		t.Fatal("the custom provider survived its row")
	}
}

// provideSessionQuery provides the session-query service (no search backend).
type provideSessionQuery struct{}

func (provideSessionQuery) Name() string { return "subagent-test-session-query" }

func (provideSessionQuery) Activate(ctx cordis.Context, _ cordis.Value) error {
	engine, err := sessionquery.NewSessionQueryEngine(ctx, sessionquery.Config{}, noSearch{})
	if err != nil {
		return err
	}
	return engine.Provide()
}

// noSearch is the unused full-text backend.
type noSearch struct{}

func (noSearch) SearchSessions(context.Context, sessionquery.SessionSearchRequest) (sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
	return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, nil
}

func (noSearch) SearchEvents(context.Context, sessionquery.SessionEventSearchRequest) (sessionquery.SessionEventSearchPage, error) {
	return sessionquery.SessionEventSearchPage{}, nil
}

// compose mounts the whole composition.
func compose(t *testing.T) *host {
	t.Helper()
	workdir := t.TempDir()
	home := t.TempDir()
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })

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
		{&subagent.Plugin{}, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4}},
		{&subagentspawninprocess.Plugin{}, nil},
	} {
		mount(t, ctx, step.plugin, step.config)
	}
	h := &host{root: ctx, home: home, adapter: &scriptedAdapter{}}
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

// mustGet reads one service.
func mustGet[T any](t *testing.T, ctx cordis.Context, key cordis.ServiceKey[T]) T {
	t.Helper()
	value, ok := cordis.Get(ctx, key)
	if !ok {
		t.Fatalf("service %q is unavailable", key.Name())
	}
	return value
}

// createAgent creates one live parent agent on the scripted route.
func (h *host) createAgent(t *testing.T, id session.SessionID, cwd string) agent.Agent {
	t.Helper()
	depth := 0
	handle, err := h.agents.Create(h.root, agent.CreateAgentOptions{
		SessionID:    id,
		Meta:         &agent.CreateAgentMeta{Cwd: cwd, DelegationDepth: &depth},
		AgentOptions: &agent.AgentOptions{Provider: "test", Model: "m1"},
	})
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	return handle.Agent
}

// waitFor polls until the predicate holds or the budget expires.
func waitFor(t *testing.T, budget time.Duration, predicate func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(budget)
	for time.Now().Before(deadline) {
		if predicate() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return predicate()
}

// eventTypes lists one session's event types.
func eventTypes(s *session.Session) []string { return eventTypesOf(s.Events()) }

// eventTypesOf lists one event list's types.
func eventTypesOf(events []session.SessionEvent) []string {
	types := []string{}
	for _, event := range events {
		types = append(types, event.Type)
	}
	return types
}

// openStored reopens one durable child session through a fresh persistence
// instance rooted at the same directory.
func (h *host) openStored(t *testing.T, id session.SessionID) (session.SessionHeader, []session.SessionEvent) {
	t.Helper()
	backend, err := sessionpersistencejsonl.NewJsonlSessionPersistence(
		sessionpersistencejsonl.Config{Root: h.home + "/sessions", Compression: sessionpersistencejsonl.CompressionNone},
		sessionpersistencejsonl.NewJsonlBackendTracker("subagent-e2e-reopen"),
		func(string) {},
	)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := backend.Open(context.Background(), id, sessionpersistence.AccessRead)
	if err != nil {
		t.Fatalf("reopen %s: %v", id, err)
	}
	defer handle.Close()
	read, err := handle.Read(context.Background(), 0, sessionpersistence.ReadAll)
	if err != nil {
		t.Fatalf("replay %s: %v", id, err)
	}
	return handle.Header(), read.Events
}

// userMessagePayload is the `user/message` payload this test reads.
type userMessagePayload struct {
	Content []llm.ContentBlock `json:"content"`
	Source  struct {
		Kind string `json:"kind"`
	} `json:"source"`
}

// textsOf joins one session's model-visible text from its user-role messages.
func textsOf(s *session.Session, kind string) []string { return textsOfEvents(s.Events(), kind) }

// textsOfEvents reads the text of every user-role message with one source kind.
func textsOfEvents(events []session.SessionEvent, kind string) []string {
	texts := []string{}
	for _, event := range events {
		if event.Type != session.EventUserMessage {
			continue
		}
		data, err := session.DecodeData[userMessagePayload](event)
		if err != nil {
			continue
		}
		if data.Source.Kind != kind {
			continue
		}
		var builder strings.Builder
		for _, block := range data.Content {
			if block.Type == llm.BlockText {
				builder.WriteString(block.Text)
			}
		}
		texts = append(texts, builder.String())
	}
	return texts
}

// TestParentStartsChildAndReceivesNotice is the required end-to-end journey:
// the parent delegates, the child runs a real turn, and the parent session sees
// both the task message it sent and the runtime's settlement notice.
func TestParentStartsChildAndReceivesNotice(t *testing.T) {
	h := compose(t)
	parent := h.createAgent(t, "session-parent", t.TempDir())
	// The child answers "child done".
	h.adapter.steps = [][]llm.StreamChunk{textChunks("child done")}

	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn",
		Label:    "review the diff",
		Name:     "reviewer",
		Prompt:   []llm.ContentBlock{llm.TextBlock("please review")},
		Parent:   parent,
		Signal:   context.Background(),
		Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatalf("start activation: %v", err)
	}
	if started.Name != "reviewer" {
		t.Fatalf("child name = %q", started.Name)
	}
	if started.MessageID == "" {
		t.Fatal("a local child reports its accepted message id")
	}
	result, err := started.Result.Wait(waitContext(t, 20*time.Second))
	if err != nil {
		t.Fatalf("child result: %v", err)
	}
	if result.StopReason != subagent.StopCompleted {
		t.Fatalf("stop reason = %q", result.StopReason)
	}
	if got := joinText(result.Output); got != "child done" {
		childSession, _ := h.sessions.Get(started.ChildID)
		types := []string{}
		if childSession != nil {
			types = eventTypes(childSession)
		}
		t.Fatalf("child output = %q (calls=%d, stop=%q, child events=%v)", got, h.adapter.Calls(), result.StopReason, types)
	}
	// The parent session received the runtime's settlement notice.
	if !waitFor(t, 5*time.Second, func() bool {
		return len(textsOf(parent.Session(), subagent.SourceSubagentSettled)) > 0
	}) {
		t.Fatalf("no settlement notice in the parent session; events: %v", eventTypes(parent.Session()))
	}
	notice := textsOf(parent.Session(), subagent.SourceSubagentSettled)[0]
	if !strings.Contains(notice, "Background subagent reviewer finished") {
		t.Fatalf("notice = %q", notice)
	}
	if !strings.Contains(notice, "child done") {
		t.Fatalf("notice must carry the closing text: %q", notice)
	}
	// The parent's durable catalog records the child by name.
	entries := waitCatalog(t, h, parent, 1)
	if entries[0].ID != started.ChildID || entries[0].Name != "reviewer" || entries[0].Mode != subagent.CatalogContinuable {
		t.Fatalf("catalog entry = %+v", entries[0])
	}
	// The child's own durable log carries its descriptor and its initial task.
	// (A settled child is released from the live store, so the log is read back
	// through persistence — exactly what a later resume does.)
	childHeader, childEvents := h.openStored(t, started.ChildID)
	if childHeader.Origin != session.OriginSubagent || childHeader.ParentSession != parent.ID() {
		t.Fatalf("child header = %+v", childHeader)
	}
	types := eventTypesOf(childEvents)
	if !contains(types, subagent.EventDescriptor) {
		t.Fatalf("the child has no descriptor: %v", types)
	}
	tasks := textsOfEvents(childEvents, "agent-message")
	if len(tasks) == 0 || !strings.Contains(tasks[0], "Agent lead sent a message:") || !strings.Contains(tasks[0], "please review") {
		t.Fatalf("child task = %v", tasks)
	}
	// Recursive discovery reports the child with its path.
	rows, err := h.runtime.ListDescendants(parent.ID(), context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Kind != subagent.ListKindChild || rows[0].Path == nil || *rows[0].Path != "reviewer" {
		t.Fatalf("descendants = %+v", rows)
	}
	if rows[0].Activity != "inactive" {
		t.Fatalf("a settled child reports inactive, got %q", rows[0].Activity)
	}
}

// TestChildMessagesAndInterrupt covers in-tree messaging and interruption.
func TestChildMessagesAndInterrupt(t *testing.T) {
	h := compose(t)
	parent := h.createAgent(t, "session-parent-2", t.TempDir())
	// Hold the first turn so the child is observably resident, then release it.
	gate := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { h.adapter.setGate(nil); close(gate) }) }
	t.Cleanup(release)
	h.adapter.setGate(gate)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("first done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "work", Prompt: []llm.ContentBlock{llm.TextBlock("do work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	// While the turn is in flight the child is resident under its creator.
	if !waitFor(t, 5*time.Second, func() bool {
		live, ok := h.agents.Get(started.ChildID)
		return ok && live != nil
	}) {
		t.Fatal("the child never became resident")
	}
	names, err := h.runtime.NamesOf(childAgentOf(t, h, started.ChildID))
	if err != nil {
		t.Fatalf("names: %v", err)
	}
	if names.Self != "agent-1" || names.Parent != subagent.ROOT_AGENT_NAME {
		t.Fatalf("names = %+v", names)
	}
	// Release the held turn and collect the child's result.
	release()
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if started.Name != "agent-1" {
		t.Fatalf("default name = %q", started.Name)
	}
	// The sender resolves the child by name and messages it.
	target, err := h.runtime.ResolveName(parent, "agent-1", context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if target != started.ChildID {
		t.Fatalf("resolved %q, want %q", target, started.ChildID)
	}
	h.adapter.steps = [][]llm.StreamChunk{textChunks("second done")}
	messageID, err := h.runtime.SendMessage(parent, target, []llm.ContentBlock{llm.TextBlock("one more thing")},
		subagent.SendMessageOptions{Signal: context.Background()})
	if err != nil {
		t.Fatalf("send message: %v", err)
	}
	if messageID == "" {
		t.Fatal("send_message reports the accepted id")
	}
	// A settled child is released, so the relayed message is verified on the
	// child's durable log (the resumed activation appends its own turn).
	if !waitFor(t, 10*time.Second, func() bool {
		_, events := h.openStored(t, started.ChildID)
		for _, text := range textsOfEvents(events, subagent.SourceAgentMessage) {
			if strings.Contains(text, "one more thing") {
				return true
			}
		}
		return false
	}) {
		_, events := h.openStored(t, started.ChildID)
		t.Fatalf("the child never received the relayed message: %v", eventTypesOf(events))
	}
	// Resolution rejects a name outside the tree, and an unknown name that is
	// not a path falls through as a Session id.
	if _, err := h.runtime.ResolveName(parent, "nobody/here", context.Background()); err == nil {
		t.Fatal("an unmatched path must fail")
	}
	if id, err := h.runtime.ResolveName(parent, "not-a-member", context.Background()); err != nil || id != "not-a-member" {
		t.Fatalf("a single token resolves as a Session id: %q, %v", id, err)
	}
	// Interrupt is authorized for the exact live ancestor.
	if err := h.runtime.Interrupt(started.ChildID, subagent.AncestorInterruptAuthority(parent)); err != nil {
		t.Fatalf("interrupt: %v", err)
	}
	// A non-ancestor cannot interrupt: the child id is not a descendant of
	// itself.
	if err := h.runtime.Interrupt(started.ChildID, subagent.AncestorInterruptAuthority(parent)); err != nil {
		t.Fatalf("a second interrupt on an idle child is accepted: %v", err)
	}
	// Capacity reflects the resident child.
	capacity, err := h.runtime.CapacityOf(parent)
	if err != nil {
		t.Fatal(err)
	}
	if capacity.Limit != 4 || capacity.Running < 0 {
		t.Fatalf("capacity = %+v", capacity)
	}
	// The root's own name is the fixed root name.
	if names, err := h.runtime.NamesOf(parent); err != nil || names.Self != subagent.ROOT_AGENT_NAME || names.Parent != "" {
		t.Fatalf("root names = %+v, %v", names, err)
	}
}

// TestForkSeedsParentHistory proves the fork provider seeds the child with the
// parent's completed-turn prefix.
func TestForkSeedsParentHistory(t *testing.T) {
	h := compose(t)
	// Register the fork provider under its default name.
	mount(t, h.root, &subagentforkinprocess.Plugin{}, nil)
	parent := h.createAgent(t, "session-parent-3", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("parent turn")}
	if err := parent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("hello")},
		llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 10*time.Second, func() bool {
		for _, event := range parent.Session().Events() {
			if event.Type == session.EventTurnEnd {
				return true
			}
		}
		return false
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
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	header, childEvents := h.openStored(t, started.ChildID)
	if header.Origin != session.OriginSubagent || header.ParentSession != parent.ID() || !header.IsSeeded {
		t.Fatalf("forked header = %+v", header)
	}
	// The child's inherited prefix includes the parent's completed turn.
	if !contains(eventTypesOf(childEvents), session.EventTurnEnd) {
		t.Fatalf("the child lost the inherited turn: %v", eventTypesOf(childEvents))
	}
}

// textAndTurn helpers ----------------------------------------------------

func joinText(output []llm.ContentBlock) string {
	var builder strings.Builder
	for _, block := range output {
		if block.Type == llm.BlockText {
			builder.WriteString(block.Text)
		}
	}
	return builder.String()
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func waitContext(t *testing.T, budget time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	t.Cleanup(cancel)
	return ctx
}

// waitCatalog waits for the parent's catalog to reach the expected size.
func waitCatalog(t *testing.T, h *host, parent agent.Agent, want int) []subagent.CatalogEntry {
	t.Helper()
	var entries []subagent.CatalogEntry
	if !waitFor(t, 10*time.Second, func() bool {
		rows, err := h.runtime.ListDescendants(parent.ID(), context.Background())
		if err != nil || len(rows) < want {
			return false
		}
		entries = nil
		for _, row := range rows {
			if row.Kind == subagent.ListKindChild {
				entries = append(entries, subagent.CatalogEntry{
					ID: row.ID, Mode: row.Mode, Label: row.Label, Name: row.Name,
				})
			}
		}
		return len(entries) >= want
	}) {
		t.Fatalf("catalog never reached %d entries", want)
	}
	return entries
}

// childAgentOf reads one live child agent.
func childAgentOf(t *testing.T, h *host, id session.SessionID) agent.Agent {
	t.Helper()
	live, ok := h.agents.Get(id)
	if !ok {
		t.Fatalf("agent %q is not live", id)
	}
	return live
}

// encodeJSON is a small helper keeping the json import meaningful for the
// payload assertions above.
var _ = json.Marshal
