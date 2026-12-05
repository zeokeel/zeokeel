// Port of DSH packages/spill/spill-policy/tests/spill-policy.spec.ts, the
// `tools/ptc-dispatch-log` cases: the durable `tool/ptc-dispatch` copy of an
// oversized sub-result is bounded while the program value stays whole.
//
// DSH drives the Node PTC runtime; the Go case drives the real PTC registry
// (`core/tool-registry-ptc`) with a scripted runtime that calls the real
// binding, so the dispatch-log waterfall, the sub-call id, the durable event
// and the spill backend are the shipped ones.

package spillpolicy

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistryptc "github.com/zeokeel/zeokeel/packages/core/tool-registry-ptc"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	tokenmeter "github.com/zeokeel/zeokeel/packages/llm/token-meter"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/spill/spill"
)

// hugeReadRuntime is the scripted PTC runtime: the program calls the
// `tools.huge_read` binding once and the runtime returns its value untouched,
// exactly what the Node runtime hands back to the program.
type hugeReadRuntime struct {
	ptcruntime.BasePtcRuntime
	// seen is the text the program received from the binding (the program
	// value the model never sees directly).
	seen string
}

func (*hugeReadRuntime) Language() string  { return "typescript" }
func (*hugeReadRuntime) Isolation() string { return "fixture" }

func (*hugeReadRuntime) Resolve(request ptcruntime.PtcRunRequest) (ptcruntime.PtcRunSpec, error) {
	if request.Cwd == "" {
		request.Cwd = "."
	}
	timeout := 120_000.0
	request.TimeoutMs = &timeout
	return ptcruntime.PtcRunSpec{PtcRunRequest: request}, nil
}

func (r *hugeReadRuntime) Run(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
	for _, namespace := range spec.Bindings {
		if namespace.Global != "tools" {
			continue
		}
		read, ok := namespace.Functions["huge_read"]
		if !ok {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("missing huge_read binding")
		}
		value, err := read(context.Background(), map[string]any{})
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		text := fmt.Sprint(value)
		if inspectable, ok := value.(*ptcruntime.PtcInspectableValue); ok {
			text = inspectable.Text
			if text == "" {
				text = fmt.Sprint(inspectable.Value)
			}
		}
		r.seen = text
		return ptcruntime.PtcRunResult{Output: []ptcruntime.PtcOutput{}, Value: text, HasValue: true}, nil
	}
	return ptcruntime.PtcRunResult{}, fmt.Errorf("missing tools namespace")
}

// ptcWorld is the PTC spine plus the policy.
type ptcWorld struct {
	root     cordis.Context
	tools    *tools.ToolsService
	spill    *stubStore
	registry *toolregistryptc.PtcToolRegistry
	agent    *agenttest.Stub
}

// ptcSpine mounts the core spine with the PTC root registry (a native root and
// a PTC root cannot share a scope).
func ptcSpine(t *testing.T, runtime ptcruntime.PtcRuntime) *ptcWorld {
	t.Helper()
	return ptcSpineWith(t, runtime, map[string]any{})
}

