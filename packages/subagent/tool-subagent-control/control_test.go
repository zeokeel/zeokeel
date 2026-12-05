// Ports the DSH tool-subagent-control suite: `send_message`, `list_agents`,
// `wait_agent`, `interrupt_agent`, and the agent-identity prompt context, all
// driven through the real tools pipeline over a real agent loop.

package toolsubagentcontrol_test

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
	"github.com/zeokeel/zeokeel/packages/subagent/subagent-spawn-in-process"
	"github.com/zeokeel/zeokeel/packages/subagent/tool-subagent"
	"github.com/zeokeel/zeokeel/packages/subagent/tool-subagent-control"
)

// --- scripted model -------------------------------------------------------

type adapter struct {
	mu    sync.Mutex
	steps [][]llm.StreamChunk
	gate  chan struct{}
}

func (a *adapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	a.mu.Lock()
	var chunks []llm.StreamChunk
	if len(a.steps) > 0 {
		chunks, a.steps = a.steps[0], a.steps[1:]
	}
	gate := a.gate
	a.mu.Unlock()
	if gate != nil {
		// Honor cancellation the way a real provider does, so a cancelled child
		// never wedges teardown.
		if options != nil && options.Signal != nil {
			select {
			case <-gate:
			case <-options.Signal.Done():
			}
		} else {
			<-gate
		}
	}
	if chunks == nil {
		chunks = textChunks("ok")
	}
	return llm.ChunksOf(chunks...)
}

func (a *adapter) setGate(gate chan struct{}) {
	a.mu.Lock()
	a.gate = gate
	a.mu.Unlock()
}

func (a *adapter) push(steps ...[]llm.StreamChunk) {
	a.mu.Lock()
	a.steps = append(a.steps, steps...)
	a.mu.Unlock()
}

func textChunks(text string) []llm.StreamChunk {
	chunks := []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockText)}
	for _, r := range text {
		chunks = append(chunks, llm.TextDeltaChunk(0, string(r)))
	}
	return append(chunks,
		llm.BlockEndChunk(0, llm.TextBlock(text)),
		llm.UsageChunk(llm.TokenUsage{InputTokens: 4, OutputTokens: len([]rune(text))}),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
	)
}

// --- composition ----------------------------------------------------------

type host struct {
	ctx      cordis.Context
	sessions *session.SessionStore
	agents   *agent.AgentRegistry
	tools    *tools.ToolsService
	prompt   *systemprompt.SystemPrompt
	runtime  *subagent.Runtime
	adapter  *adapter
	home     string
	// controlFiber is the mounted tool-subagent-control row (disposing it must
	// unregister every tool; see spec_cases_test.go).
	controlFiber *cordis.Fiber
}

type provideSessionQuery struct{}

func (provideSessionQuery) Name() string { return "tool-control-test-session-query" }

func (provideSessionQuery) Activate(ctx cordis.Context, _ cordis.Value) error {
	engine, err := sessionquery.NewSessionQueryEngine(ctx, sessionquery.Config{}, noSearch{})
	if err != nil {
		return err
	}
	return engine.Provide()
}

type noSearch struct{}

func (noSearch) SearchSessions(context.Context, sessionquery.SessionSearchRequest) (sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
	return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, nil
}

func (noSearch) SearchEvents(context.Context, sessionquery.SessionEventSearchRequest) (sessionquery.SessionEventSearchPage, error) {
	return sessionquery.SessionEventSearchPage{}, nil
}

// compose mounts the host, the delegation tool, and the control tools.
func compose(t *testing.T, controlConfig map[string]any) *host {
	t.Helper()
	var controlFiber *cordis.Fiber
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
		{&toolsubagent.Plugin{}, map[string]any{"provider": "spawn"}},
		{&toolsubagentcontrol.Plugin{}, orEmpty(controlConfig)},
	} {
		fiber := mount(t, ctx, step.plugin, step.config)
		if _, isControl := step.plugin.(*toolsubagentcontrol.Plugin); isControl {
			controlFiber = fiber
		}
	}
	h := &host{ctx: ctx, home: home, adapter: &adapter{}, controlFiber: controlFiber}
	h.sessions = getService(t, ctx, session.Key)
	h.agents = getService(t, ctx, agent.Key)
	h.tools = getService(t, ctx, tools.Key)
	h.prompt = getService(t, ctx, systemprompt.Key)
	h.runtime = getService(t, ctx, subagent.Key)
	runtime := getService(t, ctx, llm.Key)
	if _, err := runtime.RegisterAdapter(ctx, []string{"test"}, h.adapter); err != nil {
		t.Fatal(err)
	}
	return h
}

