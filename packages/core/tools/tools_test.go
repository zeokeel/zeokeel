// Port of the DSH packages/core/tools/tests/*.spec.ts cases for the tools
// service, registry composition, the execution pipeline, and batching that
// have a Go counterpart.

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

type harness struct {
	root   cordis.Context
	svc    *ToolsService
	prompt *systemprompt.SystemPrompt
	store  *session.SessionStore
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, plugin := range []struct {
		p cordis.Plugin
		c cordis.Value
	}{
		{session.Plugin{}, nil},
		{sp.Plugin{}, nil},
		{&systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false}},
		{&Plugin{}, nil},
	} {
		fiber, err := root.Plugin(plugin.p, plugin.c)
		if err != nil {
			t.Fatalf("%s: %v", plugin.p.Name(), err)
		}
		if fiber.State() != cordis.Active {
			t.Fatalf("%s: %v", plugin.p.Name(), fiber.Error())
		}
	}
	svc, ok := cordis.Get(root, Key)
	if !ok {
		t.Fatal("tools service missing")
	}
	prompt, _ := cordis.Get(root, systemprompt.Key)
	store, _ := cordis.Get(root, session.Key)
	return &harness{root: root, svc: svc, prompt: prompt, store: store}
}

func (h *harness) native(t *testing.T) *NativeToolRegistry {
	t.Helper()
	registry := NewNativeToolRegistry("")
	if _, err := h.svc.SetRoot(h.root, registry); err != nil {
		t.Fatal(err)
	}
	return registry
}

func (h *harness) agent(t *testing.T, id string) (*agenttest.Stub, cordis.Context) {
	t.Helper()
	s, err := h.store.Create(h.root, session.SessionID(id), nil)
	if err != nil {
		t.Fatal(err)
	}
	stub := agenttest.WithSession(h.root, s)
	scoped, err := scope.CreateScope(h.root, stub, nil)
	if err != nil {
		t.Fatal(err)
	}
	return stub, scoped.Ctx
}

type echoArgs struct {
	Text string `json:"text"`
}

type echoValue struct {
	Echo string `json:"echo"`
}

func echoTool(t *testing.T, name string, execute func(args echoArgs, exec *ToolExecution) (echoValue, error)) *ToolDefinition {
	t.Helper()
	if execute == nil {
		execute = func(args echoArgs, _ *ToolExecution) (echoValue, error) { return echoValue{Echo: args.Text}, nil }
	}
	tool, err := DefineTool(DefineToolOptions[echoArgs, echoValue]{
		Name:        name,
		Description: "Echo " + name,
		Parameters:  ParameterSchemaSpec{Prop("text", ValueSchemaSpec{Type: "string", Description: "text"})},
		Output: DefineToolOutput[echoArgs, echoValue]{
			Schema: ValueSchemaSpec{Type: "object", AdditionalProperties: Bool(false), Properties: ParameterSchemaSpec{Prop("echo", ValueSchemaSpec{Type: "string"})}},
			Render: func(_ echoArgs, value echoValue) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(name + ":" + value.Echo)}
			},
		},
		IsConcurrencySafe: func(echoArgs) bool { return true },
		Execute:           execute,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tool
}

func must[T any](t *testing.T, value T, err error) T {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func check[T any](value T, err error) func(*testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		return must(t, value, err)
	}
}

func call(id, name, args string) llm.ContentBlock {
	return llm.ContentBlock{Type: "tool-call", ID: llm.ToolCallID(id), Name: name, Arguments: args}
}

func text(result ToolExecutionResult) string {
	var parts []string
	for _, block := range result.Content {
		parts = append(parts, block.Text)
	}
	return strings.Join(parts, "")
}

func (h *harness) run(t *testing.T, input ToolBatchInput) ToolBatchResult {
	t.Helper()
	if input.Signal == nil {
		input.Signal = context.Background()
	}
	return check(h.svc.Execute(input))(t)
}

func (h *harness) one(t *testing.T, a *agenttest.Stub, name, args string) ToolExecutionResult {
	t.Helper()
	input := ToolBatchInput{Calls: []llm.ContentBlock{call("c1", name, args)}}
	if a != nil {
		input.Agent = a
	}
	result := h.run(t, input)
	if len(result.Results) != 1 {
		t.Fatalf("results: %+v", result.Results)
	}
	return result.Results[0].Result
}

func names(definitions []*ToolDefinition) []string {
	out := []string{}
	for _, definition := range definitions {
		out = append(out, definition.Name)
	}
	return out
}

