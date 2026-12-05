// Port of the source-plugin half of DSH
// packages/boot/plugin-manager/tests/manager.spec.ts: a real profile
// directory, root Include, Loader, and PluginManager, with probe plugins for
// rows. The DSH cases that need a package manager (installation, removal,
// updates, registries, version listings) are replaced by cases asserting this
// build's refusals (HANDOFF §7 D6).

package pluginmanager

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
	boothmr "github.com/zeokeel/zeokeel/packages/boot/hmr"
	officialbundles "github.com/zeokeel/zeokeel/packages/util/official-bundles"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/timer"
)

// probe modules the fixture mounts.
const (
	managerModule = "cordis:manager"
	probeModule   = "cordis:probe"
)

type quietPlugin struct{ name string }

func (p *quietPlugin) Name() string                                { return p.name }
func (p *quietPlugin) Activate(cordis.Context, cordis.Value) error { return nil }

// manager fixture state.
type managerFixture struct {
	t       *testing.T
	root    cordis.Context
	profile *appboot.ProfileContext
	loader  *loader.Loader
	manager *PluginManager
	events  *eventLog
}

type eventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *eventLog) add(name string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, name)
}

func (l *eventLog) names() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.events...)
}

// bundle writes one profile bundle package with the given inserted rows.
func writeBundle(t *testing.T, dir, name string, rows []map[string]any, extra map[string]any) {
	t.Helper()
	root := filepath.Join(dir, "node_modules", name)
	mustPath(t, os.MkdirAll(root, 0o755))
	manifest := map[string]any{
		"name": name, "version": "1.0.0",
		"dsh": map[string]any{"bundle": map[string]any{"patch": "./cordis.patch.yml"}},
	}
	for key, value := range extra {
		manifest[key] = value
	}
	data, _ := json.Marshal(manifest)
	mustPath(t, os.WriteFile(filepath.Join(root, "package.json"), data, 0o644))
	insert := make([]any, 0, len(rows))
	for _, row := range rows {
		insert = append(insert, row)
	}
	patch, _ := json.Marshal([]any{map[string]any{"insert": insert}})
	mustPath(t, os.WriteFile(filepath.Join(root, "cordis.patch.yml"), patch, 0o644))
}

// fixtureOptions customises the profile the fixture boots.
type fixtureOptions struct {
	// patch replaces the profile patch file's text.
	patch *string
	// dependencies replaces the profile's dependency map.
	dependencies map[string]any
	// bundles replaces the selected bundle list.
	bundles []string
	// hmr composes the host HMR row (the real service, with the recomposition
	// apps/cli's launcher relies on); without it the profile is startup-only.
	hmr bool
}

// readySignal is a launcher readiness signal that never fires (the fixture
// mounts after startup, as `hmr` requires a `profileContext` launcher to have
// one).
type readySignal struct{}

func (*readySignal) OnReady(func()) func() { return func() {} }

