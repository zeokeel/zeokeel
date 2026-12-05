// Port of the activation and declaration cases of DSH
// packages/document/tool-document/tests/tool-document.spec.ts and
// tests/activation.spec.ts that do not need the agent-loop testkit: the row's
// inject/Config schema, the three definitions (description, parameters, output
// schema), their presenters and concurrency classification, admission after a
// skill load, request-header restoration, and removal on disposal.

package tooldocument

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fsLocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
)

// fsProvider mounts a test filesystem as `ctx.fs`.
type fsProvider struct{ fs dshfs.FileSystem }

func (fsProvider) Name() string { return "test-fs" }

func (p fsProvider) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(dshfs.Key, p.fs)
	return err
}

// newTestFS mounts the real local filesystem for the tools' read authority.
func newTestFS(t *testing.T, cwd string) dshfs.FileSystem {
	t.Helper()
	value, err := fsLocal.NewLocalFileSystem(cordis.Root(), fsLocal.Config{Cwd: cwd, DiffBasisMaxBytes: fsLocal.DefaultDiffBasisMaxBytes})
	if err != nil {
		t.Fatalf("local filesystem: %v", err)
	}
	return dshfs.FileSystem(value)
}

// harness is one composed host with the tools registry and this row.
type harness struct {
	t       *testing.T
	root    cordis.Context
	service *tools.ToolsService
	fiber   *cordis.Fiber
	// workspace is the host directory the tools' working directory resolves to.
	workspace string
}

// newHost mounts every service this row injects, without the row itself.
func newHost(t *testing.T) *harness {
	t.Helper()
	return newHostWith(t, nil)
}

// newHostWith mounts the same services with the filesystem backend the caller
// supplies (nil mounts the real local backend). A case that models another
// execution world — a workspace on a remote host, or a backend whose content
// reads are denied — passes a wrapper around the local backend here.
func newHostWith(t *testing.T, wrap func(dshfs.FileSystem) dshfs.FileSystem) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mustPlugin(t, root, sessionprojection.Plugin{}, nil)
	mustPlugin(t, root, &systemprompt.Plugin{}, map[string]any{"personaPrefix": ""})
	mustPlugin(t, root, &tools.Plugin{}, nil)
	mustPlugin(t, root, toolregistrynative.Plugin{}, nil)
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var backend dshfs.FileSystem = newTestFS(t, directory)
	if wrap != nil {
		backend = wrap(backend)
	}
	mustPlugin(t, root, fsProvider{fs: backend}, nil)
	mustPlugin(t, root, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": directory})
	mustPlugin(t, root, &agent.Plugin{}, nil)
	service, ok := root.Get(tools.Key)
	if !ok {
		t.Fatal("no tools service")
	}
	return &harness{t: t, root: root, service: service, workspace: directory}
}

// mountRow mounts this package's row on the host.
func (h *harness) mountRow(config cordis.Value) {
	h.t.Helper()
	h.fiber = mustPlugin(h.t, h.root, &Plugin{}, config)
}

// newHarness mounts the host and this package's row.
func newHarness(t *testing.T, config cordis.Value) *harness {
	t.Helper()
	h := newHost(t)
	h.mountRow(config)
	return h
}