func errorCode(result ToolExecutionResult) string {
	if result.Error == nil || result.Error.Info == nil {
		return ""
	}
	return result.Error.Info.Code
}

func TestRegisterDisposeAndDuplicateNames(t *testing.T) {
	h := newHarness(t)
	h.native(t)
	tool := echoTool(t, "echo", nil)
	disposer := check(h.svc.Register(h.root, tool))(t)
	if got := check(h.svc.Get("echo", nil))(t); got != tool {
		t.Fatal("registered tool not visible")
	}
	if _, err := h.svc.Register(h.root, echoTool(t, "echo", nil)); err == nil {
		t.Fatal("duplicate accepted")
	}
	if _, err := h.svc.Register(h.root, echoTool(t, RunCodeName, nil)); err == nil {
		t.Fatal("reserved run_code accepted")
	}
	disposer.Dispose()
	if got := check(h.svc.Get("echo", nil))(t); got != nil {
		t.Fatal("disposed tool still visible")
	}
}

func TestChangeEventsFollowRegistration(t *testing.T) {
	h := newHarness(t)
	h.native(t)
	var changes atomic.Int32
	check(OnChange(h.root, func() { changes.Add(1) }))(t)
	disposer := check(h.svc.Register(h.root, echoTool(t, "echo", nil)))(t)
	disposer.Dispose()
	if changes.Load() < 2 {
		t.Fatalf("changes: %d", changes.Load())
	}
}

func TestScopedRegistrationsShadowAndRestrict(t *testing.T) {
	h := newHarness(t)
	h.native(t)
	global := echoTool(t, "echo", nil)
	check(h.svc.Register(h.root, global))(t)
	check(h.svc.Register(h.root, echoTool(t, "other", nil)))(t)
	a, actx := h.agent(t, "a")
	b, _ := h.agent(t, "b")
	local := echoTool(t, "echo", nil)
	check(h.svc.Register(actx, local))(t)
	if check(h.svc.Get("echo", a))(t) != local || check(h.svc.Get("echo", b))(t) != global || check(h.svc.Get("echo", nil))(t) != global {
		t.Fatal("nearer scope must shadow")
	}
	restriction := check(h.svc.Restrict(actx, ToolRestriction{Deny: []string{"other"}}))(t)
	if got := names(check(h.svc.GetAll(a))(t)); !reflect.DeepEqual(got, []string{"echo"}) {
		t.Fatal(got)
	}
	if got := names(check(h.svc.GetAll(b))(t)); !slices.Contains(got, "other") {
		t.Fatal(got)
	}
	restriction.Dispose()
	if got := names(check(h.svc.GetAll(a))(t)); !slices.Contains(got, "other") {
		t.Fatal(got)
	}
}

type staticSource struct{ tools []*ToolDefinition }

func (s *staticSource) Get(name string, _ scope.ScopeKey) (*ToolDefinition, error) {
	for _, tool := range s.tools {
		if tool.Name == name {
			return tool, nil
		}
	}
	return nil, nil
}

func (s *staticSource) GetAll(scope.ScopeKey) ([]*ToolDefinition, error) { return s.tools, nil }

func TestIncludeReadsSourcesAndRejectsAmbiguity(t *testing.T) {
	h := newHarness(t)
	h.native(t)
	included := echoTool(t, "from_source", nil)
	source := &staticSource{tools: []*ToolDefinition{included}}
	disposer := check(h.svc.Include(h.root, source))(t)
	if check(h.svc.Get("from_source", nil))(t) != included {
		t.Fatal("included tool missing")
	}
	if _, err := h.svc.Register(h.root, echoTool(t, "from_source", nil)); err == nil {
		t.Fatal("ambiguous registration accepted")
	}
	disposer.Dispose()
	if check(h.svc.Get("from_source", nil))(t) != nil {
		t.Fatal("inclusion outlived its disposer")
	}
}

func TestRootUnavailableFailsLookupsAndExecution(t *testing.T) {
	h := newHarness(t)
	if _, err := h.svc.GetAll(nil); err == nil {
		t.Fatal("expected unavailable root")
	}
	if _, err := h.svc.Execute(ToolBatchInput{Signal: context.Background()}); err == nil {
		t.Fatal("expected unavailable root")
	}
	if _, err := h.prompt.Assemble(context.Background(), &systemprompt.AssembleContext{}); err == nil {
		t.Fatal("prompt assembly must fail without a root")
	}
}

type reentrantRoot struct {
	*NativeToolRegistry
	svc *ToolsService
}

