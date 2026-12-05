// Port of DSH packages/experimental/cua/tests/agent-scopes.spec.ts: CUA tool
// and prompt ownership follows live Agent presets and provider disposal.

package cua

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/testenv"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	computeruse "github.com/zeokeel/zeokeel/packages/computer-use/computer-use"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	ptcruntimenode "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime-node"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

const scopesProgramPrompt = "Fixture CUA program guidance\n\nAccessibility tree defaults: maxElements=2000, maxDepth=25.\n\nMaximum click holdMs: 5000 ms."

// scopesProvider is the spec's `test-cua-scopes` provider plugin.
type scopesProvider struct{}

func (scopesProvider) Name() string { return "test-cua-scopes" }
func (scopesProvider) Inject() []string {
	return []string{computeruse.ServiceName, "subprocess", tools.ServiceName, systemprompt.ServiceName, agent.ServiceName}
}
func (scopesProvider) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := ParseCuaConfig(value)
	if err != nil {
		return err
	}
	return InstallCua(ctx, config, CuaBackend{
		HelperPath: "unused-cua-helper",
		CreateChannel: func(cordis.Context, NativeClientConfig) (NativeChannel, error) {
			return nil, errors.New("Scope tests must not start a native helper")
		},
		PermissionParameters: func(_ string, permission CuaSystemPermission, locale string) map[string]any {
			return map[string]any{"permission": permission, "locale": locale}
		},
		GetGuidance: func(kind string) string {
			if kind == "raw" {
				return "Fixture CUA guidance"
			}
			return "Fixture CUA program guidance"
		},
		Capabilities: CuaStartupCapabilities{Platform: "macos", Methods: []string{"getCapabilities", "getApp", "getState"},
			AppLevelAccessibility: true, Keyboard: []string{"app"}, CoordinateSpace: "screenshot-pixels"},
	})
}

// presetDeclaration registers one empty preset while the registry is live.
type presetDeclaration struct{ id string }

func (p presetDeclaration) Name() string   { return "preset-declaration:" + p.id }
func (presetDeclaration) Inject() []string { return []string{agentpresetregistry.ServiceName} }
func (p presetDeclaration) Activate(ctx cordis.Context, _ cordis.Value) error {
	presets, err := cordis.Require(ctx, agentpresetregistry.Key)
	if err != nil {
		return err
	}
	unregister, err := presets.Register(ctx, agentpresetregistry.PresetDefinition{ID: p.id, Plugins: []any{}})
	if err != nil {
		return err
	}
	return addCleanup(ctx, "preset-declaration", func() { _ = unregister() })
}

// sharedRuntime is the spec's plain `ctx.ptcRuntime` object.
type sharedRuntime struct {
	agentlooptestkit.FixturePtcRuntime
	format string
	retain bool
}

func (r *sharedRuntime) ProgramFormat() ptcruntime.PtcProgramFormat { return r.format }
func (r *sharedRuntime) RetainsState() bool                         { return r.retain }

type scopes struct {
	t       *testing.T
	ctx     cordis.Context
	locator func() (string, error)
	agents  *agent.AgentRegistry
	tools   *tools.ToolsService
	prompt  *systemprompt.SystemPrompt
}

// testProgramNode points the dedicated runtime at the user's Node; a
// development Node older than DSH's engines range still runs the runtime.
func testProgramNode(t *testing.T) func() (string, error) {
	t.Helper()
	path, err := exec.LookPath("node")
	if err != nil {
		testenv.SkipDependency(t, "the Node runtime", err)
	}
	locate := func() (string, error) { return path, nil }
	previous := programNodeLocator
	programNodeLocator = locate
	t.Cleanup(func() { programNodeLocator = previous })
	return locate
}

