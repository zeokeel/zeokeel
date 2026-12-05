// Port of selected DSH packages/core/tool-registry-ptc/tests/ptc.spec.ts
// cases against an in-repo fake runtime: provider contribution, the run_code
// dispatch bridge (serialization, abort, JSON normalization, error mapping,
// events, quiescence), the per-program call limit, and host reset.

package toolregistryptc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
)

// fakeRuntime is a scriptable in-repo PtcRuntime: each test sets behavior
// to drive the bindings however it needs.
type fakeRuntime struct {
	ptcruntime.BasePtcRuntime
	language     string
	format       string
	retains      bool
	sandboxMode  sandbox.SandboxMode
	timeout      *ptcruntime.PtcTimeout
	instructions string

	mu       sync.Mutex
	behavior func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error)
	resolve  func(request ptcruntime.PtcRunRequest) (ptcruntime.PtcRunSpec, error)
	requests []ptcruntime.PtcRunRequest
	released []any
}

func (r *fakeRuntime) Language() string {
	if r.language == "" {
		return "typescript"
	}
	return r.language
}
func (r *fakeRuntime) Isolation() string { return "fake" }
func (r *fakeRuntime) ProgramFormat() ptcruntime.PtcProgramFormat {
	if r.format == "" {
		return ptcruntime.FormatFunctionBody
	}
	return r.format
}
func (r *fakeRuntime) RetainsState() bool               { return r.retains }
func (r *fakeRuntime) SandboxMode() sandbox.SandboxMode { return r.sandboxMode }
func (r *fakeRuntime) Timeout() *ptcruntime.PtcTimeout  { return r.timeout }
func (r *fakeRuntime) ExecutionInstructions() string    { return r.instructions }
func (r *fakeRuntime) Release(_ context.Context, owner any) error {
	r.mu.Lock()
	r.released = append(r.released, owner)
	r.mu.Unlock()
	return nil
}

func (r *fakeRuntime) Resolve(request ptcruntime.PtcRunRequest) (ptcruntime.PtcRunSpec, error) {
	r.mu.Lock()
	r.requests = append(r.requests, request)
	resolve := r.resolve
	r.mu.Unlock()
	if resolve != nil {
		return resolve(request)
	}
	if request.TimeoutMs == nil {
		value := 120_000.0
		request.TimeoutMs = &value
	}
	return ptcruntime.PtcRunSpec{PtcRunRequest: request}, nil
}

func (r *fakeRuntime) Run(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
	r.mu.Lock()
	behavior := r.behavior
	r.mu.Unlock()
	if behavior == nil {
		return ptcruntime.PtcRunResult{}, nil
	}
	return behavior(spec)
}

func (r *fakeRuntime) setBehavior(behavior func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error)) {
	r.mu.Lock()
	r.behavior = behavior
	r.mu.Unlock()
}

// runtimePlugin provides a fake runtime as `ctx.ptcRuntime`.
type runtimePlugin struct{ runtime ptcruntime.PtcRuntime }

func (p *runtimePlugin) Name() string { return "fake-ptc-runtime" }
func (p *runtimePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := cordis.Provide(ctx, ptcruntime.Key, p.runtime)
	return err
}

func printed(text string) ptcruntime.PtcRunResult {
	return ptcruntime.PtcRunResult{Output: []ptcruntime.PtcOutput{{Type: "text", Text: text}}}
}

type harness struct {
	root     cordis.Context
	dir      string
	tools    *tools.ToolsService
	prompt   *systemprompt.SystemPrompt
	store    *session.SessionStore
	runtime  *fakeRuntime
	registry *PtcToolRegistry
	fiber    *cordis.Fiber
	agents   int
}

type setupOptions struct {
	config    map[string]any
	noRuntime bool
	runtime   *fakeRuntime
}

