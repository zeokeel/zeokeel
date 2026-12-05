// Port of DSH packages/guard/timeout-policy/tests/timeout-policy.spec.ts.
//
// The timeout-wins cases run on real timers with the DSH budgets (100ms)
// instead of vitest fake timers; the cooperative tools settle only when
// their exec.Signal is cancelled, so the outcome is still deterministic.

package timeoutpolicy

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

type world struct {
	root  cordis.Context
	tools *tools.ToolsService
}

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("%s: %v", plugin.Name(), fiber.Error())
	}
	return fiber
}

// spine mounts the registry spine (DSH: SessionProjectionRegistry,
// SystemPrompt, ToolRuntime) and, when root is nil, the native root plugin.
func spine(t *testing.T, root *tools.NativeToolRegistry) *world {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	mount(t, ctx, session.Plugin{}, nil)
	mount(t, ctx, sp.Plugin{}, nil)
	mount(t, ctx, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	mount(t, ctx, &tools.Plugin{}, nil)
	svc, _ := cordis.Get(ctx, tools.Key)
	if root == nil {
		mount(t, ctx, toolregistrynative.Plugin{}, nil)
	} else if _, err := svc.SetRoot(ctx, root); err != nil {
		t.Fatal(err)
	}
	return &world{root: ctx, tools: svc}
}

// setup mounts the spine and the zero-config timeout-policy enforcer.
func setup(t *testing.T, root *tools.NativeToolRegistry) *world {
	t.Helper()
	w := spine(t, root)
	mount(t, w.root, &Plugin{}, nil)
	return w
}

// contentTool is DSH defineContentToolFixture: the value is the content.
func contentTool(t *testing.T, name string, timeoutMs float64, execute func(exec *tools.ToolExecution) ([]llm.ContentBlock, error)) *tools.ToolDefinition {
	t.Helper()
	tool, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, []llm.ContentBlock]{
		Name: name, Description: "d", Parameters: tools.ParameterSchemaSpec{}, TimeoutMs: timeoutMs,
		Output: tools.DefineToolOutput[map[string]any, []llm.ContentBlock]{
			Schema: tools.ValueSchemaSpec{Type: "json"},
			Render: func(_ map[string]any, value []llm.ContentBlock) []llm.ContentBlock { return value },
		},
		Execute: func(_ map[string]any, exec *tools.ToolExecution) ([]llm.ContentBlock, error) { return execute(exec) },
	})
	if err != nil {
		t.Fatal(err)
	}
	return tool
}

func (w *world) register(t *testing.T, tool *tools.ToolDefinition) {
	t.Helper()
	if _, err := w.tools.Register(w.root, tool); err != nil {
		t.Fatal(err)
	}
}

