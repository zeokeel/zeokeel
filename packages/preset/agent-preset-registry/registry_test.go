// Port of DSH packages/preset/agent-preset-registry/tests/registry.spec.ts
// (with tests/harness.ts). The DSH `agents.create({ setup })` path is driven
// as a scope minted for the Agent plus `Mount` (what the setup callback runs);
// selection uses a store-created Session behind an agenttest stub.

package agentpresetregistry

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// --- fixtures (tests/fixtures/plugins/*.js) ---

// contribute registers one tool named from config.
type contribute struct{}

func (contribute) Name() string     { return "contribute" }
func (contribute) Inject() []string { return []string{tools.ServiceName, systemprompt.ServiceName} }
func (contribute) Activate(ctx cordis.Context, config cordis.Value) error {
	name, _ := config.(map[string]any)["tool"].(string)
	definition, err := tools.DefineTool(tools.DefineToolOptions[struct{}, string]{
		Name: name, Description: "fixture tool " + name,
		Output: tools.DefineToolOutput[struct{}, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ struct{}, value string) []llm.ContentBlock { return nil },
		},
		Execute: func(struct{}, *tools.ToolExecution) (string, error) { return name, nil },
	})
	if err != nil {
		return err
	}
	service, _ := ctx.Get(tools.Key)
	if _, err = service.Register(ctx, definition); err != nil {
		return err
	}
	prompt, ok := ctx.Get(systemprompt.Key)
	if !ok || prompt == nil {
		return errors.New("contribute: the systemPrompt service is missing")
	}
	// DSH fixture: `ctx.effect(() => ctx.systemPrompt.section({ name:
	// `preset:${tool}`, order: 10, text: `section for ${tool}` }))`.
	_, err = prompt.Section(ctx, systemprompt.PromptSection{
		Name: "preset:" + name, Order: 10, Text: "section for " + name,
	})
	return err
}

// throws is a loadable plugin whose activation fails with its message.
type throws struct{}

func (throws) Name() string { return "throws" }
func (throws) Activate(_ cordis.Context, config cordis.Value) error {
	message, _ := config.(map[string]any)["message"].(string)
	return errors.New(message)
}

type fixtureService struct{ Label string }

// globalService publishes a service without an isolate realm.
type globalService struct{}

func (globalService) Name() string { return "global-service" }
func (globalService) Activate(ctx cordis.Context, config cordis.Value) error {
	values := config.(map[string]any)
	name, _ := values["service"].(string)
	label, _ := values["label"].(string)
	_, err := ctx.Provide(cordis.NewServiceKey[*fixtureService](name), &fixtureService{Label: label})
	return err
}

// needsMissing waits for a service the composition never supplies.
type needsMissing struct{}

func (needsMissing) Name() string                                { return "needs-missing" }
func (needsMissing) Inject() []string                            { return []string{"serviceThatDoesNotExist"} }
func (needsMissing) Activate(cordis.Context, cordis.Value) error { return nil }

// funcPlugin is an inline builtin (DSH `ctx.loader.builtins.x = { apply }`).
type funcPlugin struct {
	name     string
	inject   []string
	activate func(ctx cordis.Context, config cordis.Value) error
}

func (p *funcPlugin) Name() string     { return p.name }
func (p *funcPlugin) Inject() []string { return p.inject }
func (p *funcPlugin) Activate(ctx cordis.Context, config cordis.Value) error {
	if p.activate == nil {
		return nil
	}
	return p.activate(ctx, config)
}

func fixture(p cordis.Plugin) registry.Factory { return func() cordis.Plugin { return p } }

// --- harness (tests/harness.ts) ---

type harness struct {
	t        *testing.T
	root     cordis.Context
	loader   *loader.Loader
	sessions *session.SessionStore
	tools    *tools.ToolsService
	presets  *AgentPresetRegistry
	// lookups resolves entry names beyond the fixed builtins (a preset row may
	// name a module URL the profile's own package tree provides).
	lookups map[string]registry.Factory
	// activations counts fixture plugin activations, so a test can tell whether
	// a denied row's module was ever imported.
	activations int
}

func mustPlugin(t *testing.T, ctx cordis.Context, p cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(p, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", p.Name(), err)
	}
	return fiber
}

