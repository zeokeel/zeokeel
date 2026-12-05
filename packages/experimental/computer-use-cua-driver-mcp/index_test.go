// Port of DSH
// packages/experimental/computer-use-cua-driver-mcp/tests/{lifecycle,composition}.spec.ts
// and the opt-in installed-driver e2e, with the external driver replaced by a
// self-executing Go fixture that speaks the same stdio MCP protocol
// (`tests/fixtures/driver.mjs`).
//
// DSH's `vi.mock('@deepseek-ai/dsh-mcp-client')` barrier is replaced by a real
// `mcp-client` mount: the fixture is a child process of this test binary
// (`TestMain` routes `ZEOKEEL_CUA_DRIVER_MCP`), so discovery, tool
// synchronization, image admission, reconnection and teardown run exactly as
// DSH runs them.

package computerusecuadrivermcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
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

// fixturePNG is the one-pixel PNG the fixture driver returns (identical to the
// DSH `driver.mjs` fixture).
const fixturePNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAACXBIWXMAAAPoAAAD6AG1e1JrAAAADElEQVQImWNgZGIGAAAOAAeCcsnOAAAAAElFTkSuQmCC"

// fixtureModeFail makes the fixture exit during `initialize`.
const fixtureModeFail = "fail"

// TestMain serves the stdio fixture when this binary is the driver child.
//
// The child is spawned by the MCP client with an explicit environment (the DSH
// provider config carries no `env` field), so the fixture is selected by its
// first argument instead of a variable: `cua-driver-fixture [mode] [log]`.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "cua-driver-fixture" {
		mode := ""
		if len(os.Args) > 2 {
			mode = os.Args[2]
		}
		if len(os.Args) > 3 {
			os.Setenv("ZEOKEEL_CUA_DRIVER_LOG", os.Args[3])
		}
		serveDriverFixture(mode)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// serveDriverFixture is the external Cua Driver stand-in: it records its
// lifecycle in ZEOKEEL_CUA_DRIVER_LOG when set and serves the MCP methods the
// client speaks.
func serveDriverFixture(mode string) {
	writer := bufio.NewWriter(os.Stdout)
	record := func(event string) {
		path := os.Getenv("ZEOKEEL_CUA_DRIVER_LOG")
		if path == "" {
			return
		}
		if file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			_, _ = file.WriteString(fmt.Sprintf(`{"event":%q,"pid":%d}`+"\n", event, os.Getpid()))
			_ = file.Close()
		}
	}
	reply := func(id json.RawMessage, result any) {
		encoded, err := json.Marshal(result)
		if err != nil {
			return
		}
		frame, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "result": json.RawMessage(encoded)})
		_, _ = writer.Write(append(frame, '\n'))
	}
	replyError := func(id json.RawMessage, code int, message string) {
		frame, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id),
			"error": map[string]any{"code": code, "message": message}})
		_, _ = writer.Write(append(frame, '\n'))
	}
	record("start")
	if os.Getenv("PATH") == "" {
		record("no-path")
	}
	reader := bufio.NewReaderSize(os.Stdin, 1<<16)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal([]byte(line), &request) != nil {
			continue
		}
		hasID := len(request.ID) > 0 && string(request.ID) != "null"
		switch request.Method {
		case "initialize":
			record("initialize")
			if mode == fixtureModeFail {
				_ = writer.Flush()
				os.Exit(1)
			}
			var params struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(request.Params, &params)
			reply(request.ID, map[string]any{
				"protocolVersion": params.ProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "cua-driver-fixture", "version": "1.0.0"},
			})
		case "notifications/initialized", "notifications/cancelled":
		case "tools/list":
			record("discover")
			reply(request.ID, map[string]any{"tools": []any{
				map[string]any{"name": "screenshot", "description": "Capture the selected display.",
					"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"display": map[string]any{"type": "integer", "minimum": 0}},
						"required": []string{"display"}, "additionalProperties": false}},
				map[string]any{"name": "disconnect", "description": "Disconnect the fixture.",
					"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
			}})
		case "tools/call":
			var params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.Unmarshal(request.Params, &params)
			display, _ := params.Arguments["display"].(float64)
			if params.Name == "screenshot" {
				reply(request.ID, map[string]any{
					"content": []any{
						map[string]any{"type": "text", "text": fmt.Sprintf("Display %d", int(display))},
						map[string]any{"type": "image", "mimeType": "image/png", "data": fixturePNG},
					},
					"structuredContent": map[string]any{"display": int(display)},
				})
			} else {
				reply(request.ID, map[string]any{"content": []any{map[string]any{"type": "text", "text": "Disconnected."}}})
				_ = writer.Flush()
				os.Exit(0)
			}
		default:
			if hasID {
				replyError(request.ID, -32601, "Method not found: "+request.Method)
			}
		}
		_ = writer.Flush()
	}
}

