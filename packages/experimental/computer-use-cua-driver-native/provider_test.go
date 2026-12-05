// Port of DSH
// packages/experimental/computer-use-cua-driver-native/tests/provider.spec.ts,
// cancellation.spec.ts and the native.e2e.ts opt-in check.
//
// DSH replaces `@trycua/cua-driver` with `vi.mock('./fixtures/cua-driver.ts')`;
// Go has no module-level mock, so the platform base is a package-level seam
// (`newBackend`) and these tests install a scripted fake desktop. Everything
// above the seam — catalog, tool semantics, target resolution, MCP result
// construction, durable screenshots, cancellation and unload ordering — runs
// for real.

package computerusecuadrivernative

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	attachmentlocal "github.com/zeokeel/zeokeel/packages/attachment/attachment-local"
	"github.com/zeokeel/zeokeel/packages/computer-use/computer-use"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// fixturePNG is the one-pixel PNG DSH's fixture returns; image admission runs
// the real attachment path on it.
const fixturePNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAACXBIWXMAAAPoAAAD6AG1e1JrAAAADElEQVQImWNgZGIGAAAOAAeCcsnOAAAAAElFTkSuQmCC"

// callRecord is one backend invocation.
type callRecord struct {
	Name string
	Args any
}

// fakeBackend is the scripted desktop (DSH `tests/fixtures/cua-driver.ts`).
type fakeBackend struct {
	mu sync.Mutex

	windows     []WindowInfo
	capture     *Capture
	captureErr  error
	permissions Permissions

	calls     []callRecord
	creates   int
	shutdowns int
	destroys  int

	captureGate  chan struct{}
	shutdownGate chan struct{}
	shutdownErr  error
	callErr      error

	clickGate chan struct{}
	seen      chan context.Context
}

// newFakeBackend builds the default scripted desktop.
func newFakeBackend() *fakeBackend {
	return &fakeBackend{
		windows: []WindowInfo{{PID: 9, WindowID: 7, App: "fixture", Title: "Cua Driver fixture window",
			Bounds: Bounds{X: 10, Y: 20, Width: 1, Height: 1}}},
		capture:     &Capture{PNG: mustPNG(), Width: 1, Height: 1, Title: "Cua Driver fixture window", Bounds: Bounds{Width: 1, Height: 1}},
		permissions: Permissions{Platform: "fixture", ScreenCapture: true, Input: true},
		seen:        make(chan context.Context, 16),
	}
}

// mustPNG decodes the fixture PNG bytes.
func mustPNG() []byte {
	decoded, err := base64.StdEncoding.DecodeString(fixturePNG)
	if err != nil {
		panic(err)
	}
	return decoded
}

// record stores one invocation.
func (f *fakeBackend) record(name string, args any) {
	f.mu.Lock()
	f.calls = append(f.calls, callRecord{Name: name, Args: args})
	f.mu.Unlock()
}

// lastCall returns the most recent invocation.
func (f *fakeBackend) lastCall() (callRecord, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return callRecord{}, false
	}
	return f.calls[len(f.calls)-1], true
}

// shutdownCount reads the recorded shutdowns.
func (f *fakeBackend) shutdownCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.shutdowns
}

// Name implements Backend.
func (*fakeBackend) Name() string { return "fixture" }

// Delivery implements Backend.
func (*fakeBackend) Delivery() string { return "background" }

// Windows implements Backend.
func (f *fakeBackend) Windows(ctx context.Context, filter WindowFilter) ([]WindowInfo, error) {
	f.record("windows", filter)
	var selected []WindowInfo
	for _, window := range f.windows {
		if filter.App != "" && !strings.Contains(strings.ToLower(window.App), strings.ToLower(filter.App)) {
			continue
		}
		selected = append(selected, window)
	}
	return selected, ctx.Err()
}