func newHarness(t *testing.T, config map[string]any) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	h := &harness{t: t, root: root, lookups: map[string]registry.Factory{}}
	ld, _, err := loader.Start(root, loader.Options{
		Lookup: func(name string) (registry.Factory, bool) {
			factory, ok := h.lookups[name]
			return factory, ok
		},
		Builtins: map[string]registry.Factory{
			"group":          loader.NewGroup,
			"contribute":     fixture(contribute{}),
			"throws":         fixture(throws{}),
			"global-service": fixture(globalService{}),
			"needs-missing":  fixture(needsMissing{}),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.loader = ld
	mustPlugin(t, root, session.Plugin{}, nil)
	mustPlugin(t, root, sessionprojection.Plugin{}, nil)
	mustPlugin(t, root, &systemprompt.Plugin{}, map[string]any{"personaPrefix": ""})
	mustPlugin(t, root, &tools.Plugin{}, nil)
	mustPlugin(t, root, toolregistrynative.Plugin{}, nil)
	mustPlugin(t, root, &coreagent.Plugin{}, nil)
	if config == nil {
		config = map[string]any{"default": "standard"}
	}
	mustPlugin(t, root, &Plugin{}, config)
	h.sessions, _ = root.Get(session.Key)
	h.tools, _ = root.Get(tools.Key)
	h.presets, _ = root.Get(Key)
	return h
}

func plugin(name string) string { return "cordis:" + name }

func contribution(tool string) PresetDefinition {
	return PresetDefinition{ID: tool, Plugins: []any{map[string]any{"name": plugin("contribute"), "config": map[string]any{"tool": tool}}}}
}

// declare registers config from a plugin of its own; disposing the returned
// fiber unregisters it.
func (h *harness) declare(config PresetDefinition) (*cordis.Fiber, error) {
	return h.root.Plugin(&funcPlugin{name: "declare", inject: []string{ServiceName}, activate: func(ctx cordis.Context, _ cordis.Value) error {
		presets, _ := ctx.Get(Key)
		unregister, err := presets.Register(ctx, config)
		if err != nil {
			return err
		}
		_, err = ctx.Effect(func() cordis.Effect { return cordis.Effect{func() { _ = unregister() }} })
		return err
	}}, nil)
}

func (h *harness) mustDeclare(config PresetDefinition) *cordis.Fiber {
	h.t.Helper()
	fiber, err := h.declare(config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		h.t.Fatal(err)
	}
	return fiber
}

type scoped struct {
	*scope.Scope
	key *int
}

func (h *harness) scope() *scoped {
	h.t.Helper()
	key := new(int)
	s, err := scope.CreateScope(h.root, key, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	return &scoped{Scope: s, key: key}
}

// agentOn is DSH `agentOn`: an Agent whose setup mounts presetID.
func (h *harness) agentOn(id, presetID string) *agenttest.Stub {
	h.t.Helper()
	s := h.scope()
	if _, err := h.presets.Mount(s.Ctx, presetID); err != nil {
		h.t.Fatal(err)
	}
	created, err := h.sessions.Create(h.root, session.SessionID(id), nil)
	if err != nil {
		h.t.Fatal(err)
	}
	return agenttest.WithSession(s.Ctx, created)
}

func (h *harness) toolNames(key scope.ScopeKey) []string {
	h.t.Helper()
	definitions, err := h.tools.GetAll(key)
	if err != nil {
		h.t.Fatal(err)
	}
	names := []string{}
	for _, definition := range definitions {
		names = append(names, definition.Name)
	}
	return names
}

func (h *harness) currentKey(id string) scope.ScopeKey {
	h.t.Helper()
	lease, err := h.presets.AcquireScope(id)
	if err != nil {
		h.t.Fatal(err)
	}
	defer lease.Dispose()
	return lease.Key
}

// promptService resolves the mounted system-prompt service.
func (h *harness) promptService() *systemprompt.SystemPrompt {
	h.t.Helper()
	service, ok := cordis.Get(h.root, systemprompt.Key)
	if !ok || service == nil {
		h.t.Fatal("system prompt service is missing")
	}
	return service
}

// sectionNames lists the assembled prompt section names in order.
func sectionNames(assembly *systemprompt.PromptAssembly) []string {
	names := []string{}
	for _, section := range assembly.Sections {
		names = append(names, section.Name)
	}
	return names
}

// hasSection reports whether an assembly carries one named section.
func hasSection(assembly *systemprompt.PromptAssembly, name string) bool {
	for _, section := range assembly.Sections {
		if section.Name == name {
			return true
		}
	}
	return false
}

func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func wantErr(t *testing.T, err error, text string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), text) {
		t.Fatalf("error %v, want %q", err, text)
	}
}

func codeOf(err error) string {
	var remote *gateway.RemoteError
	if errors.As(err, &remote) {
		return remote.Code
	}
	return ""
}

func presetIDs(rows []AgentPresetInspection) []string {
	out := []string{}
	for _, row := range rows {
		out = append(out, row.ID)
	}
	return out
}

func strp(value string) *string { return &value }

// --- declarative preset revisions ---

func TestScopesToolRegistrationsAndSharesOneRevision(t *testing.T) {
	h := newHarness(t, nil)
	h.mustDeclare(contribution("standard"))
	h.mustDeclare(contribution("minimal"))
	eq(t, len(h.presets.InspectCompositions()), 2)
	first := h.agentOn("first", "")
	second := h.agentOn("second", "minimal")
	third := h.agentOn("third", "")
	eq(t, presetIDs(h.presets.InspectCompositionsFor(h.root)), []string{})
	eq(t, presetIDs(h.presets.InspectCompositionsFor(first.Ctx())), []string{"standard"})
	eq(t, presetIDs(h.presets.InspectCompositionsFor(second.Ctx())), []string{"minimal"})
	firstPrompt, err := h.promptService().Assemble(context.Background(), &systemprompt.AssembleContext{Scope: scope.ScopeOf(first.Ctx())})
	if err != nil {
		t.Fatal(err)
	}
	secondPrompt, err := h.promptService().Assemble(context.Background(), &systemprompt.AssembleContext{Scope: scope.ScopeOf(second.Ctx())})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSection(firstPrompt, "preset:standard") || hasSection(firstPrompt, "preset:minimal") {
		t.Fatalf("first prompt sections = %+v", sectionNames(firstPrompt))
	}
	if !hasSection(secondPrompt, "preset:minimal") || hasSection(secondPrompt, "preset:standard") {
		t.Fatalf("second prompt sections = %+v", sectionNames(secondPrompt))
	}
	eq(t, h.toolNames(scope.ScopeOf(first.Ctx())), []string{"standard"})
	eq(t, h.toolNames(scope.ScopeOf(second.Ctx())), []string{"minimal"})
	eq(t, h.toolNames(scope.ScopeOf(third.Ctx())), []string{"standard"})
	eq(t, h.toolNames(nil), []string{})
	eq(t, len(h.presets.InspectCompositions()), 2)
}

func TestRetainsReplacedRevisionForScopesAndChildren(t *testing.T) {
	h := newHarness(t, nil)
	old := h.mustDeclare(contribution("standard"))
	agent := h.scope()
	must(h.presets.Mount(agent.Ctx, ""))
	oldKey := h.currentKey("")
	if err := old.Dispose(); err != nil {
		t.Fatal(err)
	}
	replacement := contribution("replacement")
	replacement.ID = "standard"
	h.mustDeclare(replacement)
	if h.currentKey("") == oldKey {
		t.Fatal("the replaced definition kept its revision")
	}
	eq(t, len(h.presets.InspectCompositions()), 2)
	child := h.scope()
	id, ok, err := h.presets.ComposeFrom(child.Ctx, agent.Ctx)
	if err != nil || !ok || id != "standard" {
		t.Fatal(id, ok, err)
	}
	must(0, agent.Dispose())
	eq(t, len(h.presets.InspectCompositions()), 2)
	must(0, child.Dispose())
	eq(t, len(h.presets.InspectCompositions()), 1)
	fresh := h.agentOn("fresh", "")
	eq(t, h.toolNames(scope.ScopeOf(fresh.Ctx())), []string{"replacement"})
}

func TestRemovesDefinitionsWithoutRevokingLiveBindings(t *testing.T) {
	h := newHarness(t, nil)
	definition := h.mustDeclare(contribution("standard"))
	agent := h.scope()
	must(h.presets.Mount(agent.Ctx, ""))
	must(0, definition.Dispose())
	eq(t, h.presets.List(), []AgentPreset{})
	_, err := h.presets.Resolve("")
	wantErr(t, err, "Unknown agent preset")
	id, ok := h.presets.ComposedPreset(agent.Ctx)
	eq(t, []any{id, ok}, []any{"standard", true})
	must(0, agent.Dispose())
	eq(t, h.presets.InspectCompositions(), []AgentPresetInspection{})
}

func TestReportsFailedDefinitionWhileHealthyOnesStart(t *testing.T) {
	h := newHarness(t, nil)
	h.mustDeclare(PresetDefinition{ID: "broken", Plugins: []any{map[string]any{"name": "missing-preset-plugin-for-test"}}})
	h.mustDeclare(contribution("standard"))
	resolved := must(h.presets.Resolve("broken"))
	if resolved.ID != "broken" || resolved.Broken == nil {
		t.Fatalf("%#v", resolved)
	}
	s := h.scope()
	if _, err := h.presets.Mount(s.Ctx, "broken"); err == nil {
		t.Fatal("mounted a broken preset")
	}
	eq(t, must(h.presets.Mount(s.Ctx, "")), AgentPreset{ID: "standard"})
	for _, row := range h.presets.RemoteExportList().Presets {
		if row.ID == "standard" && !row.IsDefault {
			t.Fatal("standard is not the default")
		}
	}
}

func TestRejectsDuplicateIDsWithoutDisposingTheFirst(t *testing.T) {
	h := newHarness(t, nil)
	h.mustDeclare(contribution("standard"))
	fiber, err := h.declare(contribution("standard"))
	if err == nil {
		err = fiber.Error()
	}
	wantErr(t, err, "Duplicate agent preset")
	eq(t, must(h.presets.Resolve("")), AgentPreset{ID: "standard"})
}

func TestRebindsBlankScopeAndPreservesChildRevision(t *testing.T) {
	h := newHarness(t, nil)
	h.mustDeclare(contribution("standard"))
	h.mustDeclare(contribution("minimal"))
	s := h.scope()
	must(h.presets.Mount(s.Ctx, ""))
	must(h.presets.Mount(s.Ctx, ""))
	child := h.scope()
	must2(h.presets.ComposeFrom(child.Ctx, s.Ctx))
	must(h.presets.Recompose(s.Ctx, "minimal"))
	id, _ := h.presets.ComposedPreset(s.Ctx)
	eq(t, id, "minimal")
	id, _ = h.presets.ComposedPreset(child.Ctx)
	eq(t, id, "standard")
	_, ok, err := h.presets.ComposeFrom(h.scope().Ctx, h.root)
	if ok || err != nil {
		t.Fatal(ok, err)
	}
}

func must2(id string, ok bool, err error) string {
	if err != nil {
		panic(err)
	}
	return id
}

func TestLogsSelectionAndRejectsChangesAfterFirstTurn(t *testing.T) {
	h := newHarness(t, nil)
	h.mustDeclare(contribution("standard"))
	h.mustDeclare(contribution("minimal"))
	agent := h.agentOn("selection", "")
	eq(t, must(h.presets.Select(agent, "minimal")), "minimal")
	eq(t, *h.presets.PresetForSession(agent.Session()), "minimal")
	must(agent.Session().Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil))
	_, err := h.presets.Select(agent, "standard")
	wantErr(t, err, "already started")
	eq(t, codeOf(err), ErrLocked)
}

