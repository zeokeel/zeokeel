// Port of DSH packages/core/agent-loop/tests/tool-executors.spec.ts (all 10
// cases). DSH spies on `ToolsService.prototype.execute` and counts `getAll`
// probes; the Go forms are the `tools.ExecutionSpec.Observe` double, a
// recording registry wrapper, and a blocking `system-prompt/assemble`
// listener (see PARITY.md). Each test names the spec case it translates.

package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// independentRegistry is the spec's `independent(name, trace, before)`: a root
// with one transport entry that calls the visible `echo` from the registrations
// it includes.
type independentRegistry struct {
	name    string
	entry   *tools.ToolDefinition
	sources struct {
		mu    sync.Mutex
		items []tools.ToolSource
	}
}

func newIndependentRegistry(t *testing.T, name string, trace *[]string, before func()) *independentRegistry {
	t.Helper()
	registry := &independentRegistry{name: name}
	entry, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: name, Description: "Evaluate through " + name + ".",
		Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(_ map[string]any, exec *tools.ToolExecution) (string, error) {
			*trace = append(*trace, name+":execute")
			if before != nil {
				before()
			}
			registry.sources.mu.Lock()
			sources := slices.Clone(registry.sources.items)
			registry.sources.mu.Unlock()
			for _, source := range sources {
				echo, err := source.Get("echo", exec.Agent)
				if err != nil {
					return "", err
				}
				if echo == nil {
					continue
				}
				value, err := echo.Execute(json.RawMessage("{}"), exec)
				if err != nil {
					return "", err
				}
				text, _ := value.(string)
				return name + ":" + text, nil
			}
			return "", errors.New("echo is not visible")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	registry.entry = entry
	return registry
}

func (r *independentRegistry) Register(*tools.ToolDefinition) (func(), error) {
	return nil, errors.New(r.name + " has no registrations")
}

func (r *independentRegistry) Include(source tools.ToolSource) (func(), error) {
	r.sources.mu.Lock()
	r.sources.items = append(r.sources.items, source)
	r.sources.mu.Unlock()
	return func() {
		r.sources.mu.Lock()
		for index, item := range r.sources.items {
			if item == source {
				r.sources.items = append(r.sources.items[:index], r.sources.items[index+1:]...)
				break
			}
		}
		r.sources.mu.Unlock()
	}, nil
}

func (r *independentRegistry) Get(name string, _ scope.ScopeKey) (*tools.ToolDefinition, error) {
	if name == r.name {
		return r.entry, nil
	}
	return nil, nil
}

func (r *independentRegistry) GetAll(scope.ScopeKey) ([]*tools.ToolDefinition, error) {
	// Only the transport entry: `echo` stays reachable through Get/Include,
	// exactly like the spec's independent() registry.
	return []*tools.ToolDefinition{r.entry}, nil
}

// toolExecutorsEnv mounts the real services and the loop with a shared echo
// registration (DSH `setup`).
func toolExecutorsEnv(t *testing.T, adapter *mockAdapter, loopConfig map[string]any) *harness {
	t.Helper()
	if loopConfig == nil {
		loopConfig = map[string]any{"agents": []any{}}
	}
	h := newHarness(t, adapter, loopConfig)
	echo, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "echo", Description: "Shared capability.",
		Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(map[string]any, *tools.ToolExecution) (string, error) { return "shared", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, echo); err != nil {
		t.Fatal(err)
	}
	return h
}

// "fails a step whose selected root is unavailable before admitting
// model-visible input".
func TestToolExecutorsFailsAStepWhoseRootIsUnavailable(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("unused")))
	h := toolExecutorsEnv(t, adapter, nil)
	key := "preset-unloaded"
	preset, err := scope.CreateScope(h.root, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "unloaded", nil)
	if _, err := scope.BindScopeParent(a, key); err != nil {
		t.Fatal(err)
	}
	trace := []string{}
	dispose, err := h.tools.SetRoot(preset.Ctx, newIndependentRegistry(t, "unloaded_eval", &trace, nil))
	if err != nil {
		t.Fatal(err)
	}
	dispose.Dispose()

	send(t, a, "go")
	waitIdle(t, a)

	if got := len(adapter.Requests()); got != 0 {
		t.Fatalf("requests %d", got)
	}
	for _, eventType := range eventTypes(a.Session()) {
		if eventType == session.EventUserMessage || eventType == "system/message" || eventType == "request/header" {
			t.Fatalf("nothing may be admitted before the registry check: %v", eventTypes(a.Session()))
		}
	}
	reason := turnEndReasons(t, a.Session())[0]
	if reason.Kind != session.TurnEndError || reason.Error == nil || !strings.Contains(reason.Error.Message, "selected tool registry is unavailable") {
		t.Fatalf("reason %+v", reason)
	}
}

