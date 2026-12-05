// Port of DSH packages/host/plugin-inventory/tests/inventory.spec.ts.
//
// The cases drive a real Loader with probe plugins: entry enablement, fiber
// phases, failed startup diagnostics, re-reads, the optional agent-preset
// roster, and the single direct `list` Remote method.

package hostplugininventory

import (
	"errors"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	typertregistry "github.com/zeokeel/zeokeel/packages/typert/registry"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// quietPlugin starts and does nothing.
type quietPlugin struct{ name string }

func (p *quietPlugin) Name() string                                { return p.name }
func (p *quietPlugin) Activate(cordis.Context, cordis.Value) error { return nil }

// pendingPlugin requires a service nobody provides, so its fiber stays
// pending (DSH `inject: ['neverReady']`).
type pendingPlugin struct{ name string }

func (p *pendingPlugin) Name() string                                { return p.name }
func (p *pendingPlugin) Inject() []string                            { return []string{"neverReady"} }
func (p *pendingPlugin) Activate(cordis.Context, cordis.Value) error { return nil }

// failingPlugin fails while its config asks it to.
type failingPlugin struct{ name string }

func (p *failingPlugin) Name() string { return p.name }

func (p *failingPlugin) Activate(_ cordis.Context, value cordis.Value) error {
	if config, ok := value.(map[string]any); ok {
		if fail, _ := config["fail"].(bool); fail {
			return errors.New("native preparation unavailable")
		}
	}
	return nil
}

// harness mounts a Loader with probe builtins and this plugin.
type harness struct {
	t       *testing.T
	ctx     cordis.Context
	loader  *loader.Loader
	service *PluginInventoryGateway
}

func newHarness(t *testing.T) *harness { return newHarnessAt(t, "") }

// newHarnessAt mounts the Loader with a resolution base, so package metadata
// resolves from that directory.
func newHarnessAt(t *testing.T, baseDir string) *harness {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	l, _, err := loader.Start(ctx, loader.Options{
		BaseDir: baseDir,
		Lookup:  func(string) (registry.Factory, bool) { return nil, false },
		Builtins: map[string]registry.Factory{
			"active":  func() cordis.Plugin { return &quietPlugin{name: "active"} },
			"pending": func() cordis.Plugin { return &pendingPlugin{name: "pending"} },
			"failing": func() cordis.Plugin { return &failingPlugin{name: "failing"} },
		},
	})
	if err != nil {
		t.Fatalf("loader: %v", err)
	}
	mustPlugin(t, ctx, &Plugin{}, nil)
	service, ok := ctx.Get(Key)
	if !ok || service == nil {
		t.Fatal("no pluginInventory service")
	}
	return &harness{t: t, ctx: ctx, loader: l, service: service}
}

// mustPlugin mounts a plugin and fails the test when it is not active.
func mustPlugin(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

// row mounts one Loader row, tolerating a row whose activation fails (its
// entry stays registered with a failed fiber, as DSH's `create` leaves it).
func (h *harness) row(options map[string]any) string {
	h.t.Helper()
	id, err := h.loader.Root.Create(options)
	if err != nil && !strings.Contains(err.Error(), "plugin failed") {
		h.t.Fatalf("create %v: %v", options, err)
	}
	return id
}

// entry returns the projected row with the given id.
func (h *harness) entry(id string) *PluginInventoryEntry {
	h.t.Helper()
	for _, entry := range h.service.List().Entries {
		if entry.EntryID == id {
			copied := entry
			return &copied
		}
	}
	return nil
}

// TestProjectsCurrentNonGroupEntries mirrors DSH "projects current non-group
// Loader entries without a second cache".
func TestProjectsCurrentNonGroupEntries(t *testing.T) {
	h := newHarness(t)
	activeID := h.row(map[string]any{"id": "active", "name": "cordis:active"})
	pendingID := h.row(map[string]any{"id": "pending", "name": "cordis:pending"})
	disabledID := h.row(map[string]any{"id": "disabled", "name": "cordis:active", "disabled": true})
	// A group row is never listed.
	h.row(map[string]any{"id": "group", "name": "cordis:active", "group": true, "config": []any{}})

	snapshot := h.service.List()
	if snapshot.AgentPresets != nil {
		t.Fatalf("snapshot carries presets without a roster: %+v", snapshot.AgentPresets)
	}
	if snapshot.ManagementAvailable != nil {
		t.Fatalf("snapshot reports management without a manager: %v", *snapshot.ManagementAvailable)
	}
	if len(snapshot.Entries) != 3 {
		t.Fatalf("entries: %+v", snapshot.Entries)
	}
	if got := h.entry(activeID); got == nil || got.ModuleName != "cordis:active" || !got.Enabled ||
		got.FiberPhase == nil || *got.FiberPhase != PhaseActive || got.Diagnostic != "" {
		t.Fatalf("active row: %+v", got)
	}
	// The pending row names a service nobody provides, so its fiber never
	// activates and stays pending.
	if got := h.entry(pendingID); got == nil || !got.Enabled || got.FiberPhase == nil || *got.FiberPhase != PhasePending {
		t.Fatalf("pending row: %+v", got)
	}
	// A disabled row is never started, so it has no fiber at all.
	if got := h.entry(disabledID); got == nil || got.Enabled || got.FiberPhase != nil || got.Diagnostic != "" {
		t.Fatalf("disabled row: %+v", got)
	}

	// The projection re-reads the Loader: disabling drops the fiber.
	if err := h.loader.Root.Update([]any{
		map[string]any{"id": "active", "name": "cordis:active", "disabled": true},
		map[string]any{"id": "pending", "name": "cordis:pending"},
		map[string]any{"id": "disabled", "name": "cordis:active", "disabled": true},
	}); err != nil {
		t.Fatal(err)
	}
	if got := h.entry(activeID); got == nil || got.Enabled || got.FiberPhase != nil {
		t.Fatalf("disabled active row: %+v", got)
	}
	// The removed row is gone.
	if err := h.loader.Root.Update([]any{}); err != nil {
		t.Fatal(err)
	}
	if h.entry(pendingID) != nil {
		t.Fatal("a removed entry is still projected")
	}
}

// TestReportsFailedFiberDiagnostics mirrors DSH "reads error startup
// diagnostics from failed fibers and clears them after recovery".
func TestReportsFailedFiberDiagnostics(t *testing.T) {
	h := newHarness(t)
	id := h.row(map[string]any{"id": "failing", "name": "cordis:failing", "config": map[string]any{"fail": true}})
	for i := 0; i < 2; i++ {
		got := h.entry(id)
		if got == nil || !got.Enabled || got.FiberPhase == nil || *got.FiberPhase != PhaseFailed ||
			got.Diagnostic != "native preparation unavailable" {
			t.Fatalf("failing row %d: %+v", i, got)
		}
	}
	// The Loader retries a failed row when its options change, so the same
	// entry recovers and the diagnostic clears.
	if err := h.loader.Root.Update([]any{
		map[string]any{"id": "failing", "name": "cordis:failing", "config": map[string]any{"fail": false}},
	}); err != nil {
		t.Fatal(err)
	}
	got := h.entry(id)
	if got == nil || got.FiberPhase == nil || *got.FiberPhase != PhaseActive || got.Diagnostic != "" {
		t.Fatalf("recovered row: %+v", got)
	}
}

// TestReportsManagementAvailability mirrors the snapshot's
// `managementAvailable` flag: present exactly while a plugin manager service
// is visible.
func TestReportsManagementAvailability(t *testing.T) {
	h := newHarness(t)
	if snapshot := h.service.List(); snapshot.ManagementAvailable != nil {
		t.Fatalf("management reported without a manager: %v", *snapshot.ManagementAvailable)
	}
	// A service named `pluginManager` is what the flag reports; its own shape
	// belongs to the manager package.
	if _, err := h.ctx.Provide(cordis.NewServiceKey[*struct{ pluginManagerMarker }]("pluginManager"), &struct{ pluginManagerMarker }{}); err != nil {
		t.Fatal(err)
	}
	snapshot := h.service.List()
	if snapshot.ManagementAvailable == nil || !*snapshot.ManagementAvailable {
		t.Fatalf("management not reported: %+v", snapshot)
	}
}

// ptr returns a pointer to its argument.
func ptr[T any](value T) *T { return &value }

// pluginManagerMarker keeps the stand-in service's type distinct from the real
// manager's.
type pluginManagerMarker struct{}

// TestCarriesComposedPresets mirrors DSH "carries each composed preset with
// root-fiber states mapped to phases".
func TestCarriesComposedPresets(t *testing.T) {
	h := newHarness(t)
	mustPlugin(t, h.ctx, session.Plugin{}, nil)
	mustPlugin(t, h.ctx, sessionprojection.Plugin{}, nil)
	mustPlugin(t, h.ctx, &tools.Plugin{}, nil)
	mustPlugin(t, h.ctx, toolregistrynative.Plugin{}, nil)
	mustPlugin(t, h.ctx, &coreagent.Plugin{}, nil)
	mustPlugin(t, h.ctx, &agentpresetregistry.Plugin{}, map[string]any{"default": "standard"})
	presets, ok := h.ctx.Get(agentpresetregistry.Key)
	if !ok {
		t.Fatal("no agentPremissets service")
	}
	if _, err := presets.Register(h.ctx, agentpresetregistry.PresetDefinition{
		ID:   "standard",
		Name: ptr("标准模式"),
		Plugins: []any{
			map[string]any{"id": "alpha", "name": "cordis:active"},
			map[string]any{"name": "cordis:pending", "disabled": true},
		},
	}); err != nil {
		t.Fatal(err)
	}
	snapshot := h.service.List()
	if len(snapshot.AgentPresets) != 1 {
		t.Fatalf("presets: %+v", snapshot.AgentPresets)
	}
	group := snapshot.AgentPresets[0]
	if group.ID != "standard" || group.Name == nil || *group.Name != "标准模式" || !group.IsDefault || group.Broken != nil {
		t.Fatalf("group: %+v", group)
	}
	if len(group.Rows) != 2 {
		t.Fatalf("rows: %+v", group.Rows)
	}
	alpha := group.Rows[0]
	// The registry mounts the default preset on registration, so its rows
	// report the live root-fiber phase.
	if alpha.EntryID == nil || *alpha.EntryID != "alpha" || alpha.ModuleName != "cordis:active" ||
		alpha.Enabled != true || alpha.FiberPhase == nil || *alpha.FiberPhase != PhaseActive || alpha.Condition != nil {
		t.Fatalf("alpha row: %+v", alpha)
	}
	// A disabled row carries the Loader's decision and has no fiber.
	file := group.Rows[1]
	if file.ModuleName != "cordis:pending" || file.Enabled != false || file.FiberPhase != nil {
		t.Fatalf("file row: %+v", file)
	}
}

// TestRemoteMethodsPublishTheDSHShape mirrors DSH "publishes one direct list
// method under the pluginInventory namespace".
func TestRemoteMethodsPublishTheDSHShape(t *testing.T) {
	h := newHarness(t)
	var published []descriptorView
	for _, descriptor := range typertregistry.Of(h.ctx).Local().List() {
		if descriptor.Namespace != Namespace {
			continue
		}
		published = append(published, descriptorView{Method: descriptor.Method, Service: descriptor.Service,
			Mode: descriptor.Mode, Parameters: len(descriptor.Parameters), Scoped: descriptor.Scope != nil})
	}
	if len(published) != 1 {
		t.Fatalf("methods: %+v", published)
	}
	got := published[0]
	if got.Method != "list" || got.Service != ServiceName || got.Mode != gateway.ModeUnary || got.Parameters != 0 || got.Scoped {
		t.Fatalf("list descriptor: %+v", got)
	}
}

// descriptorView is the part of one descriptor this test asserts.
type descriptorView struct {
	Method     string
	Service    string
	Mode       string
	Parameters int
	Scoped     bool
}