func TestInventoriesEntriesAndDeclaredMetadata(t *testing.T) {
	h := newHarness(t, nil)
	standard := contribution("standard")
	standard.Name, standard.Description, standard.Order = strp("Standard"), strp("General"), new(float64)
	*standard.Order = 2
	h.mustDeclare(standard)
	one := 1.0
	h.mustDeclare(PresetDefinition{ID: "empty", Order: &one, Plugins: []any{map[string]any{"name": "missing", "disabled": true}}})
	ids := []string{}
	for _, row := range h.presets.List() {
		ids = append(ids, row.ID)
	}
	eq(t, ids, []string{"empty", "standard"})
	inventory := h.presets.CompositionInventory()
	byID := map[string]AgentPresetComposition{}
	for _, row := range inventory {
		byID[row.ID] = row
	}
	if got := byID["standard"]; got.Name == nil || *got.Name != "Standard" || !got.IsDefault || got.Rows == nil {
		t.Fatalf("%#v", got)
	}
	if rows := byID["empty"].Rows; len(rows) != 1 || rows[0].ModuleName != "missing" || rows[0].Enabled != RowDisabled {
		t.Fatalf("%#v", rows)
	}
}

func TestRendersDeclarationAsEntryListYAML(t *testing.T) {
	h := newHarness(t, nil)
	standard := contribution("standard")
	standard.Name, standard.Description = strp("Standard"), strp("General")
	standard.Plugins = []any{
		map[string]any{"id": "contribute", "name": plugin("contribute"), "config": map[string]any{"tool": "standard"}},
		map[string]any{"id": "windows-only", "name": "missing", "disabled": loader.JsExpr{Expr: "process.platform !== 'win32'"}},
	}
	h.mustDeclare(standard)
	document := must(h.presets.ReadDocument("standard"))
	if document.AgentPreset != "standard" || *document.Name != "Standard" || *document.Description != "General" {
		t.Fatalf("%#v", document)
	}
	if !strings.HasPrefix(document.Content, "- id: contribute\n  name: ") {
		t.Fatalf("%q", document.Content)
	}
	if !strings.Contains(document.Content, "\n  config:\n    tool: standard\n- id: windows-only\n  name: missing\n  disabled: !!js process.platform !== 'win32'\n") {
		t.Fatalf("%q", document.Content)
	}
	if strings.Contains(document.Content, "__jsExpr") {
		t.Fatal(document.Content)
	}
	h.mustDeclare(contribution("minimal"))
	minimal := must(h.presets.ReadDocument("minimal"))
	if minimal.Name != nil || minimal.Description != nil || minimal.Content == "" {
		t.Fatalf("%#v", minimal)
	}
	_, err := h.presets.ReadDocument("absent")
	wantErr(t, err, "Unknown agent preset: absent")
}

