// Port of DSH packages/lsp/tool-lsp/tests/tool-lsp.spec.ts,
// tests/integration.spec.ts and tests/load-path.spec.ts.

package toollsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	timeoutpolicy "github.com/zeokeel/zeokeel/packages/guard/timeout-policy"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/lsp/lsp"
	lspstdio "github.com/zeokeel/zeokeel/packages/lsp/lsp-stdio"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

func TestMain(m *testing.M) {
	if os.Getenv("TOOL_LSP_FAKE_SERVER") == "1" {
		runFakeServer()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// runFakeServer is the inline stdio server of DSH integration.spec.ts: it
// answers initialize + definition; TOOL_LSP_FAKE_HANG stalls textDocument/*.
func runFakeServer() {
	var definition any
	_ = json.Unmarshal([]byte(os.Getenv("TOOL_LSP_FAKE_DEF")), &definition)
	hang := os.Getenv("TOOL_LSP_FAKE_HANG") == "1"
	var mu sync.Mutex
	write := func(message map[string]any) {
		message["jsonrpc"] = "2.0"
		body, _ := json.Marshal(message)
		mu.Lock()
		fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(body), body)
		mu.Unlock()
	}
	reader := bufio.NewReader(os.Stdin)
	lengthPattern := regexp.MustCompile(`(?i)content-length:\s*(\d+)`)
	for {
		length := -1
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			if m := lengthPattern.FindStringSubmatch(line); m != nil {
				length, _ = strconv.Atoi(m[1])
			}
			if strings.TrimRight(line, "\r\n") == "" {
				break
			}
		}
		body := make([]byte, length)
		if _, err := io.ReadFull(reader, body); err != nil {
			return
		}
		var message map[string]any
		if json.Unmarshal(body, &message) != nil {
			continue
		}
		switch message["method"] {
		case "initialize":
			write(map[string]any{"id": message["id"], "result": map[string]any{"capabilities": map[string]any{"positionEncoding": "utf-16", "textDocumentSync": 1, "definitionProvider": true}}})
		case "textDocument/definition":
			if !hang {
				write(map[string]any{"id": message["id"], "result": definition})
			}
		case "shutdown":
			write(map[string]any{"id": message["id"], "result": nil})
		case "exit":
			return
		}
	}
}

// stubProvider is a scripted provider recording queries.
type stubProvider struct {
	id         string
	extensions map[string]string
	respond    func(request lsp.LspProviderQuery) (lsp.LspQueryResult, error)
	mu         sync.Mutex
	seen       []lsp.LspProviderQuery
	signals    []context.Context
}

func (p *stubProvider) ID() lsp.LspProviderId { return lsp.LspProviderId(p.id) }
func (p *stubProvider) ExtensionToLanguage() map[string]string {
	if p.extensions == nil {
		return map[string]string{".ts": "typescript"}
	}
	return p.extensions
}
func (p *stubProvider) Query(signal context.Context, request lsp.LspProviderQuery) (lsp.LspQueryResult, error) {
	p.mu.Lock()
	p.seen = append(p.seen, request)
	p.signals = append(p.signals, signal)
	p.mu.Unlock()
	return p.respond(request)
}

func stub(respond func(lsp.LspProviderQuery) (lsp.LspQueryResult, error)) *stubProvider {
	return &stubProvider{id: "stub", respond: respond}
}

func fixed(result lsp.LspQueryResult) *stubProvider {
	return stub(func(lsp.LspProviderQuery) (lsp.LspQueryResult, error) { return result, nil })
}

func plugin(ctx cordis.Context, p cordis.Plugin, config cordis.Value) (*cordis.Fiber, error) {
	fiber, err := ctx.Plugin(p, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
		if err == nil {
			err = errors.New(p.Name() + " is not active")
		}
	}
	return fiber, err
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// provideWorkingDirectoryFixture is DSH agent-loop-testkit's fixture: the
// session workspace is the session header's cwd, with no fallback.
func provideWorkingDirectoryFixture(t *testing.T, ctx cordis.Context, cwd string) {
	t.Helper()
	_, err := plugin(ctx, fslocal.Plugin{}, map[string]any{"cwd": cwd})
	must(t, err)
	_, err = plugin(ctx, &workingdirectory.Plugin{}, nil)
	must(t, err)
	_, err = workingdirectory.OnAccess(ctx, func(_ context.Context, request workingdirectory.AccessRequest, _ func() (string, error)) (string, error) {
		return request.Agent.Session().Header().Cwd, nil
	})
	must(t, err)
}

func baseMount(t *testing.T, cwd string) cordis.Context {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	for _, p := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{session.Plugin{}, nil},
		{sp.Plugin{}, nil},
		{&systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false}},
		{&tools.Plugin{}, nil},
		{toolregistrynative.Plugin{}, nil},
	} {
		_, err := plugin(ctx, p.plugin, p.config)
		must(t, err)
	}
	provideWorkingDirectoryFixture(t, ctx, cwd)
	_, err := plugin(ctx, lsp.Plugin{}, nil)
	must(t, err)
	return ctx
}

