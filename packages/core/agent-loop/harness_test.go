// Go test harness for the agent-loop specs (DSH tests/mock-adapter.ts and the
// per-spec `harness()` helpers): the real llm, session, projection,
// system-prompt, tools, native root, agents and agent-loop services, with a
// scripted fake adapter registered through packages/llm/llm.

package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// --- scripted responses (DSH mock-adapter.ts) ---

func textResponse(text string) []llm.StreamChunk {
	chunks := []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockText)}
	for _, r := range text {
		chunks = append(chunks, llm.TextDeltaChunk(0, string(r)))
	}
	return append(chunks,
		llm.BlockEndChunk(0, llm.TextBlock(text)),
		llm.UsageChunk(llm.TokenUsage{InputTokens: 10, OutputTokens: len([]rune(text))}),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
	)
}

func maxTokensResponse(text string) []llm.StreamChunk {
	chunks := textResponse(text)
	chunks[len(chunks)-1] = llm.FinishChunk(llm.FinishReason{Kind: llm.FinishMaxTokens}, nil)
	return chunks
}

func toolCallResponse(callID, name string, args any, text string) []llm.StreamChunk {
	encoded, _ := json.Marshal(args)
	arguments := string(encoded)
	var chunks []llm.StreamChunk
	index := 0
	if text != "" {
		chunks = append(chunks, llm.BlockStartChunk(index, llm.BlockText), llm.TextDeltaChunk(index, text), llm.BlockEndChunk(index, llm.TextBlock(text)))
		index++
	}
	id := llm.ToolCallID(callID)
	split := min(5, len(arguments))
	return append(chunks,
		llm.BlockStartChunk(index, llm.BlockToolCall),
		llm.ToolCallDeltaChunk(index, id, &name, arguments[:split]),
		llm.ToolCallDeltaChunk(index, id, nil, arguments[split:]),
		llm.BlockEndChunk(index, llm.ToolCallBlock(id, name, arguments)),
		llm.UsageChunk(llm.TokenUsage{InputTokens: 10, OutputTokens: 5}),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
	)
}

func errorResponse(code, message string) []llm.StreamChunk {
	return []llm.StreamChunk{llm.FinishChunk(llm.FinishReason{Kind: llm.FinishError, Failure: &llm.LlmFailure{Message: message, Code: code}}, nil)}
}

// scriptEntry is one model call: fixed chunks, chunks computed from the
// request, or a hang that streams `hangAfter` (default one partial text
// block) and waits until the signal aborts.
type scriptEntry struct {
	chunks    []llm.StreamChunk
	compute   func(options *llm.GenerateOptions) []llm.StreamChunk
	hang      bool
	hangAfter []llm.StreamChunk
	// abortDelay keeps a hang entry streaming-visible for a while after its
	// signal aborts (DSH 'hang-slow': a slow abort convergence).
	abortDelay time.Duration
	// failAfter yields the entry's chunks and then fails the stream (DSH
	// `llm/stream` middleware throwing after a chunk).
	failAfter error
}

func chunksEntry(chunks []llm.StreamChunk) scriptEntry { return scriptEntry{chunks: chunks} }

func hangEntry() scriptEntry {
	return scriptEntry{hang: true, hangAfter: []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockText), llm.TextDeltaChunk(0, "partial")}}
}

// mockAdapter is the scripted adapter: each model call consumes the next
// entry and every request is recorded.
type mockAdapter struct {
	mu               sync.Mutex
	script           []scriptEntry
	requests         []*llm.GenerateOptions
	defaultMaxTokens *int
	reasoning        *llm.LlmModelReasoningInfo
	// contextWindows advertises a per-model context capacity (DSH's
	// capacity-adapting MockAdapter subclass).
	contextWindows map[string]int
	// systemPromptUpdate and toolUpdate are the route capabilities the adapter
	// reports (DSH MockAdapter's mutable `systemPromptUpdate`/`toolUpdate`).
	systemPromptUpdate string
	toolUpdate         string
	// resolveHook runs at the start of every ResolveModel call (DSH specs
	// that spy on `resolveModel`).
	resolveHook func()
	// resolveCalls counts ResolveModel calls.
	resolveCalls int
	streaming    chan struct{}
}

func newMockAdapter(entries ...scriptEntry) *mockAdapter {
	return &mockAdapter{script: entries, streaming: make(chan struct{}, 64)}
}