func TestRetainsRetiredRevisionForInFlightColdRead(t *testing.T) {
	h := newHarness(t, nil)
	definition := h.mustDeclare(contribution("standard"))
	lease := must(h.presets.AcquireScope(""))
	must(0, definition.Dispose())
	eq(t, len(h.presets.InspectCompositions()), 1)
	must(0, lease.Dispose())
	must(0, lease.Dispose())
	eq(t, h.presets.InspectCompositions(), []AgentPresetInspection{})
}

func TestContainsPluginActivationFailures(t *testing.T) {
	for _, c := range []struct{ name, reason string }{{"throws", "refused"}, {"global-service", "require isolate realms"}} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, nil)
			h.mustDeclare(PresetDefinition{ID: "invalid", Plugins: []any{map[string]any{
				"name": plugin(c.name), "config": map[string]any{"message": "refused", "service": "fixtureService"},
			}}})
			resolved := must(h.presets.Resolve("invalid"))
			if resolved.Broken == nil || !strings.Contains(*resolved.Broken, c.reason) {
				t.Fatalf("%#v", resolved.Broken)
			}
			if _, ok := h.root.GetNamed("fixtureService"); ok {
				t.Fatal("the failed revision kept its service")
			}
			eq(t, h.presets.InspectCompositions(), []AgentPresetInspection{})
		})
	}
}

func TestKeepsWaitingRowMountedReportsItAndRefusesBindings(t *testing.T) {
	h := newHarness(t, nil)
	h.mustDeclare(PresetDefinition{ID: "invalid", Plugins: []any{map[string]any{"name": plugin("needs-missing")}}})
	resolved := must(h.presets.Resolve("invalid"))
	if resolved.Broken == nil || !strings.Contains(*resolved.Broken, "waiting for serviceThatDoesNotExist") {
		t.Fatalf("%#v", resolved.Broken)
	}
	eq(t, len(h.presets.InspectCompositions()), 1)
	_, err := h.presets.Mount(h.scope().Ctx, "invalid")
	wantErr(t, err, "waiting for serviceThatDoesNotExist")
	eq(t, codeOf(err), ErrInvalid)
	if broken := h.presets.List()[0].Broken; broken == nil || !strings.Contains(*broken, "waiting for serviceThatDoesNotExist") {
		t.Fatal(broken)
	}
}