// Capture implements Backend.
func (f *fakeBackend) Capture(ctx context.Context, ref WindowRef) (*Capture, error) {
	f.record("capture", ref)
	if f.captureGate != nil {
		f.seen <- ctx
		select {
		case <-f.captureGate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if f.captureErr != nil {
		return nil, f.captureErr
	}
	return f.capture, ctx.Err()
}

// Permissions implements Backend.
func (f *fakeBackend) Permissions(ctx context.Context, prompt bool) (Permissions, error) {
	f.record("permissions", prompt)
	return f.permissions, ctx.Err()
}

// Click implements Backend.
func (f *fakeBackend) Click(ctx context.Context, ref WindowRef, at Point, button Button, count int) error {
	f.record("click", map[string]any{"ref": ref, "at": at, "button": button, "count": count})
	if f.clickGate != nil {
		f.seen <- ctx
		select {
		case <-f.clickGate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if f.callErr != nil {
		return f.callErr
	}
	return ctx.Err()
}

// Move implements Backend.
func (f *fakeBackend) Move(ctx context.Context, ref WindowRef, at Point) error {
	f.record("move", map[string]any{"ref": ref, "at": at})
	return f.callErr
}

// Scroll implements Backend.
func (f *fakeBackend) Scroll(ctx context.Context, ref WindowRef, at Point, dx, dy float64) error {
	f.record("scroll", map[string]any{"ref": ref, "at": at, "dx": dx, "dy": dy})
	return f.callErr
}

// Type implements Backend.
func (f *fakeBackend) Type(ctx context.Context, ref WindowRef, text string) error {
	f.record("type", map[string]any{"ref": ref, "text": text})
	return f.callErr
}

// Key implements Backend.
func (f *fakeBackend) Key(ctx context.Context, ref WindowRef, keys []string) error {
	f.record("key", map[string]any{"ref": ref, "keys": keys})
	return f.callErr
}

// Shutdown implements Backend.
func (f *fakeBackend) Shutdown(ctx context.Context) error {
	f.mu.Lock()
	f.shutdowns++
	f.mu.Unlock()
	if f.shutdownGate != nil {
		select {
		case <-f.shutdownGate:
		case <-ctx.Done():
		}
	}
	f.mu.Lock()
	f.destroys++
	f.mu.Unlock()
	return f.shutdownErr
}

// installFakeBackend installs the scripted desktop for one test.
func installFakeBackend(t *testing.T, fake *fakeBackend) *fakeBackend {
	t.Helper()
	previous := newBackend
	newBackend = func() (Backend, error) {
		fake.mu.Lock()
		fake.creates++
		fake.mu.Unlock()
		return fake, nil
	}
	t.Cleanup(func() { newBackend = previous })
	return fake
}

// visualAdapter declares image input so screenshot admission runs the real
// attachment path.
type visualAdapter struct{}

func (visualAdapter) Stream(*llm.GenerateOptions) llm.ChunkStream { return llm.ChunksOf() }

func (visualAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	return llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{
		Provider: provider, ID: model, Name: model,
		InputModalities: []llm.ModelModality{llm.ModalityText, llm.ModalityImage},
	}}, nil
}

// agentHolder is a bare fiber the test Agent hangs its scoped context on.
type agentHolder struct{}

func (*agentHolder) Name() string                                { return "computer-use-native-agent" }
func (*agentHolder) Activate(cordis.Context, cordis.Value) error { return nil }

// mount mounts one plugin and requires activation.
func mount(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	if err := fiber.AwaitSettled(); err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("%s: %v", plugin.Name(), fiber.Error())
	}
	return fiber
}

// harness is the composition spine the provider mounts into.
type harness struct {
	t           *testing.T
	root        cordis.Context
	tools       *tools.ToolsService
	computerUse *computeruse.ComputerUseRegistry
	attachments attachment.AttachmentStore
	prompt      *systemprompt.SystemPrompt
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sessionprojection.Plugin{}, nil)
	mount(t, root, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	mount(t, root, &tools.Plugin{}, nil)
	mount(t, root, toolregistrynative.Plugin{}, nil)
	mount(t, root, llm.Plugin{}, nil)
	mount(t, root, attachmentlocal.Plugin{}, map[string]any{"dshHome": t.TempDir()})
	mount(t, root, computeruse.Plugin{}, nil)
	toolsService, _ := cordis.Get(root, tools.Key)
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"visual"}, visualAdapter{}); err != nil {
		t.Fatal(err)
	}
	store, _ := cordis.Get(root, attachment.Key)
	registry, _ := cordis.Get(root, computeruse.Key)
	prompt, _ := cordis.Get(root, systemprompt.Key)
	return &harness{t: t, root: root, tools: toolsService, computerUse: registry, attachments: store, prompt: prompt}
}

// provider mounts the native provider.
func (h *harness) provider() *cordis.Fiber {
	h.t.Helper()
	return mount(h.t, h.root, &Plugin{}, nil)
}