func mount(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("%s: %v (%v / detail %v)", plugin.Name(), fiber.State(), fiber.Error(), fiber.ErrorDetail())
	}
	return fiber
}

func getService[T any](t *testing.T, ctx cordis.Context, key cordis.ServiceKey[T]) T {
	t.Helper()
	value, ok := cordis.Get(ctx, key)
	if !ok {
		t.Fatalf("service %q is unavailable", key.Name())
	}
	return value
}

func (h *host) createParent(t *testing.T, id session.SessionID) agent.Agent {
	t.Helper()
	depth := 0
	handle, err := h.agents.Create(h.ctx, agent.CreateAgentOptions{
		SessionID: id, Meta: &agent.CreateAgentMeta{Cwd: t.TempDir(), DelegationDepth: &depth},
		AgentOptions: &agent.AgentOptions{Provider: "test", Model: "m1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return handle.Agent
}

// call runs one tool call through the real pipeline.
func (h *host) call(t *testing.T, parent agent.Agent, name string, args map[string]any) tools.ToolExecutionResult {
	t.Helper()
	encoded, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	step, err := tools.CaptureToolStep(h.tools, parent)
	if err != nil {
		t.Fatal(err)
	}
	batch, err := h.tools.Execute(tools.ToolBatchInput{
		Calls:    []llm.ContentBlock{llm.ToolCallBlock(llm.ToolCallID("call-"+name), name, string(encoded))},
		Agent:    parent,
		Signal:   context.Background(),
		ToolStep: step,
	})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if len(batch.Results) != 1 {
		t.Fatalf("%s: %d results", name, len(batch.Results))
	}
	return batch.Results[0].Result
}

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

// delegate starts one child through the real delegation tool.
func (h *host) delegate(t *testing.T, parent agent.Agent, description, name, prompt string) string {
	t.Helper()
	args := map[string]any{"description": description, "prompt": prompt}
	if name != "" {
		args["name"] = name
	}
	result := h.call(t, parent, "subagent", args)
	if result.IsError {
		t.Fatalf("delegation failed: %+v", result.Error)
	}
	text := textOf(result.Content)
	start := strings.LastIndex(text, "started subagent ")
	if start < 0 {
		t.Fatalf("render = %q", text)
	}
	return strings.TrimSpace(text[start+len("started subagent "):])
}

// --- cases ----------------------------------------------------------------

func TestListAgentsReportsTheWholeTree(t *testing.T) {
	h := compose(t, nil)
	parent := h.createParent(t, "session-control-list")
	gate := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { h.adapter.setGate(nil); close(gate) }) }
	t.Cleanup(release)
	h.adapter.setGate(gate)
	h.adapter.push(textChunks("one"), textChunks("two"))
	h.delegate(t, parent, "first", "alpha", "task one")
	h.delegate(t, parent, "second", "", "task two")
	// Both children are resident (their turns are held by the gate).
	if !waitFor(t, 10*time.Second, func() bool {
		rows, err := h.runtime.ListDescendants(parent.ID(), context.Background())
		return err == nil && len(rows) == 2
	}) {
		t.Fatal("both children must enter the catalog")
	}
	result := h.call(t, parent, "list_agents", map[string]any{})
	if result.IsError {
		t.Fatalf("list_agents failed: %+v", result.Error)
	}
	text := textOf(result.Content)
	if !strings.Contains(text, "Subagent capacity: running=2, limit=4") {
		t.Fatalf("capacity line = %q", text)
	}
	if !strings.Contains(text, "lead [inactive] — root agent") {
		t.Fatalf("root row = %q", text)
	}
	if !strings.Contains(text, "alpha [running] — first") {
		t.Fatalf("named child row = %q", text)
	}
	if !strings.Contains(text, "agent-1 [running] — second") {
		t.Fatalf("default-named child row = %q", text)
	}
}

func TestSendMessageReachesTheChild(t *testing.T) {
	h := compose(t, nil)
	parent := h.createParent(t, "session-control-send")
	gate := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { h.adapter.setGate(nil); close(gate) }) }
	t.Cleanup(release)
	h.adapter.setGate(gate)
	h.adapter.push(textChunks("working"))
	name := h.delegate(t, parent, "work", "helper", "do the work")
	if !waitFor(t, 10*time.Second, func() bool {
		rows, err := h.runtime.ListDescendants(parent.ID(), context.Background())
		return err == nil && len(rows) == 1
	}) {
		t.Fatal("the child never entered the catalog")
	}
	result := h.call(t, parent, "send_message", map[string]any{
		"agent": name, "message": "please also check the tests",
	})
	if result.IsError {
		t.Fatalf("send_message failed: %+v", result.Error)
	}
	if text := textOf(result.Content); !strings.Contains(text, "message delivered to agent helper") {
		t.Fatalf("render = %q", text)
	}
	// The child's held turn continues and claims the relayed steering input, so
	// the durable log carries the agent message.
	release()
	childID := h.childIDOf(t, parent, name)
	if !waitFor(t, 10*time.Second, func() bool {
		for _, text := range h.agentMessages(t, childID) {
			if strings.Contains(text, "please also check the tests") {
				return true
			}
		}
		return false
	}) {
		t.Fatal("the child never received the relayed message")
	}
	// An unknown single token is treated as a Session id and fails to deliver.
	unknown := h.call(t, parent, "send_message", map[string]any{"agent": "no-such-agent", "message": "hi"})
	if !unknown.IsError {
		t.Fatal("an unknown target must fail")
	}
}