func baseServices(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sp.Plugin{}, nil)
	mount(t, root, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	mount(t, root, fslocal.Plugin{}, map[string]any{"cwd": dir})
	mount(t, root, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": dir})
	mount(t, root, &tools.Plugin{}, nil)
	h := &harness{root: root, dir: dir}
	h.tools, _ = cordis.Get(root, tools.Key)
	h.prompt, _ = cordis.Get(root, systemprompt.Key)
	h.store, _ = cordis.Get(root, session.Key)
	return h
}

func setup(t *testing.T, options setupOptions) *harness {
	t.Helper()
	h := baseServices(t)
	if !options.noRuntime {
		h.runtime = options.runtime
		if h.runtime == nil {
			h.runtime = &fakeRuntime{}
		}
		mount(t, h.root, &runtimePlugin{runtime: h.runtime}, nil)
		plugin := &Plugin{}
		var config cordis.Value
		if options.config != nil {
			config = options.config
		}
		h.fiber = mount(t, h.root, plugin, config)
		h.registry = plugin.Registry
		return h
	}
	owner := &capturePlugin{name: "ptc-owner", inject: []string{tools.ServiceName, systemprompt.ServiceName}}
	h.fiber = mount(t, h.root, owner, nil)
	registry, err := NewPtcToolRegistry(owner.ctx, PtcToolRegistryOptions{Name: tools.RunCodeName, Config: options.config})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := registry.MountRoot(); err != nil {
		t.Fatal(err)
	}
	h.registry = registry
	return h
}

func (h *harness) agent(t *testing.T) *agenttest.Stub {
	t.Helper()
	h.agents++
	s, err := h.store.Create(h.root, session.SessionID(fmt.Sprintf("ptc-agent-%d", h.agents)),
		&session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: h.dir}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	return agenttest.WithSession(h.root, s)
}

type echoArgs struct {
	Value string `json:"value"`
}

// registerEcho registers a trivial echo tool; it returns the calls it
// received.
func (h *harness) registerEcho(t *testing.T, name string) func() []string {
	t.Helper()
	var mu sync.Mutex
	var calls []string
	definition, err := tools.DefineTool(tools.DefineToolOptions[echoArgs, string]{
		Name: name, Description: "Echo tool " + name + ".",
		Parameters: tools.ParameterSchemaSpec{tools.Prop("value", tools.ValueSchemaSpec{Type: "string", Required: true})},
		Output: tools.DefineToolOutput[echoArgs, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ echoArgs, value string) []llm.ContentBlock { return []llm.ContentBlock{llm.TextBlock(value)} },
		},
		Execute: func(args echoArgs, _ *tools.ToolExecution) (string, error) {
			mu.Lock()
			calls = append(calls, args.Value)
			mu.Unlock()
			return name + ":" + args.Value, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, definition); err != nil {
		t.Fatal(err)
	}
	return func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(calls) }
}

type runExtras struct {
	agent       agent.Agent
	signal      context.Context
	description *string
	timeoutMs   *float64
	args        map[string]any
	name        string
}

func (h *harness) runCode(t *testing.T, code string, extras runExtras) tools.ToolExecutionResult {
	t.Helper()
	args := map[string]any{"code": code, "description": "Run the test program"}
	if extras.description != nil {
		args["description"] = *extras.description
	}
	if extras.timeoutMs != nil {
		args["timeoutMs"] = *extras.timeoutMs
	}
	for key, value := range extras.args {
		args[key] = value
	}
	encoded, _ := json.Marshal(args)
	signal := extras.signal
	if signal == nil {
		signal = context.Background()
	}
	name := extras.name
	if name == "" {
		name = tools.RunCodeName
	}
	input := tools.ToolBatchInput{Calls: []llm.ContentBlock{llm.ToolCallBlock("call-1", name, string(encoded))}, Signal: signal}
	if extras.agent != nil {
		input.Agent = extras.agent
	}
	batch, err := h.tools.Execute(input)
	if err != nil {
		t.Fatal(err)
	}
	return batch.Results[0].Result
}

func binding(spec ptcruntime.PtcRunSpec, name string) ptcruntime.PtcBindingFunction {
	return spec.Bindings[0].Functions[name]
}

func call(spec ptcruntime.PtcRunSpec, name string, args any) (any, error) {
	return binding(spec, name)(spec.Signal, args)
}

type loggedEvent struct {
	Type string
	Data map[string]any
}

func ptcEvents(t *testing.T, a agent.Agent, eventType string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, event := range a.Session().Events() {
		if event.Type != eventType {
			continue
		}
		encoded, err := json.Marshal(event.Data)
		if err != nil {
			t.Fatal(err)
		}
		var data map[string]any
		_ = json.Unmarshal(encoded, &data)
		out = append(out, data)
	}
	return out
}

func errorCode(result tools.ToolExecutionResult) string {
	if result.Error == nil || result.Error.Info == nil {
		return ""
	}
	return result.Error.Info.Code
}

func valueOf(t *testing.T, result tools.ToolExecutionResult) RunCodeOutput {
	t.Helper()
	if result.IsError {
		t.Fatalf("unexpected error: %+v", result.Error)
	}
	var out RunCodeOutput
	if err := json.Unmarshal(result.Value, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestConfigRejectsInvalidLimits(t *testing.T) {
	for _, field := range []string{"maxSubCallsPerMinute", "maxParallelSubCalls"} {
		for _, value := range []any{0, -1, 1.5} {
			if _, err := ParseConfig(map[string]any{field: value}); err == nil {
				t.Errorf("%s=%v accepted", field, value)
			}
		}
	}
	config, err := ParseConfig(nil)
	if err != nil || config.MaxSubCallsPerMinute != 1024 || config.MaxParallelSubCalls != 10 {
		t.Fatal(config, err)
	}
	h := baseServices(t)
	if _, err := NewPtcToolRegistry(h.root, PtcToolRegistryOptions{Name: "run_code", Config: map[string]any{"maxParallelSubCalls": 0}}); err == nil {
		t.Fatal("direct construction accepted a non-positive parallel limit")
	}
}

func TestModePtcContributesRunCodeAndTheSdkSection(t *testing.T) {
	h := setup(t, setupOptions{})
	h.registerEcho(t, "echo")
	a := h.agent(t)
	step, err := tools.CaptureToolStep(h.tools, a)
	if err != nil {
		t.Fatal(err)
	}
	if names := step.DeclaredNames(); !slices.Equal(names, []string{"run_code"}) {
		t.Fatal(names)
	}
	assembly, err := h.prompt.Assemble(context.Background(), tools.WithAssemblyToolStep(&systemprompt.AssembleContext{Scope: a, Session: a.Session()}, step))
	if err != nil {
		t.Fatal(err)
	}
	if len(assembly.Tools) != 1 || assembly.Tools[0].Name != "run_code" {
		t.Fatal(assembly.Tools)
	}
	mustContain(t, assembly.Tools[0].Description, "Execute a TypeScript program against the available tools", "the BODY of an async function",
		"Each program starts in the Session's current directory.")
	mustNotContain(t, string(assembly.Tools[0].Parameters), "timeoutMs", "sandbox_permissions")
	rendered, err := systemprompt.RenderPrompt(assembly)
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, rendered, PtcOnlyInstruction, "## Writing code for run_code", "echo: {", "/** Echo tool echo. */", "echo: string;")
	if strings.Index(rendered, PtcOnlyInstruction) > strings.Index(rendered, "## Writing code for run_code") {
		t.Fatal("ptc-only rule must precede the SDK")
	}
	// A step that did not declare the entry gets no PTC guidance.
	other, err := h.prompt.Assemble(context.Background(), &systemprompt.AssembleContext{Scope: a, Session: a.Session()})
	if err != nil {
		t.Fatal(err)
	}
	text, _ := systemprompt.RenderPrompt(other)
	mustNotContain(t, text, PtcOnlyInstruction, "## Writing code for run_code")
	// Unloading the registry removes run_code and the SDK section.
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, err := tools.CaptureToolStep(h.tools, a); err == nil {
		t.Fatal("root survived its fiber")
	}
}

func TestDeniesAModelDirectBindingCallAsUnknownTool(t *testing.T) {
	h := setup(t, setupOptions{})
	calls := h.registerEcho(t, "echo")
	result := h.runCode(t, "", runExtras{name: "echo", args: map[string]any{"value": "x"}})
	if !result.IsError || errorCode(result) != "UNKNOWN_TOOL" || len(calls()) != 0 {
		t.Fatal(result)
	}
}

func TestBridgesToolCallsAndLogsOneEventPerDispatch(t *testing.T) {
	h := setup(t, setupOptions{})
	calls := h.registerEcho(t, "echo")
	a := h.agent(t)
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if spec.Program != "program" || !spec.DiscardCompletion || spec.Cwd != h.dir || spec.StateOwner != agent.Agent(a) {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("unexpected spec %+v", spec.PtcRunRequest)
		}
		first, err := call(spec, "echo", map[string]any{"value": "a"})
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		second, _ := call(spec, "echo", map[string]any{"value": "b"})
		return printed(fmt.Sprint(first, ",", second)), nil
	})
	result := h.runCode(t, "program", runExtras{agent: a})
	if got := valueOf(t, result); !slices.Equal(got.Logs, []string{"echo:a,echo:b"}) {
		t.Fatal(got)
	}
	if len(result.Content) != 1 || result.Content[0].Text != "echo:a,echo:b" {
		t.Fatal(result.Content)
	}
	if !slices.Equal(calls(), []string{"a", "b"}) {
		t.Fatal(calls())
	}
	starts := ptcEvents(t, a, EventPtcDispatchStart)
	settles := ptcEvents(t, a, EventPtcDispatch)
	if len(starts) != 2 || len(settles) != 2 {
		t.Fatal(starts, settles)
	}
	if starts[0]["subCallId"] != "call-1:ptc:1" || starts[0]["parentCallId"] != "call-1" || starts[0]["rootCallId"] != "call-1" || starts[0]["name"] != "echo" {
		t.Fatal(starts[0])
	}
	if settles[1]["subCallId"] != "call-1:ptc:2" || settles[1]["isError"] != false {
		t.Fatal(settles[1])
	}
	content, _ := settles[0]["content"].([]any)
	if len(content) != 1 || content[0].(map[string]any)["text"] != "echo:a" {
		t.Fatal(settles[0])
	}
	if args, _ := settles[0]["arguments"].(map[string]any); args["value"] != "a" {
		t.Fatal(settles[0])
	}
	// Sub-dispatch events never derive model messages.
	messages, err := a.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range messages {
		if strings.Contains(fmt.Sprint(message), "echo:a") {
			t.Fatal("sub-call leaked into model context")
		}
	}
}