func mount(t *testing.T, provider lsp.LspProvider, config map[string]any) (cordis.Context, error) {
	t.Helper()
	ctx := baseMount(t, t.TempDir())
	if provider != nil {
		registry, _ := cordis.Get(ctx, lsp.Key)
		_, err := registry.RegisterProvider(ctx, provider)
		must(t, err)
	}
	var value cordis.Value
	if config != nil {
		value = config
	}
	_, err := plugin(ctx, &Plugin{}, value)
	return ctx, err
}

func mustMount(t *testing.T, provider lsp.LspProvider, config map[string]any) cordis.Context {
	t.Helper()
	ctx, err := mount(t, provider, config)
	must(t, err)
	return ctx
}

// executeToolFixture is DSH tool-testkit `executeToolFixture`.
func executeToolFixture(ctx cordis.Context, input tools.ToolExecutionInput) tools.ToolExecutionResult {
	service, _ := cordis.Get(ctx, tools.Key)
	pipeline, err := tools.NewToolExecutionPipeline(ctx, tools.ToolExecutionSource{
		Get: func(name string, viewing scope.ScopeKey, step *tools.ToolStep) (*tools.ToolDefinition, error) {
			definition, err := service.Get(name, viewing)
			if err != nil || definition == nil {
				return nil, err
			}
			if step != nil && !step.Declares(definition) {
				return nil, nil
			}
			return definition, nil
		},
	})
	if err != nil {
		panic(err)
	}
	prepared := pipeline.Prepare(input)
	outcome := tools.ScheduledToolDispatch{Kind: prepared.Kind, Result: prepared.Result}
	if prepared.Kind == tools.StageDispatch {
		outcome = pipeline.Dispatch(prepared.Exec)
	}
	return pipeline.Complete(prepared.Exec, outcome)
}

var seq int

// call runs `lsp`; cwd nil means "no agent".
func call(t *testing.T, ctx cordis.Context, args any, cwd *string) tools.ToolExecutionResult {
	t.Helper()
	seq++
	raw, _ := json.Marshal(args)
	input := tools.ToolExecutionInput{CallID: llm.ToolCallID(fmt.Sprintf("c-%d", seq)), Name: "lsp", Arguments: raw, Signal: context.Background()}
	if cwd != nil {
		header := &session.SessionHeader{Version: session.SessionFormatVersion, ID: session.SessionID(fmt.Sprintf("s-%d", seq)), Cwd: *cwd}
		s, err := session.NewSession(header.ID, nil, header, nil, nil)
		must(t, err)
		input.Agent = agenttest.WithSession(ctx, s)
	}
	return executeToolFixture(ctx, input)
}

func cwd(path string) *string { return &path }

const workspaceRoot = "/virtual/workspace"
const resolvedWorkspaceRoot = "/virtual/real-workspace"
const resolvedWorkspaceURI = "file:///virtual/real-workspace"
const workspaceAlias = "/virtual/workspace-alias"

var okLocations = lsp.LocationsResult(
	[]lsp.LspLocation{{URI: "file:///virtual/workspace/a.ts", Range: lsp.LspRange{End: lsp.LspPosition{Character: 1}}}},
	"file:///virtual/workspace",
)

func text(result tools.ToolExecutionResult) string {
	if len(result.Content) == 0 {
		return ""
	}
	return result.Content[0].Text
}

func info(t *testing.T, result tools.ToolExecutionResult, name, code string) {
	t.Helper()
	if !result.IsError || result.Error == nil || result.Error.Info == nil || result.Error.Info.Name != name || result.Error.Info.Code != code {
		t.Fatalf("want %s/%s, got %+v (%s)", name, code, result.Error, text(result))
	}
}