// managerFixture builds a profile with a `core` bundle (that carries plugin
// management) and an `extra` bundle (installed, with one addressable row), then
// mounts the composed rows and the manager.
func newManagerFixture(t *testing.T, options fixtureOptions) *managerFixture {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, "profile")
	bundles := options.bundles
	if bundles == nil {
		bundles = []string{"core", "extra"}
	}
	mustPath(t, os.MkdirAll(dir, 0o755))
	manifest := map[string]any{
		"name": "profile",
		"dsh":  map[string]any{"profile": map[string]any{"bundles": toAnySlice(bundles)}},
	}
	dependencies := options.dependencies
	if dependencies == nil {
		dependencies = map[string]any{"extra": "1.0.0"}
	}
	manifest["dependencies"] = dependencies
	data, _ := json.Marshal(manifest)
	mustPath(t, os.WriteFile(filepath.Join(dir, "package.json"), data, 0o644))
	writeBundle(t, dir, "core", []map[string]any{
		{"id": "manager", "name": managerModule},
		{"id": "group", "group": true, "config": []any{map[string]any{"id": "grouped", "name": probeModule}}},
	}, nil)
	writeBundle(t, dir, "extra", []map[string]any{{"id": "managed", "name": probeModule}}, nil)
	patchPath := filepath.Join(dir, appboot.ProfilePatchFilename)
	text := appboot.ProfilePatchTemplate
	if options.patch != nil {
		text = *options.patch
	}
	mustPath(t, os.WriteFile(patchPath, []byte(text), 0o644))
	mustPath(t, os.WriteFile(filepath.Join(dir, "cordis.yml"), []byte("[]\n"), 0o644))
	// The manager row is protected in DSH through PROTECTED_PLUGINS.
	officialbundles.ProtectedPlugins[managerModule] = true
	t.Cleanup(func() { delete(officialbundles.ProtectedPlugins, managerModule) })
	profile := &appboot.ProfileContext{
		Name: "test", Dir: dir, PatchPath: patchPath, InstallAnchor: filepath.Join(home, "package.json"),
		Cwd: home, Home: home, StartedBundles: []string{"core", "extra"}, OverlayPaths: []string{},
		Options: appboot.ProfileOptions{Bundles: fstest.MapFS{}},
	}
	events := &eventLog{}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, name := range []string{"plugin-manager/changed", "plugin-manager/operation"} {
		event := name
		if _, err := root.On(event, func([]cordis.Value) cordis.EventResult {
			events.add(event)
			return cordis.Continue()
		}); err != nil {
			t.Fatal(err)
		}
	}
	mustPath(t, func() error {
		_, err := root.Provide(appboot.ProfileContextKey, profile)
		return err
	}())
	l, _, err := loader.Start(root, loader.Options{
		BaseDir: home,
		Builtins: map[string]registry.Factory{
			"manager": func() cordis.Plugin { return &quietPlugin{name: "manager"} },
			"probe":   func() cordis.Plugin { return &quietPlugin{name: "probe"} },
		},
	})
	mustPath(t, err)
	if options.hmr {
		if _, err := root.Provide(cmdline.AppReadyKey, cmdline.AppReady(&readySignal{})); err != nil {
			t.Fatal(err)
		}
		if _, err := root.Plugin(timer.Plugin{}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := root.Plugin(&boothmr.Plugin{}, nil); err != nil {
			t.Fatalf("hmr: %v", err)
		}
	}
	fiber, err := root.Plugin(&Plugin{}, nil)
	if err != nil || fiber.State() != cordis.Active {
		t.Fatalf("plugin-manager: %v", err)
	}
	patches, err := appboot.ReadProfilePatches(binName, profile, nil)
	mustPath(t, err)
	if _, err := appboot.MountRootInclude(l, filepath.Join(dir, "cordis.yml"), patches); err != nil {
		t.Fatalf("mount: %v", err)
	}
	root.WhenIdle()
	manager, _ := root.Get(Key)
	return &managerFixture{t: t, root: root, profile: profile, loader: l, manager: manager, events: events}
}

func toAnySlice(values []string) []any {
	out := make([]any, len(values))
	for index, value := range values {
		out[index] = value
	}
	return out
}

// findPlugin returns the listed row with the given entry id.
func findPlugin(t *testing.T, rows []PluginInfo, id string) *PluginInfo {
	t.Helper()
	for index := range rows {
		if rows[index].EntryID == id {
			return &rows[index]
		}
	}
	return nil
}

// findBundle returns the listed bundle with the given name.
func findBundle(t *testing.T, rows []BundleInfo, name string) *BundleInfo {
	t.Helper()
	for index := range rows {
		if rows[index].Name == name {
			return &rows[index]
		}
	}
	return nil
}