func TestStructuredValuesAreInspectableWithTheirRenderedText(t *testing.T) {
	h := setup(t, setupOptions{})
	definition, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, map[string]any]{
		Name: "lookup", Description: "Lookup.", Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, map[string]any]{
			Schema: tools.ValueSchemaSpec{Type: "object", AdditionalProperties: tools.Bool(true)},
			Render: func(_ map[string]any, value map[string]any) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock("rendered lookup")}
			},
		},
		Execute: func(map[string]any, *tools.ToolExecution) (map[string]any, error) {
			return map[string]any{"answer": 42.0}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = h.tools.Register(h.root, definition)
	var got any
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		got, _ = call(spec, "lookup", map[string]any{})
		return ptcruntime.PtcRunResult{}, nil
	})
	result := h.runCode(t, "program", runExtras{})
	inspectable, ok := got.(*ptcruntime.PtcInspectableValue)
	if !ok || inspectable.Text != "rendered lookup" || inspectable.Value.(map[string]any)["answer"] != 42.0 {
		t.Fatalf("%#v", got)
	}
	if result.Content[0].Text != "(run_code completed with no output)" {
		t.Fatal(result.Content)
	}
}

func TestRejectsTheProgramSideCallWithTheToolErrorText(t *testing.T) {
	h := setup(t, setupOptions{})
	definition, _ := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "fail", Description: "Fail.", Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(map[string]any, string) []llm.ContentBlock { return nil }},
		Execute: func(map[string]any, *tools.ToolExecution) (string, error) { return "", errors.New("disk on fire") },
	})
	_, _ = h.tools.Register(h.root, definition)
	a := h.agent(t)
	var failure error
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		_, failure = call(spec, "fail", map[string]any{})
		return ptcruntime.PtcRunResult{}, nil
	})
	result := h.runCode(t, "program", runExtras{agent: a})
	if result.IsError || failure == nil || failure.Error() != "disk on fire" {
		t.Fatal(result, failure)
	}
	settles := ptcEvents(t, a, EventPtcDispatch)
	if len(settles) != 1 || settles[0]["isError"] != true {
		t.Fatal(settles)
	}
}

func TestPreExecuteDenyReachesTheProgramAsABindingRejection(t *testing.T) {
	h := setup(t, setupOptions{})
	calls := h.registerEcho(t, "echo")
	_, err := tools.OnPreExecute(h.root, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
		if exec.Name == "echo" {
			if exec.Parent == nil || exec.RootCallID != "call-1" {
				return tools.PreToolDecision{}, errors.New("nested call lacks its parent token")
			}
			return tools.DenyDecision("echo is blocked", &tools.ToolErrorInfo{Name: "PolicyError", Code: "BLOCKED"}), nil
		}
		return next()
	})
	if err != nil {
		t.Fatal(err)
	}
	a := h.agent(t)
	var failure error
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		_, failure = call(spec, "echo", map[string]any{"value": "x"})
		return ptcruntime.PtcRunResult{}, nil
	})
	h.runCode(t, "program", runExtras{agent: a})
	if failure == nil || failure.Error() != "echo is blocked" || len(calls()) != 0 {
		t.Fatal(failure)
	}
	settles := ptcEvents(t, a, EventPtcDispatch)
	if errorInfo, _ := settles[0]["error"].(map[string]any); errorInfo["code"] != "BLOCKED" {
		t.Fatal(settles)
	}
}