func valueJSON(t *testing.T, result tools.ToolExecutionResult) string {
	t.Helper()
	if result.IsError {
		t.Fatalf("tool failed: %+v", result.Error)
	}
	return string(result.Value)
}

func TestRegistersTheLspToolAndItsPromptSection(t *testing.T) {
	ctx := mustMount(t, fixed(okLocations), nil)
	service, _ := cordis.Get(ctx, tools.Key)
	if definition, _ := service.Get("lsp", nil); definition == nil {
		t.Fatal("lsp is not registered")
	}
	prompt, _ := cordis.Get(ctx, systemprompt.Key)
	assembly, err := prompt.Assemble(context.Background(), &systemprompt.AssembleContext{})
	must(t, err)
	var texts []string
	for _, section := range assembly.Sections {
		texts = append(texts, section.Text)
	}
	if !strings.Contains(strings.Join(texts, "\n"), LSP_PROMPT_TEXT) {
		t.Fatal("prompt section missing")
	}
}

func TestAttachesTheDefaultAndConfiguredTimeoutBudget(t *testing.T) {
	ctx := mustMount(t, fixed(okLocations), nil)
	service, _ := cordis.Get(ctx, tools.Key)
	definition, _ := service.Get("lsp", nil)
	if definition.TimeoutMs != DEFAULT_LSP_TOOL_TIMEOUT_MS {
		t.Fatal(definition.TimeoutMs)
	}
	ctx = mustMount(t, fixed(okLocations), map[string]any{"timeoutMs": 5000})
	service, _ = cordis.Get(ctx, tools.Key)
	definition, _ = service.Get("lsp", nil)
	if definition.TimeoutMs != 5000 {
		t.Fatal(definition.TimeoutMs)
	}
}

func TestExposesExactlyTheFourOperationsInTheSchemaEnum(t *testing.T) {
	ctx := mustMount(t, fixed(okLocations), nil)
	service, _ := cordis.Get(ctx, tools.Key)
	definition, _ := service.Get("lsp", nil)
	var schema struct {
		Properties struct {
			Operation struct {
				Enum []string `json:"enum"`
			} `json:"operation"`
		} `json:"properties"`
	}
	must(t, json.Unmarshal(definition.Parameters, &schema))
	if strings.Join(schema.Properties.Operation.Enum, ",") != "goToDefinition,findReferences,goToImplementation,hover" {
		t.Fatal(schema.Properties.Operation.Enum)
	}
}

func TestRejectsANonPositiveConfigValueAtLoad(t *testing.T) {
	if _, err := mount(t, fixed(okLocations), map[string]any{"maxLocations": 0}); err == nil || !strings.Contains(err.Error(), "maxLocations") {
		t.Fatal(err)
	}
}

func TestRejectsATimeoutAboveNodeTimerRangeAtLoad(t *testing.T) {
	// The kernel reports a schema rejection as "invalid config"; the schema's
	// own message names the field, as DSH's load error does.
	if _, err := mount(t, fixed(okLocations), map[string]any{"timeoutMs": timeout.MaxTimerDelayMs + 1}); err == nil {
		t.Fatal("loaded")
	}
	if _, err := ConfigSchema.Validate(map[string]any{"timeoutMs": float64(timeout.MaxTimerDelayMs + 1)}); err == nil || !strings.Contains(err.Error(), "timeoutMs") {
		t.Fatal(err)
	}
	err := Apply(cordis.Root(), Config{MaxLocations: 100, MaxResultChars: 16_000, TimeoutMs: timeout.MaxTimerDelayMs + 1})
	if err == nil || !strings.Contains(err.Error(), "timeoutMs") {
		t.Fatal(err)
	}
}

func TestLoaderShape(t *testing.T) {
	p := &Plugin{}
	if p.Name() != "tool-lsp" || strings.Join(p.Inject(), ",") != "tools,lsp,systemPrompt,workingDirectory" || p.ConfigSchema() == nil {
		t.Fatal(p.Name(), p.Inject())
	}
}

func TestConvertsOneBasedCoordinatesAndPassesTheSessionCwdAsWorkspaceRoot(t *testing.T) {
	provider := fixed(okLocations)
	ctx := mustMount(t, provider, nil)
	result := call(t, ctx, map[string]any{"operation": "goToDefinition", "file_path": "a.ts", "line": 3, "character": 5}, cwd(workspaceRoot))
	if result.IsError {
		t.Fatal(result.Error)
	}
	seen := provider.seen[0]
	if seen.Operation != lsp.GoToDefinition || seen.FilePath != "a.ts" || seen.Position != (lsp.LspPosition{Line: 2, Character: 4}) || seen.WorkspaceRoot != workspaceRoot {
		t.Fatalf("%+v", seen)
	}
}