// agent creates a Stub Agent on the visual route.
func (h *harness) agent() *agenttest.Stub {
	h.t.Helper()
	holder := mount(h.t, h.root, &agentHolder{}, nil)
	holderContext, _ := holder.Context()
	stub := agenttest.New(holderContext, "computer-use-native", session.OriginSide)
	stub.Options().Provider = "visual"
	stub.Options().Model = "vision"
	return stub
}

// execute runs one tool call through the real pipeline.
func (h *harness) execute(stub agent.Agent, name, arguments string, signal context.Context) tools.ToolExecutionResult {
	h.t.Helper()
	pipeline, err := tools.NewToolExecutionPipeline(h.root, tools.ToolExecutionSource{
		Get: func(name string, viewing any, _ *tools.ToolStep) (*tools.ToolDefinition, error) {
			return h.tools.Get(name, viewing)
		},
	})
	if err != nil {
		h.t.Fatal(err)
	}
	prepared := pipeline.Prepare(tools.ToolExecutionInput{
		CallID: llm.ToolCallID("native-test"), Name: name,
		Arguments: json.RawMessage(arguments), Agent: stub, Signal: signal,
	})
	if prepared.Kind != tools.StageDispatch {
		return pipeline.Complete(prepared.Exec, tools.ScheduledToolDispatch{Kind: prepared.Kind, Result: prepared.Result})
	}
	return pipeline.Complete(prepared.Exec, pipeline.Dispatch(prepared.Exec))
}

// names lists the model-visible tool names.
func (h *harness) names() []string {
	h.t.Helper()
	definitions, err := h.tools.GetAll(nil)
	if err != nil {
		h.t.Fatal(err)
	}
	names := make([]string, 0, len(definitions))
	for _, definition := range definitions {
		names = append(names, definition.Name)
	}
	return names
}

// textOf returns the single text block of a successful result.
func textOf(t *testing.T, result tools.ToolExecutionResult) string {
	t.Helper()
	if result.IsError {
		t.Fatalf("unexpected failure: %+v", result)
	}
	if len(result.Content) == 0 || result.Content[0].Type != llm.BlockText {
		t.Fatalf("content = %+v", result.Content)
	}
	return result.Content[0].Text
}

func TestRegistersTheCatalogAndCallsItsRawNames(t *testing.T) {
	fake := newFakeBackend()
	installFakeBackend(t, fake)
	h := newHarness(t)
	fiber := h.provider()
	if name, ok := h.computerUse.ProviderName(); !ok || string(name) != ProviderName {
		t.Fatalf("provider name = %q, %v", name, ok)
	}
	want := make([]string, 0, len(Catalog))
	for _, tool := range Catalog {
		want = append(want, ToolNamePrefix+tool.Name)
	}
	// Registration order is stable in this provider; the registry enumerates
	// in map order, so compare as a set.
	got := h.names()
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tools = %v", got)
	}
	stub := h.agent()
	result := h.execute(stub, "cua_driver_native__click", `{"pid":9,"window_id":7,"x":4,"y":5}`, context.Background())
	if text := textOf(t, result); text != "Clicked left at (4, 5) in window 9:7." {
		t.Fatalf("text = %q", text)
	}
	record, ok := fake.lastCall()
	if !ok || record.Name != "click" {
		t.Fatalf("calls = %+v", fake.calls)
	}
	clicked, _ := record.Args.(map[string]any)
	if !reflect.DeepEqual(clicked["ref"], WindowRef{PID: 9, WindowID: 7}) ||
		!reflect.DeepEqual(clicked["at"], Point{X: 4, Y: 5}) || clicked["button"] != ButtonLeft || clicked["count"] != 1 {
		t.Fatalf("click args = %+v", clicked)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if names := h.names(); len(names) != 0 {
		t.Fatalf("tools after disposal = %v", names)
	}
	if _, ok := h.computerUse.ProviderName(); ok {
		t.Fatal("the reservation survived disposal")
	}
	if fake.shutdowns != 1 || fake.destroys != 1 {
		t.Fatalf("shutdowns = %d destroys = %d", fake.shutdowns, fake.destroys)
	}
}

