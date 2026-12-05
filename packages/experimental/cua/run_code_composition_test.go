// Port of DSH packages/experimental/cua/tests/run-code-composition.spec.ts:
// standard-mode CUA through Loader, the native executor, and real
// persistent Node programs.

package cua

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	attachmentlocal "github.com/zeokeel/zeokeel/packages/attachment/attachment-local"
	computeruse "github.com/zeokeel/zeokeel/packages/computer-use/computer-use"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	toolregistryptc "github.com/zeokeel/zeokeel/packages/core/tool-registry-ptc"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	ptcruntimenode "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime-node"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

var compositionPrograms = []string{
	`globalThis.visits = 1; var initialCua = cua; var app = await cua.getApp("test.fixture"); var win = await app.getWindow("7"); await win.getAccessibilityTree(); await win.click("0"); var screenshot = await win.getScreenshot(); inspect(JSON.stringify({ visits, bindings: Object.keys(tools), app: app.appHandle, window: win.windowId, pid: process.pid })); inspect(screenshot)`,
	`globalThis.visits++; await win.getAccessibilityTree(); await win.click("0"); await win.getScreenshot(); inspect(JSON.stringify({ visits, sameCua: cua === initialCua, app: app.appHandle, window: win.windowId, tree: await win.getAccessibilityTree(), pid: process.pid }))`,
	`await win.click("0")`,
}

// programModel is the spec's ProgramModel adapter: each request runs the
// next program through toolName, then answers with text.
type programModel struct {
	mu       sync.Mutex
	programs []string
	requests []*llm.GenerateOptions
	toolName string
	gates    map[int]<-chan struct{}
	// beforeStream runs before request index is recorded; an error fails
	// the model call (DSH `beforeStream`).
	beforeStream func(index int, options *llm.GenerateOptions) error
}

func (m *programModel) setBeforeStream(hook func(index int, options *llm.GenerateOptions) error) {
	m.mu.Lock()
	m.beforeStream = hook
	m.mu.Unlock()
}

func (m *programModel) setToolName(name string) {
	m.mu.Lock()
	m.toolName = name
	m.mu.Unlock()
}

func (m *programModel) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	return llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{Provider: provider, ID: model, Name: model,
		InputModalities: []llm.ModelModality{llm.ModalityText, llm.ModalityImage}}}, nil
}

func (m *programModel) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	m.mu.Lock()
	gate := m.gates[len(m.requests)]
	hook, pending := m.beforeStream, len(m.requests)
	m.mu.Unlock()
	if hook != nil {
		if err := hook(pending, options); err != nil {
			return llm.FailedStream(err)
		}
	}
	if gate != nil {
		<-gate
	}
	m.mu.Lock()
	index := len(m.requests)
	m.requests = append(m.requests, options)
	var code *string
	if index < len(m.programs) {
		code = &m.programs[index]
	}
	name := m.toolName
	m.mu.Unlock()
	if code != nil {
		arguments, _ := json.Marshal(map[string]string{"code": *code, "description": "Inspect and increment the fixture counter"})
		callID := llm.ToolCallID(fmt.Sprintf("cua-program-%d", index+1))
		return llm.ChunksOf(
			llm.BlockStartChunk(0, llm.BlockToolCall),
			llm.BlockEndChunk(0, llm.ToolCallBlock(callID, name, string(arguments))),
			llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
		)
	}
	return llm.ChunksOf(
		llm.BlockStartChunk(0, llm.BlockText),
		llm.BlockEndChunk(0, llm.TextBlock("Fixture programs finished.")),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
	)
}

func (m *programModel) restart(programs []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.programs, m.requests = programs, nil
}

func (m *programModel) snapshot() []*llm.GenerateOptions {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]*llm.GenerateOptions(nil), m.requests...)
}

// outsidePlugin registers `outside_cua` and the guard that records CUA
// subcalls and denies the third click.
type outsidePlugin struct {
	native  *nativeFixture
	mu      sync.Mutex
	guarded []string
}

func (*outsidePlugin) Name() string     { return "outside" }
func (*outsidePlugin) Inject() []string { return []string{tools.ServiceName} }
func (p *outsidePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	registry, err := cordis.Require(ctx, tools.Key)
	if err != nil {
		return err
	}
	definition, err := tools.DefineTool(tools.DefineToolOptions[struct{}, string]{
		Name: "outside_cua", Description: "A tool outside the CUA program.", Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[struct{}, string]{Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(struct{}, string) []llm.ContentBlock { return []llm.ContentBlock{} }},
		Execute: func(struct{}, *tools.ToolExecution) (string, error) { return "outside", nil },
	})
	if err != nil {
		return err
	}
	if _, err := registry.Register(ctx, definition); err != nil {
		return err
	}
	_, err = registry.Guard(ctx, func(execution *tools.ToolExecution) *tools.ToolGuardDenial {
		if execution.Name != "cua" {
			return nil
		}
		var operation struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(execution.Arguments, &operation)
		p.mu.Lock()
		p.guarded = append(p.guarded, string(execution.CallID))
		p.mu.Unlock()
		if operation.Method == "click" && p.native.snapshotState().Count == 2 {
			return &tools.ToolGuardDenial{Reason: "The fixture allows two clicks.", Info: &tools.ToolErrorInfo{Name: "FixtureGuardError", Code: "FIXTURE_CLICK_DENIED"}}
		}
		return nil
	})
	return err
}

func (p *outsidePlugin) snapshot() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string{}, p.guarded...)
}