// ptcSpineWith is ptcSpine with the PTC root registry's configuration.
func ptcSpineWith(t *testing.T, runtime ptcruntime.PtcRuntime, config map[string]any) *ptcWorld {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	for _, plugin := range []struct {
		p cordis.Plugin
		c cordis.Value
	}{
		{session.Plugin{}, nil},
		{sp.Plugin{}, nil},
		{&systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false}},
		{fslocal.Plugin{}, map[string]any{"cwd": t.TempDir()}},
		{&workingdirectory.Plugin{}, nil},
		{&tools.Plugin{}, nil},
	} {
		if _, err := mount(t, ctx, plugin.p, plugin.c); err != nil {
			t.Fatalf("%s: %v", plugin.p.Name(), err)
		}
	}
	registry, err := toolregistryptc.NewPtcToolRegistry(ctx, toolregistryptc.PtcToolRegistryOptions{
		Name: tools.RunCodeName, Runtime: runtime, Config: config,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := registry.MountRoot(); err != nil {
		t.Fatal(err)
	}
	svc, _ := ctx.Get(tools.Key)
	return &ptcWorld{root: ctx, tools: svc, registry: registry, agent: agenttest.New(ctx, "s1", "")}
}

// register adds one content tool as a PTC binding.
func (w *ptcWorld) register(t *testing.T, name string, content []llm.ContentBlock) {
	t.Helper()
	tool, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, []llm.ContentBlock]{
		Name: name, Description: name, Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, []llm.ContentBlock]{
			Schema: tools.ValueSchemaSpec{Type: "json"},
			Render: func(_ map[string]any, value []llm.ContentBlock) []llm.ContentBlock { return value },
		},
		Execute: func(_ map[string]any, _ *tools.ToolExecution) ([]llm.ContentBlock, error) {
			return content, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.registry.Register(tool); err != nil {
		t.Fatal(err)
	}
}

// runCode calls the program entry through the real tool pipeline.
func (w *ptcWorld) runCode(t *testing.T, code string) tools.ToolExecutionResult {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"code": code, "description": "Read the huge document"})
	if err != nil {
		t.Fatal(err)
	}
	batch, err := w.tools.Execute(tools.ToolBatchInput{
		Calls:  []llm.ContentBlock{{Type: llm.BlockToolCall, ID: "parent-1", Name: tools.RunCodeName, Arguments: string(raw)}},
		Signal: context.Background(),
		Agent:  w.agent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(batch.Results) != 1 {
		t.Fatalf("results = %+v", batch.Results)
	}
	return batch.Results[0].Result
}

// dispatchEvents returns the decoded `tool/ptc-dispatch` payloads.
func dispatchEvents(t *testing.T, w *ptcWorld) []map[string]any {
	t.Helper()
	out := []map[string]any{}
	for _, event := range w.agent.Session().SnapshotEvents(0, -1) {
		if event.Type != toolregistryptc.EventPtcDispatch {
			continue
		}
		data, err := session.DecodeData[map[string]any](event)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, data)
	}
	return out
}

// TestBoundsThePtcDispatchCopyOfAnOversizedSubResult is DSH's `bounds the
// tool/ptc-dispatch copy of an oversized sub-result while the program value
// stays whole`.
func TestBoundsThePtcDispatchCopyOfAnOversizedSubResult(t *testing.T) {
	runtime := &hugeReadRuntime{}
	w := ptcSpine(t, runtime)
	w.spill = &stubStore{}
	if _, err := w.root.Provide(spill.Key, spill.SpillStore(w.spill)); err != nil {
		t.Fatal(err)
	}
	if _, err := mount(t, w.root, &Plugin{}, map[string]any{"maxInlineTokens": 200.0}); err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat("H", 2_000)
	w.register(t, "huge_read", []llm.ContentBlock{llm.TextBlock(body)})

	result := w.runCode(t, `const blocks = await tools.huge_read({}); inspect(blocks[0].text.length)`)
	if result.IsError {
		t.Fatalf("%+v %s", result.Error, textOf(result.Content))
	}
	// The program received the COMPLETE text, untouched by spill: the
	// canonical value still carries the whole sub-result, only the durable log
	// copy and the model-facing render are bounded.
	if runtime.seen != body {
		t.Fatalf("the program value = %d bytes, want the whole %d: spill must not touch it", len(runtime.seen), len(body))
	}
	if got := textOf(result.Content); len(got) >= len(body) {
		t.Fatalf("model-facing content = %d bytes was not bounded", len(got))
	}
	events := dispatchEvents(t, w)
	if len(events) != 1 {
		t.Fatalf("dispatch events = %d", len(events))
	}
	blocks, _ := events[0]["content"].([]any)
	if len(blocks) != 1 {
		t.Fatalf("durable content = %v", events[0]["content"])
	}
	member, _ := blocks[0].(map[string]any)
	logged, _ := member["text"].(string)
	// The durable settle event carries the bounded projection + locator.
	if priced := tokenmeter.EstimateContent([]llm.ContentBlock{llm.TextBlock(logged)}); priced > 200 {
		t.Fatalf("the durable copy priced %d > 200", priced)
	}
	if !strings.Contains(logged, "Full formatted result stored at: /spill/huge_read.txt") {
		t.Fatalf("durable copy = %q", logged)
	}
	// The artifact holds the full text under the dispatch label and sub-call id.
	var save *spill.SaveTextSpill
	for index := range w.spill.saves {
		if w.spill.saves[index].Source.Label == "dispatch" {
			save = &w.spill.saves[index]
		}
	}
	if save == nil {
		t.Fatalf("no dispatch artifact: %+v", w.spill.saves)
	}
	if save.Source.Kind != "tool" || save.Source.ToolName != "huge_read" {
		t.Fatalf("source = %+v", save.Source)
	}
	if string(save.Source.CallID) != "parent-1:ptc:1" {
		t.Fatalf("call id = %q", save.Source.CallID)
	}
	if save.Content != body {
		t.Fatalf("artifact = %d bytes, want the whole %d", len(save.Content), len(body))
	}
}