func TestListPluginsAddressesComposedRowsAndVersionsBundles(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	plugins, err := f.manager.ListPlugins()
	if err != nil {
		t.Fatal(err)
	}
	managed := findPlugin(t, plugins, "include:managed")
	if managed == nil || managed.PatchID == nil || *managed.PatchID != "managed" || !managed.Enabled {
		t.Fatalf("managed row: %+v", managed)
	}
	if managed.FiberPhase == nil || *managed.FiberPhase != "active" {
		t.Fatalf("managed fiberPhase = %v", managed.FiberPhase)
	}
	managerRow := findPlugin(t, plugins, "include:manager")
	if managerRow == nil || managerRow.ReadOnlyReason == nil || *managerRow.ReadOnlyReason != ReadOnlyManagementRequired {
		t.Fatalf("manager row: %+v", managerRow)
	}
	bundles, err := f.manager.ListBundles()
	if err != nil {
		t.Fatal(err)
	}
	core := findBundle(t, bundles, "core")
	if core == nil {
		t.Fatal("no core bundle")
	}
	if core.Enabled != true || core.Installed || core.Official || core.Optional || core.Removable ||
		core.Availability != AvailabilityProfile || core.Version != "1.0.0" {
		t.Fatalf("core: %+v", core)
	}
	if core.ReadOnlyReason == nil || *core.ReadOnlyReason != ReadOnlyManagementRequired {
		t.Fatalf("core readOnlyReason: %v", core.ReadOnlyReason)
	}
	if len(core.Rows) != 2 || core.Rows[0].RowID != "manager" || core.Rows[0].ModuleName != managerModule {
		t.Fatalf("core rows: %+v", core.Rows)
	}
	if core.Rows[0].EntryID == nil || *core.Rows[0].EntryID != "include:manager" {
		t.Fatalf("core row entry: %v", core.Rows[0].EntryID)
	}
	if len(core.Overrides) != 0 {
		t.Fatalf("core overrides: %v", core.Overrides)
	}
	extra := findBundle(t, bundles, "extra")
	if extra == nil || !extra.Installed || !extra.Removable || extra.Source != "extra@1.0.0" {
		t.Fatalf("extra: %+v", extra)
	}
	if len(extra.Rows) != 1 || extra.Rows[0].RowID != "managed" || extra.Rows[0].ModuleName != probeModule {
		t.Fatalf("extra rows: %+v", extra.Rows)
	}
	if extra.Rows[0].EntryID == nil || *extra.Rows[0].EntryID != "include:managed" {
		t.Fatalf("extra row entry: %v", extra.Rows[0].EntryID)
	}
	if extra.Update != "" {
		t.Fatalf("extra update = %q, want none", extra.Update)
	}
}

