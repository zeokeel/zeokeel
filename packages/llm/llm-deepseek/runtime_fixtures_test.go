// Port of DSH packages/llm/llm-deepseek/tests/fixtures/*.ts: the conversation
// and response samples DSH's runtime snapshots replay through the Messages
// serialization. Each fixture is one composed session — the production agent
// loop, the official route, and a Messages stand-in — whose recorded request
// bodies carry the samples the fixture asserts on.
//
// `history.ts` and `input-history.ts` exercise request conversion only, so one
// `success` behavior of packages/test-support/llm-mock-server answers them.
// `deferred-tools.ts` replays four tool calls with a different tool name each
// turn, which the shared mock server cannot script (it carries one tool name per
// instance, as DSH's does), so those response samples live in
// `testdata/fixtures/deferred-tools/*.sse` and are served in order by a
// recording stand-in.

package llmdeepseek_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	llmdeepseek "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek"
	llmdeepseekapikey "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek-api-key"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	llmmockserver "github.com/zeokeel/zeokeel/packages/test-support/llm-mock-server"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

// snapshotSession is one composed runtime snapshot: the agent loop over the
// official route and its Messages stand-in.
type snapshotSession struct {
	root    cordis.Context
	harness *agentlooptestkit.Harness
	runtime *llm.LlmRuntime
	tools   *tools.ToolsService
}

// bootSnapshot mounts the standard services, the official route over baseURL,
// and the production AgentLoop.
func bootSnapshot(t *testing.T, baseURL string) *snapshotSession {
	t.Helper()
	t.Setenv(homepaths.DshHomeEnv, t.TempDir())
	t.Setenv("DEEPSEEK_API_KEY", "fixture-key")
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, nil); err != nil {
		t.Fatal(err)
	}
	mountRow(t, root, deepseekauth.Plugin{}, nil)
	mountRow(t, root, llmdeepseekapikey.Plugin{}, map[string]any{"baseURL": baseURL})
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	runtime, _ := cordis.Get(root, llm.Key)
	toolService, _ := cordis.Get(root, tools.Key)
	if runtime == nil || toolService == nil {
		t.Fatal("the llm and tools services are missing")
	}
	return &snapshotSession{root: root, harness: harness, runtime: runtime, tools: toolService}
}

// startFixtureMock starts the shared mock server for a fixture whose response
// samples are one uniform behavior sequence.
func startFixtureMock(t *testing.T, sequence []string, options llmmockserver.Options) *llmmockserver.Server {
	t.Helper()
	options.APIKey = "fixture-key"
	options.Sequence = sequence
	server, err := llmmockserver.Start(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	return server
}

// settledRequests waits until the mock recorded want requests and every one
// reached a terminal outcome: the recorder settles just after the client saw
// the final chunk.
func settledRequests(t *testing.T, server *llmmockserver.Server, want int) []llmmockserver.RequestRecord {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		records := server.Requests()
		settled := len(records) == want
		for _, record := range records {
			if record.Outcome == "" {
				settled = false
			}
		}
		if settled {
			return records
		}
		if time.Now().After(deadline) {
			t.Fatalf("requests = %+v (want %d settled)", records, want)
		}
		time.Sleep(time.Millisecond)
	}
}

// bodyOf decodes one recorded request body.
func bodyOf(t *testing.T, record llmmockserver.RequestRecord) map[string]any {
	t.Helper()
	body, ok := record.Body.(map[string]any)
	if !ok {
		t.Fatalf("request body = %#v", record.Body)
	}
	return body
}

// scriptedMessages serves one SSE sample per request in order and records every
// request body. It stands in for DSH's per-turn mock behaviors when a fixture
// needs a different tool name each turn.
type scriptedMessages struct {
	server *httptest.Server
	mu     sync.Mutex
	bodies []map[string]any
}

// startScriptedMessages starts the stand-in over the response samples, in order.
func startScriptedMessages(t *testing.T, samples []string) *scriptedMessages {
	t.Helper()
	scripted := &scriptedMessages{}
	scripted.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		var decoded map[string]any
		_ = json.Unmarshal(body, &decoded)
		scripted.mu.Lock()
		index := len(scripted.bodies)
		scripted.bodies = append(scripted.bodies, decoded)
		scripted.mu.Unlock()
		if index >= len(samples) {
			http.Error(w, `{"error":{"type":"mock_error","message":"fixture script exhausted"}}`, http.StatusInternalServerError)
			return
		}
		w.Header().Set("content-type", "text/event-stream")
		_, _ = io.WriteString(w, samples[index])
	}))
	t.Cleanup(scripted.server.Close)
	return scripted
}