// "refreshes root projections and emits a tool registry change when a root is
// selected or unloads".
func TestToolExecutorsRefreshesRootProjectionsAndEmitsChange(t *testing.T) {
	h := toolExecutorsEnv(t, newMockAdapter(), nil)
	var mu sync.Mutex
	changes := 0
	if _, err := tools.OnChange(h.root, func() { mu.Lock(); changes++; mu.Unlock() }); err != nil {
		t.Fatal(err)
	}
	key := "preset-refresh"
	preset, err := scope.CreateScope(h.root, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	actx := &systemprompt.AssembleContext{Scope: key}
	names := func() []string {
		assembly, err := h.prompt.Assemble(context.Background(), actx)
		if err != nil {
			t.Fatalf("assemble: %v", err)
		}
		var out []string
		for _, schema := range assembly.Tools {
			out = append(out, schema.Name)
		}
		return out
	}
	if got := names(); !slices.Equal(got, []string{"echo"}) {
		t.Fatalf("tools %v", got)
	}
	trace := []string{}
	dispose, err := h.tools.SetRoot(preset.Ctx, newIndependentRegistry(t, "new_eval", &trace, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got := names(); !slices.Equal(got, []string{"new_eval"}) {
		t.Fatalf("tools %v", got)
	}
	mu.Lock()
	firstChange := changes
	mu.Unlock()
	if firstChange != 1 {
		t.Fatalf("changes %d", firstChange)
	}
	dispose.Dispose()
	if _, err := h.prompt.Assemble(context.Background(), actx); err == nil || !strings.Contains(err.Error(), "selected tool registry is unavailable") {
		t.Fatalf("assemble after unload: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if changes != 2 {
		t.Fatalf("changes %d", changes)
	}
}

// "rejects a second live root in one scope and keeps the first selected".
func TestToolExecutorsRejectsASecondLiveRoot(t *testing.T) {
	h := toolExecutorsEnv(t, newMockAdapter(), nil)
	key := "preset-occupied"
	preset, err := scope.CreateScope(h.root, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	trace := []string{}
	if _, err := h.tools.SetRoot(preset.Ctx, newIndependentRegistry(t, "first_eval", &trace, nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.SetRoot(preset.Ctx, newIndependentRegistry(t, "second_eval", &trace, nil)); err == nil ||
		!strings.Contains(err.Error(), "Only one root tool registry may be installed in each scope") {
		t.Fatalf("second root: %v", err)
	}
	assembly, err := h.prompt.Assemble(context.Background(), &systemprompt.AssembleContext{Scope: key})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, schema := range assembly.Tools {
		names = append(names, schema.Name)
	}
	if !slices.Equal(names, []string{"first_eval"}) {
		t.Fatalf("tools %v", names)
	}
}

// "keeps the foundation usable for registration and requires an explicit root
// for calls".
func TestToolExecutorsRequiresAnExplicitRootForCalls(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	// No native or PTC registry is mounted: the foundation alone.
	mount(t, root,
		pluginEntry{session.Plugin{}, nil},
		pluginEntry{sp.Plugin{}, nil},
		pluginEntry{&systemprompt.Plugin{}, nil},
		pluginEntry{&tools.Plugin{}, nil},
	)
	h := &harness{root: root}
	h.tools, _ = cordis.Get(root, tools.Key)
	if h.tools == nil {
		t.Fatal("tools service missing")
	}
	echo, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "echo", Description: "Registered without a root.",
		Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(map[string]any, *tools.ToolExecution) (string, error) { return "shared", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, echo); err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.GetAll(nil); err == nil || !strings.Contains(strings.ToLower(err.Error()), "selected tool registry is unavailable") {
		t.Fatalf("getAll: %v", err)
	}
	if _, err := h.tools.Get("echo", nil); err == nil || !strings.Contains(strings.ToLower(err.Error()), "selected tool registry is unavailable") {
		t.Fatalf("get: %v", err)
	}
	if _, err := h.tools.Execute(tools.ToolBatchInput{
		Calls:  []llm.ContentBlock{llm.ToolCallBlock("unconfigured", "echo", "{}")},
		Signal: context.Background(),
	}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "selected tool registry is unavailable") {
		t.Fatalf("execute: %v", err)
	}
	// A root selected later receives the registrations made before it.
	registry := newIndependentRegistry(t, "late_eval", &[]string{}, nil)
	if _, err := h.tools.SetRoot(h.root, registry); err != nil {
		t.Fatalf("setRoot: %v", err)
	}
	late, err := h.tools.Get("late_eval", nil)
	if err != nil || late == nil || late.Name != "late_eval" {
		t.Fatalf("late root entry: %v %v", late, err)
	}
	// The registration made before the root still resolves through the root's
	// included registrations.
	all, err := h.tools.GetAll(nil)
	if err != nil || len(all) != 1 || all[0].Name != "late_eval" {
		t.Fatalf("tools %v %v", all, err)
	}
}

// "keeps Agent scope without a model step and logs raw calls only with a
// logging step".
func TestToolExecutorsKeepsAgentScopeAndLogsOnlyWithALoggingStep(t *testing.T) {
	h := toolExecutorsEnv(t, newMockAdapter(), nil)
	a := h.create(t, "batch-scope", nil)
	restrict, err := h.tools.Restrict(a.Ctx(), tools.ToolRestriction{Deny: []string{"echo"}})
	if err != nil {
		t.Fatal(err)
	}
	defer restrict.Dispose()
	input := tools.ToolBatchInput{
		Calls:  []llm.ContentBlock{llm.ToolCallBlock("scoped", "echo", "{ }")},
		Signal: context.Background(),
	}
	scopedResult, err := h.tools.Execute(tools.ToolBatchInput{Calls: input.Calls, Signal: input.Signal, Agent: a})
	if err != nil {
		t.Fatal(err)
	}
	if len(scopedResult.Results) != 1 || scopedResult.Results[0].Result.Error == nil || scopedResult.Results[0].Result.Error.Info == nil ||
		scopedResult.Results[0].Result.Error.Info.Code != "UNKNOWN_TOOL" {
		t.Fatalf("scoped result %+v", scopedResult.Results)
	}
	if countEvent(a.Session(), session.EventToolCall) != 0 {
		t.Fatalf("no call may be logged without a logging step: %v", eventTypes(a.Session()))
	}
	if _, err := h.tools.Execute(tools.ToolBatchInput{Calls: input.Calls, Signal: input.Signal, Agent: a, Log: &tools.ToolBatchLog{Turn: 1, Step: 1}}); err != nil {
		t.Fatal(err)
	}
	calls := eventsOf(a.Session(), session.EventToolCall)
	if len(calls) != 1 || decode[session.ToolCallData](t, calls[0]).Arguments != "{ }" {
		t.Fatalf("calls %v", calls)
	}
	unowned, err := h.tools.Execute(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(unowned.Results) != 1 || unowned.Results[0].Result.IsError {
		t.Fatalf("unowned result %+v", unowned.Results)
	}
	if countEvent(a.Session(), session.EventToolCall) != 1 {
		t.Fatalf("an unowned batch must not log: %v", eventTypes(a.Session()))
	}
}

// "rejects new batches after unload while an accepted batch settles on its
// original root".
func TestToolExecutorsRejectsNewBatchesAfterUnload(t *testing.T) {
	h := toolExecutorsEnv(t, newMockAdapter(), nil)
	key := "preset-temporary"
	preset, err := scope.CreateScope(h.root, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "temporary", nil)
	if _, err := scope.BindScopeParent(a, key); err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	trace := []string{}
	dispose, err := h.tools.SetRoot(preset.Ctx, newIndependentRegistry(t, "old_eval", &trace, func() {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
	}))
	if err != nil {
		t.Fatal(err)
	}
	input := tools.ToolBatchInput{
		Calls:  []llm.ContentBlock{llm.ToolCallBlock("accepted", "old_eval", "{}")},
		Signal: context.Background(),
		Agent:  a,
	}
	type outcome struct {
		result tools.ToolBatchResult
		err    error
	}
	pending := make(chan outcome, 1)
	go func() {
		result, err := h.tools.Execute(input)
		pending <- outcome{result, err}
	}()
	<-entered
	dispose.Dispose()
	if _, err := h.prompt.Assemble(context.Background(), &systemprompt.AssembleContext{Scope: key}); err == nil ||
		!strings.Contains(err.Error(), "selected tool registry is unavailable") {
		t.Fatalf("assemble: %v", err)
	}
	if _, err := h.tools.Execute(input); err == nil || !strings.Contains(strings.ToLower(err.Error()), "selected tool registry is unavailable") {
		t.Fatalf("second batch: %v", err)
	}
	if _, err := h.tools.SetRoot(preset.Ctx, newIndependentRegistry(t, "replacement_eval", &trace, nil)); err != nil {
		t.Fatalf("replacement root: %v", err)
	}
	close(release)
	accepted := <-pending
	if accepted.err != nil || len(accepted.result.Results) != 1 || accepted.result.Results[0].Result.IsError {
		t.Fatalf("accepted batch %+v %v", accepted.result, accepted.err)
	}
	replacement, err := h.tools.Execute(tools.ToolBatchInput{
		Calls:  []llm.ContentBlock{llm.ToolCallBlock("replacement", "replacement_eval", "{}")},
		Signal: context.Background(),
		Agent:  a,
	})
	if err != nil || len(replacement.Results) != 1 || replacement.Results[0].Result.IsError {
		t.Fatalf("replacement batch %+v %v", replacement, err)
	}
	if !slices.Equal(trace, []string{"old_eval:execute", "replacement_eval:execute"}) {
		t.Fatalf("trace %v", trace)
	}
}

// tracedRegistry wraps a root and records every `Get` probe (DSH
// `nearer.get = (name, scope) => { trace.push(name); ... }`).
type tracedRegistry struct {
	registry tools.ToolRegistry
	mu       sync.Mutex
	names    []string
}

func (r *tracedRegistry) Register(tool *tools.ToolDefinition) (func(), error) {
	return r.registry.Register(tool)
}

func (r *tracedRegistry) Include(source tools.ToolSource) (func(), error) {
	return r.registry.Include(source)
}

func (r *tracedRegistry) Get(name string, viewing scope.ScopeKey) (*tools.ToolDefinition, error) {
	r.mu.Lock()
	r.names = append(r.names, name)
	r.mu.Unlock()
	return r.registry.Get(name, viewing)
}

func (r *tracedRegistry) GetAll(viewing scope.ScopeKey) ([]*tools.ToolDefinition, error) {
	return r.registry.GetAll(viewing)
}

func (r *tracedRegistry) traced() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.names)
}

func toolsByName(h *harness, viewing scope.ScopeKey) []string {
	all, err := h.tools.GetAll(viewing)
	if err != nil {
		return nil
	}
	var names []string
	for _, entry := range all {
		names = append(names, entry.Name)
	}
	return names
}

// "shares the registry and selects an independent root through the preset
// scope chain".
func TestToolExecutorsSharesTheRegistryThroughThePresetScopeChain(t *testing.T) {
	trace := []string{}
	adapter := newMockAdapter(
		chunksEntry(toolCallResponse("sdk-call", "sdk_eval", map[string]any{}, "")),
		chunksEntry(textResponse("sdk done")),
		chunksEntry(toolCallResponse("native-call", "echo", map[string]any{}, "")),
		chunksEntry(textResponse("native done")),
	)
	h := toolExecutorsEnv(t, adapter, nil)
	key := "preset-sdk"
	preset, err := scope.CreateScope(h.root, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.SetRoot(preset.Ctx, newIndependentRegistry(t, "sdk_eval", &trace, nil)); err != nil {
		t.Fatal(err)
	}
	sdk := h.create(t, "sdk", nil)
	if _, err := scope.BindScopeParent(sdk, key); err != nil {
		t.Fatal(err)
	}
	native := h.create(t, "native", nil)

	// The shared service answers from each Agent's selected root.
	if got, err := h.tools.Get("echo", sdk); err != nil || got != nil {
		t.Fatalf("sdk echo %v %v", got, err)
	}
	if got := toolsByName(h, sdk); !slices.Equal(got, []string{"sdk_eval"}) {
		t.Fatalf("sdk tools %v", got)
	}
	shared, err := h.tools.Get("echo", native)
	if err != nil || shared == nil {
		t.Fatalf("native echo %v %v", shared, err)
	}
	rootEcho, err := h.tools.Get("echo", nil)
	if err != nil || rootEcho != shared {
		t.Fatalf("the native agent must see the shared registration: %v %v", rootEcho, err)
	}

	send(t, sdk, "go")
	waitIdle(t, sdk)
	send(t, native, "go")
	waitIdle(t, native)

	requests := adapter.Requests()
	if len(requests) != 4 {
		t.Fatalf("requests %d", len(requests))
	}
	var first, third []string
	for _, schema := range requests[0].Tools {
		first = append(first, schema.Name)
	}
	for _, schema := range requests[2].Tools {
		third = append(third, schema.Name)
	}
	if !slices.Equal(first, []string{"sdk_eval"}) || !slices.Equal(third, []string{"echo"}) {
		t.Fatalf("declared tools %v / %v", first, third)
	}
	if !slices.Equal(trace, []string{"sdk_eval:execute"}) {
		t.Fatalf("trace %v", trace)
	}
	results := eventsOf(sdk.Session(), session.EventToolResult)
	if len(results) != 1 {
		t.Fatalf("sdk results %v", eventTypes(sdk.Session()))
	}
	data := decode[session.ToolResultData](t, results[0])
	if data.Message.Content[0].Text != "sdk_eval:shared" || (data.Message.IsError != nil && *data.Message.IsError) {
		t.Fatalf("sdk result %+v", data.Message)
	}
}

// "dispatches through the root selected at dispatch, which runs only entries
// the step declared".
func TestToolExecutorsDispatchesThroughTheRootSelectedAtDispatch(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	evaluator := func(label string) *tools.ToolDefinition {
		tool, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
			Name: "first_eval", Description: "Evaluate through " + label + ".",
			Parameters: tools.ParameterSchemaSpec{},
			Output: tools.DefineToolOutput[map[string]any, string]{
				Schema: tools.ValueSchemaSpec{Type: "string"},
				Render: func(_ map[string]any, value string) []llm.ContentBlock {
					return []llm.ContentBlock{llm.TextBlock(value)}
				},
			},
			Execute: func(map[string]any, *tools.ToolExecution) (string, error) {
				mu.Lock()
				bodies = append(bodies, label)
				mu.Unlock()
				return label, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return tool
	}
	nearerNative := tools.NewNativeToolRegistry("nearer")
	if _, err := nearerNative.Register(evaluator("nearer")); err != nil {
		t.Fatal(err)
	}
	nearer := &tracedRegistry{registry: nearerNative}
	var h *harness
	var agent_ *ReactLoopAgent
	adapter := newMockAdapter(scriptEntry{compute: func(*llm.GenerateOptions) []llm.StreamChunk {
		// The nearer root is selected while the model is still responding, so
		// the step's declarations come from the preset root and dispatch from
		// the nearer one.
		if _, err := h.tools.SetRoot(agent_.Ctx(), nearer); err != nil {
			t.Errorf("nearer root: %v", err)
		}
		return multiToolCallResponse(callSpec{id: "c1", name: "first_eval", args: map[string]any{}}, callSpec{id: "c2", name: "echo", args: map[string]any{}})
	}}, chunksEntry(textResponse("done")))
	h = toolExecutorsEnv(t, adapter, nil)
	key := "preset-first"
	preset, err := scope.CreateScope(h.root, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	presetRoot := tools.NewNativeToolRegistry("preset")
	if _, err := presetRoot.Register(evaluator("preset")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.SetRoot(preset.Ctx, presetRoot); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "changing", nil)
	agent_ = a
	if _, err := scope.BindScopeParent(a, key); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)

	requests := adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("requests %d", len(requests))
	}
	descriptions := func(request *llm.GenerateOptions) []string {
		var out []string
		for _, schema := range request.Tools {
			out = append(out, schema.Description)
		}
		slices.Sort(out)
		return out
	}
	if got := descriptions(requests[0]); !slices.Equal(got, []string{"Evaluate through preset.", "Shared capability."}) {
		t.Fatalf("first declarations %v", got)
	}
	if got := descriptions(requests[1]); !slices.Equal(got, []string{"Evaluate through nearer.", "Shared capability."}) {
		t.Fatalf("second declarations %v", got)
	}
	probes := map[string]bool{}
	for _, name := range nearer.traced() {
		probes[name] = true
	}
	if len(probes) != 2 || !probes["echo"] || !probes["first_eval"] {
		t.Fatalf("dispatch probes %v", nearer.traced())
	}
	mu.Lock()
	if len(bodies) != 0 {
		t.Fatalf("bodies %v", bodies)
	}
	mu.Unlock()
	results := toolResultDetails(t, a.Session())
	if len(results) != 2 || results[0][1] != "UNKNOWN_TOOL" || results[1][1] != nil {
		t.Fatalf("results %v", results)
	}
	second := decode[session.ToolResultData](t, eventsOf(a.Session(), session.EventToolResult)[1])
	if second.Message.Content[0].Text != "shared" {
		t.Fatalf("echo result %+v", second.Message)
	}
}

// "assembles independent tools for overlapping prompt assemblies".
func TestToolExecutorsAssemblesIndependentToolsForOverlappingAssemblies(t *testing.T) {
	h := toolExecutorsEnv(t, newMockAdapter(), nil)
	key := "preset-overlapping"
	preset, err := scope.CreateScope(h.root, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	actx := &systemprompt.AssembleContext{Scope: key}
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls int
	var once sync.Once
	if _, err := systemprompt.OnAssemble(h.root, func(c context.Context, assembly *systemprompt.PromptPresentation, _ *systemprompt.AssembleContext, next func() (*systemprompt.PromptPresentation, error)) (*systemprompt.PromptPresentation, error) {
		calls++
		if calls == 1 {
			once.Do(func() { close(entered) })
			<-release
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		assembly *systemprompt.PromptAssembly
		err      error
	}
	pending := make(chan outcome, 1)
	go func() {
		assembly, err := h.prompt.Assemble(context.Background(), actx)
		pending <- outcome{assembly, err}
	}()
	<-entered
	replacement := newIndependentRegistry(t, "next_eval", &[]string{}, nil)
	scoped := &countingRegistry{independentRegistry: replacement}
	var second *systemprompt.PromptAssembly
	if _, err := h.tools.SetRoot(preset.Ctx, scoped); err != nil {
		t.Fatalf("replacement root: %v", err)
	}
	scoped.arm()
	second, err = h.prompt.Assemble(context.Background(), actx)
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	first := <-pending
	if first.err != nil {
		t.Fatalf("first assembly: %v", first.err)
	}
	var firstNames, secondNames []string
	for _, schema := range first.assembly.Tools {
		firstNames = append(firstNames, schema.Name)
	}
	for _, schema := range second.Tools {
		secondNames = append(secondNames, schema.Name)
	}
	if !slices.Equal(firstNames, []string{"echo"}) {
		t.Fatalf("first tools %v", firstNames)
	}
	if !slices.Equal(secondNames, []string{"next_eval"}) {
		t.Fatalf("second tools %v", secondNames)
	}
	// Only the second assembly projects the replacement root's entries.
	if got := scoped.count(); got != 1 {
		t.Fatalf("projections %d", got)
	}
}

// countingRegistry counts `GetAll` projections of one independent root once
// armed (the spec installs its counter after `setRoot`, so the selection's own
// probe is not counted).
type countingRegistry struct {
	*independentRegistry
	mu     sync.Mutex
	armed  bool
	probes int
}

func (r *countingRegistry) arm() {
	r.mu.Lock()
	r.armed = true
	r.mu.Unlock()
}

func (r *countingRegistry) GetAll(viewing scope.ScopeKey) ([]*tools.ToolDefinition, error) {
	r.mu.Lock()
	if r.armed {
		r.probes++
	}
	r.mu.Unlock()
	return r.independentRegistry.GetAll(viewing)
}

func (r *countingRegistry) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.probes
}

// "hands ctx.tools raw calls, the step declarations, and the resolved loop
// limit $maxParallelToolCalls" (it.each undefined/1/6).
func TestToolExecutorsHandsRawCallsDeclarationsAndResolvedLimit(t *testing.T) {
	raw := []string{`{ "value": 1 }`, `[2, 3]`}
	chunks := []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockToolCall),
		llm.BlockEndChunk(0, llm.ToolCallBlock("one", "custom", raw[0])),
		llm.BlockStartChunk(1, llm.BlockToolCall),
		llm.BlockEndChunk(1, llm.ToolCallBlock("two", "custom", raw[1])),
		llm.UsageChunk(llm.TokenUsage{InputTokens: 5, OutputTokens: 5}),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
	}
	for _, limit := range []any{nil, float64(1), float64(6)} {
		name := "default"
		loopConfig := map[string]any{"agents": []any{}}
		if limit != nil {
			name = fmt.Sprintf("%v", limit)
			loopConfig["maxParallelToolCalls"] = limit
		}
		t.Run(name, func(t *testing.T) {
			adapter := newMockAdapter(chunksEntry(chunks), chunksEntry(textResponse("done")))
			h := toolExecutorsEnv(t, adapter, loopConfig)
			var mu sync.Mutex
			var batches []tools.ToolBatchInput
			h.tools.Spec = &tools.ExecutionSpec{Observe: func(input tools.ToolBatchInput) {
				mu.Lock()
				batches = append(batches, input)
				mu.Unlock()
			}}
			a := h.create(t, "raw-batch", nil)
			root := newIndependentRegistry(t, "custom", &[]string{}, nil)
			if _, err := h.tools.SetRoot(a.Ctx(), root); err != nil {
				t.Fatal(err)
			}
			send(t, a, "go")
			waitIdle(t, a)

			mu.Lock()
			got := slices.Clone(batches)
			mu.Unlock()
			if len(got) != 1 {
				t.Fatalf("batches %d", len(got))
			}
			batch := got[0]
			var arguments []string
			for _, call := range batch.Calls {
				arguments = append(arguments, call.Arguments)
			}
			if !slices.Equal(arguments, raw) {
				t.Fatalf("arguments %v", arguments)
			}
			if batch.Agent == nil || batch.Agent.ID() != "raw-batch" {
				t.Fatalf("agent %v", batch.Agent)
			}
			if batch.Log == nil || batch.Log.Turn != 1 || batch.Log.Step != 1 {
				t.Fatalf("log %+v", batch.Log)
			}
			wantLimit := tools.DefaultMaxParallelToolCalls
			if limit != nil {
				wantLimit = int(limit.(float64))
			}
			if batch.MaxParallelToolCalls != wantLimit {
				t.Fatalf("limit %d, want %d", batch.MaxParallelToolCalls, wantLimit)
			}
			if batch.ToolStep == nil || batch.ToolStep.Agent != batch.Agent {
				t.Fatalf("tool step %+v", batch.ToolStep)
			}
			declarations := batch.ToolStep.Declarations()
			if len(declarations) != 1 || declarations[0] != root.entry {
				t.Fatalf("declarations %v", declarations)
			}
			var ids []string
			for _, event := range eventsOf(a.Session(), session.EventToolResult) {
				ids = append(ids, string(decode[session.ToolResultData](t, event).Message.ToolCallID))
			}
			if !slices.Equal(ids, []string{"one", "two"}) {
				t.Fatalf("results %v", ids)
			}
		})
	}
}