func TestListBundlesReportsRowsOverridesAndListedByDefault(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	// A third package declares an anonymous row, a duplicate row and an
	// override of a built-in row.
	writeBundle(t, f.profile.Dir, "described", nil, map[string]any{"description": "Describes itself."})
	dir := filepath.Join(f.profile.Dir, "node_modules", "described")
	patch := []any{
		map[string]any{"insert": []any{
			map[string]any{"id": "described-row", "name": probeModule},
			map[string]any{"name": probeModule},
		}},
		map[string]any{"id": "managed", "disabled": true},
		map[string]any{"id": "described-row", "config": map[string]any{}},
	}
	body, _ := json.Marshal(patch)
	mustPath(t, os.WriteFile(filepath.Join(dir, appboot.ProfilePatchFilename), body, 0o644))
	manifest := map[string]any{"name": "described", "version": "2.0.0", "description": "Describes itself.",
		"dsh": map[string]any{"bundle": map[string]any{"patch": "./cordis.patch.yml", "listedByDefault": false}}}
	data, _ := json.Marshal(manifest)
	mustPath(t, os.WriteFile(filepath.Join(dir, "package.json"), data, 0o644))
	profileManifest, err := appboot.ReadProfileManifest(binName, f.profile.Dir)
	mustPath(t, err)
	profileManifest["dependencies"] = map[string]any{"extra": "1.0.0", "described": "2.0.0"}
	mustPath(t, saveManifest(f.profile.Dir, profileManifest))

	bundles, err := f.manager.ListBundles()
	mustPath(t, err)
	described := findBundle(t, bundles, "described")
	if described == nil {
		t.Fatal("no described bundle")
	}
	if described.Version != "2.0.0" || described.Description != "Describes itself." || described.Source != "described@2.0.0" {
		t.Fatalf("described: %+v", described)
	}
	if described.ListedByDefault == nil || *described.ListedByDefault {
		t.Fatalf("listedByDefault: %v", described.ListedByDefault)
	}
	if len(described.Rows) != 1 || described.Rows[0].RowID != "described-row" {
		t.Fatalf("rows: %+v", described.Rows)
	}
	if len(described.Overrides) != 1 || described.Overrides[0] != "managed" {
		t.Fatalf("overrides: %v", described.Overrides)
	}
	// An invalid declaration is a metadata diagnostic DSH reports through
	// `meta.error`; this build has no local metadata reader (PARITY.md), so
	// the listing keeps the layer and drops the diagnostic rather than
	// failing it.
	manifest["dsh"] = map[string]any{"bundle": map[string]any{"patch": "./cordis.patch.yml", "listedByDefault": "hidden"}}
	data, _ = json.Marshal(manifest)
	mustPath(t, os.WriteFile(filepath.Join(dir, "package.json"), data, 0o644))
	bundles, err = f.manager.ListBundles()
	mustPath(t, err)
	invalid := findBundle(t, bundles, "described")
	if invalid == nil || invalid.ListedByDefault != nil || invalid.Error != nil {
		t.Fatalf("invalid declaration: %+v", invalid)
	}
}

// A startup-only profile has no `hmr` row, so DSH saves the toggle and reports
// the restart it needs (`application: restart-required`, `no-hmr`).
func TestSetPluginEnabledSavesWithoutApplyingInAStartupOnlyProfile(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	plugins, err := f.manager.ListPlugins()
	mustPath(t, err)
	managed := findPlugin(t, plugins, "include:managed")
	if managed == nil {
		t.Fatal("no managed row")
	}
	result, err := f.manager.SetPluginEnabled(managed.EntryID, false)
	mustPath(t, err)
	if !result.Changed || result.Application != ApplicationRestartRequired || result.RestartReason != RestartReasonNoHMR {
		t.Fatalf("result: %+v", result)
	}
	if result.Stage != StageEnable || result.Target != managed.EntryID || result.Enabled == nil || *result.Enabled {
		t.Fatalf("result: %+v", result)
	}
	// The change is saved, and the running entry is untouched until restart.
	body, err := os.ReadFile(f.profile.PatchPath)
	mustPath(t, err)
	if !contains(string(body), "id: managed") {
		t.Fatalf("patch:\n%s", body)
	}
	plugins, err = f.manager.ListPlugins()
	mustPath(t, err)
	if row := findPlugin(t, plugins, managed.EntryID); row == nil || !row.Enabled {
		t.Fatalf("row after toggle: %+v", row)
	}
	// Saving the same value again changes nothing.
	result, err = f.manager.SetPluginEnabled(managed.EntryID, false)
	mustPath(t, err)
	if result.Changed || result.Application != ApplicationRestartRequired {
		t.Fatalf("second toggle: %+v", result)
	}
	if names := f.events.names(); len(names) < 4 {
		t.Fatalf("events: %v", names)
	}
}