func TestRejectsBindingArgumentsThatAreNotLosslessJSON(t *testing.T) {
	h := setup(t, setupOptions{})
	calls := h.registerEcho(t, "echo")
	var failures []error
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		for _, args := range []any{nil, map[string]any{"value": func() {}}} {
			_, err := call(spec, "echo", args)
			failures = append(failures, err)
		}
		return ptcruntime.PtcRunResult{}, nil
	})
	h.runCode(t, "program", runExtras{})
	if len(failures) != 2 || len(calls()) != 0 {
		t.Fatal(failures)
	}
	for _, failure := range failures {
		if failure == nil || !strings.Contains(failure.Error(), "lossless JSON") {
			t.Fatal(failure)
		}
	}
}

func TestDefaultCallLimitAllows2048CallsAndResetsPerProgram(t *testing.T) {
	h := setup(t, setupOptions{})
	calls := h.registerEcho(t, "echo")
	a := h.agent(t)
	message := "run_code exceeded its limit of 2048 tool calls (1024 per minute of its timeout); call 2049 was not dispatched. " +
		"The run_code program may contain an infinite loop. Check loop termination or split the work into smaller run_code calls."
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		for n := 1; n <= 2048; n++ {
			if _, err := call(spec, "echo", map[string]any{"value": fmt.Sprint(n)}); err != nil {
				return ptcruntime.PtcRunResult{}, err
			}
		}
		if _, err := call(spec, "echo", map[string]any{"value": "rejected"}); err == nil || err.Error() != message {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("limit not enforced: %v", err)
		}
		if spec.Signal.Err() == nil {
			return ptcruntime.PtcRunResult{}, errors.New("run signal not aborted")
		}
		if _, err := call(spec, "echo", map[string]any{"value": "caught"}); err == nil || !strings.Contains(err.Error(), "run_code run is over") {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("late call: %v", err)
		}
		return ptcruntime.PtcRunResult{Error: &ptcruntime.PtcRunFailure{Kind: "abort", Message: message}}, nil
	})
	result := h.runCode(t, "program", runExtras{agent: a})
	if errorCode(result) != CODE_RUN_FAILED || !strings.Contains(result.Error.Message, "call 2049 was not dispatched") {
		t.Fatal(result.Error)
	}
	if len(calls()) != 2048 || len(ptcEvents(t, a, EventPtcDispatchStart)) != 2048 || len(ptcEvents(t, a, EventPtcDispatch)) != 2048 {
		t.Fatal(len(calls()))
	}
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		value, err := call(spec, "echo", map[string]any{"value": "next run"})
		return printed(fmt.Sprint(value)), err
	})
	if result := h.runCode(t, "next", runExtras{agent: a}); result.IsError || len(calls()) != 2049 {
		t.Fatal(result.Error)
	}
}

func TestCallLimitUsesTheResolvedTimeout(t *testing.T) {
	for _, c := range []struct {
		requested, resolved float64
		limit               int
	}{
		{30_000, 30_000, 2}, {90_000, 90_000, 6}, {10_000, 10_000, 0}, {600_000, 90_000, 6},
	} {
		h := setup(t, setupOptions{config: map[string]any{"maxSubCallsPerMinute": 4}})
		h.runtime.timeout = &ptcruntime.PtcTimeout{DefaultMs: 120_000, MaxMs: 600_000}
		resolved := c.resolved
		h.runtime.resolve = func(request ptcruntime.PtcRunRequest) (ptcruntime.PtcRunSpec, error) {
			request.TimeoutMs = &resolved
			return ptcruntime.PtcRunSpec{PtcRunRequest: request}, nil
		}
		calls := h.registerEcho(t, "echo")
		h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
			for n := 0; n < c.limit; n++ {
				_, _ = call(spec, "echo", map[string]any{"value": fmt.Sprint(n)})
			}
			_, err := call(spec, "echo", map[string]any{"value": "rejected"})
			want := fmt.Sprintf("limit of %d tool calls (4 per minute of its timeout); call %d was not dispatched", c.limit, c.limit+1)
			if err == nil || !strings.Contains(err.Error(), want) {
				return ptcruntime.PtcRunResult{}, fmt.Errorf("got %v", err)
			}
			return ptcruntime.PtcRunResult{Error: &ptcruntime.PtcRunFailure{Kind: "abort", Message: reasonString(context.Cause(spec.Signal))}}, nil
		})
		requested := c.requested
		result := h.runCode(t, "program", runExtras{timeoutMs: &requested})
		if !result.IsError || errorCode(result) != CODE_RUN_FAILED || len(calls()) != c.limit {
			t.Fatal(c, result.Error)
		}
		if got := h.runtime.requests[0].TimeoutMs; got == nil || *got != c.requested {
			t.Fatal(got)
		}
	}
}

func TestNoFiniteAllowanceWithoutADeadline(t *testing.T) {
	h := setup(t, setupOptions{config: map[string]any{"maxSubCallsPerMinute": 1}})
	h.runtime.resolve = func(request ptcruntime.PtcRunRequest) (ptcruntime.PtcRunSpec, error) {
		request.TimeoutMs = nil
		request.NoTimeout = true
		return ptcruntime.PtcRunSpec{PtcRunRequest: request}, nil
	}
	calls := h.registerEcho(t, "echo")
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		for n := 0; n < 3; n++ {
			if _, err := call(spec, "echo", map[string]any{"value": fmt.Sprint(n)}); err != nil {
				return ptcruntime.PtcRunResult{}, err
			}
		}
		return ptcruntime.PtcRunResult{}, nil
	})
	if result := h.runCode(t, "program", runExtras{}); result.IsError || len(calls()) != 3 {
		t.Fatal(result.Error)
	}
}