// mount mounts one plugin and fails when it does not activate.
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

func (*agentHolder) Name() string                                { return "computer-use-mcp-agent" }
func (*agentHolder) Activate(cordis.Context, cordis.Value) error { return nil }

// harness is the composition spine DSH's Loader composition mounts.
type harness struct {
	t           *testing.T
	root        cordis.Context
	tools       *tools.ToolsService
	computerUse *computeruse.ComputerUseRegistry
	attachments attachment.AttachmentStore
	log         string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	home := t.TempDir()
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sessionprojection.Plugin{}, nil)
	mount(t, root, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	mount(t, root, &tools.Plugin{}, nil)
	mount(t, root, toolregistrynative.Plugin{}, nil)
	mount(t, root, llm.Plugin{}, nil)
	mount(t, root, attachmentlocal.Plugin{}, map[string]any{"dshHome": home})
	mount(t, root, computeruse.Plugin{}, nil)
	toolsService, _ := cordis.Get(root, tools.Key)
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"visual"}, visualAdapter{}); err != nil {
		t.Fatal(err)
	}
	store, _ := cordis.Get(root, attachment.Key)
	registry, _ := cordis.Get(root, computeruse.Key)
	log := home + "/driver.ndjson"
	t.Setenv("ZEOKEEL_CUA_DRIVER_LOG", log)
	return &harness{t: t, root: root, tools: toolsService, computerUse: registry, attachments: store, log: log}
}

// driverConfig is the MCP executable configuration for this binary: the
// fixture sentinel, the optional behavior mode and the lifecycle log path.
func driverConfig(t *testing.T, log string, extra map[string]any) map[string]any {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	mode, _ := extra["mode"].(string)
	delete(extra, "mode")
	args := []any{"cua-driver-fixture", mode, log}
	value := map[string]any{
		"command":   executable,
		"args":      args,
		"reconnect": map[string]any{"initialDelayMs": float64(20), "maxDelayMs": float64(40), "maxAttempts": float64(2)},
	}
	for key, entry := range extra {
		value[key] = entry
	}
	return value
}

// start mounts the provider with the fixture driver.
func (h *harness) start(config map[string]any) *cordis.Fiber {
	h.t.Helper()
	h.t.Setenv("ZEOKEEL_CUA_DRIVER_MCP_MODE", "")
	fiber, err := h.root.Plugin(&Plugin{}, config)
	if err != nil {
		h.t.Fatalf("%s: %v", Name, err)
	}
	return fiber
}

// events reads the fixture lifecycle log.
func (h *harness) events() []string {
	h.t.Helper()
	content, err := os.ReadFile(h.log)
	if err != nil {
		return nil
	}
	var events []string
	for _, line := range strings.Split(strings.TrimSpace(string(content)), "\n") {
		if line == "" {
			continue
		}
		var record struct {
			Event string `json:"event"`
		}
		if json.Unmarshal([]byte(line), &record) == nil {
			events = append(events, record.Event)
		}
	}
	return events
}

// count reports how many lifecycle events of one kind were recorded.
func (h *harness) count(event string) int {
	count := 0
	for _, recorded := range h.events() {
		if recorded == event {
			count++
		}
	}
	return count
}

// waitFor polls condition for a bounded time.
func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("condition did not hold in time")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// agentOnRoute creates a Stub Agent whose options name the visual route.
func (h *harness) agentOnRoute() *agenttest.Stub {
	h.t.Helper()
	holder := mount(h.t, h.root, &agentHolder{}, nil)
	holderContext, _ := holder.Context()
	stub := agenttest.New(holderContext, "computer-use-mcp", session.OriginSide)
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
		CallID: llm.ToolCallID("computer-use-mcp-call"), Name: name,
		Arguments: json.RawMessage(arguments), Agent: stub, Signal: signal,
	})
	if prepared.Kind != tools.StageDispatch {
		return pipeline.Complete(prepared.Exec, tools.ScheduledToolDispatch{Kind: prepared.Kind, Result: prepared.Result})
	}
	return pipeline.Complete(prepared.Exec, pipeline.Dispatch(prepared.Exec))
}