// mustPlugin mounts a plugin and fails unless it activates.
func mustPlugin(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
		if err == nil {
			err = errors.New("the fiber did not activate (state " + fiber.State().String() + ")")
		}
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

// names lists the tool names the unscoped view resolves.
func (h *harness) names() []string {
	h.t.Helper()
	definitions, err := h.service.GetAll(nil)
	if err != nil {
		h.t.Fatal(err)
	}
	names := []string{}
	for _, definition := range definitions {
		names = append(names, definition.Name)
	}
	return names
}

// TestDeclaresTheModelFacingDescriptionAndParameters mirrors DSH "declares the
// model-facing description and parameters".
func TestDeclaresTheModelFacingDescriptionAndParameters(t *testing.T) {
	h := newHarness(t, nil)
	if got := strings.Join(h.names(), " "); got != "document_render document_convert document_recalculate" {
		t.Fatalf("tools = %q", got)
	}
	wantProperties := [][]string{
		{"input", "pages", "sheet", "range", "dpi", "renderer"},
		{"input", "format", "sheet"},
		{"input", "format"},
	}
	wantRequired := [][]string{{"input"}, {"input", "format"}, {"input", "format"}}
	definitions, err := h.service.GetAll(nil)
	if err != nil {
		t.Fatal(err)
	}
	for index, definition := range definitions {
		var parameters struct {
			Properties map[string]json.RawMessage `json:"properties"`
			Required   []string                   `json:"required"`
			Order      []string                   `json:"-"`
		}
		if err := json.Unmarshal(definition.Parameters, &parameters); err != nil {
			t.Fatal(err)
		}
		if strings.Join(parameterOrder(definition.Parameters), " ") != strings.Join(wantProperties[index], " ") {
			t.Fatalf("%s properties = %v", definition.Name, parameterOrder(definition.Parameters))
		}
		if strings.Join(parameters.Required, " ") != strings.Join(wantRequired[index], " ") {
			t.Fatalf("%s required = %v", definition.Name, parameters.Required)
		}
	}
	render := definitions[0]
	if render.Description != "Render document pages, slides, or worksheet areas as images you can view." {
		t.Fatalf("render description = %q", render.Description)
	}
	if !strings.Contains(string(mustMarshal(t, render.Parameters)),
		`"renderer":{"type":"string","description":"Rendering backend; omit to use the first available for this file type. poppler renders pdf only.","enum":["libreoffice","poppler"]}`) {
		t.Fatalf("render renderer parameter: %s", render.Parameters)
	}
	if !strings.Contains(string(mustMarshal(t, definitions[1].Parameters)), `"enum":["pdf","docx","odt","txt","xlsx","ods","csv","pptx","odp"]`) {
		t.Fatalf("convert format parameter: %s", definitions[1].Parameters)
	}
	if !strings.Contains(string(mustMarshal(t, definitions[2].Parameters)), `"enum":["xlsx","ods"]`) {
		t.Fatalf("recalculate format parameter: %s", definitions[2].Parameters)
	}
	// Every output schema is a closed object whose `operation` is a const and
	// which declares no `oneOf`.
	for index, definition := range definitions {
		output := mustMarshal(t, definition.Output.Schema)
		if !strings.Contains(string(output), `"const":"`+[]string{"render", "convert", "recalculate"}[index]+`"`) {
			t.Fatalf("%s output: %s", definition.Name, output)
		}
		if strings.Contains(string(output), "oneOf") {
			t.Fatalf("%s output declares oneOf: %s", definition.Name, output)
		}
		if !strings.Contains(string(output), `"additionalProperties":false`) {
			t.Fatalf("%s output is open: %s", definition.Name, output)
		}
	}
	images := string(mustMarshal(t, definitions[0].Output.Schema))
	// A rendered image's stored encoding is one of the three DSH admits, and
	// every attachment field is required.
	if !strings.Contains(images, `"mediaType":{"type":"string","enum":["image/png","image/jpeg","image/webp"]}`) ||
		!strings.Contains(images, `"required":["attachmentId","mediaType","bytes","width","height"]`) {
		t.Fatalf("render image schema: %s", images)
	}
}

// parameterOrder lists a parameters object's member order.
func parameterOrder(raw json.RawMessage) []string {
	var document map[string]json.RawMessage
	if err := json.Unmarshal(raw, &document); err != nil {
		return nil
	}
	properties := document["properties"]
	decoder := json.NewDecoder(strings.NewReader(string(properties)))
	token, err := decoder.Token()
	if err != nil {
		return nil
	}
	if delim, ok := token.(json.Delim); !ok || delim != '{' {
		return nil
	}
	order := []string{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return order
		}
		key, _ := token.(string)
		order = append(order, key)
		var skip json.RawMessage
		if err := decoder.Decode(&skip); err != nil {
			return order
		}
	}
	return order
}

// TestPresentsPendingCallsAndClassifiesConcurrency mirrors DSH "presents
// pending calls with their files" and the concurrency classification.
func TestPresentsPendingCallsAndClassifiesConcurrency(t *testing.T) {
	h := newHarness(t, nil)
	render, _ := h.service.Get(ToolRender, nil)
	convert, _ := h.service.Get(ToolConvert, nil)
	recalculate, _ := h.service.Get(ToolRecalculate, nil)
	if got := mustMarshal(t, render.PresentCall(mustMarshal(t, map[string]any{"input": "deck.pptx"}))); string(got) != `{"card":"generic","title":"Render deck.pptx","kind":"read","locations":[{"path":"deck.pptx"}]}` {
		t.Fatalf("render presentCall = %s", got)
	}
	if got := mustMarshal(t, convert.PresentCall(mustMarshal(t, map[string]any{"input": "deck.pptx", "format": "pdf"}))); string(got) != `{"card":"generic","title":"Convert deck.pptx to pdf","kind":"other","locations":[{"path":"deck.pptx"}]}` {
		t.Fatalf("convert presentCall = %s", got)
	}
	if got := mustMarshal(t, recalculate.PresentCall(mustMarshal(t, map[string]any{"input": "book.xlsx", "format": "xlsx"}))); string(got) != `{"card":"generic","title":"Recalculate book.xlsx","kind":"other","locations":[{"path":"book.xlsx"}]}` {
		t.Fatalf("recalculate presentCall = %s", got)
	}
	if !render.IsConcurrencySafe(mustMarshal(t, map[string]any{"input": "deck.pptx"})) {
		t.Fatal("render must be concurrency safe")
	}
	if convert.IsConcurrencySafe(mustMarshal(t, map[string]any{"input": "deck.pptx", "format": "pdf"})) {
		t.Fatal("convert must not be concurrency safe")
	}
	if recalculate.IsConcurrencySafe(mustMarshal(t, map[string]any{"input": "book.xlsx", "format": "xlsx"})) {
		t.Fatal("recalculate must not be concurrency safe")
	}
}