func TestRendersLocationsRelativeToTheWorkspace(t *testing.T) {
	ctx := mustMount(t, fixed(okLocations), nil)
	result := call(t, ctx, map[string]any{"operation": "findReferences", "file_path": "a.ts", "line": 1, "character": 1}, cwd(workspaceRoot))
	if text(result) != "a.ts:1:1" {
		t.Fatal(text(result))
	}
	want, _ := json.Marshal(okLocations)
	if valueJSON(t, result) != string(want) {
		t.Fatal(string(result.Value))
	}
}

func TestKeepsAllAcquiredLocationsInTheCanonicalValueWhenPresentationIsCapped(t *testing.T) {
	root := "/virtual/capped-workspace"
	locations := []lsp.LspLocation{
		{URI: "file://" + root + "/a.ts", Range: lsp.LspRange{End: lsp.LspPosition{Character: 1}}},
		{URI: "file://" + root + "/b.ts", Range: lsp.LspRange{Start: lsp.LspPosition{Line: 1, Character: 2}, End: lsp.LspPosition{Line: 1, Character: 3}}},
	}
	expected := lsp.LocationsResult(locations, "file://"+root)
	ctx := mustMount(t, fixed(expected), map[string]any{"maxLocations": 1})
	result := call(t, ctx, map[string]any{"operation": "findReferences", "file_path": "a.ts", "line": 1, "character": 1}, cwd(root))
	if text(result) != "a.ts:1:1\n… 1 more location omitted (limit 1)." {
		t.Fatal(text(result))
	}
	want, _ := json.Marshal(expected)
	if valueJSON(t, result) != string(want) {
		t.Fatal(string(result.Value))
	}
}

func TestRelativizesAgainstTheProviderResolvedWorkspaceURI(t *testing.T) {
	provider := fixed(lsp.LocationsResult([]lsp.LspLocation{{URI: "file://" + resolvedWorkspaceRoot + "/a.ts", Range: lsp.LspRange{End: lsp.LspPosition{Character: 1}}}}, resolvedWorkspaceURI))
	ctx := mustMount(t, provider, nil)
	result := call(t, ctx, map[string]any{"operation": "goToDefinition", "file_path": "a.ts", "line": 1, "character": 1}, cwd(workspaceAlias))
	if provider.seen[0].WorkspaceRoot != workspaceAlias || text(result) != "a.ts:1:1" {
		t.Fatal(provider.seen[0].WorkspaceRoot, text(result))
	}
}

func TestRendersHoverContentAndPreservesItsRangeAndNull(t *testing.T) {
	ctx := mustMount(t, fixed(lsp.HoverResult(&lsp.LspHover{Contents: "number"})), nil)
	result := call(t, ctx, map[string]any{"operation": "hover", "file_path": "a.ts", "line": 1, "character": 1}, cwd(workspaceRoot))
	if text(result) != "number" || valueJSON(t, result) != `{"kind":"hover","hover":{"contents":"number"}}` {
		t.Fatal(text(result), string(result.Value))
	}
	r := &lsp.LspRange{Start: lsp.LspPosition{Line: 2, Character: 3}, End: lsp.LspPosition{Line: 2, Character: 7}}
	ctx = mustMount(t, fixed(lsp.HoverResult(&lsp.LspHover{Contents: "number", Range: r})), nil)
	result = call(t, ctx, map[string]any{"operation": "hover", "file_path": "a.ts", "line": 3, "character": 4}, cwd("/ws"))
	if valueJSON(t, result) != `{"kind":"hover","hover":{"contents":"number","range":{"start":{"line":2,"character":3},"end":{"line":2,"character":7}}}}` {
		t.Fatal(string(result.Value))
	}
	ctx = mustMount(t, fixed(lsp.HoverResult(nil)), nil)
	result = call(t, ctx, map[string]any{"operation": "hover", "file_path": "a.ts", "line": 1, "character": 1}, cwd("/ws"))
	if text(result) != "No hover information." || valueJSON(t, result) != `{"kind":"hover","hover":null}` {
		t.Fatal(text(result), string(result.Value))
	}
}