func TestInterruptAgentNeedsAncestry(t *testing.T) {
	h := compose(t, nil)
	parent := h.createParent(t, "session-control-interrupt")
	gate := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { h.adapter.setGate(nil); close(gate) }) }
	t.Cleanup(release)
	h.adapter.setGate(gate)
	h.adapter.push(textChunks("working"))
	name := h.delegate(t, parent, "work", "helper", "do the work")
	if !waitFor(t, 10*time.Second, func() bool {
		live, ok := h.agents.Get(h.childIDOf(t, parent, name))
		return ok && live != nil && live.Status() == agent.StatusRunning
	}) {
		t.Fatal("the child never started running")
	}
	result := h.call(t, parent, "interrupt_agent", map[string]any{"agent": name})
	if result.IsError {
		t.Fatalf("interrupt_agent failed: %+v", result.Error)
	}
	if text := textOf(result.Content); !strings.Contains(text, "interrupt requested for agent helper") {
		t.Fatalf("render = %q", text)
	}
	// The child's turn ends as aborted.
	if !waitFor(t, 10*time.Second, func() bool {
		live, ok := h.agents.Get(h.childIDOf(t, parent, name))
		return !ok || live == nil || live.Status() != agent.StatusRunning
	}) {
		t.Fatal("the child never stopped")
	}
}

func TestInterruptToolCanBeDisabled(t *testing.T) {
	h := compose(t, map[string]any{"interrupt": false})
	if h.tool(t, "interrupt_agent") != nil {
		t.Fatal("interrupt_agent must not be registered when the config disables it")
	}
	if h.tool(t, "send_message") == nil {
		t.Fatal("send_message stays registered")
	}
	if h.tool(t, "list_agents") == nil {
		t.Fatal("list_agents stays registered")
	}
}

func TestWaitAgentTimeoutAndInput(t *testing.T) {
	h := compose(t, nil)
	parent := h.createParent(t, "session-control-wait")
	// An out-of-range timeout is rejected.
	invalid := h.call(t, parent, "wait_agent", map[string]any{"timeout_ms": 999})
	if !invalid.IsError || !strings.Contains(textOf(invalid.Content), "from 10000 through 3600000") {
		t.Fatalf("invalid timeout = %q", textOf(invalid.Content))
	}
	// A wait with no input times out.
	timedOut := h.call(t, parent, "wait_agent", map[string]any{"timeout_ms": 10000})
	if timedOut.IsError {
		t.Fatalf("wait failed: %+v", timedOut.Error)
	}
	if text := textOf(timedOut.Content); !strings.Contains(text, `{"timedOut":true}`) {
		t.Fatalf("timeout render = %q", text)
	}
	// An arriving message ends the wait without timing out.
	go func() {
		time.Sleep(200 * time.Millisecond)
		_ = parent.Steer(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("incoming")},
			llm.MessageSource{Kind: llm.SourceUser}))
	}()
	arrived := h.call(t, parent, "wait_agent", map[string]any{"timeout_ms": 10000})
	if arrived.IsError {
		t.Fatalf("wait failed: %+v", arrived.Error)
	}
	if text := textOf(arrived.Content); !strings.Contains(text, `{"timedOut":false}`) {
		t.Fatalf("input render = %q", text)
	}
}