// mustMarshal encodes one value or fails the test.
func mustMarshal(t *testing.T, value any) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal %v: %v", value, err)
	}
	return encoded
}

// TestRemovesTheToolsWhenItsPluginFiberIsDisposed mirrors DSH "removes the
// tool when its plugin fiber is disposed".
func TestRemovesTheToolsWhenItsPluginFiberIsDisposed(t *testing.T) {
	h := newHarness(t, nil)
	if len(h.names()) != 3 {
		t.Fatalf("tools = %v", h.names())
	}
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := h.names(); len(got) != 0 {
		t.Fatalf("tools survived disposal: %v", got)
	}
}

// TestRowRegistersWithTheDSHSchemaAndInject mirrors the row declaration.
func TestRowRegistersWithTheDSHSchemaAndInject(t *testing.T) {
	factory, ok := registry.Lookup(PackageName)
	if !ok {
		t.Fatalf("%s is not registered", PackageName)
	}
	plugin := factory()
	if plugin.Name() != Name {
		t.Fatalf("plugin name = %q", plugin.Name())
	}
	injector, ok := plugin.(interface{ Inject() []string })
	if !ok {
		t.Fatal("the row declares no inject")
	}
	want := []string{tools.ServiceName, "fs", "workingDirectory", agent.ServiceName}
	if strings.Join(injector.Inject(), " ") != strings.Join(want, " ") {
		t.Fatalf("inject = %v", injector.Inject())
	}
	schemaful, ok := plugin.(interface{ ConfigSchema() cordis.ConfigSchema })
	if !ok {
		t.Fatal("the row declares no Config schema")
	}
	encoded := mustMarshal(t, schemaful.ConfigSchema())
	for _, member := range []string{"activationSkills", "maxImages", "maxImagePixels", "maxImageDimension", "maxImageBytes"} {
		if !strings.Contains(string(encoded), `"`+member+`"`) {
			t.Fatalf("Config schema lacks %s: %s", member, encoded)
		}
	}
}

// TestAddsTheToolsForAnAgentAfterASkillLoad mirrors the `tools/result` and
// `session/event` admission paths.
func TestAddsTheToolsForAnAgentAfterASkillLoad(t *testing.T) {
	h := newHarness(t, nil)
	agents, ok := h.root.Get(agent.Key)
	if !ok {
		t.Fatal("no agents service")
	}
	stub := agenttest.New(h.root, "office-agent", "")
	if _, err := agents.Register(h.root, stub); err != nil {
		t.Fatal(err)
	}
	if got := h.names(); len(got) != 3 {
		t.Fatalf("the unscoped view must list every registered tool: %v", got)
	}
	// Tools are added per Agent, so the Agent needs a scope keyed by itself.
	stubScope, err := scope.CreateScope(h.root, stub, nil)
	if err != nil {
		t.Fatal(err)
	}
	visible := func() []string {
		definitions, err := h.service.GetAll(scope.ScopeOf(stubScope.Ctx))
		if err != nil {
			t.Fatal(err)
		}
		names := []string{}
		for _, definition := range definitions {
			names = append(names, definition.Name)
		}
		return names
	}
	if got := visible(); len(got) != 0 {
		t.Fatalf("tools visible before a skill load: %v", got)
	}
	// A successful `skill` result for a configured skill admits the tools.
	h.root.Emit(tools.EventResult, &tools.ToolExecution{
		Name: "skill", Arguments: mustMarshal(t, map[string]any{"name": "office"}), Agent: stub,
	}, &tools.ToolExecutionResult{IsError: false}, &struct{}{})
	if got := strings.Join(visible(), " "); got != "document_render document_convert document_recalculate" {
		t.Fatalf("tools after a skill load: %q", got)
	}

	// A second agent sees nothing until its own skill invocation event.
	second := agenttest.New(h.root, "other-agent", "")
	if _, err := agents.Register(h.root, second); err != nil {
		t.Fatal(err)
	}
	secondScope, err := scope.CreateScope(h.root, second, nil)
	if err != nil {
		t.Fatal(err)
	}
	secondVisible := func() []string {
		definitions, err := h.service.GetAll(scope.ScopeOf(secondScope.Ctx))
		if err != nil {
			t.Fatal(err)
		}
		names := []string{}
		for _, definition := range definitions {
			names = append(names, definition.Name)
		}
		return names
	}
	if got := secondVisible(); len(got) != 0 {
		t.Fatalf("a second agent inherited the tools: %v", got)
	}
	h.root.Emit(session.EventSessionEvent, second.Session(), session.SessionEvent{
		Type: "user/message",
		Data: map[string]any{"source": map[string]any{"kind": "skill-invocation", "name": "office"}},
	})
	if got := secondVisible(); len(got) != 3 {
		t.Fatalf("tools after a skill invocation: %v", got)
	}
}

