// Port of the `pluginPackages` half of DSH
// packages/llm/plugin-package-inventory-deepseek/tests/inventory.spec.ts: when
// the profile supplies the package service, its lookup is the only one — the
// package a bundle selects wins over a copy hoisted in the profile, and a
// package the service cannot find is omitted with a warning instead of being
// read from `node_modules` (PARITY.md).

package pluginpackageinventorydeepseek

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
)

// writePackage writes one copy of a package at dir.
func writePackage(t *testing.T, dir, name, version string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := map[string]any{"name": name, "version": version, "main": "index.js"}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "package.json"), encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte("module.exports = {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// identityFor mounts one row and returns the contribution's packages.
func identityFor(t *testing.T, dir string, packages *appboot.PluginPackages, row string) []map[string]any {
	t.Helper()
	h := newHarnessWith(t, dir, nil, packages)
	h.row(map[string]any{"id": "row", "name": row})
	field := h.prepare("")
	if field == nil {
		return nil
	}
	list, _ := field["packages"].([]any)
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		entry, _ := item.(map[string]any)
		out = append(out, entry)
	}
	return out
}

func TestResolvesThePackageABundleSelectsThroughTheService(t *testing.T) {
	dir := t.TempDir()
	// The profile hoists one copy; the installation ships another that the
	// bundle declares and selects.
	writePackage(t, filepath.Join(dir, "node_modules", "bundled-plugin"), "bundled-plugin", "2.0.0")
	install := filepath.Join(dir, "install", "node_modules")
	writePackage(t, filepath.Join(install, "bundled-plugin"), "bundled-plugin", "1.5.0")
	writePackage(t, filepath.Join(install, "base"), "base", "1.0.0")

	// Without the service the filesystem lookup finds the hoisted copy.
	without := identityFor(t, dir, nil, "bundled-plugin")
	if len(without) != 1 || without[0]["version"] != "2.0.0" {
		t.Fatalf("without the service: %+v", without)
	}

	packages := appboot.NewPluginPackages(dir, appboot.ProfileOptions{})
	packages.SelectBundle(appboot.PluginPackageSelection{
		Bundle: "base", Dir: filepath.Join(install, "base"), Packages: []string{"bundled-plugin"},
	})
	with := identityFor(t, dir, packages, "bundled-plugin")
	if len(with) != 1 || with[0]["version"] != "1.5.0" {
		t.Fatalf("with the service: %+v", with)
	}
}

func TestOmitsAPackageTheServiceCannotResolve(t *testing.T) {
	dir := t.TempDir()
	install := filepath.Join(dir, "install", "node_modules")
	writePackage(t, filepath.Join(install, "only-selected"), "only-selected", "3.0.0")
	writePackage(t, filepath.Join(install, "base"), "base", "1.0.0")

	// The service is present, so the filesystem fallback no longer applies: a
	// package no anchor and no selection resolves is omitted, as DSH's
	// service-only lookup omits it.
	packages := appboot.NewPluginPackages(dir, appboot.ProfileOptions{})
	if got := identityFor(t, dir, packages, "only-selected"); len(got) != 0 {
		t.Fatalf("unresolvable package reported: %+v", got)
	}

	// The same package resolves once the bundle selects it.
	packages = appboot.NewPluginPackages(dir, appboot.ProfileOptions{})
	packages.SelectBundle(appboot.PluginPackageSelection{
		Bundle: "base", Dir: filepath.Join(install, "base"), Packages: []string{"only-selected"},
	})
	if got := identityFor(t, dir, packages, "only-selected"); len(got) != 1 || got[0]["version"] != "3.0.0" {
		t.Fatalf("selected package: %+v", got)
	}
}