func TestCountsFailedValidationAndFailedExecutions(t *testing.T) {
	h := setup(t, setupOptions{config: map[string]any{"maxSubCallsPerMinute": 3}})
	sixty := 60_000.0
	h.runtime.resolve = func(request ptcruntime.PtcRunRequest) (ptcruntime.PtcRunSpec, error) {
		request.TimeoutMs = &sixty
		return ptcruntime.PtcRunSpec{PtcRunRequest: request}, nil
	}
	calls := h.registerEcho(t, "echo")
	var failed atomic.Int32
	definition, _ := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "fail", Description: "Fail a tool call.", Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(map[string]any, string) []llm.ContentBlock { return nil }},
		Execute: func(map[string]any, *tools.ToolExecution) (string, error) {
			failed.Add(1)
			return "", errors.New("tool failed")
		},
	})
	_, _ = h.tools.Register(h.root, definition)
	var problems []string
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := call(spec, "echo", nil); err == nil || !strings.Contains(err.Error(), "lossless JSON") {
			problems = append(problems, fmt.Sprint("nil args: ", err))
		}
		if _, err := call(spec, "echo", map[string]any{}); err == nil {
			problems = append(problems, "missing value accepted")
		}
		if _, err := call(spec, "fail", map[string]any{}); err == nil || err.Error() != "tool failed" {
			problems = append(problems, fmt.Sprint("fail: ", err))
		}
		if _, err := call(spec, "echo", map[string]any{"value": "rejected"}); err == nil || !strings.Contains(err.Error(), "limit of 3 tool calls (3 per minute of its timeout); call 4 was not dispatched") {
			problems = append(problems, fmt.Sprint("limit: ", err))
		}
		return ptcruntime.PtcRunResult{Error: &ptcruntime.PtcRunFailure{Kind: "abort", Message: "aborted"}}, nil
	})
	if result := h.runCode(t, "program", runExtras{}); !result.IsError || len(problems) > 0 || len(calls()) != 0 || failed.Load() != 1 {
		t.Fatal(problems, result.Error)
	}
}

// gated registers a tool whose calls resolve only when the test releases
// them, observing the run-scoped abort like a real tool.
type gated struct {
	mu    sync.Mutex
	gates []chan struct{}
	live  int
	peak  int
	order []string
}

func (h *harness) registerGated(t *testing.T, name string, safe bool) *gated {
	t.Helper()
	g := &gated{}
	options := tools.DefineToolOptions[struct {
		ID string `json:"id"`
	}, string]{
		Name: name, Description: "Gated tool " + name + ".",
		Parameters: tools.ParameterSchemaSpec{tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true})},
		Output: tools.DefineToolOutput[struct {
			ID string `json:"id"`
		}, string]{Schema: tools.ValueSchemaSpec{Type: "string"}, Render: func(_ struct {
			ID string `json:"id"`
		}, value string) []llm.ContentBlock {
			return []llm.ContentBlock{llm.TextBlock(value)}
		}},
		Execute: func(args struct {
			ID string `json:"id"`
		}, exec *tools.ToolExecution) (string, error) {
			gate := make(chan struct{})
			g.mu.Lock()
			g.order = append(g.order, "start:"+args.ID)
			g.live++
			g.peak = max(g.peak, g.live)
			g.gates = append(g.gates, gate)
			g.mu.Unlock()
			select {
			case <-gate:
			case <-exec.Signal.Done():
			}
			g.mu.Lock()
			g.live--
			g.order = append(g.order, "end:"+args.ID)
			g.mu.Unlock()
			return name + ":" + args.ID, nil
		},
	}
	if safe {
		options.IsConcurrencySafe = func(struct {
			ID string `json:"id"`
		}) bool {
			return true
		}
	}
	definition, err := tools.DefineTool(options)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, definition); err != nil {
		t.Fatal(err)
	}
	return g
}

func (g *gated) pending() int { g.mu.Lock(); defer g.mu.Unlock(); return len(g.gates) }
func (g *gated) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.gates) > 0 {
		close(g.gates[0])
		g.gates = g.gates[1:]
	}
}
func (g *gated) releaseAll() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, gate := range g.gates {
		close(gate)
	}
	g.gates = nil
}
func (g *gated) snapshot() []string { g.mu.Lock(); defer g.mu.Unlock(); return slices.Clone(g.order) }

// parallel starts binding calls concurrently, like Promise.all.
func parallel(spec ptcruntime.PtcRunSpec, name string, ids ...string) func() []string {
	results := make([]string, len(ids))
	var wait sync.WaitGroup
	for index, id := range ids {
		wait.Add(1)
		go func() {
			defer wait.Done()
			value, err := call(spec, name, map[string]any{"id": id})
			if err != nil {
				results[index] = "error:" + err.Error()
				return
			}
			results[index] = fmt.Sprint(value)
		}()
		// Submission order: each call is queued before the next starts.
		time.Sleep(2 * time.Millisecond)
	}
	return func() []string { wait.Wait(); return results }
}

func TestOverlapsConcurrencySafeCalls(t *testing.T) {
	h := setup(t, setupOptions{})
	g := h.registerGated(t, "safe_read", true)
	a := h.agent(t)
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		all := parallel(spec, "safe_read", "a", "b", "c")
		eventually(t, func() bool { return g.pending() == 3 })
		g.releaseAll()
		return printed(strings.Join(all(), ",")), nil
	})
	result := h.runCode(t, "program", runExtras{agent: a})
	if got := valueOf(t, result); got.Logs[0] != "safe_read:a,safe_read:b,safe_read:c" || g.peak != 3 {
		t.Fatal(got, g.peak)
	}
	starts := ptcEvents(t, a, EventPtcDispatchStart)
	var ids []string
	for _, start := range starts {
		ids = append(ids, start["subCallId"].(string))
	}
	if !slices.Equal(ids, []string{"call-1:ptc:1", "call-1:ptc:2", "call-1:ptc:3"}) || len(ptcEvents(t, a, EventPtcDispatch)) != 3 {
		t.Fatal(ids)
	}
}

