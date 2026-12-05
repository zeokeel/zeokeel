// Port of DSH packages/preset/agent-preset-registry/tests/tool-executors.spec.ts.
//
// Root registry plugins follow the Loader-owned preset revision lifetime: a
// preset row that installs a root tool registry is scoped to the Agents of
// that revision, keeps its root after the revision is replaced, and is
// unavailable once its row unloads. The last case loads the preset through a
// real `cordis.yml` Include tree and runs a PTC program through the registry
// the `cordis:ptc` row installs.

package agentpresetregistry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tool-registry-ptc"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	llmplugin "github.com/zeokeel/zeokeel/packages/llm/llm"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// promptOf resolves the system-prompt service mounted by the harness.
func promptOf(t *testing.T, ctx cordis.Context) *systemprompt.SystemPrompt {
	t.Helper()
	service, ok := cordis.Get(ctx, systemprompt.Key)
	if !ok || service == nil {
		t.Fatal("system prompt service is missing")
	}
	return service
}

// scopeOf is the scope key of an Agent context.
func scopeOf(ctx cordis.Context) scope.ScopeKey { return scope.ScopeOf(ctx) }

// labeledRoot is DSH `labeledRoot`: a native root with one entry of its own,
// `root_label`, which answers with the root's label.
func labeledRoot(t *testing.T, label string) *tools.NativeToolRegistry {
	t.Helper()
	root := tools.NewNativeToolRegistry("")
	tool, err := tools.DefineTool(tools.DefineToolOptions[struct{}, string]{
		Name:        "root_label",
		Description: "Name the root that runs this call.",
		Parameters:  tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[struct{}, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ struct{}, value string) []llm.ContentBlock { return []llm.ContentBlock{llm.TextBlock(value)} },
		},
		Execute: func(struct{}, *tools.ToolExecution) (string, error) { return label, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := root.Register(tool); err != nil {
		t.Fatal(err)
	}
	return root
}

// labeledRootsState counts preset root activations and disposals.
type labeledRootsState struct {
	mu       sync.Mutex
	mounted  int
	disposed int
	owners   []cordis.Context
	unloads  []func()
}

func (s *labeledRootsState) next() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mounted++
	return s.mounted
}

func (s *labeledRootsState) counts() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mounted, s.disposed
}

// rootInstaller is DSH's `cordis:root` builtin row: it installs a labeled
// native root in its own (preset) scope plus a prompt section naming it.
type rootInstaller struct {
	t     *testing.T
	state *labeledRootsState
}

func (*rootInstaller) Name() string     { return "root" }
func (*rootInstaller) Inject() []string { return []string{tools.ServiceName, systemprompt.ServiceName} }

func (p *rootInstaller) Activate(ctx cordis.Context, _ cordis.Value) error {
	label := fmt.Sprintf("root-%d", p.state.next())
	root := labeledRoot(p.t, label)
	prompt, _ := cordis.Get(ctx, systemprompt.Key)
	if _, err := prompt.Section(ctx, systemprompt.PromptSection{
		Name: "tools:root", Order: 800, Text: label, Interpolate: boolp(false),
	}); err != nil {
		return err
	}
	service, _ := cordis.Get(ctx, tools.Key)
	disposer, err := service.SetRoot(ctx, root)
	if err != nil {
		return err
	}
	p.state.mu.Lock()
	p.state.unloads = append(p.state.unloads, func() { disposer.Dispose() })
	p.state.owners = append(p.state.owners, ctx)
	p.state.mu.Unlock()
	_, err = ctx.Effect(func() cordis.Effect {
		return cordis.Effect{func() {
			p.state.mu.Lock()
			p.state.disposed++
			p.state.mu.Unlock()
		}}
	})
	return err
}

func boolp(value bool) *bool { return &value }