func TestPublishesTheGuidanceSectionWithItsRetirementNotice(t *testing.T) {
	installFakeBackend(t, newFakeBackend())
	h := newHarness(t)
	fiber := h.provider()
	render := func() string {
		assembly, err := h.prompt.Assemble(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		rendered, err := systemprompt.RenderPrompt(assembly)
		if err != nil {
			t.Fatal(err)
		}
		return rendered
	}
	if !strings.Contains(render(), Guidance) {
		t.Fatal("the guidance section is missing from the assembled prompt")
	}
	// The same assembly is what a model request carries: every catalog tool is
	// offered with its declared parameters.
	assembly, err := h.prompt.Assemble(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	offered := make(map[string]llm.ToolSchema, len(assembly.Tools))
	for _, schema := range assembly.Tools {
		offered[schema.Name] = schema
	}
	for _, tool := range Catalog {
		entry, ok := offered[ToolNamePrefix+tool.Name]
		if !ok {
			t.Fatalf("tool %q is missing from the assembly", tool.Name)
		}
		if entry.Description != tool.Description || !reflect.DeepEqual(entry.Parameters, tool.InputSchema) {
			t.Fatalf("tool %q schema drifted: %+v", tool.Name, entry)
		}
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if strings.Contains(render(), "Cua Driver native computer-use tools operate the host desktop.") {
		t.Fatal("the guidance section survived disposal")
	}
}

func TestRejectsAnotherProviderBeforeCreatingANativeRuntime(t *testing.T) {
	fake := installFakeBackend(t, newFakeBackend())
	h := newHarness(t)
	release, err := h.computerUse.Register(h.root, computeruse.NewComputerUseProviderName("another-driver"))
	if err != nil {
		t.Fatal(err)
	}
	fiber, err := h.root.Plugin(&Plugin{}, nil)
	if err != nil {
		t.Fatalf("mount: %v", err)
	}
	failure := fiber.AwaitSettled()
	if failure == nil || !strings.Contains(failure.Error(), "already registered") {
		t.Fatalf("activation error = %v", failure)
	}
	if fake.creates != 0 {
		t.Fatalf("the native runtime was created %d times", fake.creates)
	}
	if name, ok := h.computerUse.ProviderName(); !ok || string(name) != "another-driver" {
		t.Fatalf("provider name = %q, %v", name, ok)
	}
	release()
}

func TestRollsBackAFailedNativeConstructor(t *testing.T) {
	previous := newBackend
	newBackend = func() (Backend, error) {
		return nil, &UnavailableError{Platform: "test", Reason: "native library initialization failed", Hint: "Install the driver."}
	}
	t.Cleanup(func() { newBackend = previous })
	h := newHarness(t)
	fiber, err := h.root.Plugin(&Plugin{}, nil)
	if err != nil {
		t.Fatalf("mount: %v", err)
	}
	failure := fiber.AwaitSettled()
	if failure == nil || !strings.Contains(failure.Error(), "native library initialization failed") {
		t.Fatalf("activation error = %v", failure)
	}
	if _, ok := h.computerUse.ProviderName(); ok {
		t.Fatal("the reservation survived a failed constructor")
	}
	if names := h.names(); len(names) != 0 {
		t.Fatalf("tools after failure = %v", names)
	}
}

func TestCatalogNamesFollowTheProtocolAlphabetAndAreUnique(t *testing.T) {
	if err := validateCatalog(Catalog); err != nil {
		t.Fatalf("catalog: %v", err)
	}
	for _, tool := range Catalog {
		if tool.Description == "" {
			t.Fatalf("%s: missing description", tool.Name)
		}
		if len(tool.InputSchema) == 0 || tool.OutputSchema == nil {
			t.Fatalf("%s: missing schema", tool.Name)
		}
	}
	cases := map[string][]catalogTool{
		"invalid function name": {{Name: strings.Repeat("x", 70)}},
		"duplicate names":       {Catalog[0], Catalog[0]},
	}
	for label, tools := range cases {
		if err := validateCatalog(tools); err == nil {
			t.Fatalf("%s: validation accepted the catalog", label)
		}
	}
}

func TestPreservesNativeToolRefusalsAsModelVisibleErrors(t *testing.T) {
	fake := newFakeBackend()
	fake.callErr = errors.New("background_unavailable")
	installFakeBackend(t, fake)
	h := newHarness(t)
	h.provider()
	stub := h.agent()
	result := h.execute(stub, "cua_driver_native__click", `{"pid":9,"window_id":7,"x":1,"y":2}`, context.Background())
	if !result.IsError || len(result.Content) != 1 || result.Content[0].Text != "Error: background_unavailable" {
		t.Fatalf("%+v", result)
	}
}

func TestClassifiesANativeCallFailure(t *testing.T) {
	fake := newFakeBackend()
	fake.callErr = errors.New("native helper unavailable")
	installFakeBackend(t, fake)
	h := newHarness(t)
	h.provider()
	stub := h.agent()
	result := h.execute(stub, "cua_driver_native__click", `{"pid":9,"window_id":7,"x":1,"y":2}`, context.Background())
	if result.Error == nil || result.Error.Info == nil ||
		result.Error.Info.Name != "CuaDriverError" || result.Error.Info.Code != CodeDriverFailed {
		t.Fatalf("%+v", result.Error)
	}
	if len(result.Content) != 1 || result.Content[0].Text != "Error: native helper unavailable" {
		t.Fatalf("%+v", result.Content)
	}
}

func TestClassifiesANativeResultThatIsNotJSON(t *testing.T) {
	installFakeBackend(t, newFakeBackend())
	previous := marshalResult
	marshalResult = func(any) ([]byte, error) { return nil, errors.New("unsupported value") }
	t.Cleanup(func() { marshalResult = previous })
	h := newHarness(t)
	h.provider()
	stub := h.agent()
	result := h.execute(stub, "cua_driver_native__click", `{"pid":9,"window_id":7,"x":1,"y":2}`, context.Background())
	if result.Error == nil || result.Error.Info == nil ||
		result.Error.Info.Name != "CuaDriverError" || result.Error.Info.Code != CodeDriverInvalidResult {
		t.Fatalf("%+v", result.Error)
	}
	if len(result.Content) != 1 || result.Content[0].Text != `Error: Cua Driver tool "click" returned a result that is not JSON` {
		t.Fatalf("%+v", result.Content)
	}
}

func TestReportsCancellationInsteadOfANativeFailure(t *testing.T) {
	fake := newFakeBackend()
	fake.clickGate = make(chan struct{})
	installFakeBackend(t, fake)
	h := newHarness(t)
	h.provider()
	stub := h.agent()
	controller, cancel := context.WithCancelCause(context.Background())
	result := make(chan tools.ToolExecutionResult, 1)
	go func() {
		result <- h.execute(stub, "cua_driver_native__click", `{"pid":9,"window_id":7,"x":1,"y":2}`, controller)
	}()
	select {
	case <-fake.seen:
	case <-time.After(5 * time.Second):
		t.Fatal("the call never started")
	}
	cancel(errors.New("Stop clicking"))
	outcome := <-result
	if outcome.Error == nil || outcome.Error.Message != "Stop clicking" ||
		outcome.Error.Info == nil || outcome.Error.Info.Code != tools.ToolAborted {
		t.Fatalf("%+v", outcome.Error)
	}
}

func TestLeavesAnUnrelatedToolRunningWhenTheNativeProviderUnloads(t *testing.T) {
	installFakeBackend(t, newFakeBackend())
	h := newHarness(t)
	fiber := h.provider()
	started := make(chan context.Context, 1)
	settled := make(chan struct{})
	unrelated, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, []llm.ContentBlock]{
		Name: "unrelated", Description: "Independent tool.", Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, []llm.ContentBlock]{
			Schema: tools.ValueSchemaSpec{Type: "json"},
			Render: func(_ map[string]any, value []llm.ContentBlock) []llm.ContentBlock { return value },
		},
		Execute: func(_ map[string]any, exec *tools.ToolExecution) ([]llm.ContentBlock, error) {
			started <- exec.Signal
			<-settled
			return []llm.ContentBlock{llm.TextBlock("Done.")}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, unrelated); err != nil {
		t.Fatal(err)
	}
	controller, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan tools.ToolExecutionResult, 1)
	go func() { result <- h.execute(nil, "unrelated", `{}`, controller) }()
	seen := <-started
	if err := fiber.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if seen != controller {
		t.Fatal("the unrelated tool's signal was replaced")
	}
	if seen.Err() != nil {
		t.Fatal("the unrelated tool was canceled by the provider unload")
	}
	if names := h.names(); !reflect.DeepEqual(names, []string{"unrelated"}) {
		t.Fatalf("tools after disposal = %v", names)
	}
	close(settled)
	if outcome := <-result; outcome.IsError {
		t.Fatalf("%+v", outcome)
	}
}

func TestRetainsTheReservationUntilAbortedCallsAndShutdownSettle(t *testing.T) {
	fake := newFakeBackend()
	fake.clickGate = make(chan struct{})
	fake.shutdownGate = make(chan struct{})
	installFakeBackend(t, fake)
	h := newHarness(t)
	fiber := h.provider()
	stub := h.agent()
	result := make(chan tools.ToolExecutionResult, 1)
	go func() {
		result <- h.execute(stub, "cua_driver_native__click", `{"pid":9,"window_id":7,"x":1,"y":2}`, context.Background())
	}()
	select {
	case <-fake.seen:
	case <-time.After(5 * time.Second):
		t.Fatal("the call never started")
	}
	disposed := make(chan error, 1)
	go func() { disposed <- fiber.Dispose() }()

	deadline := time.Now().Add(5 * time.Second)
	for fake.shutdownCount() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("native shutdown never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if name, ok := h.computerUse.ProviderName(); !ok || string(name) != ProviderName {
		t.Fatalf("provider name during teardown = %q, %v", name, ok)
	}
	if names := h.names(); len(names) != 0 {
		t.Fatalf("tools during teardown = %v", names)
	}
	close(fake.shutdownGate)
	if err := <-disposed; err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if outcome := <-result; !outcome.IsError {
		t.Fatalf("%+v", outcome)
	}
	if _, ok := h.computerUse.ProviderName(); ok {
		t.Fatal("the reservation survived teardown")
	}
	if fake.destroys != 1 {
		t.Fatalf("destroys = %d", fake.destroys)
	}
}

func TestRestartClosesTheOldNativeRuntimeBeforeToolsReturn(t *testing.T) {
	fake := newFakeBackend()
	fake.shutdownGate = make(chan struct{})
	installFakeBackend(t, fake)
	h := newHarness(t)
	fiber := h.provider()
	restarted := make(chan error, 1)
	go func() { restarted <- fiber.Restart() }()
	deadline := time.Now().Add(5 * time.Second)
	for fake.shutdownCount() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("native shutdown never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if fake.creates != 1 || fake.destroys != 0 {
		t.Fatalf("creates = %d destroys = %d", fake.creates, fake.destroys)
	}
	if name, ok := h.computerUse.ProviderName(); !ok || string(name) != ProviderName {
		t.Fatalf("provider name during restart = %q, %v", name, ok)
	}
	close(fake.shutdownGate)
	if err := <-restarted; err != nil {
		t.Fatalf("restart: %v", err)
	}
	if fake.creates != 2 || fake.shutdowns != 1 || fake.destroys != 1 {
		t.Fatalf("creates = %d shutdowns = %d destroys = %d", fake.creates, fake.shutdowns, fake.destroys)
	}
	stub := h.agent()
	if result := h.execute(stub, "cua_driver_native__check_permissions", `{}`, context.Background()); result.IsError {
		t.Fatalf("%+v", result)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if fake.shutdowns != 2 || fake.destroys != 2 {
		t.Fatalf("shutdowns = %d destroys = %d", fake.shutdowns, fake.destroys)
	}
}

func TestFailedNativeShutdownStillReleasesTheReservation(t *testing.T) {
	// DSH keeps the registration occupied when shutdown cannot prove
	// completion (the host must restart). The kernel unloads every effect, so
	// this port reports the failure and releases the slot; see PARITY §偏差.
	fake := newFakeBackend()
	fake.shutdownErr = errors.New("Native shutdown failed")
	installFakeBackend(t, fake)
	h := newHarness(t)
	fiber := h.provider()
	if err := fiber.Dispose(); err == nil || !strings.Contains(err.Error(), "Native shutdown failed") {
		t.Fatalf("dispose error = %v", err)
	}
	if names := h.names(); len(names) != 0 {
		t.Fatalf("tools = %v", names)
	}
	if _, ok := h.computerUse.ProviderName(); ok {
		t.Fatal("the reservation is still occupied")
	}
	if fake.destroys != 1 {
		t.Fatalf("destroys = %d", fake.destroys)
	}
	if _, err := h.computerUse.Register(h.root, computeruse.NewComputerUseProviderName("replacement")); err != nil {
		t.Fatalf("replacement registration: %v", err)
	}
}

func TestAbortsInFlightScreenshotsAndRestoresTheCallerSignal(t *testing.T) {
	fake := newFakeBackend()
	fake.captureGate = make(chan struct{})
	installFakeBackend(t, fake)
	h := newHarness(t)
	fiber := h.provider()
	stub := h.agent()
	controller, cancel := context.WithCancel(context.Background())
	defer cancel()
	var dispatch context.Context
	var mu sync.Mutex
	if _, err := tools.OnPreExecute(h.root, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
		mu.Lock()
		dispatch = exec.Signal
		mu.Unlock()
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	result := make(chan tools.ToolExecutionResult, 1)
	go func() {
		result <- h.execute(stub, "cua_driver_native__get_window_state", `{"pid":9,"window_id":7}`, controller)
	}()
	var admission context.Context
	select {
	case admission = <-fake.seen:
	case <-time.After(5 * time.Second):
		t.Fatal("the capture never started")
	}
	disposed := make(chan error, 1)
	go func() { disposed <- fiber.Dispose() }()
	deadline := time.Now().Add(5 * time.Second)
	for admission.Err() == nil {
		if time.Now().After(deadline) {
			t.Fatal("the capture was not interrupted")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if settled := <-result; !settled.IsError {
		t.Fatalf("%+v", settled)
	}
	if err := <-disposed; err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if controller.Err() != nil {
		t.Fatal("the caller's signal was canceled by the provider unload")
	}
	mu.Lock()
	seen := dispatch
	mu.Unlock()
	if seen != controller {
		t.Fatal("the dispatch signal was not restored")
	}
	if fake.shutdowns != 1 || fake.destroys != 1 {
		t.Fatalf("shutdowns = %d destroys = %d", fake.shutdowns, fake.destroys)
	}
}

func TestAdmitsWindowScreenshotsAsDurableAttachments(t *testing.T) {
	fake := newFakeBackend()
	installFakeBackend(t, fake)
	h := newHarness(t)
	h.provider()
	stub := h.agent()
	result := h.execute(stub, "cua_driver_native__get_window_state", `{"pid":9,"window_id":7}`, context.Background())
	if result.IsError {
		t.Fatalf("%+v", result)
	}
	if len(result.Content) != 2 || result.Content[1].Image == nil {
		t.Fatalf("content = %+v", result.Content)
	}
	ref := *result.Content[1].Image
	if ref.MediaType != "image/png" || ref.Width != 1 || ref.Height != 1 {
		t.Fatalf("ref = %+v", ref)
	}
	stored, err := h.attachments.ReadImage(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if base64.StdEncoding.EncodeToString(stored.Data) != fixturePNG {
		t.Fatal("the stored image differs from the captured PNG")
	}
	var value map[string]any
	if err := json.Unmarshal(result.Value, &value); err != nil {
		t.Fatal(err)
	}
	if _, ok := value["structuredContent"].(map[string]any); !ok {
		t.Fatalf("canonical value = %s", result.Value)
	}
	if !strings.Contains(string(result.Value), fixturePNG) {
		t.Fatal("the canonical value lost the raw image")
	}
}

func TestToolArgumentsAreResolvedPerTheProviderContract(t *testing.T) {
	fake := newFakeBackend()
	installFakeBackend(t, fake)
	h := newHarness(t)
	h.provider()
	stub := h.agent()

	// `target` and the legacy pid/window_id pair are exclusive.
	result := h.execute(stub, "cua_driver_native__click", `{"target":{"pid":9,"window_id":7},"x":1,"y":2}`, context.Background())
	if textOf(t, result) != "Clicked left at (1, 2) in window 9:7." {
		t.Fatalf("target selector failed: %+v", result)
	}
	result = h.execute(stub, "cua_driver_native__click", `{"target":{"pid":9,"window_id":7},"pid":9,"window_id":7,"x":1,"y":2}`, context.Background())
	if !result.IsError || !strings.Contains(result.Content[0].Text, "do not combine them") {
		t.Fatalf("%+v", result)
	}
	result = h.execute(stub, "cua_driver_native__click", `{"x":1,"y":2}`, context.Background())
	if !result.IsError || !strings.Contains(result.Content[0].Text, "window target is missing") {
		t.Fatalf("%+v", result)
	}
	// Element tokens need an accessibility snapshot this host does not provide.
	result = h.execute(stub, "cua_driver_native__click", `{"pid":9,"window_id":7,"element_token":"e12","x":1,"y":2}`, context.Background())
	if !result.IsError || !strings.Contains(result.Content[0].Text, "facility_unavailable") {
		t.Fatalf("%+v", result)
	}
	// Defaults: one left click.
	result = h.execute(stub, "cua_driver_native__click", `{"pid":9,"window_id":7,"x":1,"y":2,"button":"right","click_count":2}`, context.Background())
	if textOf(t, result) != "Clicked right 2 times at (1, 2) in window 9:7." {
		t.Fatalf("%+v", result)
	}
	// include_image=false keeps the text and structured output only.
	result = h.execute(stub, "cua_driver_native__get_window_state", `{"pid":9,"window_id":7,"include_image":false}`, context.Background())
	if len(result.Content) != 1 {
		t.Fatalf("content = %+v", result.Content)
	}
	// A zero scroll is a refusal.
	result = h.execute(stub, "cua_driver_native__scroll", `{"pid":9,"window_id":7,"x":1,"y":2}`, context.Background())
	if !result.IsError || !strings.Contains(result.Content[0].Text, "non-zero dx or dy") {
		t.Fatalf("%+v", result)
	}
	// list_windows filters by application.
	result = h.execute(stub, "cua_driver_native__list_windows", `{"app":"fixture"}`, context.Background())
	if textOf(t, result) != "fixture [pid 9 window 7] Cua Driver fixture window" {
		t.Fatalf("%+v", result)
	}
	result = h.execute(stub, "cua_driver_native__list_windows", `{"app":"missing"}`, context.Background())
	if textOf(t, result) != "No matching windows." {
		t.Fatalf("%+v", result)
	}
}

func TestUnavailablePlatformRejectsActivationWithActionableGuidance(t *testing.T) {
	previous := newBackend
	newBackend = func() (Backend, error) {
		return nil, &UnavailableError{Platform: "darwin",
			Reason: "AppKit/CoreGraphics desktop control is not reachable without cgo",
			Hint:   "Mount the installed Cua Driver MCP provider (@deepseek-ai/dsh-experimental-computer-use-cua-driver-mcp) instead."}
	}
	t.Cleanup(func() { newBackend = previous })
	h := newHarness(t)
	fiber, err := h.root.Plugin(&Plugin{}, nil)
	if err != nil {
		t.Fatalf("mount: %v", err)
	}
	failure := fiber.AwaitSettled()
	if failure == nil {
		t.Fatal("activation unexpectedly succeeded")
	}
	for _, fragment := range []string{"unavailable on darwin", "without cgo", "cua-driver-mcp"} {
		if !strings.Contains(failure.Error(), fragment) {
			t.Fatalf("error %q lacks %q", failure.Error(), fragment)
		}
	}
	if _, ok := h.computerUse.ProviderName(); ok {
		t.Fatal("the reservation survived an unavailable platform")
	}
	if names := h.names(); len(names) != 0 {
		t.Fatalf("tools = %v", names)
	}
}

// TestRealDesktopE2E is the opt-in check against the real platform backend
// (DSH `tests/native.e2e.ts`): it lists windows and reads permissions without
// sending input. It is skipped unless ZEOKEEL_COMPUTER_USE_NATIVE_E2E=1.
func TestRealDesktopE2E(t *testing.T) {
	if os.Getenv("ZEOKEEL_COMPUTER_USE_NATIVE_E2E") != "1" {
		t.Skip("environment: ZEOKEEL_COMPUTER_USE_NATIVE_E2E is not set")
	}
	backend, err := newPlatformBackend()
	if err != nil {
		t.Fatalf("platform backend: %v", err)
	}
	t.Cleanup(func() { _ = backend.Shutdown(context.Background()) })
	h := newHarness(t)
	h.provider()
	if names := h.names(); len(names) == 0 {
		t.Fatal("no tools registered")
	}
	stub := h.agent()
	result := h.execute(stub, "cua_driver_native__check_permissions", `{"prompt":false}`, context.Background())
	if result.IsError {
		t.Fatalf("permission status failed: %+v", result)
	}
	if text := textOf(t, result); !strings.Contains(text, "Desktop permissions on") {
		t.Fatalf("text = %q", text)
	}
	windows := h.execute(stub, "cua_driver_native__list_windows", `{}`, context.Background())
	if windows.IsError {
		t.Fatalf("window inventory failed: %+v", windows)
	}
}