// With the host `hmr` row composed (as every launcher profile composes it) the
// saved toggle applies live: the row stops and starts in the running tree, the
// result reports `applied`, and no restart reason survives. Go-only at this
// layer (DSH's case needs a module cache); the recomposition itself is
// app-boot's, exercised by packages/boot/hmr's real-profile case.
func TestSetPluginEnabledAppliesWithoutARestartWithTheHostRecomposer(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{hmr: true})
	plugins, err := f.manager.ListPlugins()
	mustPath(t, err)
	managed := findPlugin(t, plugins, "include:managed")
	if managed == nil || !managed.Enabled || managed.FiberPhase == nil || *managed.FiberPhase != "active" {
		t.Fatalf("no active managed row: %+v", managed)
	}
	live := func() *loader.Entry {
		for _, entry := range f.loader.Entries() {
			if entry.ID() == managed.EntryID {
				return entry
			}
		}
		return nil
	}
	if entry := live(); entry == nil || entry.Disabled() {
		t.Fatalf("row before toggle: %+v", entry)
	}

	result, err := f.manager.SetPluginEnabled(managed.EntryID, false)
	mustPath(t, err)
	if !result.Changed || result.Application != ApplicationApplied || result.RestartReason != "" {
		t.Fatalf("disable: %+v", result)
	}
	// The saved patch applied to the running tree: the row is gone without a
	// restart, and the listing reads the live state, not the saved one.
	if entry := live(); entry == nil || !entry.Disabled() {
		t.Fatalf("row after disable: %+v", entry)
	}
	plugins, err = f.manager.ListPlugins()
	mustPath(t, err)
	if row := findPlugin(t, plugins, managed.EntryID); row == nil || row.Enabled || (row.FiberPhase != nil && *row.FiberPhase == "active") {
		t.Fatalf("listing after disable: %+v", row)
	}

	result, err = f.manager.SetPluginEnabled(managed.EntryID, true)
	mustPath(t, err)
	if !result.Changed || result.Application != ApplicationApplied || result.RestartReason != "" {
		t.Fatalf("enable: %+v", result)
	}
	entry := live()
	if entry == nil || entry.Disabled() {
		t.Fatalf("row after enable: %+v", entry)
	}
	if fiber := entry.Fiber(); fiber == nil || fiber.State() != cordis.Active {
		t.Fatalf("row after enable has no active fiber: %+v", entry)
	}
	plugins, err = f.manager.ListPlugins()
	mustPath(t, err)
	if row := findPlugin(t, plugins, managed.EntryID); row == nil || !row.Enabled || row.FiberPhase == nil || *row.FiberPhase != "active" {
		t.Fatalf("listing after enable: %+v", row)
	}
}

func TestSetPluginEnabledRefusesManagementRowsAndUnknownEntries(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	result, err := f.manager.SetPluginEnabled("include:manager", false)
	mustPath(t, err)
	if result.Application != ApplicationFailed || result.Error == nil || result.Error.Code != CodeManagementRequired {
		t.Fatalf("management row: %+v", result)
	}
	result, err = f.manager.SetPluginEnabled("missing", true)
	mustPath(t, err)
	if result.Application != ApplicationFailed || result.Error == nil || result.Error.Code != CodeUnknownPlugin {
		t.Fatalf("unknown entry: %+v", result)
	}
}

func TestSetBundleEnabledRetainsDependencies(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	result, err := f.manager.SetBundleEnabled("extra", false)
	mustPath(t, err)
	if !result.Changed || result.Application != ApplicationRestartRequired {
		t.Fatalf("result: %+v", result)
	}
	manifest, err := appboot.ReadProfileManifest(binName, f.profile.Dir)
	mustPath(t, err)
	if got := manifest.Bundles(); len(got) != 1 || got[0] != "core" {
		t.Fatalf("bundles: %v", got)
	}
	dependencies, _ := manifest["dependencies"].(map[string]any)
	if dependencies["extra"] != "1.0.0" {
		t.Fatalf("dependencies: %v", manifest["dependencies"])
	}
	result, err = f.manager.SetBundleEnabled("extra", false)
	mustPath(t, err)
	if result.Changed {
		t.Fatalf("second deselect: %+v", result)
	}
	result, err = f.manager.SetBundleEnabled("extra", true)
	mustPath(t, err)
	if !result.Changed {
		t.Fatalf("reselect: %+v", result)
	}
	manifest, err = appboot.ReadProfileManifest(binName, f.profile.Dir)
	mustPath(t, err)
	if got := manifest.Bundles(); len(got) != 2 || got[0] != "core" || got[1] != "extra" {
		t.Fatalf("bundles: %v", got)
	}
	// A name no bundle directory answers to fails with the resolver's own
	// diagnostic.
	result, err = f.manager.SetBundleEnabled("unknown", true)
	mustPath(t, err)
	if result.Application != ApplicationFailed || result.Error == nil || result.Error.Code != CodeOperationError || result.Error.Diagnostic == "" {
		t.Fatalf("unknown bundle: %+v", result)
	}
}