// labeledRoots boots a harness with a shared `echo` tool, a rootless
// `standard` preset, and a `cordis:root` row that installs a labeled root.
func labeledRoots(t *testing.T) (*harness, *labeledRootsState) {
	t.Helper()
	h := newHarness(t, nil)
	state := &labeledRootsState{}
	h.loader.SetBuiltin("root", fixture(&rootInstaller{t: t, state: state}))
	echo, err := tools.DefineTool(tools.DefineToolOptions[struct{}, string]{
		Name:        "echo",
		Description: "Shared capability.",
		Parameters:  tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[struct{}, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ struct{}, value string) []llm.ContentBlock { return []llm.ContentBlock{llm.TextBlock(value)} },
		},
		Execute: func(struct{}, *tools.ToolExecution) (string, error) { return "shared", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, echo); err != nil {
		t.Fatal(err)
	}
	h.mustDeclare(PresetDefinition{ID: "standard", Plugins: []any{}})
	// DSH's harness mounts the real AgentLoop; an Agent's scope key is the
	// Agent itself, so `tools.Execute({agent})` resolves the preset scope the
	// revision mounted.
	mustPlugin(t, h.root, &llmplugin.Plugin{}, nil)
	mustPlugin(t, h.root, &agentloop.Plugin{}, map[string]any{"agents": []any{}})
	return h, state
}

// agentMounting is DSH `agentOn`: an Agent whose creation-time setup mounts
// presetID, created through the real Agent registry and loop factory.
func agentMounting(t *testing.T, h *harness, id, presetID string) coreagent.Agent {
	t.Helper()
	agents, ok := cordis.Get(h.root, coreagent.Key)
	if !ok || agents == nil {
		t.Fatal("agent registry is missing")
	}
	handle, err := agents.Create(h.root, coreagent.CreateAgentOptions{
		SessionID: session.SessionID(id),
		Setup: func(agentCtx cordis.Context, _ coreagent.Agent) (coreagent.AgentSetupCommit, error) {
			_, err := h.presets.Mount(agentCtx, presetID)
			return nil, err
		},
	})
	if err != nil {
		t.Fatalf("create %s: %v", id, err)
	}
	t.Cleanup(func() { _ = handle.Dispose() })
	return handle.Agent
}

var labeledPreset = PresetDefinition{ID: "custom", Plugins: []any{
	map[string]any{"id": "root", "name": "cordis:root"},
}}

// call runs one call through the root the Agent's scope selects.
func call(t *testing.T, h *harness, a coreagent.Agent, name string) (tools.ToolExecutionResult, error) {
	t.Helper()
	batch, err := h.tools.Execute(tools.ToolBatchInput{
		Calls:  []llm.ContentBlock{llm.ToolCallBlock("revision", name, "{}")},
		Signal: context.Background(),
		Agent:  a,
	})
	if err != nil {
		return tools.ToolExecutionResult{}, err
	}
	if len(batch.Results) != 1 {
		t.Fatalf("results = %+v", batch.Results)
	}
	return batch.Results[0].Result, nil
}

// echo runs one `echo` call through the root the Agent's scope selects.
func echo(t *testing.T, h *harness, a coreagent.Agent) (tools.ToolExecutionResult, error) {
	return call(t, h, a, "echo")
}

// rootLabel names the labeled root that runs an Agent's calls, or nil when
// its root has none.
func rootLabel(t *testing.T, h *harness, a coreagent.Agent) any {
	t.Helper()
	result, err := call(t, h, a, "root_label")
	if err != nil || result.IsError {
		return nil
	}
	var value any
	if err := json.Unmarshal(result.Value, &value); err != nil {
		t.Fatalf("value %s: %v", result.Value, err)
	}
	return value
}

// sectionText reports the text of the named prompt section an assembly has.
func sectionText(assembly *systemprompt.PromptAssembly, name string) (string, bool) {
	for _, section := range assembly.Sections {
		if section.Name == name {
			return section.Text, true
		}
	}
	return "", false
}

func toolNames(assembly *systemprompt.PromptAssembly) []string {
	names := []string{}
	for _, tool := range assembly.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func TestLoadsScopedRootRegistriesAndRetainsThemWithThePresetRevision(t *testing.T) {
	h, state := labeledRoots(t)
	firstRow := h.mustDeclare(labeledPreset)
	first := agentMounting(t, h, "first-root", "custom")
	sameRevision := agentMounting(t, h, "same-root", "custom")
	plain := agentMounting(t, h, "plain-root", "standard")
	if mounted, _ := state.counts(); mounted != 1 {
		t.Fatalf("mounted = %d, want 1", mounted)
	}
	firstEcho, err := h.tools.Get("echo", scopeOf(first.Ctx()))
	if err != nil {
		t.Fatal(err)
	}
	plainEcho, err := h.tools.Get("echo", scopeOf(plain.Ctx()))
	if err != nil {
		t.Fatal(err)
	}
	if firstEcho != plainEcho {
		t.Fatal("the shared echo tool is not the same definition for both roots")
	}
	prompt, err := promptOf(t, h.root).Assemble(context.Background(), &systemprompt.AssembleContext{Scope: scopeOf(first.Ctx())})
	if err != nil {
		t.Fatal(err)
	}
	if text, ok := sectionText(prompt, "tools:root"); !ok || text != "root-1" {
		t.Fatalf("tools:root section = %q %v", text, ok)
	}
	result, err := tooltestkit.ExecuteModelToolFixture(h.root, tooltestkit.ModelToolFixtureInput{
		Agent: first, CallID: "loader-root", Name: "echo", Arguments: json.RawMessage(`{}`),
		Signal: context.Background(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError || string(result.Value) != `"shared"` {
		t.Fatalf("echo result = %+v %s", result, result.Value)
	}

	if err := firstRow.Dispose(); err != nil {
		t.Fatal(err)
	}
	h.mustDeclare(labeledPreset)
	newer := agentMounting(t, h, "new-root", "custom")
	if mounted, disposed := state.counts(); mounted != 2 || disposed != 0 {
		t.Fatalf("mounted = %d disposed = %d, want 2 and 0", mounted, disposed)
	}
	older, err := promptOf(t, h.root).Assemble(context.Background(), &systemprompt.AssembleContext{Scope: scopeOf(first.Ctx())})
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := sectionText(older, "tools:root"); text != "root-1" {
		t.Fatalf("the retained revision's section = %q", text)
	}
	latest, err := promptOf(t, h.root).Assemble(context.Background(), &systemprompt.AssembleContext{Scope: scopeOf(newer.Ctx())})
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := sectionText(latest, "tools:root"); text != "root-2" {
		t.Fatalf("the new revision's section = %q", text)
	}
	for _, agent := range []coreagent.Agent{first, sameRevision, plain, newer} {
		result, err := echo(t, h, agent)
		if err != nil {
			t.Fatal(err)
		}
		if result.IsError || string(result.Value) != `"shared"` {
			t.Fatalf("echo for %s = %+v", agent.ID(), result)
		}
	}
	got := []any{
		rootLabel(t, h, first), rootLabel(t, h, sameRevision),
		rootLabel(t, h, plain), rootLabel(t, h, newer),
	}
	eq(t, got, []any{"root-1", "root-1", nil, "root-2"})
}

func TestKeepsOneRootPerPresetScopeAndLeavesAnUnloadedRootUnavailable(t *testing.T) {
	h, state := labeledRoots(t)
	h.mustDeclare(labeledPreset)
	custom := agentMounting(t, h, "custom-root", "custom")
	plain := agentMounting(t, h, "plain-root", "standard")
	owner := state.owners[0]
	service, _ := cordis.Get(owner, tools.Key)
	if _, err := service.SetRoot(owner, tools.NewNativeToolRegistry("")); err == nil ||
		!strings.Contains(err.Error(), "Only one root tool registry may be installed in each scope") {
		t.Fatalf("second root = %v", err)
	}
	if result, err := echo(t, h, custom); err != nil || result.IsError || string(result.Value) != `"shared"` {
		t.Fatalf("echo = %+v %v", result, err)
	}
	eq(t, rootLabel(t, h, custom), "root-1")

	state.unloads[0]()
	_, err := echo(t, h, custom)
	var unavailable *tools.ToolRegistryUnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("echo after unloading the root = %v", err)
	}
	if code, ok := dsherror.CodeOf(err); !ok || code != "TOOL_REGISTRY_UNAVAILABLE" {
		t.Fatalf("code = %q %v", code, ok)
	}
	prompt, err := promptOf(t, h.root).Assemble(context.Background(), &systemprompt.AssembleContext{Scope: scopeOf(plain.Ctx())})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, toolNames(prompt), []string{"echo"})
	if result, err := echo(t, h, plain); err != nil || result.IsError {
		t.Fatalf("plain echo = %+v %v", result, err)
	}
	eq(t, rootLabel(t, h, plain), nil)
}

func TestSelectsTheNewPresetRootWhenABlankAgentSwitchesPresets(t *testing.T) {
	h, _ := labeledRoots(t)
	h.mustDeclare(labeledPreset)
	agent := agentMounting(t, h, "switching-root", "standard")
	if result, err := echo(t, h, agent); err != nil || result.IsError {
		t.Fatalf("echo = %+v %v", result, err)
	}
	eq(t, rootLabel(t, h, agent), nil)

	eq(t, must(h.presets.Select(agent, "custom")), "custom")
	if result, err := echo(t, h, agent); err != nil || result.IsError {
		t.Fatalf("echo = %+v %v", result, err)
	}
	eq(t, rootLabel(t, h, agent), "root-1")
	eq(t, must(h.presets.Select(agent, "standard")), "standard")
	if result, err := echo(t, h, agent); err != nil || result.IsError {
		t.Fatalf("echo = %+v %v", result, err)
	}
	eq(t, rootLabel(t, h, agent), nil)
}

// programFixture is DSH's deterministic external program backend: it invokes
// the provided echo binding and reports its value as the program output.
type programFixture struct {
	ptcruntime.BasePtcRuntime
}

func (*programFixture) Language() string  { return "typescript" }
func (*programFixture) Isolation() string { return "fixture" }

func (*programFixture) Resolve(request ptcruntime.PtcRunRequest) (ptcruntime.PtcRunSpec, error) {
	if request.Cwd == "" {
		request.Cwd = os.TempDir()
	}
	if request.TimeoutMs == nil {
		timeout := 120_000.0
		request.TimeoutMs = &timeout
	}
	return ptcruntime.PtcRunSpec{PtcRunRequest: request}, nil
}

func (*programFixture) Run(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
	if spec.Program != `inspect(await tools.echo({ value: "ptc" }))` {
		return ptcruntime.PtcRunResult{}, fmt.Errorf("program = %q", spec.Program)
	}
	for _, namespace := range spec.Bindings {
		if namespace.Global != "tools" {
			continue
		}
		echo, ok := namespace.Functions["echo"]
		if !ok {
			return ptcruntime.PtcRunResult{}, errors.New("missing echo binding")
		}
		value, err := echo(context.Background(), map[string]any{"value": "ptc"})
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		text, ok := value.(string)
		if !ok {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("expected a string echo result, got %T", value)
		}
		return ptcruntime.PtcRunResult{Output: []ptcruntime.PtcOutput{{Type: "text", Text: text}}}, nil
	}
	return ptcruntime.PtcRunResult{}, errors.New("missing tools namespace")
}

// TestLoadsCordisYMLRootRegistryPresetsWithRuntimeAvailability is DSH's
// `it.each([true, false])('loads cordis.yml root registry presets with
// runtime availability %s')`: the same Include-read preset tree, with and
// without the PTC runtime.
func TestLoadsCordisYMLRootRegistryPresetsWithRuntimeAvailability(t *testing.T) {
	for _, hasRuntime := range []bool{true, false} {
		t.Run(fmt.Sprintf("runtime=%v", hasRuntime), func(t *testing.T) {
			root := t.TempDir()
			h := newHarness(t, nil)
			mustPlugin(t, h.root, &llmplugin.Plugin{}, nil)
			mustPlugin(t, h.root, &agentloop.Plugin{}, map[string]any{"agents": []any{}})
			mustPlugin(t, h.root, fslocal.Plugin{}, map[string]any{"cwd": root})
			mustPlugin(t, h.root, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": root})
			h.loader.SetBuiltin("include", registry.Factory(include.New))
			h.loader.SetBuiltin("preset", fixture(&presetRow{}))
			h.loader.SetBuiltin("ptc", fixture(&toolregistryptc.Plugin{}))
			if hasRuntime {
				mustPlugin(t, h.root, &programFixturePlugin{runtime: &programFixture{}}, nil)
			}
			echoTool, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
				Name:        "echo",
				Description: "Shared capability.",
				Parameters:  tools.ParameterSchemaSpec{tools.Prop("value", tools.ValueSchemaSpec{Type: "string", Required: true})},
				Output: tools.DefineToolOutput[map[string]any, string]{
					Schema: tools.ValueSchemaSpec{Type: "string"},
					Render: func(_ map[string]any, value string) []llm.ContentBlock {
						return []llm.ContentBlock{llm.TextBlock(value)}
					},
				},
				Execute: func(args map[string]any, _ *tools.ToolExecution) (string, error) {
					return fmt.Sprintf("echo:%v", args["value"]), nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.tools.Register(h.root, echoTool); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "cordis.yml")
			if err := os.WriteFile(path, []byte(`- id: native-preset
  name: cordis:preset
  config:
    id: standard
    plugins: []
- id: ptc-preset
  name: cordis:preset
  config:
    id: ptc
    plugins:
      - id: root
        name: cordis:ptc
        config:
          maxParallelSubCalls: 2
`), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := h.loader.Create(loader.EntryOptions{"name": "cordis:include", "config": map[string]any{"path": path}}, "", -1); err != nil {
				t.Fatal(err)
			}
			h.root.WhenIdle()

			// `standard` is declared by the preset row; `custom` (declared by
			// the harness) stays as the deployment default.
			native := agentMounting(t, h, "native-package", "standard")
			prompt, err := promptOf(t, h.root).Assemble(context.Background(), &systemprompt.AssembleContext{Scope: scopeOf(native.Ctx())})
			if err != nil {
				t.Fatal(err)
			}
			eq(t, toolNames(prompt), []string{"echo"})
			if !hasRuntime {
				_, err := h.presets.Mount(h.scope().Ctx, "ptc")
				wantErr(t, err, "root (cordis:ptc): waiting for ptcRuntime")
				return
			}
			ptc := agentMounting(t, h, "ptc-package", "ptc")
			prompt, err = promptOf(t, h.root).Assemble(context.Background(), &systemprompt.AssembleContext{Scope: scopeOf(ptc.Ctx())})
			if err != nil {
				t.Fatal(err)
			}
			eq(t, toolNames(prompt), []string{tools.RunCodeName})
			result, err := tooltestkit.ExecuteModelToolFixture(h.root, tooltestkit.ModelToolFixtureInput{
				Agent: native, Name: "echo", Arguments: json.RawMessage(`{"value":"native"}`),
				CallID: "native", Signal: context.Background(),
			})
			if err != nil {
				t.Fatal(err)
			}
			if result.IsError || string(result.Value) != `"echo:native"` {
				t.Fatalf("native echo = %+v %s", result, result.Value)
			}
			result, err = tooltestkit.ExecuteModelToolFixture(h.root, tooltestkit.ModelToolFixtureInput{
				Agent: ptc, Name: tools.RunCodeName, CallID: "program", Signal: context.Background(),
				Arguments: json.RawMessage(`{"code":"inspect(await tools.echo({ value: \"ptc\" }))","description":"Echo through the program"}`),
			})
			if err != nil {
				t.Fatal(err)
			}
			if result.IsError || len(result.Content) != 1 || result.Content[0].Text != "echo:ptc" {
				t.Fatalf("run_code = %+v", result)
			}
			var dispatched map[string]any
			found := false
			for _, event := range ptc.Session().SnapshotEvents(0, -1) {
				if event.Type != toolregistryptc.EventPtcDispatch {
					continue
				}
				found = true
				data, err := session.DecodeData[map[string]any](event)
				if err != nil {
					t.Fatal(err)
				}
				dispatched = data
			}
			if !found {
				t.Fatal("no tool/ptc-dispatch event")
			}
			eq(t, dispatched["name"], "echo")
			eq(t, dispatched["isError"], false)
			content, _ := dispatched["content"].([]any)
			if len(content) != 1 {
				t.Fatalf("content = %+v", dispatched["content"])
			}
			block, _ := content[0].(map[string]any)
			eq(t, block["text"], "echo:ptc")
		})
	}
}

// presetRow is the `cordis:preset` row stand-in: agent-preset imports this
// package, so this package's tests cannot import it (the cycle DSH's TS test
// avoids). The row registers the declaration its config carries, exactly what
// `agent-preset`'s Definition does.
type presetRow struct {
	registry *AgentPresetRegistry
}

func (*presetRow) Name() string     { return "preset" }
func (*presetRow) Inject() []string { return []string{ServiceName} }

func (p *presetRow) Activate(ctx cordis.Context, value cordis.Value) error {
	// The row config arrives as an ordered session-format object when the
	// Include read the YAML file (D12); read the same members either way.
	config, _ := sf.Members(value)
	definition := PresetDefinition{Plugins: config["plugins"]}
	definition.ID, _ = config["id"].(string)
	registry, ok := cordis.Get(ctx, Key)
	if !ok || registry == nil {
		return errors.New("preset: the agentPresets service is missing")
	}
	p.registry = registry
	unregister, err := p.registry.Register(ctx, definition)
	if err != nil {
		return err
	}
	_, err = ctx.Effect(func() cordis.Effect { return cordis.Effect{func() { _ = unregister() }} })
	return err
}

// programFixturePlugin provides `ptcRuntime` from the fixture backend.
type programFixturePlugin struct{ runtime ptcruntime.PtcRuntime }

func (*programFixturePlugin) Name() string { return "ptc-runtime-fixture" }

func (p *programFixturePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(ptcruntime.Key, p.runtime)
	return err
}