// execute is DSH executeToolFixture: one call through the real pipeline.
func (w *world) execute(t *testing.T, callID, name string, signal context.Context) tools.ToolExecutionResult {
	t.Helper()
	pipeline, err := tools.NewToolExecutionPipeline(w.root, tools.ToolExecutionSource{
		Get: func(name string, viewing any, _ *tools.ToolStep) (*tools.ToolDefinition, error) {
			return w.tools.Get(name, viewing)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	prepared := pipeline.Prepare(tools.ToolExecutionInput{
		CallID: llm.ToolCallID(callID), Name: name, Arguments: json.RawMessage(`{}`), Signal: signal,
	})
	if prepared.Kind != tools.StageDispatch {
		return pipeline.Complete(prepared.Exec, tools.ScheduledToolDispatch{Kind: prepared.Kind, Result: prepared.Result})
	}
	return pipeline.Complete(prepared.Exec, pipeline.Dispatch(prepared.Exec))
}

var ok = []llm.ContentBlock{llm.TextBlock("ok")}

// cooperative settles only when its exec.Signal is cancelled.
func cooperative(exec *tools.ToolExecution) ([]llm.ContentBlock, error) {
	<-exec.Signal.Done()
	return []llm.ContentBlock{llm.TextBlock("stopped cooperatively")}, nil
}

// abortThrowing returns its own upstream-abort error when cancelled
// (web-provider shape).
func abortThrowing(exec *tools.ToolExecution) ([]llm.ContentBlock, error) {
	<-exec.Signal.Done()
	return nil, dsherror.New("web fetch aborted", "WEB_ABORTED", nil)
}

var timeoutFailure = &tools.ToolFailure{
	Message: "tool call timed out after 100ms",
	Info:    &tools.ToolErrorInfo{Name: "ToolTimeoutError", Code: "TOOL_TIMEOUT"},
}

func expectTimeout(t *testing.T, result tools.ToolExecutionResult) {
	t.Helper()
	if !result.IsError || !reflect.DeepEqual(result.Error, timeoutFailure) || result.Value != nil {
		t.Fatalf("%+v", result)
	}
	if !reflect.DeepEqual(result.Content, []llm.ContentBlock{llm.TextBlock("Error: tool call timed out after 100ms")}) {
		t.Fatalf("%+v", result.Content)
	}
}

// probe records the exec.Signal one stage sees.
type probe struct{ seen context.Context }

func TestDelegatesAToolWithNoDeclaredBudgetUnchanged(t *testing.T) {
	w := setup(t, nil)
	w.register(t, contentTool(t, "probe", 0, func(*tools.ToolExecution) ([]llm.ContentBlock, error) { return ok, nil }))
	// The pipeline always fuses the caller signal into the body's signal, so
	// the observation point is a tools/execute wrapper registered after
	// (inside) timeout-policy.
	var p probe
	if _, err := tools.OnExecute(w.root, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.ToolExecutionResult, error)) (tools.ToolExecutionResult, error) {
		p.seen = exec.Signal
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	upstream, cancel := context.WithCancel(context.Background())
	defer cancel()
	if result := w.execute(t, "c1", "probe", upstream); result.IsError {
		t.Fatalf("%+v", result)
	}
	if p.seen != upstream {
		t.Fatal("exec.Signal was replaced for a tool with no budget")
	}
}

func TestABudgetedToolThatReturnsFastKeepsItsOwnResult(t *testing.T) {
	w := setup(t, nil)
	w.register(t, contentTool(t, "fast", 10_000, func(*tools.ToolExecution) ([]llm.ContentBlock, error) { return ok, nil }))
	result := w.execute(t, "c1", "fast", context.Background())
	if result.IsError || result.Error != nil || !reflect.DeepEqual(result.Content, ok) || string(result.Value) != `[{"type":"text","text":"ok"}]` {
		t.Fatalf("%+v value=%s", result, result.Value)
	}
}

func TestABudgetedToolReceivesTheDerivedDeadlineSignal(t *testing.T) {
	w := setup(t, nil)
	w.register(t, contentTool(t, "probe", 10_000, func(*tools.ToolExecution) ([]llm.ContentBlock, error) { return ok, nil }))
	var p probe
	if _, err := tools.OnExecute(w.root, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.ToolExecutionResult, error)) (tools.ToolExecutionResult, error) {
		p.seen = exec.Signal
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	upstream, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.execute(t, "c1", "probe", upstream)
	if p.seen == nil || p.seen == upstream {
		t.Fatal("the budgeted tool did not receive the derived deadline signal")
	}
}

func TestRestoresTheCallerSignalForPostExecute(t *testing.T) {
	w := setup(t, nil)
	w.register(t, contentTool(t, "fast", 10_000, func(*tools.ToolExecution) ([]llm.ContentBlock, error) { return ok, nil }))
	var post context.Context
	if _, err := tools.OnPostExecute(w.root, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		post = exec.Signal
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	upstream, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.execute(t, "c1", "fast", upstream)
	if post != upstream {
		t.Fatal("post-execute did not see the caller signal")
	}
}

func TestReplacesACooperativeToolResultWithToolTimeout(t *testing.T) {
	w := setup(t, nil)
	w.register(t, contentTool(t, "slow", 100, cooperative))
	expectTimeout(t, w.execute(t, "c1", "slow", context.Background()))
}

func TestReadsTheBudgetFromTheDefinitionTheRootResolves(t *testing.T) {
	root := tools.NewNativeToolRegistry("")
	w := setup(t, root)
	// Plugins register through the tools service; registering in the root
	// leaves the call's definition as the only source.
	if _, err := root.Register(contentTool(t, "slow", 100, cooperative)); err != nil {
		t.Fatal(err)
	}
	result := w.execute(t, "c1", "slow", context.Background())
	if result.Error == nil || !reflect.DeepEqual(result.Error.Info, timeoutFailure.Info) {
		t.Fatalf("%+v", result.Error)
	}
}

func TestReplacesAProviderOwnedAbortErrorWithToolTimeout(t *testing.T) {
	w := setup(t, nil)
	w.register(t, contentTool(t, "aborter", 100, abortThrowing))
	expectTimeout(t, w.execute(t, "c1", "aborter", context.Background()))
}

func TestPreservesRegistryAbortedWhenTheCallerAbortsFirst(t *testing.T) {
	w := setup(t, nil)
	entered := make(chan struct{})
	w.register(t, contentTool(t, "slow", 100, func(exec *tools.ToolExecution) ([]llm.ContentBlock, error) {
		close(entered)
		return cooperative(exec)
	}))
	upstream, cancel := context.WithCancelCause(context.Background())
	go func() {
		<-entered
		cancel(context.Canceled)
	}()
	result := w.execute(t, "c1", "slow", upstream)
	want := &tools.ToolFailure{Message: "tool call aborted", Info: &tools.ToolErrorInfo{Name: "AbortError", Code: tools.ToolAborted}}
	if !result.IsError || !reflect.DeepEqual(result.Error, want) || result.Content[0].Text != "Error: tool call aborted" {
		t.Fatalf("%+v", result)
	}
}

func TestPreservesToolTimeoutWhenTheDeadlineWinsBeforeALaterCallerAbort(t *testing.T) {
	w := setup(t, nil)
	sawAbort := make(chan struct{})
	releaseCleanup := make(chan struct{})
	w.register(t, contentTool(t, "slow-cleanup", 100, func(exec *tools.ToolExecution) ([]llm.ContentBlock, error) {
		<-exec.Signal.Done()
		close(sawAbort)
		<-releaseCleanup
		return []llm.ContentBlock{llm.TextBlock("cleanup complete")}, nil
	}))
	upstream, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-sawAbort
		cancel()
		close(releaseCleanup)
	}()
	result := w.execute(t, "timeout-first", "slow-cleanup", upstream)
	if !result.IsError || !reflect.DeepEqual(result.Error, timeoutFailure) {
		t.Fatalf("%+v", result.Error)
	}
}

func TestExposesTheOwnedCodeConstant(t *testing.T) {
	if TOOL_TIMEOUT != "TOOL_TIMEOUT" {
		t.Fatal(TOOL_TIMEOUT)
	}
}

func TestRemovesItsListenerWhenThePluginFiberDisposes(t *testing.T) {
	w := spine(t, nil)
	w.register(t, contentTool(t, "probe", 10_000, func(*tools.ToolExecution) ([]llm.ContentBlock, error) { return ok, nil }))
	fiber := mount(t, w.root, &Plugin{}, nil)
	var p probe
	if _, err := tools.OnExecute(w.root, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.ToolExecutionResult, error)) (tools.ToolExecutionResult, error) {
		p.seen = exec.Signal
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	upstream, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.execute(t, "c1", "probe", upstream)
	if p.seen == upstream {
		t.Fatal("timeout-policy did not wrap the budgeted tool")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	w.execute(t, "c2", "probe", upstream)
	if p.seen != upstream {
		t.Fatal("timeout-policy still wraps after disposal")
	}
}

func TestLoaderRowKeepsNameAndInject(t *testing.T) {
	plugin := &Plugin{}
	if plugin.Name() != "timeout-policy" || !reflect.DeepEqual(plugin.Inject(), []string{"tools"}) {
		t.Fatal(plugin.Name(), plugin.Inject())
	}
	w := spine(t, nil)
	w.register(t, contentTool(t, "fast", 5_000, func(*tools.ToolExecution) ([]llm.ContentBlock, error) { return ok, nil }))
	fiber := mount(t, w.root, plugin, nil)
	if result := w.execute(t, "c1", "fast", context.Background()); result.IsError {
		t.Fatalf("%+v", result)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
}