func (r *reentrantRoot) GetAll(viewing scope.ScopeKey) ([]*ToolDefinition, error) {
	return r.svc.GetAll(viewing)
}

func TestRootReadingToolsIsRejected(t *testing.T) {
	h := newHarness(t)
	if _, err := h.svc.SetRoot(h.root, &reentrantRoot{NativeToolRegistry: NewNativeToolRegistry(""), svc: h.svc}); err == nil {
		if _, err := h.svc.GetAll(nil); err == nil {
			t.Fatal("re-entrant root read accepted")
		}
	} else if !strings.Contains(err.Error(), "must not include or read ctx.tools") {
		t.Fatal(err)
	}
}

func TestInclusionCycleIsRejected(t *testing.T) {
	h := newHarness(t)
	h.native(t)
	if _, err := h.svc.Include(h.root, h.svc); err == nil {
		t.Fatal("self inclusion accepted")
	}
}

func TestAgentToolRegistryFiltersPerAgent(t *testing.T) {
	h := newHarness(t)
	h.native(t)
	registry := NewAgentToolRegistry()
	check(registry.Register(echoTool(t, "a1", nil)))(t)
	check(registry.Register(echoTool(t, "a2", nil)))(t)
	check(h.svc.Include(h.root, registry))(t)
	a, _ := h.agent(t, "a")
	b, _ := h.agent(t, "b")
	if err := registry.Set(a, []string{"missing"}); err == nil {
		t.Fatal("unregistered name accepted")
	}
	if err := registry.Set(a, []string{"a2"}); err != nil {
		t.Fatal(err)
	}
	if got := names(check(h.svc.GetAll(a))(t)); !reflect.DeepEqual(got, []string{"a2"}) {
		t.Fatal(got)
	}
	if got := names(check(h.svc.GetAll(b))(t)); len(got) != 0 {
		t.Fatal(got)
	}
	if got := names(check(h.svc.GetAll(nil))(t)); !reflect.DeepEqual(got, []string{"a1", "a2"}) {
		t.Fatal(got)
	}
	registry.Forget(a)
	if got := names(check(h.svc.GetAll(a))(t)); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestExecuteSuccessRendersContentAndLogsSessionEvents(t *testing.T) {
	h := newHarness(t)
	h.native(t)
	check(h.svc.Register(h.root, echoTool(t, "echo", nil)))(t)
	a, _ := h.agent(t, "log")
	result := h.run(t, ToolBatchInput{Agent: a, Log: &ToolBatchLog{Turn: 1, Step: 2}, Calls: []llm.ContentBlock{call("c1", "echo", `{"text":"hi"}`)}})
	got := result.Results[0].Result
	if got.IsError || text(got) != "echo:hi" || string(got.Value) != `{"echo":"hi"}` {
		t.Fatalf("%+v", got)
	}
	var types []string
	for _, event := range a.Session().Events() {
		types = append(types, string(event.Type))
	}
	if !slices.Contains(types, string(session.EventToolCall)) || !slices.Contains(types, string(session.EventToolResult)) {
		t.Fatal(types)
	}
}

func TestUnknownToolAndInvalidArgumentsFailAsResults(t *testing.T) {
	h := newHarness(t)
	h.native(t)
	check(h.svc.Register(h.root, echoTool(t, "echo", nil)))(t)
	unknown := h.one(t, nil, "nope", `{}`)
	if !unknown.IsError || errorCode(unknown) != "UNKNOWN_TOOL" {
		t.Fatalf("%+v %+v", unknown, unknown.Error)
	}
	invalid := h.one(t, nil, "echo", `{"text":1}`)
	if !invalid.IsError || errorCode(invalid) != "INVALID_ARGS" {
		t.Fatalf("%+v %s", invalid.Error, text(invalid))
	}
	malformed := h.one(t, nil, "echo", `{"text":`)
	if !malformed.IsError {
		t.Fatal("malformed arguments accepted")
	}
}

func TestThrowingAndPanickingToolsFailTheCallOnly(t *testing.T) {
	h := newHarness(t)
	h.native(t)
	check(h.svc.Register(h.root, echoTool(t, "boom", func(echoArgs, *ToolExecution) (echoValue, error) {
		return echoValue{}, errors.New("kaput")
	})))(t)
	check(h.svc.Register(h.root, echoTool(t, "panic", func(echoArgs, *ToolExecution) (echoValue, error) { panic("oh no") })))(t)
	if result := h.one(t, nil, "boom", `{"text":""}`); !result.IsError || !strings.Contains(text(result), "kaput") {
		t.Fatalf("%+v", result)
	}
	if result := h.one(t, nil, "panic", `{"text":""}`); !result.IsError || !strings.Contains(text(result), "oh no") {
		t.Fatalf("%+v", result)
	}
}

func TestPreExecuteDenyCancelAndAskWithoutApproval(t *testing.T) {
	h := newHarness(t)
	h.native(t)
	ran := atomic.Int32{}
	check(h.svc.Register(h.root, echoTool(t, "echo", func(args echoArgs, _ *ToolExecution) (echoValue, error) {
		ran.Add(1)
		return echoValue{Echo: args.Text}, nil
	})))(t)
	decision := AllowDecision()
	check(OnPreExecute(h.root, func(_ context.Context, _ *ToolExecution, next func() (PreToolDecision, error)) (PreToolDecision, error) {
		if decision.Kind == DecisionAllow {
			return next()
		}
		return decision, nil
	}))(t)
	decision = DenyDecision("not today", &ToolErrorInfo{Name: "Policy", Code: "POLICY_DENIED"})
	if result := h.one(t, nil, "echo", `{"text":"x"}`); !result.IsError || !strings.Contains(text(result), "not today") || errorCode(result) != "POLICY_DENIED" {
		t.Fatalf("%+v %+v", result, result.Error)
	}
	decision = CancelDecision()
	if result := h.one(t, nil, "echo", `{"text":"x"}`); !result.IsError || errorCode(result) != ToolAbortedBeforeDispatch {
		t.Fatalf("%+v", result.Error)
	}
	decision = AskDecision("please", nil)
	if result := h.one(t, nil, "echo", `{"text":"x"}`); !result.IsError || errorCode(result) != ApprovalUnavailable {
		t.Fatalf("%+v", result.Error)
	}
	if ran.Load() != 0 {
		t.Fatal("denied tool ran")
	}
	decision = AllowDecision()
	if result := h.one(t, nil, "echo", `{"text":"x"}`); result.IsError || ran.Load() != 1 {
		t.Fatalf("%+v", result)
	}
}

func TestGuardsDenyAfterPolicy(t *testing.T) {
	h := newHarness(t)
	h.native(t)
	check(h.svc.Register(h.root, echoTool(t, "echo", nil)))(t)
	a, actx := h.agent(t, "guarded")
	check(h.svc.Guard(actx, func(exec *ToolExecution) *ToolGuardDenial {
		return &ToolGuardDenial{Reason: "guarded " + exec.ToolName()}
	}))(t)
	if result := h.one(t, a, "echo", `{"text":"x"}`); !result.IsError || !strings.Contains(text(result), "guarded echo") {
		t.Fatalf("%+v", result)
	}
	if result := h.one(t, nil, "echo", `{"text":"x"}`); result.IsError {
		t.Fatalf("guard leaked out of its scope: %+v", result)
	}
}

func TestPostExecuteReplacesValueOrBlocks(t *testing.T) {
	h := newHarness(t)
	h.native(t)
	check(h.svc.Register(h.root, echoTool(t, "echo", nil)))(t)
	mode := ""
	check(OnPostExecute(h.root, func(_ context.Context, _ *ToolExecution, _ ToolExecutionResult, next func() (PostToolDecision, error)) (PostToolDecision, error) {
		switch mode {
		case "value":
			return PostToolDecision{Kind: DecisionAccept, Value: map[string]any{"echo": "replaced"}, HasValue: true}, nil
		case "bad-value":
			return PostToolDecision{Kind: DecisionAccept, Value: map[string]any{"echo": 1}, HasValue: true}, nil
		case "block":
			return PostToolDecision{Kind: DecisionBlock, Feedback: []llm.ContentBlock{llm.TextBlock("blocked!")}}, nil
		}
		return next()
	}))(t)
	mode = "value"
	if result := h.one(t, nil, "echo", `{"text":"x"}`); result.IsError || text(result) != "echo:replaced" {
		t.Fatalf("%+v", result)
	}
	mode = "bad-value"
	if result := h.one(t, nil, "echo", `{"text":"x"}`); !result.IsError {
		t.Fatalf("invalid replacement accepted: %+v", result)
	}
	mode = "block"
	if result := h.one(t, nil, "echo", `{"text":"x"}`); !result.IsError || text(result) != "blocked!" {
		t.Fatalf("%+v", result)
	}
}

func TestExecuteWrapperAndResultObserver(t *testing.T) {
	h := newHarness(t)
	h.native(t)
	check(h.svc.Register(h.root, echoTool(t, "echo", nil)))(t)
	var wrapped atomic.Int32
	check(OnExecute(h.root, func(_ context.Context, _ *ToolExecution, next func() (ToolExecutionResult, error)) (ToolExecutionResult, error) {
		wrapped.Add(1)
		return next()
	}))(t)
	var observed []string
	var mu sync.Mutex
	check(OnResult(h.root, func(exec *ToolExecution, result ToolExecutionResult) error {
		mu.Lock()
		observed = append(observed, exec.Name+"="+text(result))
		mu.Unlock()
		return errors.New("observer failures are contained")
	}))(t)
	if result := h.one(t, nil, "echo", `{"text":"x"}`); result.IsError {
		t.Fatalf("%+v", result)
	}
	if wrapped.Load() != 1 || !reflect.DeepEqual(observed, []string{"echo=echo:x"}) {
		t.Fatal(wrapped.Load(), observed)
	}
}

func TestCancellationBeforeAndAfterDispatch(t *testing.T) {
	h := newHarness(t)
	h.native(t)
	started := make(chan struct{})
	check(h.svc.Register(h.root, echoTool(t, "wait", func(_ echoArgs, exec *ToolExecution) (echoValue, error) {
		close(started)
		<-exec.Signal.Done()
		return echoValue{}, exec.Signal.Err()
	})))(t)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	result := h.run(t, ToolBatchInput{Signal: cancelled, Calls: []llm.ContentBlock{call("c1", "wait", `{"text":""}`), call("c2", "wait", `{"text":""}`)}})
	for _, item := range result.Results {
		if errorCode(item.Result) != ToolAbortedBeforeDispatch {
			t.Fatalf("%+v", item.Result.Error)
		}
	}
	live, stop := context.WithCancel(context.Background())
	go func() { <-started; stop() }()
	result = h.run(t, ToolBatchInput{Signal: live, Calls: []llm.ContentBlock{call("c1", "wait", `{"text":""}`)}})
	if errorCode(result.Results[0].Result) != ToolAborted {
		t.Fatalf("%+v", result.Results[0].Result.Error)
	}
}

func TestDeferredContextsAndConcludeTurn(t *testing.T) {
	h := newHarness(t)
	h.native(t)
	check(h.svc.Register(h.root, echoTool(t, "finish", func(args echoArgs, exec *ToolExecution) (echoValue, error) {
		exec.DeferContext(llm.Message{Role: "user", Content: []llm.ContentBlock{llm.TextBlock("ctx " + args.Text)}})
		exec.ConcludeTurn()
		return echoValue{Echo: args.Text}, nil
	})))(t)
	result := h.run(t, ToolBatchInput{Calls: []llm.ContentBlock{call("c1", "finish", `{"text":"a"}`), call("c2", "finish", `{"text":"b"}`)}})
	if !result.Concluded || len(result.AdditionalContexts) != 2 || result.AdditionalContexts[0].Content[0].Text != "ctx a" {
		t.Fatalf("%+v", result)
	}
}

func TestInvalidOutputFailsTheCall(t *testing.T) {
	h := newHarness(t)
	h.native(t)
	tool := echoTool(t, "bad", nil)
	tool.Execute = func(json.RawMessage, *ToolExecution) (any, error) { return map[string]any{"echo": 3}, nil }
	check(h.svc.Register(h.root, tool))(t)
	if result := h.one(t, nil, "bad", `{"text":""}`); !result.IsError {
		t.Fatalf("%+v", result)
	}
}

func TestFinalizeContentAndPresentationMeta(t *testing.T) {
	h := newHarness(t)
	h.native(t)
	tool := echoTool(t, "meta", nil)
	tool.Output.PresentationMeta = func(_, value json.RawMessage) (any, error) {
		return map[string]any{"seen": json.RawMessage(value)}, nil
	}
	tool.FinalizeContent = func(_ *ToolExecution, result *ToolExecutionResult) []llm.ContentBlock {
		return append(result.Content, llm.TextBlock("!"))
	}
	check(h.svc.Register(h.root, tool))(t)
	result := h.one(t, nil, "meta", `{"text":"m"}`)
	if text(result) != "meta:m!" || string(result.Meta) != `{"seen":{"echo":"m"}}` {
		t.Fatalf("%q %s", text(result), result.Meta)
	}
}

func TestParallelCallsOverlapButCommitInModelOrder(t *testing.T) {
	h := newHarness(t)
	h.native(t)
	var running, peak atomic.Int32
	check(h.svc.Register(h.root, echoTool(t, "slow", func(args echoArgs, _ *ToolExecution) (echoValue, error) {
		now := running.Add(1)
		for {
			old := peak.Load()
			if now <= old || peak.CompareAndSwap(old, now) {
				break
			}
		}
		delay := 30 * time.Millisecond
		if args.Text == "0" {
			delay = 60 * time.Millisecond
		}
		time.Sleep(delay)
		running.Add(-1)
		return echoValue{Echo: args.Text}, nil
	})))(t)
	var calls []llm.ContentBlock
	for i := range 4 {
		calls = append(calls, call(fmt.Sprintf("c%d", i), "slow", fmt.Sprintf(`{"text":"%d"}`, i)))
	}
	result := h.run(t, ToolBatchInput{Calls: calls, MaxParallelToolCalls: 3})
	for i, item := range result.Results {
		if string(item.CallID) != fmt.Sprintf("c%d", i) || text(item.Result) != fmt.Sprintf("slow:%d", i) {
			t.Fatalf("%d: %+v", i, item)
		}
	}
	if peak.Load() < 2 || peak.Load() > 3 {
		t.Fatalf("peak %d", peak.Load())
	}
}

func TestSystemPromptReceivesScopedToolSchemasAndGuidance(t *testing.T) {
	h := newHarness(t)
	h.native(t)
	guided := echoTool(t, "guided", nil)
	guided.Guidance = &ToolGuidance{Order: "TOOL_READ", Text: "Use guided wisely."}
	unknown := echoTool(t, "unknown_order", nil)
	unknown.Guidance = &ToolGuidance{Order: "nope", Text: "x"}
	if _, err := h.svc.Register(h.root, unknown); err == nil || !strings.Contains(err.Error(), `unknown section order "nope"`) {
		t.Fatal(err)
	}
	if got := check(h.svc.Get("unknown_order", nil))(t); got != nil {
		t.Fatal("failed registration left a tool behind")
	}
	check(h.svc.Register(h.root, guided))(t)
	a, actx := h.agent(t, "prompted")
	check(h.svc.Register(actx, echoTool(t, "local", nil)))(t)
	assembly := check(h.prompt.Assemble(context.Background(), &systemprompt.AssembleContext{Scope: a, Session: a.Session()}))(t)
	var schemaNames []string
	for _, schema := range assembly.Tools {
		schemaNames = append(schemaNames, schema.Name)
	}
	if !slices.Contains(schemaNames, "guided") || !slices.Contains(schemaNames, "local") {
		t.Fatal(schemaNames)
	}
	rendered := check(systemprompt.RenderPrompt(assembly))(t)
	if !strings.Contains(rendered, "Use guided wisely.") {
		t.Fatal(rendered)
	}
	global := check(h.prompt.Assemble(context.Background(), &systemprompt.AssembleContext{}))(t)
	for _, schema := range global.Tools {
		if schema.Name == "local" {
			t.Fatal("scoped tool leaked into the global prompt")
		}
	}
}

func TestCaptureToolStepPinsDeclarations(t *testing.T) {
	h := newHarness(t)
	h.native(t)
	check(h.svc.Register(h.root, echoTool(t, "echo", nil)))(t)
	a, _ := h.agent(t, "step")
	step := check(CaptureToolStep(h.svc, a))(t)
	if !reflect.DeepEqual(step.DeclaredNames(), []string{"echo"}) {
		t.Fatal(step.DeclaredNames())
	}
	check(h.svc.Register(h.root, echoTool(t, "late", nil)))(t)
	result := h.run(t, ToolBatchInput{Agent: a, ToolStep: step, Calls: []llm.ContentBlock{call("c1", "late", `{"text":""}`)}})
	if errorCode(result.Results[0].Result) != "UNKNOWN_TOOL" {
		t.Fatalf("%+v", result.Results[0].Result.Error)
	}
}

func TestFsActorContract(t *testing.T) {
	h := newHarness(t)
	a, _ := h.agent(t, "actor")
	exec := &ToolExecution{Name: "read", Agent: a}
	var actor interface {
		ToolName() string
		AgentSession() any
	} = exec
	if actor.ToolName() != "read" || actor.AgentSession() != a.Session() {
		t.Fatal("actor contract broken")
	}
	if (&ToolExecution{}).AgentSession() != nil {
		t.Fatal("standalone actor must have no session")
	}
}