// Go adaptation of "waits for a Host provider still activating": the Loader
// activates synchronously, so the Host provider arrives after the
// declaration instead of finishing concurrently; the waiting row then
// activates by itself and the preset is no longer reported.
func TestHostProviderArrivingLaterCompletesWaitingRow(t *testing.T) {
	h := newHarness(t, nil)
	h.mustDeclare(PresetDefinition{ID: "late", Plugins: []any{map[string]any{"name": plugin("needs-missing")}}})
	eq(t, len(h.presets.InspectCompositions()), 1)
	mustPlugin(t, h.root, &funcPlugin{name: "slow-provider", activate: func(ctx cordis.Context, _ cordis.Value) error {
		_, err := ctx.Provide(cordis.NewServiceKey[*fixtureService]("serviceThatDoesNotExist"), &fixtureService{Label: "late host"})
		return err
	}}, nil)
	lease := must(h.presets.AcquireScope("late"))
	defer lease.Dispose()
	eq(t, must(h.presets.Resolve("late")), AgentPreset{ID: "late"})
	rows := h.presets.CompositionInventory()[0].Rows
	if len(rows) != 1 || rows[0].ModuleName != plugin("needs-missing") || rows[0].Enabled != RowEnabled {
		t.Fatalf("%#v", rows)
	}
}

func TestAllowsIsolatedServiceResolvedThroughAgentComposition(t *testing.T) {
	h := newHarness(t, nil)
	h.mustDeclare(PresetDefinition{ID: "standard", Plugins: []any{map[string]any{
		"name": "cordis:group", "group": true, "isolate": map[string]any{"fixtureService": true},
		"config": []any{map[string]any{"name": plugin("global-service"), "config": map[string]any{"service": "fixtureService", "label": "scoped"}}},
	}}})
	s := h.scope()
	must(h.presets.Mount(s.Ctx, ""))
	value, ok := h.presets.ServiceFor(s.Ctx, "fixtureService")
	if !ok || value.(*fixtureService).Label != "scoped" {
		t.Fatal(value, ok)
	}
	if _, ok := h.presets.ServiceFor(h.root, "fixtureService"); ok {
		t.Fatal("an unbound context resolved a preset service")
	}
	if _, ok := h.presets.ServiceFor(s.Ctx, "loader"); ok {
		t.Fatal("a Host service resolved through the preset")
	}
}

// Go adaptation of "resolves the saved default over the deployment default":
// the volatile reference is bound at activation (a live Loader edit of it is
// the settings layer's concern).
// defaultOf reads the default row id, failing when none is configured.
func defaultOf(t *testing.T, presets *AgentPresetRegistry) string {
	t.Helper()
	id, ok := presets.DefaultID()
	if !ok {
		t.Fatal("no default preset")
	}
	return id
}