func TestSetBundleEnabledRefusesDeselectingPluginManagement(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	result, err := f.manager.SetBundleEnabled("core", false)
	mustPath(t, err)
	if result.Application != ApplicationFailed || result.Error == nil || result.Error.Code != CodeManagementRequired {
		t.Fatalf("core: %+v", result)
	}
}

func TestUnsupportedPackageOperationsKeepDSHFailureShapes(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	install, err := f.manager.InstallBundle("@acme/plugin", &InstallBundleOptions{Enabled: ptr(false)})
	mustPath(t, err)
	if install.Application != ApplicationFailed || install.Stage != StageInstall || install.Target != "@acme/plugin" {
		t.Fatalf("install: %+v", install)
	}
	if install.Error == nil || install.Error.Code != CodeOperationError || install.Error.Diagnostic != UnsupportedText {
		t.Fatalf("install error: %+v", install.Error)
	}
	if install.Enabled == nil || *install.Enabled {
		t.Fatalf("install enabled: %v", install.Enabled)
	}
	remove, err := f.manager.RemoveBundle("extra")
	mustPath(t, err)
	if remove.Application != ApplicationFailed || remove.Stage != StageRemove || remove.Error == nil || remove.Error.Code != CodeOperationError {
		t.Fatalf("remove: %+v", remove)
	}
	update, err := f.manager.UpdateBundle("extra", "2.0.0", nil)
	mustPath(t, err)
	if update.Step != "check" || update.To != "2.0.0" || update.Result.Application != ApplicationFailed {
		t.Fatalf("update: %+v", update)
	}
	inspection, err := f.manager.Inspect("@acme/plugin", nil)
	mustPath(t, err)
	if inspection.Status != InspectionRefused || inspection.Problem != ProblemUnknown || inspection.Reason != UnsupportedText {
		t.Fatalf("inspect: %+v", inspection)
	}
	// `extra` is a profile dependency whose saved range is its own name's, so
	// DSH would ask the registry; this build asks nothing and refuses.
	versions, err := f.manager.ListVersions("extra", nil)
	mustPath(t, err)
	if versions.Status != InspectionRefused || versions.Problem != ProblemUnknown || versions.Attempts == nil {
		t.Fatalf("versions: %+v", versions)
	}
	// A name that is not a third-party package installed in this profile is
	// DSH's own `not-updatable` refusal.
	versions, err = f.manager.ListVersions("absent", nil)
	mustPath(t, err)
	if versions.Status != InspectionRefused || versions.Problem != ProblemNotUpdatable ||
		versions.Reason != "absent is not a third-party package installed in this profile" ||
		versions.Attempts == nil || len(versions.Attempts) != 0 {
		t.Fatalf("absent versions: %+v", versions)
	}
	waiting, err := f.manager.WaitForInstall("request")
	mustPath(t, err)
	if waiting != nil {
		t.Fatalf("waitForInstall = %+v, want null", waiting)
	}
	cancellation, err := f.manager.CancelInstall("request")
	mustPath(t, err)
	if cancellation.Status != CancellationNotRunning {
		t.Fatalf("cancelInstall: %+v", cancellation)
	}
	// A version exemption is not a package operation: it saves the exact grant
	// this startup-only profile applies on its next start.
	exemption, err := f.manager.SetVersionExemption("plugin@1.0.0", appboot.DshRuntimeVersion, true, true)
	mustPath(t, err)
	if exemption.Application != ApplicationRestartRequired || !exemption.Changed || exemption.Error != nil {
		t.Fatalf("setVersionExemption: %+v", exemption)
	}
	// An installed bundle with no `meta.detail` and no README has no document.
	if detail, err := f.manager.ReadBundleDetail("core", "en", nil); err != nil {
		t.Fatalf("readBundleDetail: %v", err)
	} else if detail.Status != "none" {
		t.Fatalf("readBundleDetail = %+v, want none", detail)
	}
	if _, err := f.manager.ReadBundleDetail("absent-bundle", "en", nil); err == nil {
		t.Fatal("readBundleDetail accepted an unknown bundle")
	} else if remote := remoteErrorCode(err); remote != "plugin-manager/unknown-bundle" {
		t.Fatalf("readBundleDetail error: %v", err)
	}
}