func TestAnExclusiveCallBarsOverlap(t *testing.T) {
	h := setup(t, setupOptions{})
	safe := h.registerGated(t, "safe_read", true)
	writer := h.registerGated(t, "writer", false)
	var order []string
	var orderMu sync.Mutex
	record := func(entry string) { orderMu.Lock(); order = append(order, entry); orderMu.Unlock() }
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		reads := parallel(spec, "safe_read", "r1", "r2")
		write := parallel(spec, "writer", "w")
		late := parallel(spec, "safe_read", "r3")
		eventually(t, func() bool { return safe.pending() == 2 })
		time.Sleep(20 * time.Millisecond)
		if writer.pending() != 0 {
			record("writer overlapped reads")
		}
		safe.releaseAll()
		eventually(t, func() bool { return writer.pending() == 1 })
		time.Sleep(20 * time.Millisecond)
		if safe.pending() != 0 {
			record("late read overlapped the writer")
		}
		writer.release()
		eventually(t, func() bool { return safe.pending() == 1 })
		safe.releaseAll()
		reads()
		write()
		late()
		return ptcruntime.PtcRunResult{}, nil
	})
	if result := h.runCode(t, "program", runExtras{}); result.IsError || len(order) > 0 {
		t.Fatal(order, result.Error)
	}
	if writer.peak != 1 {
		t.Fatal(writer.peak)
	}
}

func TestMaxParallelSubCallsCapsTheOverlapWindow(t *testing.T) {
	h := setup(t, setupOptions{config: map[string]any{"maxParallelSubCalls": 2}})
	g := h.registerGated(t, "safe_read", true)
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		all := parallel(spec, "safe_read", "a", "b", "c", "d")
		for released := 0; released < 4; released++ {
			eventually(t, func() bool { return g.pending() >= 1 })
			time.Sleep(5 * time.Millisecond)
			g.release()
		}
		all()
		return ptcruntime.PtcRunResult{}, nil
	})
	if result := h.runCode(t, "program", runExtras{}); result.IsError || g.peak != 2 {
		t.Fatal(g.peak, result.Error)
	}
}

func TestAbortsActiveCallsAbandonsQueuedAndDrainsLogs(t *testing.T) {
	h := setup(t, setupOptions{config: map[string]any{"maxSubCallsPerMinute": 1, "maxParallelSubCalls": 1}})
	a := h.agent(t)
	queued := h.registerEcho(t, "queued")
	entered := make(chan struct{})
	var cleaned atomic.Bool
	definition, _ := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "active", Description: "Wait for cancellation.", Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(map[string]any, string) []llm.ContentBlock { return nil }},
		Execute: func(_ map[string]any, exec *tools.ToolExecution) (string, error) {
			close(entered)
			<-exec.Signal.Done()
			cleaned.Store(true)
			return "", context.Cause(exec.Signal)
		},
	})
	_, _ = h.tools.Register(h.root, definition)
	var outcomes []string
	var outcomesMu sync.Mutex
	var problem error
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		var wait sync.WaitGroup
		wait.Add(2)
		go func() {
			defer wait.Done()
			if _, err := call(spec, "active", map[string]any{}); err != nil {
				outcomesMu.Lock()
				outcomes = append(outcomes, "active canceled")
				outcomesMu.Unlock()
			}
		}()
		<-entered
		go func() {
			defer wait.Done()
			if _, err := call(spec, "queued", map[string]any{"value": "queued"}); err != nil {
				outcomesMu.Lock()
				outcomes = append(outcomes, "queued abandoned")
				outcomesMu.Unlock()
			}
		}()
		eventually(t, func() bool { return spec.Signal.Err() == nil && len(h.runtime.requests) > 0 })
		time.Sleep(10 * time.Millisecond)
		if _, err := call(spec, "queued", map[string]any{"value": "excess"}); err == nil || !strings.Contains(err.Error(), "limit of 2 tool calls (1 per minute of its timeout); call 3 was not dispatched") {
			problem = fmt.Errorf("excess: %v", err)
		}
		wait.Wait()
		return ptcruntime.PtcRunResult{Error: &ptcruntime.PtcRunFailure{Kind: "abort", Message: "execution canceled"}}, nil
	})
	result := h.runCode(t, "program", runExtras{agent: a})
	if problem != nil || errorCode(result) != CODE_RUN_FAILED || !cleaned.Load() || len(queued()) != 0 {
		t.Fatal(problem, result.Error)
	}
	slices.Sort(outcomes)
	if !slices.Equal(outcomes, []string{"active canceled", "queued abandoned"}) {
		t.Fatal(outcomes)
	}
	starts := ptcEvents(t, a, EventPtcDispatchStart)
	settles := ptcEvents(t, a, EventPtcDispatch)
	if len(starts) != 1 || starts[0]["name"] != "active" || len(settles) != 1 || settles[0]["isError"] != true {
		t.Fatal(starts, settles)
	}
}

func TestAbortingTheOuterSignalAbortsInFlightSubDispatches(t *testing.T) {
	h := setup(t, setupOptions{})
	g := h.registerGated(t, "safe_read", true)
	outer, cancel := context.WithCancel(context.Background())
	var settled []string
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		all := parallel(spec, "safe_read", "a")
		eventually(t, func() bool { return g.pending() == 1 })
		cancel()
		settled = all()
		<-spec.Signal.Done()
		return ptcruntime.PtcRunResult{Error: &ptcruntime.PtcRunFailure{Kind: "abort", Message: "execution canceled"}}, nil
	})
	result := h.runCode(t, "program", runExtras{signal: outer})
	if !result.IsError || errorCode(result) != tools.ToolAborted || !strings.HasPrefix(settled[0], "error:") {
		t.Fatal(result.Error, settled)
	}
}