// compositionProvider is the spec's `cua` fixture provider.
type compositionProvider struct {
	native         *nativeFixture
	platform       string
	selectorPid    *int
	heldInputState bool
	disposeNative  func(state fixtureState) error
}

func (*compositionProvider) Name() string { return "cua" }
func (*compositionProvider) Inject() []string {
	return []string{computeruse.ServiceName, "subprocess", tools.ServiceName, systemprompt.ServiceName, agent.ServiceName}
}
func (p *compositionProvider) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := ParseCuaConfig(value)
	if err != nil {
		return err
	}
	var disposeNative func() error
	if p.disposeNative != nil {
		disposeNative = func() error { return p.disposeNative(p.native.snapshotState()) }
	}
	executable, _ := os.Executable()
	keyboard := []string{"app"}
	if p.platform == "windows" {
		keyboard = []string{"window"}
	}
	return InstallCua(ctx, config, CuaBackend{
		HelperPath: executable, CreateChannel: p.native.createChannel,
		GetGuidance:        func(string) string { return COMMON_GUIDANCE },
		AcceptsPidSelector: p.selectorPid != nil, HeldInputState: p.heldInputState, DisposeNative: disposeNative,
		Capabilities: CuaStartupCapabilities{Platform: p.platform,
			Methods:               []string{"getCapabilities", "listApps", "findApps", "getApp", "getState", "click", "screenshot", "sendKeyEvent", "toggleMouse"},
			AppLevelAccessibility: p.platform != "windows", Keyboard: keyboard, CoordinateSpace: "screenshot-pixels"},
		PermissionParameters: func(_ string, permission CuaSystemPermission, locale string) map[string]any {
			return map[string]any{"permission": permission, "locale": locale}
		},
	})
}

type compositionOptions struct {
	platform       string
	selectorPid    *int
	presetFree     bool
	heldInputState bool
	// timeoutMs is the provider's native timeout (0 = 30 s).
	timeoutMs int
	// disposeNative is the backend's shared-transport disposer (nil = none).
	disposeNative func(state fixtureState) error
}

type composition struct {
	t        *testing.T
	ctx      cordis.Context
	dir      string
	native   *nativeFixture
	outside  *outsidePlugin
	model    *programModel
	agent    agent.Agent
	handle   *agent.AgentHandle
	provider *cordis.Fiber
	tools    *tools.ToolsService
	prompt   *systemprompt.SystemPrompt
}

func setupComposition(t *testing.T, programs []string, options compositionOptions) *composition {
	t.Helper()
	locate := testProgramNode(t)
	if options.platform == "" {
		options.platform = "macos"
	}
	// Not under /tmp: the runtime's sandbox may give processes a private /tmp.
	base := ""
	if home, err := os.UserHomeDir(); err == nil {
		base = home
	}
	dir, err := os.MkdirTemp(base, ".zeokeel-cua-run-code-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, _, err := loader.Start(ctx, loader.Options{
		Lookup: func(string) (registry.Factory, bool) { return nil, false },
		Builtins: map[string]registry.Factory{
			"native": func() cordis.Plugin { return toolregistrynative.Plugin{} },
		},
	}); err != nil {
		t.Fatal(err)
	}
	native := newNativeFixture(options.selectorPid)
	outside := &outsidePlugin{native: native}
	steps := []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{llm.Plugin{}, nil},
		{session.Plugin{}, nil},
		{sp.Plugin{}, nil},
		{&systemprompt.Plugin{}, map[string]any{}},
		{&tools.Plugin{}, nil},
		{&agent.Plugin{}, nil},
		{&agentloop.Plugin{}, map[string]any{"agents": []any{}}},
	}
	if !options.presetFree {
		steps = append(steps, struct {
			plugin cordis.Plugin
			config cordis.Value
		}{&agentpresetregistry.Plugin{}, map[string]any{"default": "standard"}})
	}
	steps = append(steps, []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{fslocal.Plugin{}, nil},
		{&workingdirectory.Plugin{}, map[string]any{"defaultDirectory": dir}},
		{subprocesslocal.Plugin{}, nil},
		{&sandboxlocal.Plugin{}, map[string]any{}},
		{&sandboxpolicy.Plugin{}, map[string]any{"mode": "danger-full-access", "workspaceRoot": dir}},
		{&ptcruntimenode.Plugin{LocateNode: locate}, map[string]any{"executionMode": "per-call"}},
		{attachmentlocal.Plugin{}, map[string]any{"dshHome": dir}},
		{computeruse.Plugin{}, nil},
	}...)
	for _, step := range steps {
		mustMount(t, ctx, step.plugin, step.config)
	}
	if options.presetFree {
		mustMount(t, ctx, toolregistrynative.Plugin{}, nil)
	} else {
		presets, _ := cordis.Get(ctx, agentpresetregistry.Key)
		if _, err := presets.Register(ctx, agentpresetregistry.PresetDefinition{ID: "standard",
			Plugins: []any{map[string]any{"name": "cordis:native"}}}); err != nil {
			t.Fatal(err)
		}
	}
	mustMount(t, ctx, outside, nil)
	if options.timeoutMs == 0 {
		options.timeoutMs = 30_000
	}
	provider := mustMount(t, ctx, &compositionProvider{native: native, platform: options.platform, selectorPid: options.selectorPid,
		heldInputState: options.heldInputState, disposeNative: options.disposeNative}, map[string]any{"timeoutMs": options.timeoutMs,
		"allowedApps": []any{map[string]any{"id": repeatA(), "name": "Fixture", "executablePath": "/fixture/app"}}})
	if err := provider.AwaitSettled(); err != nil || provider.State() != cordis.Active {
		t.Fatalf("provider: %v %v", provider.State(), err)
	}
	model := &programModel{programs: programs, toolName: "cua_run_code", gates: map[int]<-chan struct{}{}}
	llmRuntime, _ := cordis.Get(ctx, llm.Key)
	if _, err := llmRuntime.RegisterAdapter(ctx, []string{"cua-fixture"}, model); err != nil {
		t.Fatal(err)
	}
	agents, _ := cordis.Get(ctx, agent.Key)
	create := agent.CreateAgentOptions{SessionID: "cua-standard-composition", Meta: &agent.CreateAgentMeta{Cwd: dir},
		AgentOptions: &agent.AgentOptions{Provider: "cua-fixture", Model: "vision"}}
	if !options.presetFree {
		create.Setup = func(owner cordis.Context, _ agent.Agent) (agent.AgentSetupCommit, error) {
			presets, err := cordis.Require(ctx, agentpresetregistry.Key)
			if err != nil {
				return nil, err
			}
			_, err = presets.Mount(owner, "standard")
			return nil, err
		}
	}
	handle, err := agents.Create(ctx, create)
	if err != nil {
		t.Fatal(err)
	}
	c := &composition{t: t, ctx: ctx, dir: dir, native: native, outside: outside, model: model, agent: handle.Agent, handle: handle, provider: provider}
	c.tools, _ = cordis.Get(ctx, tools.Key)
	c.prompt, _ = cordis.Get(ctx, systemprompt.Key)
	return c
}

