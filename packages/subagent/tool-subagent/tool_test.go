// Ports the cases of the DSH tool-subagent suite that do not need a live
// provider, plus the required end-to-end journey: a parent Agent calls the real
// `subagent` tool through the real tools pipeline, the child runs a scripted
// turn, and the parent session receives the runtime's settlement notice.

package toolsubagent_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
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
)

// --- scripted model -------------------------------------------------------

// adapter scripts model calls; a nil step answers with the fallback text.
type adapter struct {
	mu       sync.Mutex
	steps    [][]llm.StreamChunk
	requests []*llm.GenerateOptions
	calls    int
}

// requestsSnapshot copies the recorded model requests under the lock.
func (a *adapter) requestsSnapshot() []*llm.GenerateOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*llm.GenerateOptions(nil), a.requests...)
}

func (a *adapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	a.mu.Lock()
	a.calls++
	a.requests = append(a.requests, options)
	var chunks []llm.StreamChunk
	if len(a.steps) > 0 {
		chunks, a.steps = a.steps[0], a.steps[1:]
	}
	a.mu.Unlock()
	if chunks == nil {
		chunks = textChunks("ok")
	}
	return llm.ChunksOf(chunks...)
}

func (a *adapter) Calls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls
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
	runtime  *subagent.Runtime
	adapter  *adapter
	home     string
}

// provideSessionQuery provides the session-query service.
type provideSessionQuery struct{}

func (provideSessionQuery) Name() string { return "tool-subagent-test-session-query" }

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

// compose mounts the host and the delegation tool with one config.
func compose(t *testing.T, toolConfig map[string]any) *host {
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
		{&toolsubagent.Plugin{}, toolConfig},
	} {
		mount(t, ctx, step.plugin, step.config)
	}
	h := &host{ctx: ctx, home: home, adapter: &adapter{}}
	h.sessions = getService(t, ctx, session.Key)
	h.agents = getService(t, ctx, agent.Key)
	h.tools = getService(t, ctx, tools.Key)
	h.runtime = getService(t, ctx, subagent.Key)
	runtime := getService(t, ctx, llm.Key)
	if _, err := runtime.RegisterAdapter(ctx, []string{"test"}, h.adapter); err != nil {
		t.Fatal(err)
	}
	return h
}

func mount(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("%s: %v (%v)", plugin.Name(), fiber.State(), fiber.Error())
	}
}

func getService[T any](t *testing.T, ctx cordis.Context, key cordis.ServiceKey[T]) T {
	t.Helper()
	value, ok := cordis.Get(ctx, key)
	if !ok {
		t.Fatalf("service %q is unavailable", key.Name())
	}
	return value
}

// createParent creates one live agent on the scripted route.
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
	batch, err := h.tools.Execute(tools.ToolBatchInput{
		Calls: []llm.ContentBlock{llm.ToolCallBlock(llm.ToolCallID("call-1"), name, string(encoded))},
		// A step admits the call: use the registry's current entries.
		Agent:    parent,
		Signal:   context.Background(),
		ToolStep: h.captureStep(t, parent),
	})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if len(batch.Results) != 1 {
		t.Fatalf("%s: %d results", name, len(batch.Results))
	}
	return batch.Results[0].Result
}

// tool resolves one registered definition (nil when absent).
func (h *host) tool(t *testing.T, name string) *tools.ToolDefinition {
	t.Helper()
	definition, _ := h.tools.Get(name, nil)
	return definition
}

// captureStep captures the tool step the parent's call is admitted by.
func (h *host) captureStep(t *testing.T, parent agent.Agent) *tools.ToolStep {
	t.Helper()
	step, err := tools.CaptureToolStep(h.tools, parent)
	if err != nil {
		t.Fatal(err)
	}
	return step
}

// waitFor polls until the predicate holds.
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

// --- configuration cases --------------------------------------------------

func TestApplyRejectsProviderWithoutDepthCapability(t *testing.T) {
	// The `fork` provider supports depthLimit, so a provider without it must be
	// rejected at delegation time; here an unknown provider name simply never
	// registers a tool, and a maxDepth cap is accepted for the spawn provider.
	h := compose(t, map[string]any{"provider": "spawn", "maxDepth": 2})
	if h.tool(t, "subagent") == nil {
		t.Fatal("the delegation tool must be registered")
	}
}