func TestFailsLspWorkspaceRequiredWithoutASessionCwd(t *testing.T) {
	ctx := mustMount(t, fixed(okLocations), nil)
	info(t, call(t, ctx, map[string]any{"operation": "goToDefinition", "file_path": "a.ts", "line": 1, "character": 1}, nil), "LspError", "LSP_WORKSPACE_REQUIRED")
	info(t, call(t, ctx, map[string]any{"operation": "goToDefinition", "file_path": "a.ts", "line": 1, "character": 1}, cwd("")), "LspError", "LSP_WORKSPACE_REQUIRED")
}

func TestSurfacesAStructuredLspUnavailableWhenNoProviderHandlesTheFile(t *testing.T) {
	provider := fixed(okLocations)
	provider.extensions = map[string]string{".py": "python"}
	ctx := mustMount(t, provider, nil)
	info(t, call(t, ctx, map[string]any{"operation": "goToDefinition", "file_path": "a.ts", "line": 1, "character": 1}, cwd(workspaceRoot)), "LspError", "LSP_UNAVAILABLE")
}

func TestReturnsAStructuredInvalidArgsOnABadOperation(t *testing.T) {
	ctx := mustMount(t, fixed(okLocations), nil)
	info(t, call(t, ctx, map[string]any{"operation": "rename", "file_path": "a.ts", "line": 1, "character": 1}, cwd(workspaceRoot)), "ToolArgsError", "INVALID_ARGS")
}

func TestReturnsAStructuredInvalidArgsForBadCoordinates(t *testing.T) {
	cases := []struct {
		args      map[string]any
		violation string
	}{
		{map[string]any{"file_path": "  ", "line": 1, "character": 1}, "file_path must be a non-empty string"},
		{map[string]any{"file_path": "a.ts", "line": 0, "character": 1}, "line must be a positive integer (one-based)"},
		{map[string]any{"file_path": "a.ts", "line": 1, "character": 1.5}, "character must be a positive integer (one-based)"},
	}
	for _, c := range cases {
		provider := fixed(okLocations)
		ctx := mustMount(t, provider, nil)
		c.args["operation"] = "hover"
		result := call(t, ctx, c.args, cwd(workspaceRoot))
		info(t, result, "ToolArgsError", "INVALID_ARGS")
		if !strings.Contains(result.Error.Message, c.violation) || len(provider.seen) != 0 {
			t.Fatal(result.Error.Message, len(provider.seen))
		}
	}
}

func TestKeepsAProviderFailuresNameAndCodeOnTheToolResult(t *testing.T) {
	ctx := mustMount(t, stub(func(lsp.LspProviderQuery) (lsp.LspQueryResult, error) {
		return lsp.LspQueryResult{}, lsp.NewLspError("language server exited", "LSP_SERVER_EXITED", nil)
	}), nil)
	info(t, call(t, ctx, map[string]any{"operation": "goToDefinition", "file_path": "a.ts", "line": 1, "character": 1}, cwd(workspaceRoot)), "LspError", "LSP_SERVER_EXITED")
}

func TestForwardsExecSignalToTheSeamQuery(t *testing.T) {
	provider := &stubProvider{id: "sig", respond: func(lsp.LspProviderQuery) (lsp.LspQueryResult, error) { return okLocations, nil }}
	ctx := mustMount(t, provider, nil)
	call(t, ctx, map[string]any{"operation": "goToDefinition", "file_path": "a.ts", "line": 1, "character": 1}, cwd(workspaceRoot))
	if len(provider.signals) != 1 || provider.signals[0] == nil {
		t.Fatal(provider.signals)
	}
}

func TestPresentCallRendersThePendingCardFromArgs(t *testing.T) {
	ctx := mustMount(t, fixed(okLocations), nil)
	service, _ := cordis.Get(ctx, tools.Key)
	definition, _ := service.Get("lsp", nil)
	raw, _ := json.Marshal(definition.PresentCall(json.RawMessage(`{"operation":"hover","file_path":"a.ts","line":2,"character":3}`)))
	if string(raw) != `{"card":"generic","title":"LSP hover a.ts:2:3","kind":"search","locations":[{"path":"a.ts","line":2}]}` {
		t.Fatal(string(raw))
	}
}

// --- integration (tool + seam + lsp-stdio + subprocess-local) --------------

func integrationMount(t *testing.T, ws string, hang bool) cordis.Context {
	t.Helper()
	return integrationMountWith(t, ws, hang, false, nil)
}