func (c *composition) run() error {
	if err := c.agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Inspect and increment the fixture counter.")},
		llm.MessageSource{Kind: "user"})); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return c.agent.WhenIdle(ctx)
}

func (c *composition) mustRun() {
	c.t.Helper()
	if err := c.run(); err != nil {
		c.t.Fatal(err)
	}
}

func (c *composition) has(name string) bool {
	definition, err := c.tools.Get(name, c.agent)
	return err == nil && definition != nil
}

func (c *composition) results() []llm.Message {
	c.t.Helper()
	messages, err := c.agent.Session().DeriveMessages()
	if err != nil {
		c.t.Fatal(err)
	}
	out := []llm.Message{}
	for _, message := range messages {
		if message.Role == "tool" {
			out = append(out, message)
		}
	}
	return out
}

func isErrors(results []llm.Message) []bool {
	out := make([]bool, len(results))
	for i, result := range results {
		out[i] = result.IsError != nil && *result.IsError
	}
	return out
}

func textOf(message llm.Message, separator string) string {
	parts := []string{}
	for _, block := range message.Content {
		if block.Type == llm.BlockText {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, separator)
}

func parseJSON(t *testing.T, text string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%q: %v", text, err)
	}
	return out
}

func (c *composition) events(eventType string) []map[string]any {
	c.t.Helper()
	var out []map[string]any
	for _, event := range c.agent.Session().Events() {
		if event.Type != eventType {
			continue
		}
		encoded, err := json.Marshal(event.Data)
		if err != nil {
			c.t.Fatal(err)
		}
		var data map[string]any
		_ = json.Unmarshal(encoded, &data)
		out = append(out, data)
	}
	return out
}

func requestToolNames(options *llm.GenerateOptions) []string {
	names := []string{}
	for _, tool := range options.Tools {
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	return names
}

func imagesOf(options *llm.GenerateOptions) []llm.ContentBlock {
	var out []llm.ContentBlock
	for _, message := range options.Messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockImage {
				out = append(out, block)
			}
		}
	}
	return out
}

func methodOf(arguments any) string {
	encoded, _ := json.Marshal(arguments)
	var operation struct {
		Method string `json:"method"`
	}
	_ = json.Unmarshal(encoded, &operation)
	return operation.Method
}