func (a *mockAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	a.mu.Lock()
	a.resolveCalls++
	hook := a.resolveHook
	a.mu.Unlock()
	if hook != nil {
		hook()
	}
	info := llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{Provider: provider, ID: model, Name: model}}
	info.DefaultMaxTokens = a.defaultMaxTokens
	info.Reasoning = a.reasoning
	if window, ok := a.contextWindows[model]; ok {
		info.Context = &llm.LlmModelContext{ContextWindow: window}
	}
	a.mu.Lock()
	info.SystemPromptUpdate = a.systemPromptUpdate
	info.ToolUpdate = a.toolUpdate
	a.mu.Unlock()
	return info, nil
}

func (a *mockAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		a.mu.Lock()
		a.requests = append(a.requests, options)
		if len(a.script) == 0 {
			a.mu.Unlock()
			yield(llm.StreamChunk{}, errors.New("MockAdapter: script exhausted"))
			return
		}
		entry := a.script[0]
		a.script = a.script[1:]
		a.mu.Unlock()
		if entry.hang {
			for _, chunk := range entry.hangAfter {
				if !yield(chunk, nil) {
					return
				}
			}
			// Delivered chunks are pushed by the time yield returns.
			a.streaming <- struct{}{}
			if options.Signal != nil {
				<-options.Signal.Done()
			}
			if entry.abortDelay > 0 {
				time.Sleep(entry.abortDelay)
			}
			yield(llm.StreamChunk{}, errors.New("aborted"))
			return
		}
		a.streaming <- struct{}{}
		chunks := entry.chunks
		if entry.compute != nil {
			chunks = entry.compute(options)
		}
		for _, chunk := range chunks {
			if options.Signal != nil && options.Signal.Err() != nil {
				yield(llm.StreamChunk{}, errors.New("aborted"))
				return
			}
			if !yield(chunk, nil) {
				return
			}
		}
		if entry.failAfter != nil {
			yield(llm.StreamChunk{}, entry.failAfter)
		}
	}
}

func (a *mockAdapter) Requests() []*llm.GenerateOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*llm.GenerateOptions{}, a.requests...)
}

// --- harness ---

type harness struct {
	root    cordis.Context
	loop    *AgentLoop
	llm     *llm.LlmRuntime
	tools   *tools.ToolsService
	prompt  *systemprompt.SystemPrompt
	agents  *coreagent.AgentRegistry
	store   *session.SessionStore
	adapter *mockAdapter
}

type pluginEntry struct {
	plugin cordis.Plugin
	config cordis.Value
}

func mount(t *testing.T, root cordis.Context, entries ...pluginEntry) {
	t.Helper()
	for _, entry := range entries {
		fiber, err := root.Plugin(entry.plugin, entry.config)
		if err != nil {
			t.Fatalf("%s: %v", entry.plugin.Name(), err)
		}
		if fiber.State() != cordis.Active {
			t.Fatalf("%s: %v (%v)", entry.plugin.Name(), fiber.State(), fiber.Error())
		}
	}
}

func newHarness(t *testing.T, adapter *mockAdapter, loopConfig map[string]any, extra ...pluginEntry) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	return newHarnessOn(t, root, adapter, loopConfig, extra...)
}

func newHarnessOn(t *testing.T, root cordis.Context, adapter *mockAdapter, loopConfig map[string]any, extra ...pluginEntry) *harness {
	t.Helper()
	return newHarnessWithPromptConfig(t, root, adapter, loopConfig, nil, extra...)
}

// newHarnessWithPromptConfig is newHarnessOn with a system-prompt config
// (DSH passes `personaPrefix`/`toolOrder` to the real plugin).
func newHarnessWithPromptConfig(t *testing.T, root cordis.Context, adapter *mockAdapter, loopConfig map[string]any, promptConfig cordis.Value, extra ...pluginEntry) *harness {
	t.Helper()
	if loopConfig == nil {
		loopConfig = map[string]any{"agents": []any{}}
	}
	if _, ok := loopConfig["maxParallelToolCalls"]; !ok {
		loopConfig["maxParallelToolCalls"] = float64(DefaultMaxParallelToolCalls)
	}
	h := mountHarnessServices(t, root, promptConfig, extra...)
	h.adapter = adapter
	if adapter != nil {
		if _, err := h.llm.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
			t.Fatal(err)
		}
	}
	mount(t, root, pluginEntry{&Plugin{}, loopConfig})
	h.loop, _ = cordis.Get(root, Key)
	if h.loop == nil {
		t.Fatal("agentLoop service missing")
	}
	return h
}