func (s *scriptedMessages) URL() string { return s.server.URL }

func (s *scriptedMessages) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.bodies)
}

func (s *scriptedMessages) body(index int) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if index >= len(s.bodies) {
		return nil
	}
	return s.bodies[index]
}

// waitForRequests waits until the stand-in recorded want requests.
func (s *scriptedMessages) waitForRequests(t *testing.T, want int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for s.count() < want {
		if time.Now().After(deadline) {
			t.Fatalf("requests = %d (want %d)", s.count(), want)
		}
		time.Sleep(time.Millisecond)
	}
}

// sample reads one response sample of the fixture directory.
func sample(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "fixtures", "deferred-tools", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// wireMessages lists the messages of one recorded request body.
func wireMessages(t *testing.T, body map[string]any) []any {
	t.Helper()
	listed, _ := body["messages"].([]any)
	return listed
}

// toolNames lists the wire tool declarations of one recorded request body.
func toolNames(t *testing.T, body map[string]any) []string {
	t.Helper()
	declared, _ := body["tools"].([]any)
	names := make([]string, 0, len(declared))
	for _, entry := range declared {
		row, _ := entry.(map[string]any)
		if name, ok := row["name"].(string); ok {
			names = append(names, name)
		}
	}
	return names
}

// deferredTools lists the wire tool names declared with `defer_loading: true`.
func deferredTools(t *testing.T, body map[string]any) []string {
	t.Helper()
	declared, _ := body["tools"].([]any)
	names := []string{}
	for _, entry := range declared {
		row, _ := entry.(map[string]any)
		if deferred, _ := row["defer_loading"].(bool); deferred {
			if name, ok := row["name"].(string); ok {
				names = append(names, name)
			}
		}
	}
	return names
}

// systemMessages lists the `system`-role messages of one recorded request body.
func systemMessages(t *testing.T, body map[string]any) []any {
	t.Helper()
	system := []any{}
	for _, entry := range wireMessages(t, body) {
		row, _ := entry.(map[string]any)
		if row["role"] == "system" {
			system = append(system, row)
		}
	}
	return system
}

// mustJSON renders one JSON-shaped value compactly.
func mustJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestFixtureMessagesAllDeferredToolsSnapshot pins DSH's
// `messages-all-deferred-tools-snapshot`: a deferred-only declaration reaches
// the provider with `defer_loading: true`, unchanged by the projection, and no
// tool-update message.
func TestFixtureMessagesAllDeferredToolsSnapshot(t *testing.T) {
	server := startFixtureMock(t, []string{"success"}, llmmockserver.Options{SuccessText: "done"})
	snapshot := bootSnapshot(t, server.BaseURL)
	if _, err := coreagent.OnCreated(snapshot.root, func(_ context.Context, payload coreagent.CreatedPayload) error {
		agent := payload.Agent
		if _, err := snapshot.tools.Restrict(agent.Ctx(), tools.ToolRestriction{Allow: []string{}}); err != nil {
			return err
		}
		definition, err := tooltestkit.DefineContentToolFixture(tooltestkit.ContentToolFixtureOptions[map[string]any]{
			Name: "snapshot_pending", Description: "Wait for activation.", Parameters: tools.ParameterSchemaSpec{},
			DeferLoading: true,
			Execute: func(map[string]any, *tools.ToolExecution) ([]llm.ContentBlock, error) {
				return nil, errors.New("An unactivated tool must not be called")
			},
		})
		if err != nil {
			return err
		}
		_, err = snapshot.tools.Register(agent.Ctx(), definition)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// The fixture asserts the projection before the request leaves: it must be
	// the caller's declarations, unchanged.
	unchanged := false
	if _, err := snapshot.root.OnWaterfall(llm.EventStream, func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value {
		options, _ := args[0].(*llm.GenerateOptions)
		projected := llm.ProjectToolUpdates(options.Messages, options.Tools, llm.ToolUpdateAdditionOnly, options.ToolHistory)
		unchanged = mustJSON(t, projected.Tools) == mustJSON(t, options.Tools)
		return next.Next()
	}); err != nil {
		t.Fatal(err)
	}
	agent := createAgent(t, snapshot.harness, "all-deferred-tools", officialProvider, "deepseek-flash")
	followup(t, agent, "hello")
	whenIdle(t, agent)
	records := settledRequests(t, server, 1)
	if !unchanged {
		t.Fatal("the addition-only projection changed the declarations")
	}
	body := bodyOf(t, records[0])
	if names := toolNames(t, body); len(names) != 1 || names[0] != "snapshot_pending" {
		t.Fatalf("wire tools = %v", names)
	}
	if deferred := deferredTools(t, body); len(deferred) != 1 || deferred[0] != "snapshot_pending" {
		t.Fatalf("defer_loading tools = %v", deferred)
	}
	if system := systemMessages(t, body); len(system) != 0 {
		t.Fatalf("tool-update messages = %v", system)
	}
}

// TestFixtureMessagesDeferredToolsSnapshot pins DSH's
// `messages-deferred-tools-snapshot`: additions to an empty tool set, then the
// replacements after them, one `tool_addition` message per deferred activation.
func TestFixtureMessagesDeferredToolsSnapshot(t *testing.T) {
	scripted := startScriptedMessages(t, []string{
		sample(t, "initial.sse"),
		sample(t, "ping.sse"),
		sample(t, "later.sse"),
		sample(t, "final.sse"),
		sample(t, "done.sse"),
	})
	snapshot := bootSnapshot(t, scripted.URL())
	// registered tracks the tool each turn removes and replaces, as the
	// fixture's nested `remove*` disposers do.
	var (
		mu          sync.Mutex
		started     bool
		projections []string
	)
	register := func(agent coreagent.Agent, name, description string, execute func() ([]llm.ContentBlock, error)) func() {
		definition, err := tooltestkit.DefineContentToolFixture(tooltestkit.ContentToolFixtureOptions[map[string]any]{
			Name: name, Description: description, Parameters: tools.ParameterSchemaSpec{},
			Execute: func(map[string]any, *tools.ToolExecution) ([]llm.ContentBlock, error) { return execute() },
		})
		if err != nil {
			t.Error(err)
			return func() {}
		}
		disposer, err := snapshot.tools.Register(agent.Ctx(), definition)
		if err != nil {
			t.Error(err)
			return func() {}
		}
		return func() {
			if disposer != nil {
				disposer.Dispose()
			}
		}
	}
	if _, err := coreagent.OnCreated(snapshot.root, func(_ context.Context, payload coreagent.CreatedPayload) error {
		_, err := snapshot.tools.Restrict(payload.Agent.Ctx(), tools.ToolRestriction{Allow: []string{}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// The fixture replays its whole conversation from one turn-stopping hook:
	// the prompt and the first tool arrive as the opening turn ends.
	if _, err := coreagent.OnTurnStopping(snapshot.root, func(_ context.Context, payload coreagent.TurnStoppingPayload) error {
		mu.Lock()
		if started {
			mu.Unlock()
			return nil
		}
		started = true
		mu.Unlock()
		agent := payload.Agent
		if err := agent.Send(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(
			"Call snapshot_initial, snapshot_ping, and snapshot_later, then reply DONE.")},
			llm.MessageSource{Kind: llm.SourceUser}), coreagent.NextStep, false); err != nil {
			return err
		}
		var removeInitial func()
		removeInitial = register(agent, "snapshot_initial", "Make snapshot_ping available.", func() ([]llm.ContentBlock, error) {
			removeInitial()
			var removePing func()
			// The fixture keeps the ping replacement registered: only the
			// initial and later tools remove themselves.
			removePing = register(agent, "snapshot_ping", "Return pong once.", func() ([]llm.ContentBlock, error) {
				var removeLater func()
				removeLater = register(agent, "snapshot_later", "Return later.", func() ([]llm.ContentBlock, error) {
					removeLater()
					register(agent, "snapshot_final", "Return final.", func() ([]llm.ContentBlock, error) {
						return []llm.ContentBlock{llm.TextBlock("final")}, nil
					})
					return []llm.ContentBlock{llm.TextBlock("later")}, nil
				})
				return []llm.ContentBlock{llm.TextBlock("pong")}, nil
			})
			_ = removePing
			return []llm.ContentBlock{llm.TextBlock("snapshot_ping is available.")}, nil
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Every request must carry the projection unchanged: what the fixture
	// serializes is what the provider sees.
	if _, err := snapshot.root.OnWaterfall(llm.EventStream, func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value {
		options, _ := args[0].(*llm.GenerateOptions)
		projected := llm.ProjectToolUpdates(options.Messages, options.Tools, llm.ToolUpdateAdditionOnly, options.ToolHistory)
		if projected.Tools == nil {
			t.Error("the projection dropped the declarations")
			return next.Next()
		}
		withTools := *options
		withTools.Tools = projected.Tools
		serialized, err := llmdeepseek.Serialize(&withTools, fixtureConnection(t), projected.Messages, nil, nil, nil, nil)
		if err != nil {
			t.Error(err)
			return next.Next()
		}
		declared := make([]string, 0, len(serialized.Tools))
		for _, tool := range serialized.Tools {
			entry := tool.Name
			if tool.DeferLoading {
				entry += "(deferred)"
			}
			declared = append(declared, entry)
		}
		mu.Lock()
		projections = append(projections, strings.Join(declared, ","))
		mu.Unlock()
		return next.Next()
	}); err != nil {
		t.Fatal(err)
	}
	agent := createAgent(t, snapshot.harness, "deferred-tools", officialProvider, "deepseek-flash")
	followup(t, agent, "hello")
	whenIdle(t, agent)
	scripted.waitForRequests(t, 5)

	// Request 0: an empty tool set.
	if names := toolNames(t, scripted.body(0)); len(names) != 0 {
		t.Fatalf("request 0 tools = %v", names)
	}
	// Request 1: the first addition, before any update message.
	if names := toolNames(t, scripted.body(1)); len(names) != 1 || names[0] != "snapshot_initial" {
		t.Fatalf("request 1 tools = %v", names)
	}
	if system := systemMessages(t, scripted.body(1)); len(system) != 0 {
		t.Fatalf("request 1 tool-update messages = %v", system)
	}
	// Request 2: the replacement after the initial tool removed itself.
	if names := toolNames(t, scripted.body(2)); len(names) != 1 || names[0] != "snapshot_ping" {
		t.Fatalf("request 2 tools = %v", names)
	}
	if system := systemMessages(t, scripted.body(2)); len(system) != 0 {
		t.Fatalf("request 2 tool-update messages = %v", system)
	}
	// Request 3: the deferred addition, announced by one tool_addition message.
	if names := toolNames(t, scripted.body(3)); len(names) != 2 || names[0] != "snapshot_ping" || names[1] != "snapshot_later" {
		t.Fatalf("request 3 tools = %v", names)
	}
	if deferred := deferredTools(t, scripted.body(3)); len(deferred) != 1 || deferred[0] != "snapshot_later" {
		t.Fatalf("request 3 defer_loading tools = %v", deferred)
	}
	system := systemMessages(t, scripted.body(3))
	if len(system) != 1 {
		t.Fatalf("request 3 tool-update messages = %v", system)
	}
	// Exactly one `tool_addition` block naming the deferred tool, and nothing
	// else: the recorded sample decodes into a map, so the message is compared
	// structurally.
	update, _ := system[0].(map[string]any)
	blocks, _ := update["content"].([]any)
	if update["role"] != "system" || len(blocks) != 1 {
		t.Fatalf("request 3 tool-update message = %s", mustJSON(t, system[0]))
	}
	addition, _ := blocks[0].(map[string]any)
	reference, _ := addition["tool"].(map[string]any)
	if addition["type"] != "tool_addition" || reference["type"] != "tool_reference" || reference["name"] != "snapshot_later" {
		t.Fatalf("request 3 tool-update message = %s", mustJSON(t, system[0]))
	}
	// Request 4: the final replacement, activated immediately.
	if names := toolNames(t, scripted.body(4)); len(names) != 2 || names[0] != "snapshot_ping" || names[1] != "snapshot_final" {
		t.Fatalf("request 4 tools = %v", names)
	}
	if system := systemMessages(t, scripted.body(4)); len(system) != 0 {
		t.Fatalf("request 4 tool-update messages = %v", system)
	}
	// No sixth request: the turn ends on the DONE reply.
	if count := scripted.count(); count != 5 {
		t.Fatalf("requests = %d", count)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"", "snapshot_initial", "snapshot_ping", "snapshot_ping,snapshot_later(deferred)", "snapshot_ping,snapshot_final"}
	if strings.Join(projections, "|") != strings.Join(want, "|") {
		t.Fatalf("projections = %v, want %v", projections, want)
	}
}

// fixtureConnection is the adapter connection the fixtures serialize with.
func fixtureConnection(t *testing.T) *llmdeepseek.DeepSeekConnectionOptions {
	t.Helper()
	connection, err := llmdeepseek.ResolveAdapterOptions(llmdeepseek.Options{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return connection
}

// TestFixtureMessagesHistorySnapshot pins DSH's `messages-history-snapshot`:
// a history recorded from another protocol replays without an empty text block.
func TestFixtureMessagesHistorySnapshot(t *testing.T) {
	server := startFixtureMock(t, []string{"success"}, llmmockserver.Options{SuccessText: "recorded answer"})
	snapshot := bootSnapshot(t, server.BaseURL)
	history := recordedHistory()
	serialized, err := llmdeepseek.Serialize(&llm.GenerateOptions{Provider: officialProvider, Model: "deepseek-flash", Messages: history},
		fixtureConnection(t), history, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range serialized.Messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockText && block.Text == "" {
				t.Fatalf("messages history contains an empty text block: %s", mustJSON(t, message))
			}
		}
	}
	finish := assemble(t, snapshot.runtime, &llm.GenerateOptions{Provider: officialProvider,
		Model: "deepseek-flash", Messages: history})
	if finish.Kind != llm.FinishStop {
		t.Fatalf("finish = %+v", finish)
	}
	records := settledRequests(t, server, 1)
	body := bodyOf(t, records[0])
	listed := wireMessages(t, body)
	if len(listed) != len(serialized.Messages) {
		t.Fatalf("wire messages = %d, serialized = %d", len(listed), len(serialized.Messages))
	}
	for _, entry := range listed {
		row, _ := entry.(map[string]any)
		content, _ := row["content"].([]any)
		for _, item := range content {
			block, _ := item.(map[string]any)
			if block["type"] == "text" && block["text"] == "" {
				t.Fatalf("the wire body carries an empty text block: %s", mustJSON(t, row))
			}
		}
	}
}

// TestFixtureMessagesInputHistorySnapshot pins DSH's
// `messages-input-history-snapshot`: a persisted user input carrying
// assistant-only content keeps its text notice and drops the blocks the
// provider cannot read.
func TestFixtureMessagesInputHistorySnapshot(t *testing.T) {
	server := startFixtureMock(t, []string{"success"}, llmmockserver.Options{SuccessText: "done"})
	snapshot := bootSnapshot(t, server.BaseURL)
	const sourceKind = "plugin:messages-input-history-snapshot"
	if _, err := coreagent.OnPreStepPrepend(snapshot.root, func(_ context.Context, payload coreagent.PreStepPayload,
		next func() (coreagent.PreStepDecision, error),
	) (coreagent.PreStepDecision, error) {
		decision, err := next()
		if err != nil || decision.Kind != coreagent.DecisionEnter {
			return decision, err
		}
		source := llm.MessageSource{Kind: sourceKind}
		decision.Messages = append(decision.Messages,
			llm.CreateUserMessage([]llm.ContentBlock{
				llm.TextBlock("Background subagent finished. Its closing message: Saved child answer."),
				llm.ReasoningBlock("unforwarded-child-thought"),
				llm.ToolCallBlock(llm.ToolCallID("unforwarded-child-call"), "bash", "{}"),
			}, source),
			llm.CreateUserMessage([]llm.ContentBlock{llm.ReasoningBlock("unforwarded-empty-notice")}, source))
		return decision, nil
	}); err != nil {
		t.Fatal(err)
	}
	agent := createAgent(t, snapshot.harness, "input-history", officialProvider, "deepseek-flash")
	followup(t, agent, "hello")
	whenIdle(t, agent)
	records := settledRequests(t, server, 1)
	body := bodyOf(t, records[0])
	payload := mustJSON(t, body["messages"])
	if !strings.Contains(payload, "Saved child answer.") {
		t.Fatalf("the notice text was dropped: %s", payload)
	}
	if strings.Contains(payload, "unforwarded-") {
		t.Fatalf("an assistant-only block reached the provider: %s", payload)
	}
	for _, entry := range wireMessages(t, body) {
		row, _ := entry.(map[string]any)
		content, _ := row["content"].([]any)
		if len(content) == 0 {
			t.Fatalf("an empty message reached the provider: %s", mustJSON(t, row))
		}
	}
}

// recordedHistory is the conversation sample recorded from another protocol:
// reasoning beside an empty text, a tool call and its result.
func recordedHistory() []llm.Message {
	model := llm.AssistantProviderMetadata{Provider: officialProvider, Model: "deepseek-flash"}
	call := llm.ToolCallID("recorded-call")
	return []llm.Message{
		llm.CreateSystemMessage("Recorded system prompt."),
		llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("read the file")}, llm.MessageSource{Kind: llm.SourceUser}),
		llm.CreateAssistantMessage([]llm.ContentBlock{
			llm.ReasoningBlock("the other protocol recorded this thought"),
			llm.TextBlock(""),
			llm.ToolCallBlock(call, "read", `{"path":"a.txt"}`),
		}, model),
		llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: call,
			Content: []llm.ContentBlock{llm.TextBlock("file body")}}),
		llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock("")}, model),
		llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("thanks")}, llm.MessageSource{Kind: llm.SourceUser}),
	}
}