func TestRunCodePresentsTheObjectAPIAndPreservesGuardedCallsAndScreenshots(t *testing.T) {
	f := setupComposition(t, compositionPrograms, compositionOptions{})
	shared, _ := cordis.Get(f.ctx, ptcruntime.Key)
	expectTrue(t, !shared.RetainsState(), "shared runtime retains state")
	expectTrue(t, !f.has("cua") && f.has("cua_run_code"), "tool form")
	f.mustRun()

	requests := f.model.snapshot()
	expectTrue(t, len(requests) == 4, "requests %d", len(requests))
	expectTrue(t, reflect.DeepEqual(requestToolNames(requests[0]), []string{"cua_run_code", "outside_cua"}), "%v", requestToolNames(requests[0]))
	var description string
	for _, tool := range requests[0].Tools {
		if tool.Name == "cua_run_code" {
			description = tool.Description
		}
	}
	for _, want := range []string{"The global cua object is ready to use", "Call other session tools directly outside cua_run_code.",
		"Use inspect(...values) to display selected text and images."} {
		expectTrue(t, strings.Contains(description, want), "description %q lacks %q", description, want)
	}
	expectTrue(t, !strings.Contains(description, "tools.cua"), "description %q", description)
	guidance := []string{}
	for _, message := range requests[0].Messages {
		if message.Role == "system" {
			guidance = append(guidance, textOf(message, "\n"))
		}
	}
	joined := strings.Join(guidance, "\n")
	expectTrue(t, strings.Contains(joined, "cua.getApp(selector: string)"), "guidance lacks the object API")
	expectTrue(t, !strings.Contains(joined, "Raw tools use { method, params }"), "raw guidance")
	expectTrue(t, !strings.Contains(joined, "getAccessibilityTree maps to getState"), "raw guidance")
	results := f.results()
	expectTrue(t, reflect.DeepEqual(isErrors(results), []bool{false, false, true}), "%+v", results)
	first := parseJSON(t, textOf(results[0], "\n"))
	expectTrue(t, first["visits"] == float64(1) && reflect.DeepEqual(first["bindings"], []any{"cua"}) && first["app"] == "fixture-app" && first["window"] == "7", "%v", first)
	pid := int(first["pid"].(float64))
	expectTrue(t, pid != os.Getpid(), "program ran in the host process")
	second := parseJSON(t, textOf(results[1], "\n"))
	want := map[string]any{"visits": float64(2), "sameCua": true, "app": "fixture-app", "window": "7",
		"tree": "- [0] AXButton \"Increment\"\n- AXStaticText \"Count: 2\"", "pid": float64(pid)}
	expectTrue(t, reflect.DeepEqual(second, want), "%v", second)
	expectTrue(t, f.native.snapshotState().Count == 2, "count %d", f.native.snapshotState().Count)
	dispatches := f.events(toolregistryptc.EventPtcDispatch)
	guarded := f.outside.snapshot()
	subCalls := []string{}
	program2 := []string{}
	for _, dispatch := range dispatches {
		subCalls = append(subCalls, dispatch["subCallId"].(string))
		expectTrue(t, dispatch["name"] == "cua", "%v", dispatch)
		if dispatch["rootCallId"] == "cua-program-2" {
			program2 = append(program2, methodOf(dispatch["arguments"]))
		}
	}
	expectTrue(t, reflect.DeepEqual(subCalls, guarded), "%v != %v", subCalls, guarded)
	expectTrue(t, reflect.DeepEqual(program2, []string{"getState", "click", "screenshot", "getState"}), "%v", program2)
	last := dispatches[len(dispatches)-1]
	lastError, _ := last["error"].(map[string]any)
	expectTrue(t, last["rootCallId"] == "cua-program-3" && last["isError"] == true && lastError["name"] == "FixtureGuardError" &&
		lastError["code"] == "FIXTURE_CLICK_DENIED", "%v", last)
	callIDs := []string{}
	for _, call := range f.native.snapshotCalls() {
		callIDs = append(callIDs, call.ID)
	}
	expectTrue(t, reflect.DeepEqual(callIDs, guarded[:len(guarded)-1]), "%v != %v", callIDs, guarded)
	images := imagesOf(requests[1])
	expectTrue(t, len(images) == 1 && len(imagesOf(requests[2])) == 1, "images %d/%d", len(images), len(imagesOf(requests[2])))
	image := images[0].Image
	expectTrue(t, image != nil && image.MediaType == "image/png" && image.Width == 1 && image.Height == 1, "%+v", image)
	store, _ := cordis.Get(f.ctx, attachment.Key)
	stored, err := store.ReadImage(context.Background(), *image)
	if err != nil {
		t.Fatal(err)
	}
	expectTrue(t, base64.StdEncoding.EncodeToString(stored.Data) == fixturePng, "stored image differs")
	messages, _ := f.agent.Session().DeriveMessages()
	encoded, _ := json.Marshal(messages)
	expectTrue(t, !strings.Contains(string(encoded), fixturePng), "image bytes in history")

	if err := f.provider.Dispose(); err != nil {
		t.Fatal(err)
	}
	all, _ := f.tools.GetAll(f.agent)
	names := []string{}
	for _, definition := range all {
		names = append(names, definition.Name)
	}
	expectTrue(t, reflect.DeepEqual(names, []string{"outside_cua"}), "%v", names)
	assembly, err := f.prompt.Assemble(context.Background(), &systemprompt.AssembleContext{Scope: f.agent})
	if err != nil {
		t.Fatal(err)
	}
	for _, section := range assembly.Sections {
		expectTrue(t, section.Name != CUA_PROMPT_SECTION_NAME, "CUA section kept")
	}
	expectTrue(t, f.native.snapshotState() == fixtureState{Count: 2, OpenedChannels: 1, ClosedChannels: 1}, "%+v", f.native.snapshotState())
	expectTrue(t, !processAlive(pid), "program process %d survived", pid)
	shared, _ = cordis.Get(f.ctx, ptcruntime.Key)
	expectTrue(t, !shared.RetainsState(), "shared runtime retains state")
}

func TestRunCodeRunsProgramsWithoutPresets(t *testing.T) {
	f := setupComposition(t, compositionPrograms[:2], compositionOptions{presetFree: true})
	_, ok := cordis.Get(f.ctx, agentpresetregistry.Key)
	expectTrue(t, !ok, "preset registry mounted")
	expectTrue(t, !f.has("cua"), "raw tool")
	f.mustRun()
	requests := f.model.snapshot()
	expectTrue(t, len(requests) == 3, "requests %d", len(requests))
	expectTrue(t, reflect.DeepEqual(requestToolNames(requests[0]), []string{"cua_run_code", "outside_cua"}), "%v", requestToolNames(requests[0]))
	results := f.results()
	expectTrue(t, reflect.DeepEqual(isErrors(results), []bool{false, false}), "%+v", results)
	second := parseJSON(t, textOf(results[1], "\n"))
	expectTrue(t, second["visits"] == float64(2) && second["sameCua"] == true && second["app"] == "fixture-app" && second["window"] == "7", "%v", second)
	expectTrue(t, f.native.snapshotState().Count == 2, "count")
	expectTrue(t, len(f.events(agentpresetregistry.EventSelected)) == 0, "preset selection recorded")
}