// TestLeavesAWithinCapSubResultLogUntouched is DSH's `leaves a within-cap
// sub-result log untouched and saves nothing for it`.
func TestLeavesAWithinCapSubResultLogUntouched(t *testing.T) {
	runtime := &hugeReadRuntime{}
	w := ptcSpine(t, runtime)
	w.spill = &stubStore{}
	if _, err := w.root.Provide(spill.Key, spill.SpillStore(w.spill)); err != nil {
		t.Fatal(err)
	}
	if _, err := mount(t, w.root, &Plugin{}, map[string]any{"maxInlineTokens": 200.0}); err != nil {
		t.Fatal(err)
	}
	w.register(t, "huge_read", []llm.ContentBlock{llm.TextBlock("tiny")})

	if result := w.runCode(t, `await tools.huge_read({})`); result.IsError {
		t.Fatalf("%+v", result.Error)
	}
	events := dispatchEvents(t, w)
	if len(events) != 1 {
		t.Fatalf("dispatch events = %d", len(events))
	}
	blocks, _ := events[0]["content"].([]any)
	if len(blocks) != 1 {
		t.Fatalf("durable content = %v", events[0]["content"])
	}
	member, _ := blocks[0].(map[string]any)
	if member["text"] != "tiny" {
		t.Fatalf("durable content = %v", events[0]["content"])
	}
	for _, save := range w.spill.saves {
		if save.Source.Label == "dispatch" {
			t.Fatalf("a within-cap sub-result was saved: %+v", save)
		}
	}
}

// TestLeavesANonTextSubResultLogUnchanged is DSH's `leaves a non-text
// sub-result log unchanged (flatten declines)`.
func TestLeavesANonTextSubResultLogUnchanged(t *testing.T) {
	w := ptcSpine(t, &hugeReadRuntime{})
	w.spill = &stubStore{}
	if _, err := w.root.Provide(spill.Key, spill.SpillStore(w.spill)); err != nil {
		t.Fatal(err)
	}
	if _, err := mount(t, w.root, &Plugin{}, map[string]any{"maxInlineTokens": 5.0}); err != nil {
		t.Fatal(err)
	}
	w.register(t, "huge_read", []llm.ContentBlock{
		llm.TextBlock(strings.Repeat("x", 100)),
		{Type: llm.BlockReasoning, Text: "why"},
	})
	if result := w.runCode(t, `await tools.huge_read({})`); result.IsError {
		t.Fatalf("%+v", result.Error)
	}
	events := dispatchEvents(t, w)
	if len(events) != 1 {
		t.Fatalf("dispatch events = %d", len(events))
	}
	blocks, _ := events[0]["content"].([]any)
	if len(blocks) != 2 {
		t.Fatalf("durable content = %v, want the two original blocks", events[0]["content"])
	}
	for _, save := range w.spill.saves {
		if save.Source.Label == "dispatch" {
			t.Fatalf("a non-text sub-result was saved: %+v", save)
		}
	}
}

// warnCapture records warning messages from the kernel logger.
type warnCapture struct {
	mu       sync.Mutex
	messages []string
}