func TestRegistriesReportsConfiguredRegistriesAndNoResolvedOne(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	f.manager.options.Registry = "https://Registry.Example.com"
	f.manager.options.FallbackRegistries = []string{"https://registry.npmmirror.com"}
	registries, err := f.manager.Registries()
	mustPath(t, err)
	if registries.Registry == nil || *registries.Registry != "https://registry.example.com/" {
		t.Fatalf("registry: %v", registries.Registry)
	}
	if len(registries.FallbackRegistries) != 1 || registries.FallbackRegistries[0] != "https://registry.npmmirror.com/" {
		t.Fatalf("fallbacks: %v", registries.FallbackRegistries)
	}
	if registries.Resolved != nil {
		t.Fatalf("resolved: %v", registries.Resolved)
	}
}

func TestListVersionExemptionsReadsTheProfileFile(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	empty, err := f.manager.ListVersionExemptions()
	mustPath(t, err)
	if len(empty.Exemptions) != 0 || len(empty.Warnings) != 0 {
		t.Fatalf("empty: %+v", empty)
	}
	body := `{"@acme/plugin@1.0.0":["0.2.3-alpha.3"],"bad key":["x"],"@acme/other@1.0.0":"nope"}`
	mustPath(t, os.WriteFile(filepath.Join(f.profile.Dir, compatibilityFilename), []byte(body), 0o644))
	read, err := f.manager.ListVersionExemptions()
	mustPath(t, err)
	if len(read.Exemptions) != 1 || len(read.Exemptions["@acme/plugin@1.0.0"]) != 1 {
		t.Fatalf("exemptions: %+v", read.Exemptions)
	}
	if len(read.Warnings) != 2 {
		t.Fatalf("warnings: %v", read.Warnings)
	}
}

func TestChangeAnnouncesOperationDiagnostics(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	plugins, err := f.manager.ListPlugins()
	mustPath(t, err)
	managed := findPlugin(t, plugins, "include:managed")
	if managed == nil {
		t.Fatal("no managed row")
	}
	if _, err := f.manager.SetPluginEnabled(managed.EntryID, false); err != nil {
		t.Fatal(err)
	}
	names := f.events.names()
	var changes, operations int
	for _, name := range names {
		switch name {
		case "plugin-manager/changed":
			changes++
		case "plugin-manager/operation":
			operations++
		}
	}
	// DSH announces the started and settled records plus the change event.
	if changes != 1 || operations != 2 {
		t.Fatalf("events: %v", names)
	}
}

// remoteErrorCode is the code of a Remote error anywhere in err's chain.
func remoteErrorCode(err error) string {
	if remote := gateway.RemoteErrorOf(err); remote != nil {
		return remote.Code
	}
	return ""
}
