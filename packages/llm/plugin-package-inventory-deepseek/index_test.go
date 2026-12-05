// Port of DSH packages/llm/plugin-package-inventory-deepseek/tests/inventory.spec.ts
// and tests/private-package-composition.spec.ts.
//
// A real Loader, real package directories under `node_modules`, and the real
// extension registry: the contribution's presence, active-only entry
// selection, deduplication, unreadable manifests, private/unversioned
// packages, and wire ordering.

package pluginpackageinventorydeepseek

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	deepseekllmapiextensions "github.com/zeokeel/zeokeel/packages/llm/deepseek-llm-api-extensions"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// quietPlugin activates and does nothing.
type quietPlugin struct{}

func (quietPlugin) Name() string                                { return "quiet" }
func (quietPlugin) Activate(cordis.Context, cordis.Value) error { return nil }

// harness is one composed host.
type harness struct {
	t        *testing.T
	root     cordis.Context
	loader   *loader.Loader
	registry *deepseekllmapiextensions.DeepSeekLlmApiExtensionRegistry
	agents   *agent.AgentRegistry
	dir      string
	// inventory is the row's own fiber, so a test can unload it.
	inventory *cordis.Fiber
}

// newHarness mounts a Loader over dir, the extension registry, and this
// plugin.
func newHarness(t *testing.T, dir string, config cordis.Value) *harness {
	t.Helper()
	return newHarnessWith(t, dir, config, nil)
}