func (c *warnCapture) Export(record cordis.LogRecord) {
	if record.Level != cordis.LogWarn {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.messages = append(c.messages, record.Message)
}

func (c *warnCapture) contains(text string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, message := range c.messages {
		if strings.Contains(message, text) {
			return true
		}
	}
	return false
}

// TestASaveTextFailureKeepsTheCompleteContentInTheDurableLog is DSH's `a
// saveText failure keeps the complete content in the durable log
// (best-effort)`.
func TestASaveTextFailureKeepsTheCompleteContentInTheDurableLog(t *testing.T) {
	runtime := &hugeReadRuntime{}
	w := ptcSpine(t, runtime)
	w.spill = &stubStore{fail: true}
	if _, err := w.root.Provide(spill.Key, spill.SpillStore(w.spill)); err != nil {
		t.Fatal(err)
	}
	if _, err := mount(t, w.root, &Plugin{}, map[string]any{"maxInlineTokens": 40.0}); err != nil {
		t.Fatal(err)
	}
	logs := &warnCapture{}
	w.root.LoggerService().Exporter(logs)
	body := strings.Repeat("H", 2_000)
	w.register(t, "huge_read", []llm.ContentBlock{llm.TextBlock(body)})

	result := w.runCode(t, `(await tools.huge_read({}))[0].text.length`)
	if result.IsError {
		t.Fatalf("%+v", result.Error)
	}
	// The durable copy keeps the complete content when the backend refuses.
	events := dispatchEvents(t, w)
	if len(events) != 1 {
		t.Fatalf("dispatch events = %d", len(events))
	}
	blocks, _ := events[0]["content"].([]any)
	if len(blocks) != 1 {
		t.Fatalf("durable content = %v", events[0]["content"])
	}
	member, _ := blocks[0].(map[string]any)
	if member["text"] != body {
		t.Fatalf("durable copy = %d bytes, want the whole %d", len(fmt.Sprint(member["text"])), len(body))
	}
	// DSH asserts the contained-failure warning; the Go port logs it through
	// the kernel logger.
	if !logs.contains("keeping the inline content") {
		t.Fatalf("no contained-failure warning: %v", logs.messages)
	}
}

// slowBackendRuntime calls two bindings in order and reports whether the
// second ran while the first one's durable save was still inside the backend
// (DSH's `smallStarted` observation).
type slowBackendRuntime struct {
	ptcruntime.BasePtcRuntime
	spill      *stubStore
	overlapped atomic.Bool
	sawSmall   atomic.Bool
	total      atomic.Int64
}

func (*slowBackendRuntime) Language() string  { return "typescript" }
func (*slowBackendRuntime) Isolation() string { return "fixture" }

func (*slowBackendRuntime) Resolve(request ptcruntime.PtcRunRequest) (ptcruntime.PtcRunSpec, error) {
	if request.Cwd == "" {
		request.Cwd = "."
	}
	timeout := 120_000.0
	request.TimeoutMs = &timeout
	return ptcruntime.PtcRunSpec{PtcRunRequest: request}, nil
}

func (r *slowBackendRuntime) Run(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
	for _, namespace := range spec.Bindings {
		if namespace.Global != "tools" {
			continue
		}
		big, err := namespace.Functions["huge_read"](context.Background(), map[string]any{})
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		small, err := namespace.Functions["small_read"](context.Background(), map[string]any{})
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		r.sawSmall.Store(true)
		if atomic.LoadInt32(&r.spill.inFlight) > 0 {
			r.overlapped.Store(true)
		}
		r.total.Store(int64(ptcTextLen(big) + ptcTextLen(small)))
		return ptcruntime.PtcRunResult{Output: []ptcruntime.PtcOutput{}, Value: fmt.Sprintf("%d", r.total.Load()), HasValue: true}, nil
	}
	return ptcruntime.PtcRunResult{}, fmt.Errorf("missing tools namespace")
}

// ptcTextLen is the model-facing text length of one binding value.
func ptcTextLen(value any) int {
	if inspectable, ok := value.(*ptcruntime.PtcInspectableValue); ok && inspectable.Text != "" {
		return len(inspectable.Text)
	}
	return len(fmt.Sprint(value))
}

// TestASlowSpillBackendNeverDelaysTheProgramValue is DSH's `a slow spill
// backend never delays the program value or a later dispatch slot`: the
// program's second binding runs while the first result's durable save is
// still blocked, so log shaping stays off the program path.
func TestASlowSpillBackendNeverDelaysTheProgramValue(t *testing.T) {
	spillStore := &stubStore{}
	runtime := &slowBackendRuntime{spill: spillStore}
	w := ptcSpine(t, runtime)
	w.spill = spillStore
	if _, err := w.root.Provide(spill.Key, spill.SpillStore(w.spill)); err != nil {
		t.Fatal(err)
	}
	if _, err := mount(t, w.root, &Plugin{}, map[string]any{"maxInlineTokens": 40.0}); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	spillStore.gate = func() { <-release }
	w.register(t, "huge_read", []llm.ContentBlock{llm.TextBlock(strings.Repeat("H", 2_000))})
	w.register(t, "small_read", []llm.ContentBlock{llm.TextBlock("tiny")})

	done := make(chan tools.ToolExecutionResult, 1)
	go func() { done <- w.runCode(t, `await tools.huge_read({}); await tools.small_read({})`) }()
	// The gated save cannot finish until release; the program reaches the
	// second binding anyway.
	deadline := time.Now().Add(5 * time.Second)
	// Both the blocked save and the later binding must be observable while the
	// backend is still held, i.e. the program ran ahead of the durable copy.
	for !(runtime.sawSmall.Load() && atomic.LoadInt32(&spillStore.inFlight) > 0) {
		if time.Now().After(deadline) {
			close(release)
			t.Fatal("the blocked save and the second binding never coexisted")
		}
		time.Sleep(time.Millisecond)
	}
	total := int(runtime.total.Load())
	// Everything the program needed is already done; only the durable log
	// copies were blocked, so releasing the backend finishes the run.
	close(release)
	if total != 2_004 {
		t.Fatalf("program lengths = %d", total)
	}
	result := <-done
	if result.IsError {
		t.Fatalf("%+v", result.Error)
	}
	if events := dispatchEvents(t, w); len(events) != 2 {
		t.Fatalf("dispatch events = %d", len(events))
	}
}

// burstRuntime calls the same binding three times concurrently, as DSH's
// `Promise.all([huge_read(), huge_read(), huge_read()])` program does.
type burstRuntime struct {
	ptcruntime.BasePtcRuntime
}

func (*burstRuntime) Language() string  { return "typescript" }
func (*burstRuntime) Isolation() string { return "fixture" }

func (*burstRuntime) Resolve(request ptcruntime.PtcRunRequest) (ptcruntime.PtcRunSpec, error) {
	if request.Cwd == "" {
		request.Cwd = "."
	}
	timeout := 120_000.0
	request.TimeoutMs = &timeout
	return ptcruntime.PtcRunSpec{PtcRunRequest: request}, nil
}

func (*burstRuntime) Run(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
	for _, namespace := range spec.Bindings {
		if namespace.Global != "tools" {
			continue
		}
		var wg sync.WaitGroup
		errs := make([]error, 3)
		for index := 0; index < 3; index++ {
			wg.Add(1)
			go func(index int) {
				defer wg.Done()
				_, errs[index] = namespace.Functions["huge_read"](context.Background(), map[string]any{})
			}(index)
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				return ptcruntime.PtcRunResult{}, err
			}
		}
		return ptcruntime.PtcRunResult{Output: []ptcruntime.PtcOutput{}, Value: `"done"`, HasValue: true}, nil
	}
	return ptcruntime.PtcRunResult{}, fmt.Errorf("missing tools namespace")
}