func mustMount(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

// setupScopes is the spec's setup(presetIds, withSandbox); presetIds nil
// omits the preset registry.
func setupScopes(t *testing.T, presetIds []string, withSandbox bool) *scopes {
	t.Helper()
	locate := testProgramNode(t)
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, _, err := loader.Start(ctx, loader.Options{Lookup: func(string) (registry.Factory, bool) { return nil, false }}); err != nil {
		t.Fatal(err)
	}
	if err := agentlooptestkit.MountDependencies(ctx, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	if withSandbox {
		mustMount(t, ctx, &sandboxlocal.Plugin{}, map[string]any{})
	}
	mustMount(t, ctx, &sandboxpolicy.Plugin{}, map[string]any{"mode": "danger-full-access"})
	if _, err := agentlooptestkit.MountHarness(ctx); err != nil {
		t.Fatal(err)
	}
	mustMount(t, ctx, computeruse.Plugin{}, nil)
	mustMount(t, ctx, subprocesslocal.Plugin{}, nil)
	if presetIds != nil {
		mustMount(t, ctx, &agentpresetregistry.Plugin{}, map[string]any{"default": "standard"})
		for _, id := range presetIds {
			mustMount(t, ctx, presetDeclaration{id: id}, nil)
		}
	}
	s := &scopes{t: t, ctx: ctx, locator: locate}
	s.agents, _ = cordis.Get(ctx, agent.Key)
	s.tools, _ = cordis.Get(ctx, tools.Key)
	s.prompt, _ = cordis.Get(ctx, systemprompt.Key)
	return s
}

func (s *scopes) mountProvider(config map[string]any) *cordis.Fiber {
	s.t.Helper()
	fiber := mustMount(s.t, s.ctx, scopesProvider{}, config)
	if fiber.State() != cordis.Active {
		s.t.Fatalf("provider: %v (%v)", fiber.State(), fiber.Error())
	}
	return fiber
}

func (s *scopes) tryCreate(id, preset string) (*agent.AgentHandle, error) {
	options := agent.CreateAgentOptions{SessionID: session.SessionID(id)}
	if preset != "" {
		options.Setup = func(owner cordis.Context, _ agent.Agent) (agent.AgentSetupCommit, error) {
			presets, err := cordis.Require(s.ctx, agentpresetregistry.Key)
			if err != nil {
				return nil, err
			}
			_, err = presets.Mount(owner, preset)
			return nil, err
		}
	}
	return s.agents.Create(s.ctx, options)
}

// create is the spec's create(id, preset); an empty preset creates an
// uncomposed Agent.
func (s *scopes) create(id, preset string) agent.Agent {
	s.t.Helper()
	handle, err := s.tryCreate(id, preset)
	if err != nil {
		s.t.Fatalf("create %s: %v", id, err)
	}
	return handle.Agent
}

func (s *scopes) has(name string, a agent.Agent) bool {
	return s.get(name, a) != nil
}

func (s *scopes) get(name string, a agent.Agent) *tools.ToolDefinition {
	definition, err := s.tools.Get(name, a)
	if err != nil {
		return nil
	}
	return definition
}

func (s *scopes) names(a agent.Agent) []string {
	all, _ := s.tools.GetAll(a)
	out := make([]string, len(all))
	for i, definition := range all {
		out[i] = definition.Name
	}
	return out
}

func (s *scopes) presets() *agentpresetregistry.AgentPresetRegistry {
	presets, _ := cordis.Get(s.ctx, agentpresetregistry.Key)
	return presets
}

func (s *scopes) sections(a agent.Agent) []systemprompt.AssembledSection {
	s.t.Helper()
	assembly, err := s.prompt.Assemble(context.Background(), &systemprompt.AssembleContext{Scope: a})
	if err != nil {
		s.t.Fatal(err)
	}
	return assembly.Sections
}

func (s *scopes) cuaPrompts(a agent.Agent) []string {
	s.t.Helper()
	out := []string{}
	for _, section := range s.sections(a) {
		if section.Name == CUA_PROMPT_SECTION_NAME {
			out = append(out, section.Text)
		}
	}
	return out
}

// commitPrompt appends the Agent's prepared system messages and returns them.
func (s *scopes) commitPrompt(a agent.Agent) []llm.Message {
	s.t.Helper()
	assembly, err := s.prompt.Assemble(context.Background(), &systemprompt.AssembleContext{Scope: a, Session: a.Session()})
	if err != nil {
		s.t.Fatal(err)
	}
	updates, err := assembly.SystemUpdates(false)
	if err != nil {
		s.t.Fatal(err)
	}
	out := make([]llm.Message, len(updates))
	for i, update := range updates {
		intent := update.Intent
		if _, err := a.Session().Append(session.EventSystemMessage, session.SystemMessageData{Turn: 1, Step: 1, Message: update.Message}, &intent); err != nil {
			s.t.Fatal(err)
		}
		out[i] = update.Message
	}
	return out
}

// fibers lists the live fibers of every plugin runtime named name.
func (s *scopes) fibers(name string) []*cordis.Fiber {
	var out []*cordis.Fiber
	for _, runtime := range s.ctx.Registry().Values() {
		if runtime.Name() == name {
			out = append(out, runtime.Fibers()...)
		}
	}
	return out
}

func (s *scopes) fiber(name string) *cordis.Fiber {
	s.t.Helper()
	found := s.fibers(name)
	if len(found) == 0 {
		s.t.Fatalf("missing %s fiber", name)
	}
	return found[0]
}

func (s *scopes) programs() (CuaPrograms, bool) {
	programs, ok := cordis.Get(s.ctx, ProgramsKey)
	return programs, ok && programs != nil
}

// toolDescription is the model-visible description: DSH's PTC entry exposes
// it through a `description` getter, the Go definition through its schema
// projection.
func toolDescription(t *testing.T, definition *tools.ToolDefinition) string {
	t.Helper()
	if definition == nil {
		t.Fatal("missing tool")
	}
	if definition.SchemaProjection == nil {
		return definition.Description
	}
	description, _, err := definition.SchemaProjection()
	if err != nil {
		t.Fatal(err)
	}
	return description
}

// poll is vitest's expect.poll.
func poll(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func expectTrue(t *testing.T, ok bool, format string, args ...any) {
	t.Helper()
	if !ok {
		t.Fatalf(format, args...)
	}
}

func contains(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

func TestScopesRejectsExplicitProgramEvaluationSettings(t *testing.T) {
	for _, unsupported := range []map[string]any{
		{"executionMode": "per-call"},
		{"executionMode": "persistent-in-memory"},
		{"scriptPersistence": true},
		{"scriptPersistence": false},
	} {
		runtime := map[string]any{"timeoutMs": 1000}
		for k, v := range unsupported {
			runtime[k] = v
		}
		if _, err := ParseCuaConfig(map[string]any{"standaloneRunCode": map[string]any{"runtime": runtime}}); err == nil {
			t.Fatalf("%v: accepted", unsupported)
		}
	}
	config, err := ParseCuaConfig(map[string]any{"standaloneRunCode": map[string]any{"runtime": map[string]any{"timeoutMs": 1000}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := config.StandaloneRunCode.Runtime["timeoutMs"]; got != float64(1000) && got != 1000 {
		t.Fatalf("timeoutMs = %#v", got)
	}
}

func TestScopesProgramToolForEveryAgentOffTheConfiguredPreset(t *testing.T) {
	s := setupScopes(t, []string{"standard", "ptc", "cordis", "minimal", "custom"}, true)
	shared := &sharedRuntime{format: ptcruntime.FormatFunctionBody}
	if _, err := cordis.Provide[ptcruntime.PtcRuntime](s.ctx, ptcruntime.Key, shared); err != nil {
		t.Fatal(err)
	}
	mounted := s.mountProvider(map[string]any{})
	for _, preset := range []string{"standard", "cordis", "minimal", "custom"} {
		handle, err := s.tryCreate("cua-"+preset, preset)
		if err != nil {
			t.Fatal(err)
		}
		a := handle.Agent
		expectTrue(t, contains(s.names(a), "cua_run_code"), "%s: %v", preset, s.names(a))
		expectTrue(t, !s.has("cua", a), "%s: raw cua exposed", preset)
		description := toolDescription(t, s.get("cua_run_code", a))
		expectTrue(t, strings.Contains(description, "global cua object is ready"), "description %q", description)
		if err := handle.Dispose(); err != nil {
			t.Fatal(err)
		}
		expectTrue(t, !s.has("cua_run_code", a), "%s: program tool kept after dispose", preset)
	}
	uncomposed := s.create("cua-uncomposed", "")
	expectTrue(t, s.has("cua_run_code", uncomposed), "uncomposed program tool")
	expectTrue(t, !s.has("cua", uncomposed), "uncomposed raw tool")
	if got := s.cuaPrompts(uncomposed); !reflect.DeepEqual(got, []string{scopesProgramPrompt}) {
		t.Fatalf("%q", got)
	}
	current, _ := cordis.Get(s.ctx, ptcruntime.Key)
	expectTrue(t, current == ptcruntime.PtcRuntime(shared), "shared runtime replaced")
	programs, ok := s.programs()
	expectTrue(t, ok, "cuaPrograms missing")
	if err := programs.Release(context.Background(), uncomposed); err != nil {
		t.Fatal(err)
	}
	image := attachment.ImageAttachmentRef{AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("b", 64)), MediaType: "image/png", Bytes: 1, Width: 400, Height: 200}
	expectTrue(t, programs.ScreenshotRequestTarget(image) == nil, "screenshot target")
	if err := mounted.Dispose(); err != nil {
		t.Fatal(err)
	}
	_, ok = s.programs()
	expectTrue(t, !ok, "cuaPrograms kept after provider dispose")
}

func TestScopesKeepsExplicitGlobalRawToolRegistration(t *testing.T) {
	s := setupScopes(t, []string{"standard", "ptc"}, true)
	mounted := s.mountProvider(map[string]any{"agentPreset": false})
	a := s.create("cua-global", "standard")
	expectTrue(t, s.has("cua", a), "raw tool")
	expectTrue(t, !s.has("cua_run_code", a), "program tool")
	guidance := strings.Join(s.cuaPrompts(a), "\n")
	expectTrue(t, strings.Contains(guidance, "Fixture CUA guidance"), "%q", guidance)
	expectTrue(t, !strings.Contains(guidance, "Raw tools use { method, params }"), "%q", guidance)
	expectTrue(t, !strings.Contains(guidance, "getAccessibilityTree maps to getState"), "%q", guidance)
	_, ok := s.programs()
	expectTrue(t, !ok, "cuaPrograms in global mode")
	_ = mounted.Dispose()
	expectTrue(t, !s.has("cua", a), "raw tool kept after dispose")
}

func TestScopesProgramToolWithoutPresetRegistry(t *testing.T) {
	s := setupScopes(t, nil, true)
	expectTrue(t, s.presets() == nil, "preset registry mounted")
	existing := s.create("no-registry-existing", "")
	mounted := s.mountProvider(map[string]any{})
	poll(t, "existing program tool", func() bool { return s.has("cua_run_code", existing) })
	handle, err := s.tryCreate("no-registry-fresh", "")
	if err != nil {
		t.Fatal(err)
	}
	fresh := handle.Agent
	expectTrue(t, contains(s.names(fresh), "cua_run_code"), "%v", s.names(fresh))
	expectTrue(t, !s.has("cua", fresh), "raw tool")
	if got := s.cuaPrompts(fresh); !reflect.DeepEqual(got, []string{scopesProgramPrompt}) {
		t.Fatalf("%q", got)
	}
	_ = handle.Dispose()
	expectTrue(t, !s.has("cua_run_code", fresh), "fresh kept")
	_ = mounted.Dispose()
	expectTrue(t, !s.has("cua_run_code", existing), "existing kept")
	if got := s.cuaPrompts(existing); len(got) != 0 {
		t.Fatalf("%q", got)
	}
	_, ok := s.programs()
	expectTrue(t, !ok, "cuaPrograms kept")
}

// mountPtcRegistry mounts the preset registry with one `ptc` preset.
func (s *scopes) mountPtcRegistry() (registry, declaration *cordis.Fiber) {
	s.t.Helper()
	registry = mustMount(s.t, s.ctx, &agentpresetregistry.Plugin{}, map[string]any{"default": "ptc"})
	declaration = mustMount(s.t, s.ctx, presetDeclaration{id: "ptc"}, nil)
	return registry, declaration
}

func TestScopesSwitchesWhenThePresetRegistryLoadsUnloadsAndReloads(t *testing.T) {
	s := setupScopes(t, nil, true)
	s.mountProvider(map[string]any{})
	early := s.create("registry-early", "")
	expectTrue(t, s.has("cua_run_code", early), "early program tool")
	registryFiber, declaration := s.mountPtcRegistry()
	ptc := s.create("registry-ptc", "ptc")
	expectTrue(t, s.has("cua", ptc) && !s.has("cua_run_code", ptc), "ptc raw")
	expectTrue(t, s.has("cua_run_code", early) && !s.has("cua", early), "early program")
	_ = registryFiber.Dispose()
	poll(t, "ptc program tool", func() bool { return s.has("cua_run_code", ptc) })
	expectTrue(t, !s.has("cua", ptc), "ptc raw after unload")
	if got := s.cuaPrompts(ptc); !reflect.DeepEqual(got, []string{scopesProgramPrompt}) {
		t.Fatalf("%q", got)
	}
	// A registry mounted again holds no composition for an Agent created under the previous one.
	mustMount(t, s.ctx, &agentpresetregistry.Plugin{}, map[string]any{"default": "ptc"})
	poll(t, "declaration active", func() bool { return declaration.State() == cordis.Active })
	remounted := s.create("registry-remounted", "ptc")
	expectTrue(t, s.has("cua", remounted) && !s.has("cua_run_code", remounted), "remounted raw")
	expectTrue(t, s.has("cua_run_code", ptc) && !s.has("cua", ptc), "previous ptc program")
}

func TestScopesSelectsOneTransportForExistingAndNewAgents(t *testing.T) {
	s := setupScopes(t, []string{"standard", "ptc"}, true)
	existing := s.create("existing", "ptc")
	standard := s.create("standard", "standard")
	expectTrue(t, !s.has("cua", existing), "raw before provider")
	mounted := s.mountProvider(map[string]any{})
	poll(t, "existing raw", func() bool { return s.has("cua", existing) })
	expectTrue(t, !s.has("cua", standard), "standard raw")
	poll(t, "standard program", func() bool { return s.has("cua_run_code", standard) })
	expectTrue(t, !s.has("cua_run_code", existing), "existing program")
	_, ok := cordis.Get(s.ctx, ptcruntime.Key)
	expectTrue(t, !ok, "private runtime leaked to the Host")
	expectTrue(t, strings.Contains(strings.Join(s.cuaPrompts(existing), ""), "Fixture CUA guidance"), "raw guidance")
	presets := s.presets()
	if _, err := presets.Select(existing, "ptc"); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, name := range s.names(existing) {
		if name == "cua" {
			count++
		}
	}
	expectTrue(t, count == 1, "raw tool count %d", count)
	freshHandle, err := s.tryCreate("fresh", "ptc")
	if err != nil {
		t.Fatal(err)
	}
	expectTrue(t, s.has("cua", freshHandle.Agent), "fresh raw")
	if _, err := presets.Select(existing, "standard"); err != nil {
		t.Fatal(err)
	}
	poll(t, "existing raw removed", func() bool { return !s.has("cua", existing) })
	poll(t, "existing program", func() bool { return s.has("cua_run_code", existing) })
	expectTrue(t, strings.Contains(strings.Join(s.cuaPrompts(existing), ""), "Fixture CUA program guidance"), "program guidance")
	if _, err := presets.Select(existing, "ptc"); err != nil {
		t.Fatal(err)
	}
	poll(t, "existing raw again", func() bool { return s.has("cua", existing) })
	s.commitPrompt(existing)
	_ = freshHandle.Dispose()
	expectTrue(t, !s.has("cua", freshHandle.Agent), "fresh kept")
	_ = mounted.Dispose()
	expectTrue(t, !s.has("cua_run_code", standard), "standard kept")
	expectTrue(t, !s.has("cua", existing), "existing kept")
	retirement := s.commitPrompt(existing)
	retired, notice := false, false
	for _, message := range retirement {
		for _, section := range message.Source.Sections {
			if section.Name == CUA_PROMPT_SECTION_NAME && section.State == "retired" {
				retired = true
			}
		}
		for _, block := range message.Content {
			if block.Type == "text" && block.Text == "The CUA instructions no longer apply." {
				notice = true
			}
		}
	}
	expectTrue(t, retired && notice, "retirement %+v", retirement)
	expectTrue(t, len(s.cuaPrompts(existing)) == 0, "section kept")
	reloaded := s.mountProvider(map[string]any{})
	poll(t, "existing raw after reload", func() bool { return s.has("cua", existing) })
	expectTrue(t, !s.has("cua", standard), "standard raw after reload")
	_ = reloaded.Dispose()
}

func TestScopesKeepsInitializationWhileProgramToolsReloadTheirDirectory(t *testing.T) {
	s := setupScopes(t, []string{"standard", "ptc"}, true)
	s.mountProvider(map[string]any{})
	// DSH spies on registerEnvironmentInitializer; the Go port observes the
	// initializer fiber, which registers exactly once per activation.
	initializer := s.fiber("cua-program-initializer")
	initializerUID, _ := initializer.UID()
	standard := s.create("cua-dependency-standard", "standard")
	ptc := s.create("cua-dependency-ptc", "ptc")
	previous := s.get("cua_run_code", standard)
	raw := s.get("cua", ptc)
	rawPrompts := s.cuaPrompts(ptc)
	expectTrue(t, previous != nil && raw != nil && len(rawPrompts) == 1, "fixture")
	directory := s.fiber((&workingdirectory.Plugin{}).Name())
	_ = directory.Dispose()
	expectTrue(t, !s.has("cua_run_code", standard), "program kept without directory")
	expectTrue(t, s.get("cua", ptc) == raw, "raw replaced")
	expectTrue(t, reflect.DeepEqual(s.cuaPrompts(ptc), rawPrompts), "raw prompts changed")
	expectTrue(t, len(s.cuaPrompts(standard)) == 0, "program prompt kept")
	mustMount(t, s.ctx, &workingdirectory.Plugin{}, nil)
	poll(t, "program restored", func() bool { return s.has("cua_run_code", standard) })
	expectTrue(t, s.get("cua_run_code", standard) != previous, "program tool reused")
	currentUID, _ := initializer.UID()
	expectTrue(t, initializer.State() == cordis.Active && currentUID == initializerUID && len(s.fibers("cua-program-initializer")) == 1,
		"initializer re-registered")
	expectTrue(t, s.get("cua", ptc) == raw, "raw replaced")
	expectTrue(t, reflect.DeepEqual(s.cuaPrompts(ptc), rawPrompts), "raw prompts changed")
	presets := s.presets()
	if _, err := presets.Select(standard, "ptc"); err != nil {
		t.Fatal(err)
	}
	expectTrue(t, !s.has("cua_run_code", standard) && s.has("cua", standard), "select ptc")
	if _, err := presets.Select(standard, "standard"); err != nil {
		t.Fatal(err)
	}
	expectTrue(t, s.has("cua_run_code", standard) && !s.has("cua", standard), "select standard")
}

func TestScopesKeepsRawAndSharedRuntimeWhileThePrivateRuntimeIsAbsent(t *testing.T) {
	s := setupScopes(t, []string{"standard", "ptc"}, true)
	shared := &sharedRuntime{format: ptcruntime.FormatRepl, retain: true}
	if _, err := cordis.Provide[ptcruntime.PtcRuntime](s.ctx, ptcruntime.Key, shared); err != nil {
		t.Fatal(err)
	}
	s.mountProvider(map[string]any{})
	standard := s.create("private-loss-standard", "standard")
	ptc := s.create("private-loss-ptc", "ptc")
	raw := s.get("cua", ptc)
	rawPrompts := s.cuaPrompts(ptc)
	previous := s.get("cua_run_code", standard)
	private := s.fiber((&ptcruntimenode.Plugin{}).Name())
	parent, ok := private.Parent()
	expectTrue(t, ok, "private runtime parent")
	_ = private.Dispose()
	expectTrue(t, s.get("cua", ptc) == raw, "raw replaced")
	expectTrue(t, reflect.DeepEqual(s.cuaPrompts(ptc), rawPrompts), "raw prompts changed")
	expectTrue(t, !s.has("cua_run_code", standard), "program kept")
	expectTrue(t, len(s.cuaPrompts(standard)) == 0, "program prompt kept")
	current, _ := cordis.Get(s.ctx, ptcruntime.Key)
	expectTrue(t, current == ptcruntime.PtcRuntime(shared), "shared runtime replaced")
	fresh := s.create("private-loss-new-ptc", "ptc")
	expectTrue(t, s.get("cua", fresh) == raw, "fresh raw")
	mustMount(t, parent, &ptcruntimenode.Plugin{LocateNode: s.locator}, map[string]any{"executionMode": "persistent-in-memory"})
	poll(t, "program restored", func() bool { return s.has("cua_run_code", standard) })
	expectTrue(t, s.get("cua_run_code", standard) != previous, "program tool reused")
	expectTrue(t, s.get("cua", ptc) == raw, "raw replaced")
	current, _ = cordis.Get(s.ctx, ptcruntime.Key)
	expectTrue(t, current == ptcruntime.PtcRuntime(shared), "shared runtime replaced")
}

func TestScopesCreatesRawAgentsWhilePrivateRuntimeStartupIsPending(t *testing.T) {
	s := setupScopes(t, []string{"standard", "ptc"}, false)
	s.mountProvider(map[string]any{})
	ptc := s.create("private-pending-ptc", "ptc")
	raw := s.get("cua", ptc)
	expectTrue(t, raw != nil, "raw tool")
	expectTrue(t, strings.Contains(strings.Join(s.cuaPrompts(ptc), ""), "Fixture CUA guidance"), "raw guidance")
	for _, preset := range []string{"standard", ""} {
		_, err := s.tryCreate("private-pending-"+preset+"x", preset)
		expectTrue(t, err != nil && strings.Contains(err.Error(), "CUA program tool is unavailable"), "%q: %v", preset, err)
	}
	mustMount(t, s.ctx, &sandboxlocal.Plugin{}, map[string]any{})
	standard := s.create("private-restored-standard", "standard")
	expectTrue(t, s.has("cua_run_code", standard), "restored program tool")
	expectTrue(t, s.get("cua", ptc) == raw, "raw replaced")
}

func TestScopesUsesACorrectedPrivateRuntimeAfterTheFailedInstanceIsReplaced(t *testing.T) {
	s := setupScopes(t, []string{"standard", "ptc"}, true)
	s.mountProvider(map[string]any{"standaloneRunCode": map[string]any{"runtime": map[string]any{"maxOutputBytes": 1}}})
	ptc := s.create("failed-node-ptc", "ptc")
	raw := s.get("cua", ptc)
	expectTrue(t, raw != nil, "raw tool")
	failed := s.fiber((&ptcruntimenode.Plugin{}).Name())
	parent, ok := failed.Parent()
	expectTrue(t, ok, "failed runtime parent")
	_, err := s.tryCreate("failed-node-standard", "standard")
	expectTrue(t, err != nil && strings.Contains(err.Error(), "maxOutputBytes"), "%v", err)
	_ = failed.Dispose()
	mustMount(t, parent, &ptcruntimenode.Plugin{LocateNode: s.locator}, map[string]any{"executionMode": "persistent-in-memory"})
	standard := s.create("replacement-node-standard", "standard")
	expectTrue(t, s.has("cua_run_code", standard), "replacement program tool")
	expectTrue(t, s.get("cua", ptc) == raw, "raw replaced")
	expectTrue(t, strings.Contains(strings.Join(s.cuaPrompts(ptc), ""), "Fixture CUA guidance"), "raw guidance")
}

func TestScopesIgnoresAQueuedRawCreationListenerAfterUnload(t *testing.T) {
	s := setupScopes(t, []string{"standard", "ptc"}, true)
	entered, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	// Registered before the provider, this listener runs ahead of its
	// creation listener (DSH `{ prepend: true }`).
	if _, err := agent.OnCreated(s.ctx, func(context.Context, agent.CreatedPayload) error {
		once.Do(func() { close(entered); <-resume })
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	mounted := s.mountProvider(map[string]any{})
	type outcome struct {
		handle *agent.AgentHandle
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		handle, err := s.tryCreate("queued-raw-unload", "ptc")
		done <- outcome{handle, err}
	}()
	<-entered
	_ = mounted.Dispose()
	close(resume)
	result := <-done
	if result.err != nil {
		t.Fatal(result.err)
	}
	a := result.handle.Agent
	expectTrue(t, !s.has("cua", a) && !s.has("cua_run_code", a), "tool registered after unload")
	expectTrue(t, len(s.cuaPrompts(a)) == 0, "prompt registered after unload")
}

func TestScopesSwitchesModesWithoutExposingBothToolsWhileProgramsAreUnavailable(t *testing.T) {
	s := setupScopes(t, []string{"standard", "ptc"}, true)
	s.mountProvider(map[string]any{})
	owner := s.create("unavailable-switch", "ptc")
	_ = s.fiber((&workingdirectory.Plugin{}).Name()).Dispose()
	var mu sync.Mutex
	counts := []int{}
	if _, err := s.ctx.On(tools.EventChange, func([]cordis.Value) cordis.EventResult {
		count := 0
		for _, name := range s.names(owner) {
			if name == "cua" || name == "cua_run_code" {
				count++
			}
		}
		mu.Lock()
		counts = append(counts, count)
		mu.Unlock()
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	presets := s.presets()
	if _, err := presets.Select(owner, "standard"); err != nil {
		t.Fatal(err)
	}
	expectTrue(t, !s.has("cua", owner) && !s.has("cua_run_code", owner), "tools while unavailable")
	expectTrue(t, len(s.cuaPrompts(owner)) == 0, "prompt while unavailable")
	if _, err := presets.Select(owner, "ptc"); err != nil {
		t.Fatal(err)
	}
	expectTrue(t, s.has("cua", owner), "raw after select")
	expectTrue(t, strings.Contains(strings.Join(s.cuaPrompts(owner), ""), "Fixture CUA guidance"), "raw guidance")
	mustMount(t, s.ctx, &workingdirectory.Plugin{}, nil)
	if _, err := presets.Select(owner, "standard"); err != nil {
		t.Fatal(err)
	}
	poll(t, "program tool", func() bool { return s.has("cua_run_code", owner) })
	expectTrue(t, !s.has("cua", owner), "raw kept")
	if got := s.cuaPrompts(owner); !reflect.DeepEqual(got, []string{scopesProgramPrompt}) {
		t.Fatalf("%q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	expectTrue(t, len(counts) > 0, "no tools/change")
	for _, count := range counts {
		expectTrue(t, count <= 1, "both tools exposed: %v", counts)
	}
}

func TestScopesIgnoresUnloadedSessionSelections(t *testing.T) {
	s := setupScopes(t, []string{"standard", "ptc"}, true)
	a := s.create("active", "ptc")
	s.mountProvider(map[string]any{})
	poll(t, "raw tool", func() bool { return s.has("cua", a) })
	s.ctx.Emit(agentpresetregistry.EventSelected, session.SessionID("unloaded"), "ptc")
	expectTrue(t, s.has("cua", a), "raw removed")
	if _, err := s.presets().Select(a, "standard"); err != nil {
		t.Fatal(err)
	}
	poll(t, "raw removed", func() bool { return !s.has("cua", a) })
}

func TestScopesAcceptsAMatchingPresetRegisteredAfterTheProvider(t *testing.T) {
	s := setupScopes(t, []string{}, true)
	s.mountProvider(map[string]any{})
	expectTrue(t, !s.has("cua", nil), "global raw tool")
	mustMount(t, s.ctx, presetDeclaration{id: "ptc"}, nil)
	a := s.create("late-preset", "ptc")
	expectTrue(t, s.has("cua", a), "raw tool")
}

func TestScopesProvidesInitializationPerSharedRuntime(t *testing.T) {
	for _, runtime := range []struct {
		format string
		retain bool
	}{
		{ptcruntime.FormatScript, true},
		{ptcruntime.FormatScript, false},
		{ptcruntime.FormatRepl, false},
		{ptcruntime.FormatFunctionBody, true},
		{ptcruntime.FormatFunctionBody, false},
	} {
		t.Run(runtime.format+"/"+map[bool]string{true: "true", false: "false"}[runtime.retain], func(t *testing.T) {
			s := setupScopes(t, []string{"standard", "ptc"}, true)
			if _, err := cordis.Provide[ptcruntime.PtcRuntime](s.ctx, ptcruntime.Key, &sharedRuntime{format: runtime.format, retain: runtime.retain}); err != nil {
				t.Fatal(err)
			}
			s.mountProvider(map[string]any{})
			owner := s.create("cua-runtime-guidance", "ptc")
			prompts := s.cuaPrompts(owner)
			expectTrue(t, len(prompts) == 1, "%q", prompts)
			prompt := prompts[0]
			expectTrue(t, strings.Contains(prompt, "Persistent PTC initialization:") == runtime.retain, "%q", prompt)
			expectTrue(t, strings.Contains(prompt, "use the host-provided bridge initialization once and retain the returned objects") == runtime.retain, "%q", prompt)
			expectTrue(t, strings.Contains(prompt, "cua comes from that bridge and is not a preinstalled global") == runtime.retain, "%q", prompt)
			expectTrue(t, strings.Contains(prompt, "var cua = connectCua(() => tools.cua);"), "%q", prompt)
			expectTrue(t, strings.Contains(prompt, "at the start of every program") == !runtime.retain, "%q", prompt)
			expectTrue(t, !strings.Contains(prompt, "Raw tools use { method, params }"), "%q", prompt)
		})
	}
}

func TestScopesSkippedCases(t *testing.T) {
	for name, reason := range map[string]string{
		"keeps other Agents current when one registration fails as the preset registry unloads": "needs vi.spyOn(ctx.systemPrompt, 'section') to fail one registration; the Go prompt service is a concrete type with no injection seam",
		"creates raw Agents at every point of provider startup while the private runtime fails": "drives 32 JS microtask turns of agent/created announcements; Go has no microtask interleaving to reproduce",
		"finishes Agent creation when optional CUA unloads during private readiness":            "needs vi.spyOn(runtime.await) to pause the private fiber's readiness",
		"creates raw Agents even when private initialization registration fails":                "needs vi.spyOn(NodeRuntime.prototype.registerEnvironmentInitializer) to throw",
		"rolls back a partial program publication without withdrawing raw CUA":                  "needs vi.spyOn(ctx.systemPrompt, 'section') to fail the program publication",
		"reports a failed live scope update (composedPreset lookup throws)":                     "needs vi.spyOn(ctx.agentPresets, 'composedPreset'); the unloaded-Session half is ported",
	} {
		t.Run(name, func(t *testing.T) { t.Skip(reason) })
	}
}