// mountHarnessServices mounts the real services a loop harness runs on —
// llm, session, projection, system-prompt, tools, the native tool registry and
// the agent registry — without an adapter or the loop plugin itself. The
// admission and multi-route specs mount several adapters and the loop on top.
func mountHarnessServices(t *testing.T, root cordis.Context, promptConfig cordis.Value, extra ...pluginEntry) *harness {
	t.Helper()
	mount(t, root,
		pluginEntry{llm.Plugin{}, nil},
		pluginEntry{session.Plugin{}, nil},
		pluginEntry{sp.Plugin{}, nil},
		pluginEntry{&systemprompt.Plugin{}, promptConfig},
		pluginEntry{&tools.Plugin{}, nil},
		pluginEntry{toolregistrynative.Plugin{}, nil},
		pluginEntry{&coreagent.Plugin{}, nil},
	)
	mount(t, root, extra...)
	h := &harness{root: root}
	h.llm, _ = cordis.Get(root, llm.Key)
	h.tools, _ = cordis.Get(root, tools.Key)
	h.prompt, _ = cordis.Get(root, systemprompt.Key)
	h.agents, _ = cordis.Get(root, coreagent.Key)
	h.store, _ = cordis.Get(root, session.Key)
	return h
}

func (h *harness) create(t *testing.T, id string, options *coreagent.AgentOptions) *ReactLoopAgent {
	t.Helper()
	if options == nil {
		options = &coreagent.AgentOptions{Provider: "mock", Model: "mock"}
	}
	a, err := h.loop.Create(session.SessionID(id), options, nil)
	if err != nil {
		t.Fatal(err)
	}
	return a.(*ReactLoopAgent)
}

func userMessage(text string) llm.Message {
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser})
}

func send(t *testing.T, a coreagent.Agent, text string) llm.Message {
	t.Helper()
	message := userMessage(text)
	if err := a.Followup(message); err != nil {
		t.Fatal(err)
	}
	return message
}

func waitIdle(t *testing.T, a coreagent.Agent) {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := a.WhenIdle(c); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
}

func eventTypes(s *session.Session) []string {
	var types []string
	for _, event := range s.Events() {
		types = append(types, event.Type)
	}
	return types
}

func eventsOf(s *session.Session, eventType string) []session.SessionEvent {
	var out []session.SessionEvent
	for _, event := range s.Events() {
		if event.Type == eventType {
			out = append(out, event)
		}
	}
	return out
}

func decode[T any](t *testing.T, event session.SessionEvent) T {
	t.Helper()
	value, err := session.DecodeData[T](event)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func lastTurnEnd(t *testing.T, s *session.Session) session.TurnEndReason {
	t.Helper()
	ends := eventsOf(s, session.EventTurnEnd)
	if len(ends) == 0 {
		t.Fatalf("no turn/end in %v", eventTypes(s))
	}
	return decode[session.TurnEndData](t, ends[len(ends)-1]).Reason
}

func userTexts(t *testing.T, s *session.Session) []string {
	t.Helper()
	var texts []string
	for _, event := range eventsOf(s, session.EventUserMessage) {
		message := decode[llm.Message](t, event)
		for _, block := range message.Content {
			if block.Type == llm.BlockText {
				texts = append(texts, block.Text)
			}
		}
	}
	return texts
}

type echoArgs struct {
	Text string `json:"text"`
}

func echoTool(t *testing.T, name string, execute func(args echoArgs, exec *tools.ToolExecution) (string, error)) *tools.ToolDefinition {
	t.Helper()
	if execute == nil {
		execute = func(args echoArgs, _ *tools.ToolExecution) (string, error) { return "echo: " + args.Text, nil }
	}
	tool, err := tools.DefineTool(tools.DefineToolOptions[echoArgs, string]{
		Name:        name,
		Description: "echo back",
		Parameters:  tools.ParameterSchemaSpec{tools.Prop("text", tools.ValueSchemaSpec{Type: "string"})},
		Output: tools.DefineToolOutput[echoArgs, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ echoArgs, value string) []llm.ContentBlock { return []llm.ContentBlock{llm.TextBlock(value)} },
		},
		Execute: execute,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tool
}