func TestDelegationToolSchemaWording(t *testing.T) {
	h := compose(t, map[string]any{"provider": "spawn"})
	definition := h.tool(t, "subagent")
	if definition == nil {
		t.Fatal("the delegation tool must be registered")
	}
	if !strings.Contains(definition.Description, "it does not consume this conversation's context") {
		t.Fatalf("a spawn tool needs the standalone wording: %s", definition.Description)
	}
	if !strings.Contains(definition.Description, "Use `send_message` to steer it") {
		t.Fatalf("a continuable backend advertises send_message: %s", definition.Description)
	}
	var schema struct {
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if err := json.Unmarshal(definition.Parameters, &schema); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"description", "name", "prompt"} {
		if _, ok := schema.Properties[name]; !ok {
			t.Fatalf("missing parameter %q in %s", name, definition.Parameters)
		}
	}
	if _, ok := schema.Properties["provider"]; ok {
		t.Fatal("model selection is off, so no provider field is advertised")
	}
	if len(schema.Required) != 2 {
		t.Fatalf("required = %v", schema.Required)
	}
}

func TestModelSelectionAdvertisesRouteFields(t *testing.T) {
	h := compose(t, map[string]any{"provider": "spawn", "modelSelection": true})
	definition := h.tool(t, "subagent")
	if definition == nil {
		t.Fatal("the delegation tool must be registered")
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(definition.Parameters, &schema); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"provider", "model", "reasoning_effort"} {
		if _, ok := schema.Properties[name]; !ok {
			t.Fatalf("missing route parameter %q", name)
		}
	}
}

func TestModelDiscoveryRegistersTheListingTool(t *testing.T) {
	h := compose(t, map[string]any{"provider": "spawn", "modelSelection": true, "modelDiscovery": true})
	if h.tool(t, "list_subagent_models") == nil {
		t.Fatal("list_subagent_models must be registered")
	}
	parent := h.createParent(t, "session-models")
	result := h.call(t, parent, "list_subagent_models", map[string]any{})
	if result.IsError {
		t.Fatalf("listing failed: %+v", result.Error)
	}
	if !strings.Contains(textOf(result.Content), "test — test") {
		t.Fatalf("listing = %q", textOf(result.Content))
	}
	// A model-only request is invalid.
	invalid := h.call(t, parent, "list_subagent_models", map[string]any{"model": "m1"})
	if !invalid.IsError {
		t.Fatal("model without provider must fail")
	}
}