// TestASustainedSlowBackendBoundsTheDurableLogLane is DSH's `a sustained slow
// backend backpressures the run instead of accumulating unbounded log tasks`.
// DSH observes the scheduler's `tool/ptc-dispatch-start` events and asserts the
// third dispatch has not started; the Go transport has no such event and
// applies its bound after submitting (`for logWork > maxParallel`), so the
// observable ceiling is one more than the cap, constant however many
// dispatches a program issues instead of one queued task per dispatch.
func TestASustainedSlowBackendBoundsTheDurableLogLane(t *testing.T) {
	spillStore := &stubStore{}
	w := ptcSpineWith(t, &burstRuntime{}, map[string]any{"maxParallelSubCalls": 1.0})
	w.spill = spillStore
	if _, err := w.root.Provide(spill.Key, spill.SpillStore(w.spill)); err != nil {
		t.Fatal(err)
	}
	if _, err := mount(t, w.root, &Plugin{}, map[string]any{"maxInlineTokens": 40.0}); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	var peak int32
	spillStore.gate = func() {
		if inFlight := atomic.LoadInt32(&spillStore.inFlight); inFlight > atomic.LoadInt32(&peak) {
			atomic.StoreInt32(&peak, inFlight)
		}
		<-release
	}
	w.register(t, "huge_read", []llm.ContentBlock{llm.TextBlock(strings.Repeat("H", 2_000))})

	done := make(chan tools.ToolExecutionResult, 1)
	go func() {
		done <- w.runCode(t, `await Promise.all([tools.huge_read({}), tools.huge_read({}), tools.huge_read({})])`)
	}()
	// The lane is bounded: the run cannot push three saves at once.
	deadline := time.Now().Add(5 * time.Second)
	for atomic.LoadInt32(&peak) == 0 {
		if time.Now().After(deadline) {
			close(release)
			t.Fatal("no save reached the backend")
		}
		time.Sleep(time.Millisecond)
	}
	close(release)
	result := <-done
	if result.IsError {
		t.Fatalf("%+v", result.Error)
	}
	if got := atomic.LoadInt32(&peak); got > 2 {
		t.Fatalf("%d saves were in flight at once (the lane admits 1+1)", got)
	}
	if events := dispatchEvents(t, w); len(events) != 3 {
		t.Fatalf("dispatch events = %d", len(events))
	}
}