// toolNames lists the model-visible tool names.
func (h *harness) toolNames() []string {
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

func TestReservesComputerUseAndAdmitsInstalledDriverScreenshots(t *testing.T) {
	h := newHarness(t)
	fiber := h.start(driverConfig(t, h.log, nil))
	if err := fiber.AwaitSettled(); err != nil {
		t.Fatalf("driver activation: %v", err)
	}
	if name, ok := h.computerUse.ProviderName(); !ok || string(name) != ProviderName {
		t.Fatalf("provider name = %q, %v", name, ok)
	}
	names := h.toolNames()
	// The registry collects this generation's tools in map order; assert the
	// set, as DSH's own assertion is order-insensitive.
	sort.Strings(names)
	want := "mcp__cua-driver-mcp__disconnect,mcp__cua-driver-mcp__screenshot"
	if strings.Join(names, ",") != want {
		t.Fatalf("tools = %v", names)
	}
	for _, definition := range mustDefinitions(t, h) {
		if definition.Name != "mcp__cua-driver-mcp__screenshot" {
			continue
		}
		if definition.Description != "Capture the selected display." {
			t.Fatalf("description = %q", definition.Description)
		}
		var parameters, want map[string]any
		if err := json.Unmarshal(definition.Parameters, &parameters); err != nil {
			t.Fatalf("parameters = %s (%v)", definition.Parameters, err)
		}
		_ = json.Unmarshal([]byte(`{"type":"object","properties":{"display":{"type":"integer","minimum":0}},"required":["display"],"additionalProperties":false}`), &want)
		if !reflect.DeepEqual(parameters, want) {
			t.Fatalf("parameters = %s", definition.Parameters)
		}
	}
	stub := h.agentOnRoute()
	result := h.execute(stub, "mcp__cua-driver-mcp__screenshot", `{"display":0}`, context.Background())
	if result.IsError {
		t.Fatalf("%+v", result)
	}
	if len(result.Content) != 2 || result.Content[0].Text != "Display 0" || result.Content[1].Image == nil {
		t.Fatalf("content = %+v", result.Content)
	}
	ref := *result.Content[1].Image
	stored, err := h.attachments.ReadImage(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if ref.MediaType != "image/png" || ref.Width != 1 || ref.Height != 1 || len(stored.Data) == 0 {
		t.Fatalf("ref = %+v", ref)
	}
	// The canonical value keeps the raw image for programmatic callers; the
	// model-facing content carries the durable reference instead.
	if !strings.Contains(string(result.Value), fixturePNG) {
		t.Fatalf("canonical value lost the raw image: %s", result.Value)
	}
	if h.count("discover") != 1 || h.count("initialize") != 1 {
		t.Fatalf("driver events = %v", h.events())
	}
	// DSH's MCP SDK inherits the host environment for a stdio child; the Go
	// transport spawns with the configured environment only, so the provider
	// passes the host environment through.
	if h.count("no-path") != 0 {
		t.Fatalf("the driver child inherited no PATH: %v", h.events())
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if _, ok := h.computerUse.ProviderName(); ok {
		t.Fatal("the reservation survived disposal")
	}
	if names := h.toolNames(); len(names) != 0 {
		t.Fatalf("tools after disposal = %v", names)
	}
}

func TestSecondProviderIsRejectedWhileTheDriverHoldsTheReservation(t *testing.T) {
	h := newHarness(t)
	first := h.start(driverConfig(t, h.log, nil))
	defer func() { _ = first.Dispose() }()
	second, err := h.root.Plugin(&Plugin{}, map[string]any{"command": "/configured/driver"})
	if err != nil {
		t.Fatalf("mount: %v", err)
	}
	failure := second.AwaitSettled()
	if failure == nil || !strings.Contains(failure.Error(), "already registered") {
		t.Fatalf("second provider error = %v", failure)
	}
	if _, err := h.computerUse.Register(h.root, computeruse.NewComputerUseProviderName("another-driver")); err == nil || !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("direct registration = %v", err)
	}
}

func TestFailedInitializationReleasesOwnershipAndTools(t *testing.T) {
	h := newHarness(t)
	fiber := h.start(driverConfig(t, h.log, map[string]any{"mode": fixtureModeFail, "reconnect": map[string]any{"enabled": false}}))
	failure := fiber.AwaitSettled()
	if failure == nil || !strings.Contains(failure.Error(), "initial connection or tool synchronization failed") {
		t.Fatalf("activation error = %v", failure)
	}
	if _, ok := h.computerUse.ProviderName(); ok {
		t.Fatal("the reservation survived a failed activation")
	}
	if names := h.toolNames(); len(names) != 0 {
		t.Fatalf("tools after failure = %v", names)
	}
	// The fixture exits during `initialize`, so discovery never runs.
	if h.count("discover") != 0 || h.count("initialize") != 1 {
		t.Fatalf("driver events = %v", h.events())
	}
}

func TestRejectsInvalidExecutableAndConnectionOptionsBeforeAcquiringADriver(t *testing.T) {
	h := newHarness(t)
	for _, config := range []map[string]any{
		{"command": ""},
		{"command": "  "},
		{"toolCallTimeoutMs": float64(0)},
		{"reconnect": map[string]any{"maxAttempts": float64(0)}},
	} {
		fiber, err := h.root.Plugin(&Plugin{}, config)
		if err != nil {
			t.Fatalf("mount: %v", err)
		}
		if fiber.AwaitSettled() == nil {
			t.Fatalf("%v: activation unexpectedly succeeded", config)
		}
	}
	if _, ok := h.computerUse.ProviderName(); ok {
		t.Fatal("a refused configuration reserved computer use")
	}
	if events := h.events(); len(events) != 0 {
		t.Fatalf("the driver ran for a refused configuration: %v", events)
	}
	if names := h.toolNames(); len(names) != 0 {
		t.Fatalf("tools after refusals = %v", names)
	}
}

func TestRetainsExclusiveOwnershipAcrossADriverReconnect(t *testing.T) {
	h := newHarness(t)
	fiber := h.start(driverConfig(t, h.log, nil))
	if err := fiber.AwaitSettled(); err != nil {
		t.Fatalf("driver activation: %v", err)
	}
	stub := h.agentOnRoute()
	result := h.execute(stub, "mcp__cua-driver-mcp__disconnect", `{}`, context.Background())
	if result.IsError {
		t.Fatalf("%+v", result)
	}
	// The registration survives the disconnect while the MCP client reconnects.
	if name, ok := h.computerUse.ProviderName(); !ok || string(name) != ProviderName {
		t.Fatalf("provider name = %q, %v", name, ok)
	}
	waitFor(t, func() bool { return h.count("initialize") >= 2 })
	waitFor(t, func() bool {
		again := h.execute(stub, "mcp__cua-driver-mcp__screenshot", `{"display":2}`, context.Background())
		return !again.IsError && len(again.Content) > 0 && again.Content[0].Text == "Display 2"
	})
	if name, ok := h.computerUse.ProviderName(); !ok || string(name) != ProviderName {
		t.Fatalf("provider name after reconnect = %q, %v", name, ok)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if _, ok := h.computerUse.ProviderName(); ok {
		t.Fatal("the reservation survived disposal")
	}
}

// mustDefinitions lists the registered definitions.
func mustDefinitions(t *testing.T, h *harness) []*tools.ToolDefinition {
	t.Helper()
	definitions, err := h.tools.GetAll(nil)
	if err != nil {
		t.Fatal(err)
	}
	return definitions
}

// TestInstalledDriverE2E is the opt-in compatibility check against a real Cua
// Driver executable (DSH `tests/installed-driver.e2e.ts`). It is skipped unless
// ZEOKEEL_COMPUTER_USE_MCP_EXECUTABLE names an absolute path.
func TestInstalledDriverE2E(t *testing.T) {
	executable := os.Getenv("ZEOKEEL_COMPUTER_USE_MCP_EXECUTABLE")
	if executable == "" {
		t.Skip("environment: ZEOKEEL_COMPUTER_USE_MCP_EXECUTABLE is not set")
	}
	if !strings.HasPrefix(executable, "/") {
		t.Fatal("ZEOKEEL_COMPUTER_USE_MCP_EXECUTABLE must be an absolute executable path")
	}
	args := []string{"mcp"}
	if raw := os.Getenv("ZEOKEEL_COMPUTER_USE_MCP_ARGS"); raw != "" {
		var parsed []any
		if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
			t.Fatal("ZEOKEEL_COMPUTER_USE_MCP_ARGS must be a JSON array of strings")
		}
		args = make([]string, len(parsed))
		for index, entry := range parsed {
			text, ok := entry.(string)
			if !ok {
				t.Fatal("ZEOKEEL_COMPUTER_USE_MCP_ARGS must be a JSON array of strings")
			}
			args[index] = text
		}
	}
	h := newHarness(t)
	argsValue := make([]any, len(args))
	for index, argument := range args {
		argsValue[index] = argument
	}
	fiber := h.start(map[string]any{"command": executable, "args": argsValue, "reconnect": map[string]any{"enabled": false}})
	if err := fiber.AwaitSettled(); err != nil {
		t.Fatalf("activation: %v", err)
	}
	if name, ok := h.computerUse.ProviderName(); !ok || string(name) != ProviderName {
		t.Fatalf("provider name = %q, %v", name, ok)
	}
	names := h.toolNames()
	if len(names) == 0 {
		t.Fatal("no tools discovered")
	}
	for _, name := range names {
		if !strings.HasPrefix(name, "mcp__cua-driver-mcp__") {
			t.Fatalf("unexpected tool %q", name)
		}
	}
	stub := h.agentOnRoute()
	result := h.execute(stub, "mcp__cua-driver-mcp__check_permissions", `{"prompt":false}`, context.Background())
	if result.IsError {
		t.Fatalf("permission check failed: %+v", result)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if names := h.toolNames(); len(names) != 0 {
		t.Fatalf("tools after disposal = %v", names)
	}
	if _, ok := h.computerUse.ProviderName(); ok {
		t.Fatal("the reservation survived disposal")
	}
}