// TestRestoresTheToolsFromAnEarlierOfficeDeclaration mirrors the request-header
// restoration across resume and fork.
func TestRestoresTheToolsFromAnEarlierOfficeDeclaration(t *testing.T) {
	h := newHost(t)
	agents, ok := h.root.Get(agent.Key)
	if !ok {
		t.Fatal("no agents service")
	}
	// The Session's log records a request header that declared the earlier
	// `office_render` name, as a resumed Session does.
	stub := agenttest.New(h.root, "resumed-agent", "")
	if _, err := stub.Session().Append(session.EventRequestHeader, session.RequestHeaderData{
		Header: session.EpochHeader{
			Config: llm.LlmCallConfig{Provider: "fixture", Model: "fixture"},
			Tools:  []llm.ToolSchema{{Name: "office_render"}},
		},
		Reason: session.HeaderResume,
	}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := agents.Register(h.root, stub); err != nil {
		t.Fatal(err)
	}
	// The row mounts after the Agent exists, so its activation restores the
	// declaration for every Agent already live.
	h.mountRow(nil)
	restoredScope, err := scope.CreateScope(h.root, stub, nil)
	if err != nil {
		t.Fatal(err)
	}
	definitions, err := h.service.GetAll(scope.ScopeOf(restoredScope.Ctx))
	if err != nil {
		t.Fatal(err)
	}
	if len(definitions) != 3 {
		t.Fatalf("restored tools: %v", definitions)
	}
}

// TestRefusesACallWithoutAnAgent mirrors "refuses a direct body call without an
// Agent": the Office tools run only in an Agent step.
func TestRefusesACallWithoutAnAgent(t *testing.T) {
	h := newHarness(t, nil)
	calls := map[string]map[string]any{
		ToolRender:      {"input": "deck.pptx"},
		ToolConvert:     {"input": "book.xlsx", "format": "csv"},
		ToolRecalculate: {"input": "book.xlsx", "format": "xlsx"},
	}
	for _, name := range documentToolNames {
		definition, err := h.service.Get(name, nil)
		if err != nil || definition == nil {
			t.Fatalf("%s: %v", name, err)
		}
		_, err = definition.Execute(mustMarshal(t, calls[name]), &tools.ToolExecution{
			Name: name, Signal: nil,
		})
		if err == nil {
			t.Fatalf("%s accepted an Agent-less call", name)
		}
		if !strings.Contains(err.Error(), "Office tools run only in an Agent step") {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// TestReportsTheOfficeServiceAsUnavailable mirrors "stays registered without
// the Office service, fails each call as unavailable": no `officeKit` service
// is mounted here, and the call reports DSH's unavailable failure with its
// guidance.
func TestReportsTheOfficeServiceAsUnavailable(t *testing.T) {
	h := newHarness(t, nil)
	agents, ok := h.root.Get(agent.Key)
	if !ok {
		t.Fatal("no agents service")
	}
	stub := agenttest.New(h.root, "office-agent", "")
	if _, err := agents.Register(h.root, stub); err != nil {
		t.Fatal(err)
	}
	definition, err := h.service.Get(ToolRender, nil)
	if err != nil || definition == nil {
		t.Fatalf("document_render: %v", err)
	}
	_, err = definition.Execute(mustMarshal(t, map[string]any{"input": "deck.pptx"}), &tools.ToolExecution{
		Name: ToolRender, Signal: nil, Agent: stub,
	})
	if err == nil {
		t.Fatal("the call succeeded without an Office service")
	}
	message := err.Error()
	if message != `cannot render "deck.pptx": The document converter is unavailable. Tell the user this operation is unavailable, or retry later if the cause may be temporary; do not substitute system soffice, npx, or another converter.` {
		t.Fatalf("message = %q", message)
	}
	if OfficeKitFailureCodes["unavailable"] != CodeUnavailable {
		t.Fatal("the unavailable code mapping changed")
	}
	var toolError *OfficeToolError
	if !errors.As(err, &toolError) || toolError.ErrorCode() != CodeUnavailable {
		t.Fatalf("error code: %v", err)
	}
}