func TestIdentityContextNamesTheMember(t *testing.T) {
	h := compose(t, nil)
	parent := h.createParent(t, "session-control-identity")
	assembly, err := h.prompt.Assemble(context.Background(), agent.AssembleContextFor(parent))
	if err != nil {
		t.Fatal(err)
	}
	text := contextsText(assembly.Contexts)
	if !strings.Contains(text, `You are the root agent. Your name is "lead".`) {
		t.Fatalf("root identity = %q", text)
	}
	if !strings.Contains(text, "Use list_agents({}) to find your collaborator agents and their names.") {
		t.Fatalf("guidance = %q", text)
	}
}

// --- helpers --------------------------------------------------------------

// tool resolves one registered definition (nil when absent).
func (h *host) tool(t *testing.T, name string) *tools.ToolDefinition {
	t.Helper()
	definition, _ := h.tools.Get(name, nil)
	return definition
}

// childIDOf resolves one child's Session id from the parent's catalog.
func (h *host) childIDOf(t *testing.T, parent agent.Agent, name string) session.SessionID {
	t.Helper()
	var found session.SessionID
	waitFor(t, 5*time.Second, func() bool {
		rows, err := h.runtime.ListDescendants(parent.ID(), context.Background())
		if err != nil {
			return false
		}
		for _, row := range rows {
			if row.Path != nil && *row.Path == name {
				found = row.ID
				return true
			}
		}
		return false
	})
	if found == "" {
		t.Fatalf("child %q is not in the catalog", name)
	}
	return found
}

// agentMessages reads the relayed agent messages of one child's durable log.
func (h *host) agentMessages(t *testing.T, id session.SessionID) []string {
	t.Helper()
	backend, err := sessionpersistencejsonl.NewJsonlSessionPersistence(
		sessionpersistencejsonl.Config{Root: h.home + "/sessions", Compression: sessionpersistencejsonl.CompressionNone},
		sessionpersistencejsonl.NewJsonlBackendTracker("tool-control-test-reopen"),
		func(string) {},
	)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := backend.Open(context.Background(), id, sessionpersistence.AccessRead)
	if err != nil {
		return nil
	}
	defer handle.Close()
	read, err := handle.Read(context.Background(), 0, sessionpersistence.ReadAll)
	if err != nil {
		return nil
	}
	out := []string{}
	for _, event := range read.Events {
		if event.Type != session.EventUserMessage {
			continue
		}
		data, err := session.DecodeData[struct {
			Content []llm.ContentBlock `json:"content"`
			Source  struct {
				Kind string `json:"kind"`
			} `json:"source"`
		}](event)
		if err != nil || data.Source.Kind != subagent.SourceAgentMessage {
			continue
		}
		out = append(out, textOf(data.Content))
	}
	return out
}

// contextsText joins assembled prompt contexts.
func contextsText(contexts []systemprompt.AssembledContext) string {
	parts := make([]string, 0, len(contexts))
	for _, entry := range contexts {
		parts = append(parts, entry.Text)
	}
	return strings.Join(parts, "\n")
}

// textOf joins the text blocks of one content list.
func textOf(content []llm.ContentBlock) string {
	parts := make([]string, 0, len(content))
	for _, block := range content {
		if block.Type == llm.BlockText {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// orEmpty passes an empty config object for a plugin whose schema rejects a
// typed nil map (the loader supplies `{}` in production).
func orEmpty(config map[string]any) map[string]any {
	if config == nil {
		return map[string]any{}
	}
	return config
}