func TestForwardsContextsAndTerminalConclusionOntoRunCode(t *testing.T) {
	h := setup(t, setupOptions{})
	definition, _ := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "finish", Description: "Finish the turn.", Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			}},
		Execute: func(_ map[string]any, exec *tools.ToolExecution) (string, error) {
			exec.DeferContext(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("deferred note")}, llm.MessageSource{Kind: "test"}))
			exec.ConcludeTurn()
			return "done", nil
		},
	})
	_, _ = h.tools.Register(h.root, definition)
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		_, err := call(spec, "finish", map[string]any{})
		return ptcruntime.PtcRunResult{}, err
	})
	batch, err := h.tools.Execute(tools.ToolBatchInput{Calls: []llm.ContentBlock{llm.ToolCallBlock("call-1", "run_code", `{"code":"x","description":"Finish"}`)}, Signal: context.Background()})
	if err != nil {
		t.Fatal(err)
	}
	if !batch.Concluded || len(batch.AdditionalContexts) != 1 || !strings.Contains(fmt.Sprint(batch.AdditionalContexts[0].Content), "deferred note") {
		t.Fatalf("%+v", batch)
	}
}

func TestMissingRuntimeIsAStructuredError(t *testing.T) {
	h := setup(t, setupOptions{noRuntime: true})
	result := h.runCode(t, "program", runExtras{})
	if !result.IsError || errorCode(result) != tools.ToolContextUnavailable || !strings.Contains(result.Error.Message, `mode "ptc" requires a PTC runtime`) {
		t.Fatal(result.Error)
	}
	a := h.agent(t)
	step, err := tools.CaptureToolStep(h.tools, a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.prompt.Assemble(context.Background(), tools.WithAssemblyToolStep(&systemprompt.AssembleContext{Scope: a, Session: a.Session()}, step)); err == nil {
		t.Fatal("assembly without a runtime must fail")
	}
}

func TestRejectsAWhitespaceOnlyDescription(t *testing.T) {
	h := setup(t, setupOptions{})
	blank := "   "
	result := h.runCode(t, "program", runExtras{description: &blank})
	if !result.IsError || !strings.Contains(result.Error.Message, "invalid description: expected a non-empty string") || len(h.runtime.requests) != 0 {
		t.Fatal(result.Error)
	}
}

func TestPresentsTheDescriptionAsTheExecuteCardTitle(t *testing.T) {
	h := setup(t, setupOptions{})
	view := h.registry.Entry().PresentCall(json.RawMessage(`{"code":"inspect(1)","description":"Count markers"}`))
	generic, ok := view.(tools.GenericCallView)
	if !ok || generic.Title != "Count markers" || generic.Kind != "execute" || generic.RawInput != "inspect(1)" {
		t.Fatalf("%#v", view)
	}
}

func TestClassifiesRuntimeRejections(t *testing.T) {
	h := setup(t, setupOptions{})
	h.runtime.setBehavior(func(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		return ptcruntime.PtcRunResult{}, errors.New("worker crashed")
	})
	result := h.runCode(t, "program", runExtras{})
	if errorCode(result) != CODE_RUN_FAILED || result.Error.Message != "code run failed: worker crashed" {
		t.Fatal(result.Error)
	}
	h.runtime.setBehavior(func(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		return ptcruntime.PtcRunResult{}, ptcruntime.NewPtcRuntimeError("busy", ptcruntime.PTC_RUNTIME_CONFLICT, nil)
	})
	if result := h.runCode(t, "program", runExtras{}); errorCode(result) != ptcruntime.PTC_RUNTIME_CONFLICT {
		t.Fatal(result.Error)
	}
	h.runtime.setBehavior(func(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		return ptcruntime.PtcRunResult{Output: []ptcruntime.PtcOutput{{Type: "text", Text: "partial\n"}},
			Error: &ptcruntime.PtcRunFailure{Kind: "exception", Message: "boom"}}, nil
	})
	result = h.runCode(t, "program", runExtras{})
	if errorCode(result) != CODE_RUN_FAILED || result.Error.Message != "code run failed (exception): boom\nCaptured output:\npartial\n" {
		t.Fatalf("%q", result.Error.Message)
	}
}

func TestAdvertisesTimeoutAndSandboxControlsOnlyWhenSupported(t *testing.T) {
	h := setup(t, setupOptions{runtime: &fakeRuntime{
		format: ptcruntime.FormatRepl, instructions: "Top-level await is supported.",
		timeout: &ptcruntime.PtcTimeout{DefaultMs: 120_000, MaxMs: 600_000}, sandboxMode: sandbox.ModeReadOnly,
	}})
	schema, err := tools.ProjectToolSchema(h.registry.Entry(), false)
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, schema.Description, "Execute a TypeScript program against the available tools", "Top-level await is supported.",
		"Nested tools retain their own policies and approvals")
	mustNotContain(t, schema.Description, "the BODY of an async function")
	mustContain(t, string(schema.Parameters), "Default 120000; capped at 600000", `"sandbox_permissions"`, `"justification"`)
	if strings.Index(string(schema.Parameters), `"code"`) > strings.Index(string(schema.Parameters), `"description"`) {
		t.Fatal("code must precede description")
	}
	plain := setup(t, setupOptions{})
	result := plain.runCode(t, "program", runExtras{args: map[string]any{"timeoutMs": 1000}})
	if !result.IsError || !strings.Contains(result.Error.Message, "timeoutMs is not available for this PTC runtime") {
		t.Fatal(result.Error)
	}
	result = plain.runCode(t, "program", runExtras{args: map[string]any{"sandbox_permissions": "workspace-write", "justification": "x"}})
	if !result.IsError || !strings.Contains(result.Error.Message, "sandbox_permissions and justification are not available") {
		t.Fatal(result.Error)
	}
}