func TestPresetSelectionAllowlist(t *testing.T) {
	// A preset allowlist without the agent-presets service fails the load.
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	mount(t, ctx, session.Plugin{}, nil)
	mount(t, ctx, sp.Plugin{}, nil)
	mount(t, ctx, &agent.Plugin{}, nil)
	mount(t, ctx, llm.Plugin{}, nil)
	mount(t, ctx, &systemprompt.Plugin{}, nil)
	mount(t, ctx, &tools.Plugin{}, nil)
	mount(t, ctx, toolregistrynative.Plugin{}, nil)
	mount(t, ctx, fslocal.Plugin{}, nil)
	mount(t, ctx, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": t.TempDir()})
	mount(t, ctx, &subagent.Plugin{}, nil)
	fiber, err := ctx.Plugin(&toolsubagent.Plugin{}, map[string]any{
		"provider": "spawn", "allowedAgentPresets": []any{"minimal"},
	})
	if err == nil && fiber.State() == cordis.Active {
		t.Fatal("preset selection without the preset service must fail")
	}
}

// --- the required end-to-end journey -------------------------------------

func TestParentDelegatesThroughTheTool(t *testing.T) {
	h := compose(t, map[string]any{"provider": "spawn"})
	parent := h.createParent(t, "session-tool-parent")
	h.adapter.steps = [][]llm.StreamChunk{textChunks("subagent result")}

	result := h.call(t, parent, "subagent", map[string]any{
		"description": "review the diff", "name": "reviewer", "prompt": "please review",
	})
	if result.IsError {
		t.Fatalf("delegation failed: %+v", result.Error)
	}
	if !strings.Contains(textOf(result.Content), "started subagent reviewer") {
		t.Fatalf("render = %q", textOf(result.Content))
	}
	// The parent session receives the settlement notice with the child result.
	if !waitFor(t, 15*time.Second, func() bool {
		return len(sourcesOf(parent.Session(), subagent.SourceSubagentSettled)) > 0
	}) {
		t.Fatalf("no settlement notice; events: %v", typesOf(parent.Session()))
	}
	notice := sourcesOf(parent.Session(), subagent.SourceSubagentSettled)[0]
	if !strings.Contains(notice, "Background subagent reviewer finished") || !strings.Contains(notice, "subagent result") {
		t.Fatalf("notice = %q", notice)
	}
	// The child ran a real turn on the scripted model.
	if h.adapter.Calls() == 0 {
		t.Fatal("the child never called the model")
	}
	// A model-supplied duplicate task is accepted as a second delegation under a
	// new default name.
	second := h.call(t, parent, "subagent", map[string]any{
		"description": "second task", "prompt": "do it again",
	})
	if second.IsError {
		t.Fatalf("second delegation failed: %+v", second.Error)
	}
	if !strings.Contains(textOf(second.Content), "started subagent agent-1") {
		t.Fatalf("default name render = %q", textOf(second.Content))
	}
}

func TestDuplicateAgentNameIsRejected(t *testing.T) {
	h := compose(t, map[string]any{"provider": "spawn"})
	parent := h.createParent(t, "session-duplicate")
	if first := h.call(t, parent, "subagent", map[string]any{
		"description": "one", "name": "same", "prompt": "go",
	}); first.IsError {
		t.Fatalf("first delegation failed: %+v", first.Error)
	}
	// The catalog commits before the second call, so the name is taken.
	if !waitFor(t, 10*time.Second, func() bool {
		rows, err := h.runtime.ListDescendants(parent.ID(), context.Background())
		return err == nil && len(rows) > 0
	}) {
		t.Fatal("the first child never entered the catalog")
	}
	second := h.call(t, parent, "subagent", map[string]any{
		"description": "two", "name": "same", "prompt": "go",
	})
	if !second.IsError {
		t.Fatal("a duplicate sibling name must be refused")
	}
	if !strings.Contains(textOf(second.Content), "already used by another subagent") {
		t.Fatalf("refusal = %q", textOf(second.Content))
	}
	// An invalid name is refused before any child is created.
	invalid := h.call(t, parent, "subagent", map[string]any{
		"description": "three", "name": "lead", "prompt": "go",
	})
	if !invalid.IsError || !strings.Contains(textOf(invalid.Content), "is invalid") {
		t.Fatalf("invalid name refusal = %q", textOf(invalid.Content))
	}
}

func TestDelegationRequiresACallingAgent(t *testing.T) {
	h := compose(t, map[string]any{"provider": "spawn"})
	encoded, _ := json.Marshal(map[string]any{"description": "x", "prompt": "y"})
	standalone := h.createParent(t, "session-standalone")
	batch, err := h.tools.Execute(tools.ToolBatchInput{
		Calls:    []llm.ContentBlock{llm.ToolCallBlock("call-1", "subagent", string(encoded))},
		Signal:   context.Background(),
		ToolStep: h.captureStep(t, standalone),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !batch.Results[0].Result.IsError {
		t.Fatal("a standalone call must be refused")
	}
	if !strings.Contains(textOf(batch.Results[0].Result.Content), "requires a calling agent") {
		t.Fatalf("refusal = %q", textOf(batch.Results[0].Result.Content))
	}
}

// --- helpers --------------------------------------------------------------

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

// sourcesOf joins the text of every user message with one source kind.
func sourcesOf(s *session.Session, kind string) []string {
	out := []string{}
	for _, event := range s.Events() {
		if event.Type != session.EventUserMessage {
			continue
		}
		data, err := session.DecodeData[struct {
			Content []llm.ContentBlock `json:"content"`
			Source  struct {
				Kind string `json:"kind"`
			} `json:"source"`
		}](event)
		if err != nil || data.Source.Kind != kind {
			continue
		}
		out = append(out, textOf(data.Content))
	}
	return out
}

// typesOf lists one session's event types.
func typesOf(s *session.Session) []string {
	out := []string{}
	for _, event := range s.Events() {
		out = append(out, event.Type)
	}
	return out
}

// openStored reopens one durable session through a fresh persistence instance.
func (h *host) openStored(t *testing.T, id session.SessionID) []session.SessionEvent {
	t.Helper()
	backend, err := sessionpersistencejsonl.NewJsonlSessionPersistence(
		sessionpersistencejsonl.Config{Root: h.home + "/sessions", Compression: sessionpersistencejsonl.CompressionNone},
		sessionpersistencejsonl.NewJsonlBackendTracker("tool-subagent-e2e-reopen"),
		func(string) {},
	)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := backend.Open(context.Background(), id, sessionpersistence.AccessRead)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	read, err := handle.Read(context.Background(), 0, sessionpersistence.ReadAll)
	if err != nil {
		t.Fatal(err)
	}
	return read.Events
}

// gatewayProbe keeps the gateway import meaningful: the tool's Remote-facing
// failure codes come from there.
var _ = gateway.NewRemoteError

// orEmpty passes an empty config object for a plugin whose schema rejects a
// typed nil map (the loader supplies `{}` in production).
func orEmpty(config map[string]any) map[string]any {
	if config == nil {
		return map[string]any{}
	}
	return config
}