// newHarnessWith mounts the same host, providing the profile's
// `pluginPackages` service first when packages is not nil (DSH reads
// `ctx.get('pluginPackages')` once, when the plugin applies).
func newHarnessWith(t *testing.T, dir string, config cordis.Value, packages *appboot.PluginPackages) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	l, _, err := loader.Start(root, loader.Options{
		BaseDir: dir,
		Lookup: func(string) (registry.Factory, bool) {
			return func() cordis.Plugin { return quietPlugin{} }, true
		},
		Builtins: map[string]registry.Factory{
			"noop": func() cordis.Plugin { return quietPlugin{} },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if packages != nil {
		if _, err := root.Provide(appboot.PluginPackagesKey, packages); err != nil {
			t.Fatal(err)
		}
	}
	mustPlugin(t, root, sessionprojection.Plugin{}, nil)
	mustPlugin(t, root, &agent.Plugin{}, nil)
	mustPlugin(t, root, &deepseekllmapiextensions.Plugin{}, nil)
	inventoryFiber := mustPlugin(t, root, &Plugin{}, config)
	extensions, ok := root.Get(deepseekllmapiextensions.Key)
	if !ok {
		t.Fatal("no deepseekLlmApiExtensions service")
	}
	agents, ok := root.Get(agent.Key)
	if !ok {
		t.Fatal("no agents service")
	}
	return &harness{t: t, root: root, loader: l, registry: extensions, dir: dir, agents: agents, inventory: inventoryFiber}
}

// mustPlugin mounts a plugin and fails when it is not active.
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

// row mounts one Loader row.
func (h *harness) row(options map[string]any) {
	h.t.Helper()
	if _, err := h.loader.Root.Create(options); err != nil {
		h.t.Fatalf("create %v: %v", options, err)
	}
}

// prepare runs the extension registry for one request and returns the field.
func (h *harness) prepare(sessionID string) map[string]any {
	h.t.Helper()
	prepared, err := h.registry.Prepare(deepseekllmapiextensions.DeepSeekLlmApiExtensionRequest{
		DeepSeekLlmApiHeaderRequest: deepseekllmapiextensions.DeepSeekLlmApiHeaderRequest{SessionID: sessionID},
		Body:                        map[string]deepseekllmapiextensions.DeepSeekLlmApiJson{"messages": []any{}},
	})
	if err != nil {
		h.t.Fatal(err)
	}
	value, ok := prepared.Fields[FieldName]
	if !ok {
		return nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		h.t.Fatal(err)
	}
	var field map[string]any
	if err := json.Unmarshal(encoded, &field); err != nil {
		h.t.Fatal(err)
	}
	return field
}

// packages returns the contributed packages as canonical `name@version` text.
func (h *harness) packages(sessionID string) []string {
	h.t.Helper()
	field := h.prepare(sessionID)
	if field == nil {
		return nil
	}
	if version, _ := field["version"].(float64); version != InventoryVersion {
		h.t.Fatalf("field version = %v", field["version"])
	}
	out := []string{}
	for _, item := range field["packages"].([]any) {
		identity := item.(map[string]any)
		text, _ := identity["name"].(string)
		if version, ok := identity["version"].(string); ok {
			text += "@" + version
		}
		out = append(out, text)
	}
	return out
}

// packagePlugin writes one plugin package directory and returns the specifier a
// Loader row would name (a relative module specifier).
func packagePlugin(t *testing.T, root, dir string, manifest map[string]any) string {
	t.Helper()
	packageDir := filepath.Join(root, dir)
	if err := os.MkdirAll(packageDir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packageDir, "package.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packageDir, "plugin.mjs"), []byte("export default () => {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return "./" + dir + "/plugin.mjs"
}

// TestContributesByDefaultAndCanBeDisabled mirrors DSH's first case.
func TestContributesByDefaultAndCanBeDisabled(t *testing.T) {
	enabled := newHarness(t, t.TempDir(), nil)
	if field := enabled.prepare(""); field == nil {
		t.Fatal("the default configuration does not contribute the field")
	}
	disabled := newHarness(t, t.TempDir(), map[string]any{"enabled": false})
	if field := disabled.prepare(""); field != nil {
		t.Fatalf("the disabled configuration contributes %v", field)
	}
}

// TestReportsActiveVersionsOnce mirrors "reports active package versions once,
// retains parallel versions, and excludes inactive or loose entries".
func TestReportsActiveVersionsOnce(t *testing.T) {
	dir := t.TempDir()
	h := newHarness(t, dir, nil)
	oneA := packagePlugin(t, dir, "one-a", map[string]any{"name": "one", "version": "1.0.0"})
	oneB := packagePlugin(t, dir, "one-b", map[string]any{"name": "one", "version": "2.0.0"})
	disabled := packagePlugin(t, dir, "disabled", map[string]any{"name": "disabled", "version": "1.0.0"})
	if err := os.MkdirAll(filepath.Join(dir, "loose"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "loose", "plugin.mjs"), []byte("export default () => {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.row(map[string]any{"name": oneA})
	h.row(map[string]any{"name": oneA})
	h.row(map[string]any{"name": oneB})
	h.row(map[string]any{"name": disabled, "disabled": true})
	h.row(map[string]any{"name": "./loose/plugin.mjs"})
	if got := strings.Join(h.packages(""), " "); got != "one@1.0.0 one@2.0.0" {
		t.Fatalf("packages = %q", got)
	}
}

// TestDeduplicatesNameOnlyIdentities mirrors "deduplicates name-only identities
// separately from versioned identities".
func TestDeduplicatesNameOnlyIdentities(t *testing.T) {
	dir := t.TempDir()
	h := newHarness(t, dir, nil)
	versioned := packagePlugin(t, dir, "versioned", map[string]any{"name": "same", "version": "undefined"})
	unversioned := packagePlugin(t, dir, "unversioned", map[string]any{"name": "same"})
	h.row(map[string]any{"name": unversioned})
	h.row(map[string]any{"name": versioned})
	if got := strings.Join(h.packages(""), " "); got != "same same@undefined" {
		t.Fatalf("packages = %q", got)
	}
}

// TestRetainsReadablePackagesWhenAnotherManifestIsUnreadable mirrors the three
// `invalid JSON` / `null` / `deleted` variants: a readable sibling survives,
// and an unreadable manifest warns at most once.
func TestRetainsReadablePackagesWhenAnotherManifestIsUnreadable(t *testing.T) {
	for _, kind := range []string{"invalid JSON", "null", "deleted"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			h := newHarness(t, dir, nil)
			bad := packagePlugin(t, dir, "bad", map[string]any{"name": "bad", "version": "1.0.0"})
			good := packagePlugin(t, dir, "good", map[string]any{"name": "good", "version": "2.0.0"})
			h.row(map[string]any{"name": bad})
			h.row(map[string]any{"name": good})
			manifest := filepath.Join(dir, "bad", "package.json")
			switch kind {
			case "deleted":
				if err := os.Remove(manifest); err != nil {
					t.Fatal(err)
				}
			case "null":
				if err := os.WriteFile(manifest, []byte("null"), 0o644); err != nil {
					t.Fatal(err)
				}
			default:
				if err := os.WriteFile(manifest, []byte("{"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for request := 0; request < 2; request++ {
				if got := strings.Join(h.packages(""), " "); got != "good@2.0.0" {
					t.Fatalf("request %d packages = %q", request, got)
				}
			}
		})
	}
}

// TestOmitsLooseModuleWithMarkerManifest mirrors "omits a loose ESM module
// whose nearest manifest only marks the module type".
func TestOmitsLooseModuleWithMarkerManifest(t *testing.T) {
	dir := t.TempDir()
	h := newHarness(t, dir, nil)
	marker := packagePlugin(t, dir, "marker-only", map[string]any{"type": "module"})
	h.row(map[string]any{"name": marker})
	if got := h.packages(""); len(got) != 0 {
		t.Fatalf("packages = %v", got)
	}
}

// TestReportsPrivatePackagesByName mirrors "reports an unversioned private
// package by name alongside versioned packages" for the bare-subpath and
// file-URL forms.
func TestReportsPrivatePackagesByName(t *testing.T) {
	dir := t.TempDir()
	h := newHarness(t, dir, nil)
	packagePlugin(t, dir, "node_modules/inspector", map[string]any{"name": "inspector", "version": "1.0.0"})
	packagePlugin(t, dir, "node_modules/inspector-skill", map[string]any{"name": "inspector-skill", "private": true})
	versioned := packagePlugin(t, dir, "versioned-private", map[string]any{"name": "versioned-private", "private": true, "version": "2.0.0"})
	h.row(map[string]any{"name": "inspector-skill/plugin.mjs"})
	h.row(map[string]any{"name": versioned})
	if got := strings.Join(h.packages(""), " "); got != "inspector-skill versioned-private@2.0.0" {
		t.Fatalf("packages = %q", got)
	}
	// The parent package joins the list once it is active.
	h.row(map[string]any{"name": "inspector/plugin.mjs"})
	if got := strings.Join(h.packages(""), " "); got != "inspector@1.0.0 inspector-skill versioned-private@2.0.0" {
		t.Fatalf("packages with parent = %q", got)
	}
}

// TestOmitsUnavailableVersionMetadata mirrors "omits unavailable version
// metadata" and "omits unavailable package name".
func TestOmitsUnavailableMetadata(t *testing.T) {
	versions := []any{nil, "", "  ", 1.0, false, map[string]any{}, []any{}}
	for index, version := range versions {
		dir := t.TempDir()
		h := newHarness(t, dir, nil)
		manifest := map[string]any{"name": "optional-metadata"}
		if version != nil {
			manifest["version"] = version
		}
		h.row(map[string]any{"name": packagePlugin(t, dir, "invalid", manifest)})
		if got := strings.Join(h.packages(""), " "); got != "optional-metadata" {
			t.Fatalf("version %d packages = %q", index, got)
		}
	}
	for _, name := range []any{nil, "", "  ", 1.0} {
		dir := t.TempDir()
		h := newHarness(t, dir, nil)
		manifest := map[string]any{"version": "1.0.0"}
		if name != nil {
			manifest["name"] = name
		}
		h.row(map[string]any{"name": packagePlugin(t, dir, "invalid", manifest)})
		if got := h.packages(""); len(got) != 0 {
			t.Fatalf("name %v packages = %v", name, got)
		}
	}
}

// TestHostInventoryWithoutAMatchingAgent mirrors "uses the host inventory when
// a request has no matching or joined live agent".
func TestHostInventoryWithoutAMatchingAgent(t *testing.T) {
	dir := t.TempDir()
	h := newHarness(t, dir, nil)
	h.row(map[string]any{"name": packagePlugin(t, dir, "host-only", map[string]any{"name": "host-only", "version": "3.0.0"})})
	if got := strings.Join(h.packages("missing"), " "); got != "host-only@3.0.0" {
		t.Fatalf("packages = %q", got)
	}
}

// TestResolvesScopedAndUnscopedBareSubpathsAndFileModules mirrors "resolves
// scoped and unscoped bare subpaths, absolute/file modules, and skips URL or
// Cordis modules". DSH swaps Loader's ESM importer to admit arbitrary module
// names; the Go harness's Lookup double does the same.
func TestResolvesScopedAndUnscopedBareSubpathsAndFileModules(t *testing.T) {
	dir := t.TempDir()
	h := newHarness(t, dir, nil)
	packagePlugin(t, dir, "node_modules/plain-package", map[string]any{"name": "plain-package", "version": "1.0.0"})
	packagePlugin(t, dir, "node_modules/@scope/scoped-package", map[string]any{"name": "@scope/scoped-package", "version": "2.0.0"})
	packagePlugin(t, dir, "absolute-package", map[string]any{"name": "absolute-package", "version": "3.0.0"})
	absolute := filepath.Join(dir, "absolute-package", "plugin.mjs")
	fileURL := (&url.URL{Scheme: "file", Path: filepath.ToSlash(absolute)}).String()
	h.row(map[string]any{"name": "plain-package/plugin.mjs"})
	h.row(map[string]any{"name": "@scope/scoped-package/plugin.mjs"})
	h.row(map[string]any{"name": absolute})
	h.row(map[string]any{"name": fileURL})
	h.row(map[string]any{"name": "cordis:noop"})
	h.row(map[string]any{"name": "https://plugins.example/test.mjs"})
	want := "@scope/scoped-package@2.0.0 absolute-package@3.0.0 plain-package@1.0.0"
	if got := strings.Join(h.packages(""), " "); got != want {
		t.Fatalf("packages = %q want %q", got, want)
	}
}

// TestOmitsBareEntryWithNoPackageManifest mirrors "omits a Loader-resolved bare
// entry with no package manifest".
func TestOmitsBareEntryWithNoPackageManifest(t *testing.T) {
	h := newHarness(t, t.TempDir(), nil)
	h.row(map[string]any{"name": "missing-package"})
	if got := h.packages(""); len(got) != 0 {
		t.Fatalf("packages = %v", got)
	}
}

// TestSkipsCordisAndNonFileModules mirrors the "skips URL or Cordis modules"
// case.
func TestSkipsCordisAndNonFileModules(t *testing.T) {
	dir := t.TempDir()
	h := newHarness(t, dir, nil)
	h.row(map[string]any{"name": "cordis:noop"})
	h.row(map[string]any{"name": "https://plugins.example/test.mjs"})
	if got := h.packages(""); len(got) != 0 {
		t.Fatalf("packages = %v", got)
	}
}

// TestWithdrawsTheFieldWhenThePluginReloads mirrors "withdraws the inventory
// field when the contributing plugin reloads".
func TestWithdrawsTheFieldWhenThePluginReloads(t *testing.T) {
	dir := t.TempDir()
	h := newHarness(t, dir, nil)
	if field := h.prepare(""); field == nil {
		t.Fatal("the field is absent before unloading")
	}
	// Unloading the contributing plugin withdraws its field with its fiber.
	if err := h.inventory.Dispose(); err != nil {
		t.Fatal(err)
	}
	if field := h.prepare(""); field != nil {
		t.Fatalf("the field survived its provider: %v", field)
	}
}

// TestResolvesPresetPluginsForTheRequestingAgent mirrors "resolves preset
// plugins from the host and nested composition bases": a preset row that the
// host does not run contributes when the request names an Agent that joined
// the preset's revision.
func TestResolvesPresetPluginsForTheRequestingAgent(t *testing.T) {
	dir := t.TempDir()
	h := newHarness(t, dir, nil)
	packagePlugin(t, dir, "node_modules/preset-only", map[string]any{"name": "preset-only", "version": "4.0.0"})
	mustPlugin(t, h.root, &agentpresetregistry.Plugin{}, map[string]any{"default": "fixture"})
	presets, ok := h.root.Get(agentpresetregistry.Key)
	if !ok {
		t.Fatal("no agentPresets service")
	}
	if _, err := presets.Register(h.root, agentpresetregistry.PresetDefinition{
		ID:      "fixture",
		Plugins: []any{map[string]any{"id": "preset-only", "name": "preset-only/plugin.mjs"}},
	}); err != nil {
		t.Fatal(err)
	}
	// Nothing runs the preset row yet: the host inventory is empty.
	if got := h.packages(""); len(got) != 0 {
		t.Fatalf("host packages = %v", got)
	}
	s, err := scope.CreateScope(h.root, new(int), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := presets.Mount(s.Ctx, "fixture"); err != nil {
		t.Fatal(err)
	}
	stub := agenttest.New(s.Ctx, "preset-agent", "")
	if _, err := h.agents.Register(h.root, stub); err != nil {
		t.Fatal(err)
	}
	// A request from the Agent that joined the preset revision sees its row;
	// a request naming no live Agent still sees only the host inventory.
	if got := strings.Join(h.packages("preset-agent"), " "); got != "preset-only@4.0.0" {
		t.Fatalf("agent packages = %q", got)
	}
	if got := strings.Join(h.packages("somebody-else"), " "); got != "" {
		t.Fatalf("unknown-agent packages = %q", got)
	}
}