func (c *composition) programs() CuaPrograms {
	c.t.Helper()
	programs, ok := cordis.Get(c.ctx, ProgramsKey)
	if !ok || programs == nil {
		c.t.Fatal("CUA provider did not publish ctx.cuaPrograms")
	}
	return programs
}

// onSessionEvent calls listener for this Agent's Session events.
func (c *composition) onSessionEvent(listener func(event session.SessionEvent)) {
	c.t.Helper()
	if _, err := session.OnEvent(c.ctx, func(s *session.Session, event session.SessionEvent) {
		if s == c.agent.Session() {
			listener(event)
		}
	}); err != nil {
		c.t.Fatal(err)
	}
}

func TestRunCodeReleasesOneAgentEnvironmentThroughCuaPrograms(t *testing.T) {
	f := setupComposition(t, []string{
		`globalThis.visits = 1; var app = await cua.getApp("test.fixture"); var win = await app.getWindow("7"); inspect(process.pid)`,
		`inspect(JSON.stringify(typeof win === "undefined" ? { fresh: true, visits: globalThis.visits ?? null, pid: process.pid } : { fresh: false, pid: process.pid }))`,
	}, compositionOptions{})
	programs := f.programs()
	firstSettled, released := make(chan struct{}), make(chan struct{})
	f.model.gates[1] = released
	var once sync.Once
	f.onSessionEvent(func(event session.SessionEvent) {
		if event.Type == session.EventToolResult && strings.Contains(mustJSON(event.Data), `"toolCallId":"cua-program-1"`) {
			once.Do(func() { close(firstSettled) })
		}
	})
	completed := make(chan error, 1)
	go func() { completed <- f.run() }()
	<-firstSettled
	if err := programs.Release(context.Background(), f.agent); err != nil {
		t.Fatal(err)
	}
	close(released)
	if err := <-completed; err != nil {
		t.Fatal(err)
	}
	results := f.results()
	expectTrue(t, reflect.DeepEqual(isErrors(results), []bool{false, false}), "%+v", results)
	var firstPid int
	if err := json.Unmarshal([]byte(textOf(results[0], "\n")), &firstPid); err != nil || firstPid <= 0 {
		t.Fatalf("%q", textOf(results[0], "\n"))
	}
	second := parseJSON(t, textOf(results[1], "\n"))
	expectTrue(t, second["fresh"] == true && second["visits"] == nil, "%v", second)
	expectTrue(t, second["pid"] != float64(firstPid), "same process")
	expectTrue(t, !processAlive(firstPid), "released process survived")
	state := f.native.snapshotState()
	expectTrue(t, state.OpenedChannels == 1 && state.ClosedChannels == 0, "%+v", state)
	if err := programs.Release(context.Background(), f.agent); err != nil {
		t.Fatal(err)
	}
}

func mustJSON(value any) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func TestRunCodeFailsARunningProgramAsAbortedWhenItsEnvironmentIsReleased(t *testing.T) {
	f := setupComposition(t, []string{
		`globalThis.visits = 1; var app = await cua.getApp("test.fixture"); await new Promise(() => {})`,
		`inspect(JSON.stringify({ visits: globalThis.visits ?? null, hasApp: typeof app !== "undefined" }))`,
	}, compositionOptions{})
	programs := f.programs()
	released, selected := make(chan struct{}), make(chan struct{})
	f.model.gates[1] = released
	var once sync.Once
	f.onSessionEvent(func(event session.SessionEvent) {
		if event.Type == toolregistryptc.EventPtcDispatch && strings.Contains(mustJSON(event.Data), `"rootCallId":"cua-program-1"`) {
			once.Do(func() { close(selected) })
		}
	})
	completed := make(chan error, 1)
	go func() { completed <- f.run() }()
	<-selected
	if err := programs.Release(context.Background(), f.agent); err != nil {
		t.Fatal(err)
	}
	close(released)
	if err := <-completed; err != nil {
		t.Fatal(err)
	}
	results := f.results()
	expectTrue(t, reflect.DeepEqual(isErrors(results), []bool{true, false}), "%+v", results)
	expectTrue(t, strings.Contains(textOf(results[0], "\n"), "code run failed (abort)"), "%q", textOf(results[0], "\n"))
	expectTrue(t, reflect.DeepEqual(parseJSON(t, textOf(results[1], "\n")), map[string]any{"visits": nil, "hasApp": false}), "%q", textOf(results[1], "\n"))
	state := f.native.snapshotState()
	expectTrue(t, state.OpenedChannels == 1 && state.ClosedChannels == 0, "%+v", state)
}

func TestRunCodeRecreatesTheAutomaticFacadeWhenItsEnvironmentIsRebuilt(t *testing.T) {
	f := setupComposition(t, []string{
		`var previousCua = cua; inspect("created")`,
		`process.exit(0)`,
		`inspect(JSON.stringify({ ready: typeof cua.getApp === "function", previous: typeof previousCua }))`,
	}, compositionOptions{})
	f.mustRun()
	results := f.results()
	expectTrue(t, reflect.DeepEqual(isErrors(results), []bool{false, true, false}), "%+v", results)
	expectTrue(t, reflect.DeepEqual(parseJSON(t, textOf(results[2], "\n")), map[string]any{"ready": true, "previous": "undefined"}), "%q", textOf(results[2], "\n"))
}