// integrationMountWith is integrationMount plus DSH's optional
// `ctx.plugin(TimeoutPolicy)` row and the tool plugin's own config.
func integrationMountWith(t *testing.T, ws string, hang, withTimeoutPolicy bool, toolConfig map[string]any) cordis.Context {
	t.Helper()
	ctx := baseMount(t, ws)
	_, err := plugin(ctx, subprocesslocal.Plugin{}, nil)
	must(t, err)
	exe, err := os.Executable()
	must(t, err)
	definition, _ := json.Marshal(map[string]any{"uri": "file://" + filepath.ToSlash(filepath.Join(ws, "a.ts")), "range": map[string]any{"start": map[string]any{"line": 0, "character": 0}, "end": map[string]any{"line": 0, "character": 3}}})
	env := map[string]any{"TOOL_LSP_FAKE_SERVER": "1", "TOOL_LSP_FAKE_DEF": string(definition), "GORACE": "atexit_sleep_ms=0"}
	if hang {
		env["TOOL_LSP_FAKE_HANG"] = "1"
	}
	_, err = plugin(ctx, &lspstdio.Plugin{}, map[string]any{"servers": map[string]any{"inline": map[string]any{
		"command":             exe,
		"args":                []any{},
		"env":                 env,
		"extensionToLanguage": map[string]any{".ts": "typescript"},
		"shutdownTimeoutMs":   200,
		"killGraceMs":         200,
	}}})
	must(t, err)
	// DSH mounts `@deepseek-ai/dsh-tool-call-timeout-policy` before the tool
	// row; it arms the definition's `timeoutMs` budget around the dispatch.
	if withTimeoutPolicy {
		_, err = plugin(ctx, &timeoutpolicy.Plugin{}, nil)
		must(t, err)
	}
	var value cordis.Value
	if toolConfig != nil {
		value = toolConfig
	}
	_, err = plugin(ctx, &Plugin{}, value)
	must(t, err)
	return ctx
}

func integrationRoot(t *testing.T) (root, ws string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	ws = filepath.Join(root, "ws")
	must(t, os.Mkdir(ws, 0o755))
	must(t, os.WriteFile(filepath.Join(ws, "a.ts"), []byte("const x = 1\n"), 0o644))
	return root, ws
}

func TestIntegrationRoundTripsADefinitionQueryThroughTheRealProvider(t *testing.T) {
	_, ws := integrationRoot(t)
	ctx := integrationMount(t, ws, false)
	result := call(t, ctx, map[string]any{"operation": "goToDefinition", "file_path": "a.ts", "line": 1, "character": 7}, cwd(ws))
	if result.IsError || text(result) != "a.ts:1:1" {
		t.Fatalf("%+v %s", result.Error, text(result))
	}
}

func TestIntegrationKeepsProviderFailureNamesAndCodesOnToolResults(t *testing.T) {
	root, ws := integrationRoot(t)
	outside := filepath.Join(root, "outside.ts")
	must(t, os.WriteFile(outside, []byte("x"), 0o644))
	ctx := integrationMount(t, ws, false)
	info(t, call(t, ctx, map[string]any{"operation": "goToDefinition", "file_path": "missing.ts", "line": 1, "character": 1}, cwd(ws)), "FsError", "FS_NOT_FOUND")
	info(t, call(t, ctx, map[string]any{"operation": "goToDefinition", "file_path": outside, "line": 1, "character": 1}, cwd(ws)), "LspError", "LSP_FILE_OUTSIDE_WORKSPACE")
}

// TestIntegrationEnforcesTheToolTimeoutBudgetWhenTheServerHangs is DSH's
// `enforces the TOOL_TIMEOUT budget when the server hangs`: the model-facing
// result is a structured TOOL_TIMEOUT from the real timeout policy row, not
// the provider's own failure.
func TestIntegrationEnforcesTheToolTimeoutBudgetWhenTheServerHangs(t *testing.T) {
	_, ws := integrationRoot(t)
	ctx := integrationMountWith(t, ws, true, true, map[string]any{"timeoutMs": 300.0})
	started := time.Now()
	result := call(t, ctx, map[string]any{"operation": "goToDefinition", "file_path": "a.ts", "line": 1, "character": 7}, cwd(ws))
	info(t, result, "ToolTimeoutError", "TOOL_TIMEOUT")
	if !strings.Contains(result.Error.Message, "timed out after 300ms") {
		t.Fatalf("message = %q", result.Error.Message)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("the budget did not bound the call: %s", elapsed)
	}
}