func TestHostResetClearsTheOwnerAndQueuesANotice(t *testing.T) {
	h := setup(t, setupOptions{runtime: &fakeRuntime{retains: true}})
	a := h.agent(t)
	var injected []llm.Message
	stub := &injectingAgent{Stub: a, inject: func(message llm.Message) { injected = append(injected, message) }}
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if spec.StateOwner != agent.Agent(stub) {
			return ptcruntime.PtcRunResult{}, errors.New("state owner is not the agent")
		}
		return ptcruntime.PtcRunResult{}, nil
	})
	if result := h.runCode(t, "program", runExtras{agent: stub}); result.IsError {
		t.Fatal(result.Error)
	}
	if err := h.registry.Reset(stub); err != nil {
		t.Fatal(err)
	}
	if len(h.runtime.released) != 1 || h.runtime.released[0] != agent.Agent(stub) {
		t.Fatal(h.runtime.released)
	}
	if len(injected) != 1 || injected[0].Source.Kind != SourcePtcMode || !strings.Contains(injected[0].Content[0].Text, "Program environment reset") {
		t.Fatal(injected)
	}
	plain := setup(t, setupOptions{})
	var resetErr *CodeResetFailedError
	if err := plain.registry.Reset(plain.agent(t)); !errors.As(err, &resetErr) || err.Error() != "The PTC runtime does not retain an environment" {
		t.Fatal(err)
	}
	// Reset stays outside the model schema and SDK.
	schema, _ := tools.ProjectToolSchema(h.registry.Entry(), false)
	mustNotContain(t, schema.Description+string(schema.Parameters), "reset")
}

type injectingAgent struct {
	*agenttest.Stub
	inject func(llm.Message)
}

func (a *injectingAgent) Inject(message llm.Message) error {
	a.inject(message)
	return nil
}

func TestIncludedRegistryBindsOnlyItsOwnRegistrations(t *testing.T) {
	h := baseServices(t)
	if _, err := h.tools.SetRoot(h.root, tools.NewNativeToolRegistry("")); err != nil {
		t.Fatal(err)
	}
	runtime := &fakeRuntime{retains: true, format: ptcruntime.FormatRepl, instructions: "Top-level await is supported; the last expression is returned.",
		timeout: &ptcruntime.PtcTimeout{DefaultMs: 120_000, MaxMs: 600_000}}
	var bodies atomic.Int32
	private, _ := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "cua", Description: "Operate the test computer.", Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			}},
		Execute: func(map[string]any, *tools.ToolExecution) (string, error) {
			bodies.Add(1)
			return "private result", nil
		},
	})
	description := "Run computer operations through cua."
	owner := &capturePlugin{name: "cua-programs", inject: []string{tools.ServiceName}}
	var programs *PtcToolRegistry
	owner.apply = func(ctx cordis.Context) error {
		var err error
		if programs, err = NewPtcToolRegistry(ctx, PtcToolRegistryOptions{Name: "cua_run_code", Description: &description, Runtime: runtime}); err != nil {
			return err
		}
		if _, err := programs.Register(private); err != nil {
			return err
		}
		_, err = h.tools.Include(ctx, programs)
		return err
	}
	mount(t, h.root, owner, nil)
	a := h.agent(t)
	if got, _ := h.tools.Get("cua", a); got != nil {
		t.Fatal("binding leaked as a direct tool")
	}
	if bound, _ := programs.Bindings(a, nil); len(bound) != 1 || bound[0] != private {
		t.Fatal(bound)
	}
	entry, _ := h.tools.Get("cua_run_code", a)
	if entry != programs.Entry() {
		t.Fatal("entry not offered")
	}
	schema, _ := tools.ProjectToolSchema(entry, false)
	mustContain(t, schema.Description, description, runtime.instructions)
	mustContain(t, string(schema.Parameters), "Default 120000; capped at 600000")
	step, _ := tools.CaptureToolStep(h.tools, a)
	var problem error
	runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if spec.StateOwner != agent.Agent(a) || len(spec.Bindings[0].Functions) != 1 {
			problem = fmt.Errorf("spec %+v", spec.PtcRunRequest)
		}
		value, err := call(spec, "cua", map[string]any{})
		if err != nil || value != "private result" {
			problem = fmt.Errorf("binding %v %v", value, err)
		}
		return printed("private result"), nil
	})
	batch, err := h.tools.Execute(tools.ToolBatchInput{
		Calls: []llm.ContentBlock{llm.ToolCallBlock("program", "cua_run_code", `{"code":"await cua.inspect()","description":"Inspect the current computer"}`)},
		Agent: a, ToolStep: step, Signal: context.Background(),
	})
	if err != nil || problem != nil || batch.Results[0].Result.IsError || bodies.Load() != 1 {
		t.Fatal(err, problem, batch.Results[0].Result.Error)
	}
	direct, _ := h.tools.Execute(tools.ToolBatchInput{Calls: []llm.ContentBlock{llm.ToolCallBlock("direct", "cua", `{}`)}, Agent: a, ToolStep: step, Signal: context.Background()})
	if errorCode(direct.Results[0].Result) != "UNKNOWN_TOOL" {
		t.Fatal(direct.Results[0].Result)
	}
}

func TestRejectsUnsupportedRuntimeLanguages(t *testing.T) {
	h := baseServices(t)
	for _, language := range []string{"python", "ruby", "constructor"} {
		_, err := NewPtcToolRegistry(h.root, PtcToolRegistryOptions{Name: "unsupported_program", Runtime: &fakeRuntime{language: language}})
		var unavailable *tools.ToolContextUnavailableError
		if !errors.As(err, &unavailable) || unavailable.Code != tools.ToolContextUnavailable {
			t.Fatal(language, err)
		}
	}
}