func TestRunCodeSettlesAnInFlightNativeCallBeforeReleasingTheProvider(t *testing.T) {
	f := setupComposition(t, []string{
		`var app = await cua.getApp("test.fixture"); var win = await app.getWindow("7"); await win.getAccessibilityTree(); inspect(process.pid)`,
		`await win.click("0")`,
	}, compositionOptions{})
	started := f.native.holdNextClick()
	f.onSessionEvent(func(event session.SessionEvent) {
		if event.Type == toolregistryptc.EventPtcDispatch && strings.Contains(mustJSON(event.Data), `"rootCallId":"cua-program-2"`) {
			f.native.pushEvent("subcall-settled")
		}
	})
	completed := make(chan error, 1)
	go func() { completed <- f.run() }()
	select {
	case <-started:
	case err := <-completed:
		t.Fatalf("CUA turn ended before the held native click: %v %+v", err, f.results())
	}
	results := f.results()
	var pid int
	if err := json.Unmarshal([]byte(textOf(results[0], "\n")), &pid); err != nil || pid <= 0 {
		t.Fatalf("%q", textOf(results[0], "\n"))
	}
	expectTrue(t, processAlive(pid), "program process exited early")
	expectTrue(t, f.native.snapshotState().Count == 0, "click dispatched")
	if err := f.provider.Dispose(); err != nil {
		t.Fatal(err)
	}
	if err := <-completed; err != nil {
		t.Fatal(err)
	}
	expectTrue(t, reflect.DeepEqual(f.native.snapshotEvents(), []string{"native-cancelled", "subcall-settled", "native-close"}), "%v", f.native.snapshotEvents())
	expectTrue(t, f.native.snapshotState() == fixtureState{OpenedChannels: 1, ClosedChannels: 1}, "%+v", f.native.snapshotState())
	starts, ends := []map[string]any{}, []map[string]any{}
	for _, event := range f.events(toolregistryptc.EventPtcDispatchStart) {
		if event["rootCallId"] == "cua-program-2" {
			starts = append(starts, event)
		}
	}
	for _, event := range f.events(toolregistryptc.EventPtcDispatch) {
		if event["rootCallId"] == "cua-program-2" {
			ends = append(ends, event)
		}
	}
	expectTrue(t, len(starts) == 1 && len(ends) == 1, "starts %d ends %d", len(starts), len(ends))
	content := []any{map[string]any{"type": "text", "text": "Error: NATIVE_CANCELLED: Operation cancelled; inspect fresh state before retrying input"}}
	expectTrue(t, ends[0]["subCallId"] == starts[0]["subCallId"] && ends[0]["isError"] == true &&
		reflect.DeepEqual(ends[0]["content"], content), "%v", ends[0])
	var outer map[string]any
	for _, event := range f.events(session.EventToolResult) {
		if strings.Contains(mustJSON(event), `"toolCallId":"cua-program-2"`) {
			outer = event
		}
	}
	outerError, _ := outer["error"].(map[string]any)
	expectTrue(t, outerError["name"] == "CodeRunFailedError" && outerError["code"] == "CODE_RUN_FAILED", "%v", outer)
	expectTrue(t, reflect.DeepEqual(isErrors(f.results()), []bool{false, true}), "%+v", f.results())
	expectTrue(t, !processAlive(pid), "program process survived")
	expectTrue(t, !f.has("cua_run_code"), "program tool kept")
}

func TestRunCodeReturnsOnlyUsableApplicationSelectors(t *testing.T) {
	pid := 101
	for _, tc := range []struct {
		platform        string
		selectorPid     *int
		expectedProcess map[string]any
		selector        string
	}{
		{"windows", nil, map[string]any{}, "test.fixture"},
		{"fixture", &pid, map[string]any{"pid": float64(101)}, "101"},
	} {
		t.Run(tc.platform, func(t *testing.T) {
			f := setupComposition(t, []string{
				`var apps = await cua.listApps(); inspect(JSON.stringify(apps)); await cua.getApp(String(apps[0].pid ?? apps[0].id))`,
			}, compositionOptions{platform: tc.platform, selectorPid: tc.selectorPid})
			f.mustRun()
			results := f.results()
			expectTrue(t, len(results) > 0 && !isErrors(results)[0], "%+v", results)
			var apps []map[string]any
			if err := json.Unmarshal([]byte(textOf(results[0], "")), &apps); err != nil {
				t.Fatal(err)
			}
			want := map[string]any{"id": "test.fixture", "displayName": "Fixture", "identity": nil, "isRunning": true}
			for k, v := range tc.expectedProcess {
				want[k] = v
			}
			expectTrue(t, reflect.DeepEqual(apps, []map[string]any{want}), "%v", apps)
			selectors := []any{}
			for _, call := range f.native.snapshotCalls() {
				if call.Method == "getApp" {
					selectors = append(selectors, call.Params["selector"])
				}
			}
			expectTrue(t, reflect.DeepEqual(selectors, []any{tc.selector}), "%v", selectors)
		})
	}
}

func TestRunCodeUsesTheRunningApplicationListForTheStateSummary(t *testing.T) {
	f := setupComposition(t, []string{`inspect(JSON.stringify(await cua.getState()))`}, compositionOptions{})
	f.mustRun()
	results := f.results()
	expectTrue(t, len(results) == 1 && !isErrors(results)[0], "%+v", results)
	want := map[string]any{"apps": []any{map[string]any{"id": "test.fixture", "displayName": "Fixture", "identity": nil, "isRunning": true}}, "browsers": []any{}}
	expectTrue(t, reflect.DeepEqual(parseJSON(t, textOf(results[0], "")), want), "%q", textOf(results[0], ""))
	calls := f.native.snapshotCalls()
	expectTrue(t, len(calls) == 1 && calls[0].Method == "listApps" && len(calls[0].Params) == 0, "%+v", calls)
}