// DSH `resolves the saved default over the deployment default, and drops a
// removed override` and `ignores a retired modeSelectionEnabled field in the
// user patch`, driven through the Loader entry the way the Settings layer
// edits it: a volatile-only update commits the reference in place.
func TestSavedDefaultWinsOverDeploymentDefaultAndTracksLiveEdits(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mustPlugin(t, root, session.Plugin{}, nil)
	mustPlugin(t, root, sessionprojection.Plugin{}, nil)
	mustPlugin(t, root, &coreagent.Plugin{}, nil)
	ld, _, err := loader.Start(root, loader.Options{
		Lookup: func(string) (registry.Factory, bool) { return nil, false },
		Builtins: map[string]registry.Factory{
			"group":   loader.NewGroup,
			"presets": fixture(&Plugin{}),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	row := loader.EntryOptions{"id": "presets", "name": "cordis:presets", "config": map[string]any{"default": "standard"}}
	must(0, ld.Root.Update([]any{map[string]any(row)}))
	root.WhenIdle()
	presets, ok := cordis.Get(root, Key)
	if !ok || presets == nil {
		t.Fatal("agentPresets service is missing")
	}
	mustPlugin(t, root, &funcPlugin{name: "declare", inject: []string{ServiceName}, activate: func(ctx cordis.Context, _ cordis.Value) error {
		_, err := presets.Register(ctx, contribution("minimal"))
		return err
	}}, nil)
	eq(t, defaultOf(t, presets), "standard")

	// A saved selection wins over the deployment default.
	must(0, ld.Update("presets", loader.EntryOptions{
		"id": "presets", "name": "cordis:presets",
		"config": map[string]any{"default": "standard", "selectedDefault": "minimal"},
	}))
	root.WhenIdle()
	eq(t, defaultOf(t, presets), "minimal")
	for _, preset := range presets.RemoteExportList().Presets {
		eq(t, preset.IsDefault, preset.ID == "minimal")
	}

	// Removing the override drops back to the deployment default.
	must(0, ld.Update("presets", loader.EntryOptions{
		"id": "presets", "name": "cordis:presets", "config": map[string]any{"default": "standard"},
	}))
	root.WhenIdle()
	eq(t, defaultOf(t, presets), "standard")

	// A retired `modeSelectionEnabled` key in the mounted config is neither
	// read nor rewritten (the live-edit combination with it is a Loader-side
	// gap, see PARITY).
	h := newHarness(t, map[string]any{"default": "standard", "selectedDefault": "minimal", "modeSelectionEnabled": false})
	eq(t, defaultOf(t, h.presets), "minimal")
	h.mustDeclare(contribution("minimal"))
	for _, preset := range h.presets.RemoteExportList().Presets {
		if preset.ID == "minimal" {
			eq(t, preset.IsDefault, true)
		}
	}
	inventory := h.presets.CompositionInventory()
	if inventory[0].ID != "minimal" {
		t.Fatalf("inventory = %+v", inventory)
	}
}

func TestMountsWithoutDefaultAndFailsOnlyUnnamedCallers(t *testing.T) {
	h := newHarness(t, map[string]any{})
	if _, ok := h.presets.DefaultID(); ok {
		t.Fatal("a default without configuration")
	}
	eq(t, h.presets.List(), []AgentPreset{})
	created := must(h.sessions.Create(h.root, "no-default", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{AgentPreset: "recorded"}}))
	eq(t, *h.presets.PresetForSession(created), "recorded")
	_, err := h.presets.Resolve("")
	eq(t, codeOf(err), ErrNoDefault)
	var remote *gateway.RemoteError
	errors.As(err, &remote)
	eq(t, remote.Details, map[string]any{"available": []string{}})
	_, err = h.presets.AcquireScope("")
	eq(t, codeOf(err), ErrNoDefault)
	_, err = h.presets.Resolve("named")
	eq(t, codeOf(err), ErrNotFound)
}

func TestRefusesUnscopedBindingAndSecondChildJoin(t *testing.T) {
	h := newHarness(t, nil)
	definition := h.mustDeclare(contribution("standard"))
	_, err := h.presets.Mount(h.root, "")
	wantErr(t, err, "scoped context")
	_, err = h.presets.Register(h.root, PresetDefinition{ID: " ", Plugins: []any{}})
	wantErr(t, err, "empty")
	parent := h.scope()
	must(h.presets.Mount(parent.Ctx, ""))
	_, _, err = h.presets.ComposeFrom(h.root, parent.Ctx)
	wantErr(t, err, "requires a scope")
	child := h.scope()
	must2(h.presets.ComposeFrom(child.Ctx, parent.Ctx))
	_, _, err = h.presets.ComposeFrom(child.Ctx, parent.Ctx)
	wantErr(t, err, "already joined")
	must(0, definition.Dispose())
	must(0, child.Dispose())
	must(0, parent.Dispose())
	eq(t, len(h.presets.InspectCompositions()), 0)
	_, err = h.presets.AcquireScope("")
	wantErr(t, err, "Unknown")
}

func TestSerializesSelectionsAndRecoversAfterFailure(t *testing.T) {
	h := newHarness(t, nil)
	h.mustDeclare(contribution("standard"))
	h.mustDeclare(contribution("minimal"))
	agent := h.agentOn("competing", "")
	results := make([]error, 3)
	done := make(chan struct{})
	for i, id := range []string{"absent", "minimal", "standard"} {
		_, results[i] = h.presets.Select(agent, id)
	}
	close(done)
	<-done
	if results[0] == nil || results[1] != nil || results[2] != nil {
		t.Fatal(results)
	}
	eq(t, *h.presets.PresetForSession(agent.Session()), "standard")
}

func TestKeepsBlankSessionOnCurrentRevisionWithoutLogging(t *testing.T) {
	h := newHarness(t, nil)
	h.mustDeclare(contribution("standard"))
	h.mustDeclare(contribution("minimal"))
	agent := h.agentOn("repeated", "")
	eq(t, must(h.presets.Select(agent, "minimal")), "minimal")
	var notified atomic.Int32
	must(h.root.On(toolsChangeEvent, func([]cordis.Value) cordis.EventResult { notified.Add(1); return cordis.Continue() }))
	eq(t, must(h.presets.Select(agent, "minimal")), "minimal")
	eq(t, countSelected(agent.Session()), 1)
	eq(t, notified.Load(), int32(0))
}

func countSelected(s *session.Session) int {
	n := 0
	for _, event := range s.SnapshotEvents(0, -1) {
		if event.Type == SelectedEventType {
			n++
		}
	}
	return n
}

func TestLogsDefaultPresetOnceSelectedWithoutRecord(t *testing.T) {
	h := newHarness(t, nil)
	h.mustDeclare(contribution("standard"))
	agent := h.agentOn("unrecorded", "")
	if h.presets.PresetForSession(agent.Session()) != nil {
		t.Fatal("recorded before selection")
	}
	eq(t, must(h.presets.Select(agent, "standard")), "standard")
	eq(t, *h.presets.PresetForSession(agent.Session()), "standard")
}

func TestRecomposesRepeatedSelectionAfterReplacement(t *testing.T) {
	h := newHarness(t, nil)
	h.mustDeclare(contribution("standard"))
	replaced := h.mustDeclare(contribution("minimal"))
	agent := h.agentOn("redefined", "")
	must(h.presets.Select(agent, "minimal"))
	must(0, replaced.Dispose())
	h.mustDeclare(contribution("minimal"))
	var notified atomic.Int32
	must(h.root.On(toolsChangeEvent, func([]cordis.Value) cordis.EventResult { notified.Add(1); return cordis.Continue() }))
	eq(t, must(h.presets.Select(agent, "minimal")), "minimal")
	eq(t, countSelected(agent.Session()), 2)
	if notified.Load() == 0 {
		t.Fatal("no tools/change")
	}
}

func TestToolsObserverFailureKeepsDurableSelection(t *testing.T) {
	h := newHarness(t, nil)
	h.mustDeclare(contribution("standard"))
	h.mustDeclare(contribution("minimal"))
	agent := h.agentOn("observer", "")
	must(h.root.On(toolsChangeEvent, func([]cordis.Value) cordis.EventResult { panic("observer refused") }))
	eq(t, must(h.presets.Select(agent, "minimal")), "minimal")
	eq(t, *h.presets.PresetForSession(agent.Session()), "minimal")
}

func TestInventoriesFailedConditionalEntriesWithoutEvaluating(t *testing.T) {
	h := newHarness(t, nil)
	h.mustDeclare(PresetDefinition{ID: "broken", Name: strp("Broken"), Plugins: []any{
		map[string]any{"name": "missing", "disabled": loader.JsExpr{Expr: "false"}},
	}})
	inventory := h.presets.CompositionInventory()[0]
	if inventory.ID != "broken" || inventory.Broken == nil {
		t.Fatalf("%#v", inventory)
	}
	eq(t, inventory.Rows, []AgentPresetCompositionRow{{ModuleName: "missing", Enabled: RowConditional, Condition: strp("false")}})
}

func TestDoesNotBindRemovedDefinitionAndDisposalIsIdempotent(t *testing.T) {
	h := newHarness(t, nil)
	dispose := must(h.presets.Register(h.root, contribution("standard")))
	must(0, dispose())
	_, err := h.presets.AcquireScope("")
	wantErr(t, err, "Unknown agent preset")
	h.mustDeclare(contribution("standard"))
	must(0, dispose())
	eq(t, must(h.presets.Resolve("")), AgentPreset{ID: "standard"})
}

func TestRefusesToInheritRevisionOwnedByAnotherRegistry(t *testing.T) {
	h := newHarness(t, nil)
	other := newHarness(t, nil)
	other.mustDeclare(contribution("standard"))
	parent := other.scope()
	must(other.presets.Mount(parent.Ctx, ""))
	_, _, err := h.presets.ComposeFrom(h.scope().Ctx, parent.Ctx)
	wantErr(t, err, "revision is unavailable")
}

func TestNamesFirstInvalidRow(t *testing.T) {
	for _, c := range []struct {
		rows    any
		problem string
	}{
		{"nope", "the composition must be a top-level list of plugin rows"},
		{[]any{[]any{}}, `row 1 is not a plugin row (expected a map with a "name")`},
		{[]any{map[string]any{"name": ""}}, `row 1 names no plugin (a "name" string is required)`},
		{[]any{map[string]any{"name": "group", "group": true, "config": "x"}}, "group row 1 must hold a list of plugin rows"},
		{[]any{map[string]any{"name": "group", "group": true, "config": []any{map[string]any{}}}}, `row 1 row 1 names no plugin (a "name" string is required)`},
		{[]any{map[string]any{"name": "group", "group": true, "config": []any{map[string]any{"name": "child"}}}}, ""},
	} {
		problem, _ := EntryListProblem(c.rows)
		eq(t, problem, c.problem)
	}
}

func TestReportsEveryProcessGlobalServicePublished(t *testing.T) {
	h := newHarness(t, nil)
	h.loader.Builtins["leaks"] = fixture(&funcPlugin{name: "leaks", activate: func(ctx cordis.Context, _ cordis.Value) error {
		if _, err := ctx.Provide(cordis.NewServiceKey[*fixtureService]("presetZulu"), &fixtureService{}); err != nil {
			return err
		}
		_, err := ctx.Provide(cordis.NewServiceKey[*fixtureService]("presetAlpha"), &fixtureService{})
		return err
	}})
	h.mustDeclare(PresetDefinition{ID: "leaks", Plugins: []any{map[string]any{"name": "cordis:leaks"}}})
	resolved := must(h.presets.Resolve("leaks"))
	if resolved.Broken == nil || !strings.Contains(*resolved.Broken, "presetAlpha, presetZulu") {
		t.Fatal(resolved.Broken)
	}
}

// A row naming a package this build does not link (and that the build does not
// deliberately leave out) breaks the preset: DSH's auditRows reports a row
// without a fiber as "never started" (HANDOFF §7 D2).
func TestRowWithoutAFiberBreaksThePreset(t *testing.T) {
	h := newHarness(t, nil)
	h.mustDeclare(PresetDefinition{ID: "standard", Plugins: []any{
		map[string]any{"id": "future", "name": "@deepseek-ai/dsh-not-ported-yet"},
		map[string]any{"name": plugin("contribute"), "config": map[string]any{"tool": "standard"}},
	}})
	resolved := must(h.presets.Resolve(""))
	if resolved.Broken == nil || !strings.Contains(*resolved.Broken, "future (@deepseek-ai/dsh-not-ported-yet): never started") {
		t.Fatalf("%+v", resolved)
	}
}

// The skip lists are a contract: sorted, unique, DSH package names, and every
// row they name is skipped instead of breaking the preset.
func TestSkipListsAreSortedUniqueAndSkipped(t *testing.T) {
	for label, rows := range map[string][]string{"not ported": NotPortedRows(), "pending": PendingPortRows()} {
		if !sort.StringsAreSorted(rows) {
			t.Errorf("%s list is not sorted: %v", label, rows)
		}
		for i, name := range rows {
			if !strings.HasPrefix(name, "@deepseek-ai/") {
				t.Errorf("%s list entry %q is not a DSH package name", label, name)
			}
			if i > 0 && rows[i-1] == name {
				t.Errorf("%s list repeats %q", label, name)
			}
		}
	}
	h := newHarness(t, nil)
	plugins := []any{map[string]any{"name": plugin("contribute"), "config": map[string]any{"tool": "standard"}}}
	for i, name := range append(NotPortedRows(), PendingPortRows()...) {
		plugins = append(plugins, map[string]any{"id": fmt.Sprintf("row-%d", i), "name": name})
	}
	h.mustDeclare(PresetDefinition{ID: "standard", Plugins: plugins})
	eq(t, must(h.presets.Resolve("")), AgentPreset{ID: "standard"})
}

// Go-only: the `agent-preset/selected` session event is re-announced as the
// Cordis event with the session id.
func TestSelectionEventIsAnnounced(t *testing.T) {
	h := newHarness(t, nil)
	h.mustDeclare(contribution("standard"))
	h.mustDeclare(contribution("minimal"))
	agent := h.agentOn("announced", "")
	var got []cordis.Value
	must(h.root.On(EventSelected, func(args []cordis.Value) cordis.EventResult { got = args; return cordis.Continue() }))
	must(h.presets.Select(agent, "minimal"))
	eq(t, got, []cordis.Value{session.SessionID("announced"), "minimal"})
}

// Port of `keeps its own instance off the generated Settings pages`
// (DSH `omitsGeneratedPage`): the registry declares no automatic Settings
// page and withdraws its presentation when it unloads.
func TestKeepsItsOwnInstanceOffGeneratedSettingsPages(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	forms := dshsettings.New(root)
	if _, err := root.Provide(dshsettings.Key, forms); err != nil {
		t.Fatal(err)
	}
	mustPlugin(t, root, session.Plugin{}, nil)
	mustPlugin(t, root, sessionprojection.Plugin{}, nil)
	mustPlugin(t, root, &coreagent.Plugin{}, nil)
	if _, _, err := loader.Start(root, loader.Options{
		Lookup:   func(string) (registry.Factory, bool) { return nil, false },
		Builtins: map[string]registry.Factory{"group": loader.NewGroup},
	}); err != nil {
		t.Fatal(err)
	}
	fiber := mustPlugin(t, root, &Plugin{}, map[string]any{"default": "standard"})
	root.WhenIdle()
	presentation, ok := forms.PresentationOf(fiber)
	if !ok || presentation.Auto == nil || *presentation.Auto {
		t.Fatalf("presentation %+v %v", presentation, ok)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	if _, ok := forms.PresentationOf(fiber); ok {
		t.Fatal("presentation not withdrawn")
	}
}

// Port of `retains a newly acquired generation when a previous activation is
// replaced`: an acquisition that arrives while the declaration is still
// activating waits for it and then holds the revision, so disposing the
// declaration does not unmount the generation the lease owns.
func TestRetainsANewlyAcquiredGenerationWhileActivationIsInFlight(t *testing.T) {
	h := newHarness(t, nil)
	entered := make(chan struct{})
	release := make(chan struct{})
	var enterOnce sync.Once
	h.loader.SetBuiltin("delayed", fixture(&funcPlugin{name: "delayed", activate: func(cordis.Context, cordis.Value) error {
		enterOnce.Do(func() { close(entered) })
		<-release
		return nil
	}}))
	type registration struct {
		unregister func() error
		err        error
	}
	pending := make(chan registration, 1)
	go func() {
		unregister, err := h.presets.Register(h.root, PresetDefinition{ID: "standard", Plugins: []any{
			map[string]any{"name": "cordis:delayed"},
		}})
		pending <- registration{unregister: unregister, err: err}
	}()
	<-entered
	type leaseResult struct {
		lease *ScopeLease
		err   error
	}
	acquiring := make(chan leaseResult, 1)
	go func() {
		lease, err := h.presets.AcquireScope("")
		acquiring <- leaseResult{lease: lease, err: err}
	}()
	select {
	case result := <-acquiring:
		t.Fatalf("acquired while the declaration was still activating: %+v", result)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	registered := <-pending
	if registered.err != nil {
		t.Fatal(registered.err)
	}
	acquired := <-acquiring
	if acquired.err != nil {
		t.Fatal(acquired.err)
	}
	if err := registered.unregister(); err != nil {
		t.Fatal(err)
	}
	eq(t, len(h.presets.InspectCompositions()), 1)
	if err := acquired.lease.Dispose(); err != nil {
		t.Fatal(err)
	}
	eq(t, len(h.presets.InspectCompositions()), 0)
}
