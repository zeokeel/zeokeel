// Port of DSH packages/host/plugin-inventory/tests/inventory.spec.ts (the
// display-metadata cases): metadata is read through the profile's
// `pluginPackages` service from the declaring tree's base, without activating
// the plugin, and is omitted when the package declares none at that address.

package hostplugininventory

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// writeLocalizedPackage writes one package whose `feature` subpath exports its
// locale resources; the package itself must never be executed to read them.
func writeLocalizedPackage(t *testing.T, dir string) {
	t.Helper()
	packageDir := filepath.Join(dir, "node_modules", "local-plugin")
	writeTestFile(t, packageDir, "package.json", map[string]any{
		"name": "local-plugin",
		"exports": map[string]any{
			"./feature":               "./index.js",
			"./feature/locale/*.json": "./locale/*.json",
		},
	})
	writeTestFile(t, packageDir, "index.js", "throw new Error('metadata must not execute the plugin')\n")
	writeTestFile(t, packageDir, "locale/en.json", map[string]any{
		"meta": map[string]any{"title": "Preset plugin", "description": "Preset description"},
	})
	writeTestFile(t, packageDir, "locale/zh.json", map[string]any{
		"meta": map[string]any{"title": "预设插件"},
	})
}

// writeTestFile writes one JSON or text file under a package directory.
func writeTestFile(t *testing.T, dir, rel string, value any) {
	t.Helper()
	target := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	var content []byte
	switch value := value.(type) {
	case string:
		content = []byte(value)
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		content = encoded
	}
	if err := os.WriteFile(target, content, 0o644); err != nil {
		t.Fatal(err)
	}
}

// providePackages provides the profile's package service.
func providePackages(t *testing.T, h *harness, dir string) {
	t.Helper()
	if _, err := h.ctx.Provide(appboot.PluginPackagesKey, appboot.NewPluginPackages(dir, appboot.ProfileOptions{})); err != nil {
		t.Fatal(err)
	}
}

// TestReadsLocalMetadataForADisabledEntry mirrors DSH "reads local metadata
// while the package entry remains disabled".
func TestReadsLocalMetadataForADisabledEntry(t *testing.T) {
	dir := t.TempDir()
	writeLocalizedPackage(t, dir)
	h := newHarnessAt(t, dir)
	providePackages(t, h, dir)
	id := h.row(map[string]any{"name": "local-plugin/feature", "disabled": true})
	entry := h.entry(id)
	if entry == nil {
		t.Fatal("no entry")
	}
	if entry.Enabled || entry.FiberPhase != nil {
		t.Fatalf("entry = %+v", entry)
	}
	if entry.Meta == nil || entry.Meta.Error != "" {
		t.Fatalf("meta = %+v", entry.Meta)
	}
	if entry.Meta.Title == nil || len(entry.Meta.Title.Locales) != 2 ||
		entry.Meta.Title.Locales[0].Language != "en" || entry.Meta.Title.Locales[0].Text != "Preset plugin" ||
		entry.Meta.Title.Locales[1].Language != "zh" || entry.Meta.Title.Locales[1].Text != "预设插件" {
		t.Fatalf("title = %+v", entry.Meta.Title)
	}
	if entry.Meta.Description == nil || len(entry.Meta.Description.Locales) != 1 ||
		entry.Meta.Description.Locales[0].Text != "Preset description" {
		t.Fatalf("description = %+v", entry.Meta.Description)
	}
}

// TestResolvesPresetRowMetadataFromTheProfileBase mirrors DSH "resolves preset
// row metadata from the profile base without loading the plugins".
func TestResolvesPresetRowMetadataFromTheProfileBase(t *testing.T) {
	dir := t.TempDir()
	writeLocalizedPackage(t, dir)
	h := newHarnessAt(t, dir)
	providePackages(t, h, dir)
	// Both rows name the same package; only the address that exports locale
	// resources carries display metadata.
	h.loader.Builtins["local-plugin/feature"] = func() cordis.Plugin { return &quietPlugin{name: "feature"} }
	h.loader.Builtins["local-plugin/private"] = func() cordis.Plugin { return &quietPlugin{name: "private"} }
	mustPlugin(t, h.ctx, session.Plugin{}, nil)
	mustPlugin(t, h.ctx, sessionprojection.Plugin{}, nil)
	mustPlugin(t, h.ctx, &tools.Plugin{}, nil)
	mustPlugin(t, h.ctx, toolregistrynative.Plugin{}, nil)
	mustPlugin(t, h.ctx, &coreagent.Plugin{}, nil)
	mustPlugin(t, h.ctx, &agentpresetregistry.Plugin{}, map[string]any{"default": "local"})
	presets, ok := h.ctx.Get(agentpresetregistry.Key)
	if !ok || presets == nil {
		t.Fatal("no agentPresets service")
	}
	if _, err := presets.Register(h.ctx, agentpresetregistry.PresetDefinition{
		ID: "local",
		Plugins: []any{
			map[string]any{"id": "feature", "name": "local-plugin/feature"},
			map[string]any{"name": "local-plugin/private"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	snapshot := h.service.List()
	if len(snapshot.AgentPresets) != 1 || len(snapshot.AgentPresets[0].Rows) != 2 {
		t.Fatalf("presets = %+v", snapshot.AgentPresets)
	}
	rows := snapshot.AgentPresets[0].Rows
	if rows[0].Meta == nil || rows[0].Meta.Title == nil || rows[0].Meta.Title.Locales[0].Text != "Preset plugin" {
		t.Fatalf("feature row = %+v", rows[0])
	}
	if rows[1].Meta != nil {
		t.Fatalf("private row read metadata it does not export: %+v", rows[1].Meta)
	}
}

// TestOmitsMetadataWithoutThePackageService mirrors DSH's optional lookup: no
// service, no metadata (the client falls back to technical names).
func TestOmitsMetadataWithoutThePackageService(t *testing.T) {
	dir := t.TempDir()
	writeLocalizedPackage(t, dir)
	h := newHarnessAt(t, dir)
	id := h.row(map[string]any{"name": "local-plugin/feature", "disabled": true})
	entry := h.entry(id)
	if entry == nil || entry.Meta != nil {
		t.Fatalf("entry = %+v", entry)
	}
}