func TestRunCodeForwardsPerReadAccessibilityLimitsToWindows(t *testing.T) {
	f := setupComposition(t, []string{
		`var app = await cua.getApp("test.fixture"); var win = await app.getWindow("7"); await win.getAccessibilityTree({ maxElements: 30, maxDepth: 3 })`,
	}, compositionOptions{platform: "windows"})
	f.mustRun()
	for _, call := range f.native.snapshotCalls() {
		if call.Method == "getState" {
			expectTrue(t, call.Params["maxElements"] == float64(30) && call.Params["maxDepth"] == float64(3), "%v", call.Params)
			return
		}
	}
	t.Fatal("no getState call")
}

const (
	holdProgram       = `var app = await cua.getApp("test.fixture"); await app.sendKeyEvent("w", "down")`
	holdWindowProgram = `var app = await cua.getApp("test.fixture"); var win = await app.getWindow("7"); await win.sendKeyEvent("w", "down")`
)

// reminders lists the text of user messages of one CUA source kind.
func (c *composition) reminders(kind string) []string {
	c.t.Helper()
	out := []string{}
	for _, event := range c.events(session.EventUserMessage) {
		source, _ := event["source"].(map[string]any)
		if source["kind"] != kind {
			continue
		}
		content, _ := event["content"].([]any)
		for _, block := range content {
			if entry, ok := block.(map[string]any); ok && entry["type"] == "text" {
				out = append(out, entry["text"].(string))
			}
		}
	}
	return out
}

func TestRunCodeReportsNativeHeldInputAcrossTurnsUntilExplicitUp(t *testing.T) {
	f := setupComposition(t, []string{holdProgram, `inspect("still holding")`}, compositionOptions{presetFree: true, heldInputState: true})
	f.mustRun()
	expectTrue(t, reflect.DeepEqual(f.native.heldKeys(), []string{"w"}), "%v", f.native.heldKeys())
	expectTrue(t, reflect.DeepEqual(f.native.snapshotEvents(), []string{"w:down"}), "%v", f.native.snapshotEvents())
	reminders := f.reminders("cua-held-inputs")
	expectTrue(t, len(reminders) == 2, "%q", reminders)
	expectTrue(t, strings.Contains(reminders[0], `Key "w", appHandle "fixture-app"`), "%q", reminders[0])
	requests := f.model.snapshot()
	expectTrue(t, strings.Contains(mustJSON(requests[1].Messages), "CUA inputs are still held"), "no held reminder in the next request")
	for _, call := range f.native.snapshotCalls() {
		expectTrue(t, call.Method != "releaseHeldInputs", "released held input")
	}
	f.model.restart([]string{`await app.sendKeyEvent("w", "up")`})
	f.mustRun()
	expectTrue(t, reflect.DeepEqual(f.native.snapshotEvents(), []string{"w:down", "w:up"}), "%v", f.native.snapshotEvents())
	expectTrue(t, len(f.reminders("cua-held-inputs")) == 2, "%q", f.reminders("cua-held-inputs"))
}

func TestRunCodeReportsTheWindowsKeyboardWindowAndSystemInputMode(t *testing.T) {
	f := setupComposition(t, []string{holdWindowProgram}, compositionOptions{platform: "windows", presetFree: true, heldInputState: true})
	f.mustRun()
	expectTrue(t, reflect.DeepEqual(f.native.snapshotEvents(), []string{"w:down"}), "%v", f.native.snapshotEvents())
	reminders := f.reminders("cua-held-inputs")
	expectTrue(t, len(reminders) > 0 && strings.Contains(reminders[0], `Key "w", appHandle "fixture-app", windowId "7" (system input)`), "%q", reminders)
	f.model.restart([]string{`await win.sendKeyEvent("w", "up")`})
	f.mustRun()
	expectTrue(t, reflect.DeepEqual(f.native.snapshotEvents(), []string{"w:down", "w:up"}), "%v", f.native.snapshotEvents())
	expectTrue(t, len(f.reminders("cua-held-inputs")) == 1, "%q", f.reminders("cua-held-inputs"))
}

func (c *composition) releaseCalls() int {
	count := 0
	for _, call := range c.native.snapshotCalls() {
		if call.Method == "releaseHeldInputs" {
			count++
		}
	}
	return count
}

func TestRunCodeReleasesKeyboardAndMouseInMixedReverseOrderOnProgramFailure(t *testing.T) {
	f := setupComposition(t, []string{holdProgram,
		`await app.sendKeyEvent("shift", "down"); var win = await app.getWindow("7"); await win.toggleMouse("left", "down"); await app.sendKeyEvent("d", "down"); throw Error("program failed")`,
		`inspect("recovered")`}, compositionOptions{presetFree: true, heldInputState: true})
	f.mustRun()
	want := []string{"w:down", "shift:down", "left:down", "d:down", "d:up", "left:up", "shift:up", "w:up"}
	expectTrue(t, reflect.DeepEqual(f.native.snapshotEvents(), want), "%v", f.native.snapshotEvents())
	expectTrue(t, len(f.native.heldKeys()) == 0, "%v", f.native.heldKeys())
	expectTrue(t, len(f.reminders("cua-held-inputs")) == 1, "%q", f.reminders("cua-held-inputs"))
	expectTrue(t, f.releaseCalls() == 1, "release calls %d", f.releaseCalls())
	expectTrue(t, reflect.DeepEqual(isErrors(f.results()), []bool{false, true, false}), "%+v", f.results())
}

func TestRunCodeRemindersNameTheMouseTargetAndOmitReleasedInputs(t *testing.T) {
	f := setupComposition(t, []string{holdProgram,
		`await app.sendKeyEvent("w", "up"); var win = await app.getWindow("7"); await win.toggleMouse("left", "down")`},
		compositionOptions{presetFree: true, heldInputState: true})
	f.mustRun()
	reminders := f.reminders("cua-held-inputs")
	expectTrue(t, len(reminders) > 1, "%q", reminders)
	expectTrue(t, strings.Contains(reminders[1], `Mouse left, appHandle "fixture-app", windowId "7" (window input)`), "%q", reminders[1])
	expectTrue(t, !strings.Contains(reminders[1], `Key "w"`), "%q", reminders[1])
	if err := f.handle.Dispose(); err != nil {
		t.Fatal(err)
	}
	expectTrue(t, len(f.native.heldKeys()) == 0, "%v", f.native.heldKeys())
}

func TestRunCodeCancelsAnInFlightDownBeforeReleasingInput(t *testing.T) {
	f := setupComposition(t, []string{holdProgram}, compositionOptions{presetFree: true, heldInputState: true})
	down := f.native.controlNext("sendKeyEvent", true, true)
	var finished sync.WaitGroup
	finished.Add(1)
	var done bool
	var doneMu sync.Mutex
	go func() {
		defer finished.Done()
		_ = f.run()
		doneMu.Lock()
		done = true
		doneMu.Unlock()
	}()
	<-down.entered
	if err := f.agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil); err != nil {
		t.Fatal(err)
	}
	<-down.cancelled
	expectTrue(t, reflect.DeepEqual(f.native.heldKeys(), []string{"w"}), "%v", f.native.heldKeys())
	expectTrue(t, f.releaseCalls() == 0, "released before the down settled")
	release := f.native.controlNext("releaseHeldInputs", false, false)
	down.reply(map[string]any{"code": "NATIVE_CANCELLED", "message": "Stopped after dispatch"})
	<-release.entered
	doneMu.Lock()
	early := done
	doneMu.Unlock()
	release.reply(nil)
	expectTrue(t, !early, "turn finished before cleanup")
	finished.Wait()
	expectTrue(t, len(f.native.heldKeys()) == 0, "%v", f.native.heldKeys())
	f.model.restart([]string{holdProgram})
	f.mustRun()
	expectTrue(t, reflect.DeepEqual(f.native.heldKeys(), []string{"w"}), "%v", f.native.heldKeys())
	ups := 0
	for _, event := range f.native.snapshotEvents() {
		if event == "w:up" {
			ups++
		}
	}
	expectTrue(t, ups == 1, "%v", f.native.snapshotEvents())
}

func TestRunCodeReportsCleanupFailureAndDisablesFurtherCua(t *testing.T) {
	for _, failure := range []string{"refusal", "disconnect", "timeout"} {
		t.Run(failure, func(t *testing.T) {
			timeout := 30_000
			if failure == "timeout" {
				timeout = 200
			}
			f := setupComposition(t, []string{holdProgram + `; throw Error("program failed")`},
				compositionOptions{presetFree: true, heldInputState: true, timeoutMs: timeout})
			var mu sync.Mutex
			errs := []error{}
			if _, err := agent.OnError(f.ctx, func(payload agent.ErrorPayload) error {
				mu.Lock()
				errs = append(errs, payload.Error)
				mu.Unlock()
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			release := f.native.controlNext("releaseHeldInputs", false, false)
			running := make(chan error, 1)
			go func() { running <- f.run() }()
			<-release.entered
			switch failure {
			case "refusal":
				release.reply(map[string]any{"code": "INPUT_CLEANUP_FAILED", "message": "Release rejected"})
			case "disconnect":
				release.disconnect()
			}
			<-running
			mu.Lock()
			reported := len(errs)
			mu.Unlock()
			expectTrue(t, reported == 1, "errors %v", errs)
			count := len(f.native.snapshotCalls())
			f.model.restart([]string{holdProgram + `; throw Error("program failed")`})
			f.mustRun()
			expectTrue(t, len(f.native.snapshotCalls()) == count, "native calls after cleanup failure")
			messages, _ := f.agent.Session().DeriveMessages()
			expectTrue(t, strings.Contains(mustJSON(messages), "INPUT_CLEANUP_UNCONFIRMED"), "no INPUT_CLEANUP_UNCONFIRMED")
		})
	}
}

func TestRunCodeReportsFailedNativeStateInspectionAndReleasesHeldInput(t *testing.T) {
	f := setupComposition(t, []string{holdProgram}, compositionOptions{presetFree: true, heldInputState: true})
	query := f.native.controlNext("getHeldInputs", false, false)
	running := make(chan error, 1)
	go func() { running <- f.run() }()
	<-query.entered
	query.reply(map[string]any{"code": "NATIVE_ERROR", "message": "Held state unavailable"})
	<-running
	expectTrue(t, len(f.reminders("cua-held-inputs")) == 0, "%q", f.reminders("cua-held-inputs"))
	expectTrue(t, len(f.native.heldKeys()) == 0, "%v", f.native.heldKeys())
	messages, _ := f.agent.Session().DeriveMessages()
	expectTrue(t, strings.Contains(mustJSON(messages), "Held state unavailable"), "diagnostic missing")
}
