// The package `exports` gate: Node hides every file a package does not
// declare, so the metadata reader resolves `<specifier>/<subpath>` through the
// map exactly as `createRequire(...).resolve` does (exact key, then the longest
// `*` pattern, then the first available condition).

package appboot

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestResolvePackageSubpath(t *testing.T) {
	pkg := func(exports any) *PluginPackage {
		manifest := map[string]any{"name": "pkg", "version": "1.0.0"}
		if exports != nil {
			manifest["exports"] = exports
		}
		return &PluginPackage{Name: "pkg", Dir: "/pkg", ManifestPath: "/pkg/package.json", Manifest: manifest}
	}
	for _, c := range []struct {
		title   string
		exports any
		subpath string
		want    string
		ok      bool
	}{
		{"no exports map exposes every file", nil, "./locale/fr.json", "locale/fr.json", true},
		{"an exact key", map[string]any{"./icon": "./assets/icon.svg"}, "./icon", "assets/icon.svg", true},
		{"a conditional target", map[string]any{"./icon": map[string]any{
			"import": "./esm/icon.svg", "default": "./icon.svg"}}, "./icon", "icon.svg", true},
		{"the first available condition", map[string]any{"./icon": map[string]any{
			"import": "./esm/icon.svg"}}, "./icon", "esm/icon.svg", true},
		{"a pattern key", map[string]any{"./locale/*.json": "./data/*.json"},
			"./locale/fr.json", "data/fr.json", true},
		{"the longest pattern wins", map[string]any{
			"./*": "./generic/*", "./locale/*.json": "./data/*.json"}, "./locale/fr.json", "data/fr.json", true},
		{"a subpath the map hides", map[string]any{"./icon": "./icon.svg"}, "./locale/en.json", "", false},
		{"a string export maps the root only", "./index.js", ".", "index.js", true},
		{"a string export hides subpaths", "./index.js", "./icon", "", false},
		{"a null target is not exported", map[string]any{"./icon": nil}, "./icon", "", false},
		{"a target escaping the package", map[string]any{"./icon": "../outside.svg"}, "./icon", "", false},
		{"a target in another package", map[string]any{"./icon": "other/icon.svg"}, "./icon", "", false},
		{"a fallback list uses its first valid target", map[string]any{
			"./icon": []any{"other/icon.svg", "./icon.svg"}}, "./icon", "icon.svg", true},
	} {
		got, ok := resolvePackageSubpath(pkg(c.exports), c.subpath)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: %q %v, want %q %v", c.title, got, ok, c.want, c.ok)
		}
	}
}

// TestPluginMetaFollowsAnExportTarget reads a locale resource whose export
// target lives in another directory of the package: the file is read where it
// resolved, and its siblings share that directory.
func TestPluginMetaFollowsAnExportTarget(t *testing.T) {
	f := newMetaFixture(t)
	f.manifest(map[string]any{"./locale/*.json": "./translations/*.json"}, nil)
	f.file(filepath.Join("translations", "en.json"), `{"meta":{"title":"Team"}}`)
	f.file(filepath.Join("translations", "fr.json"), `{"meta":{"title":"Équipe"}}`)
	// A sibling in the authored locale directory is not part of the resolved
	// set, because the export map sends every resource to ./translations.
	f.file(filepath.Join("locale", "de.json"), `{"meta":{"title":"Team"}}`)
	meta := f.packages().MetaOf("localized", "")
	if meta == nil || meta.Error != "" || meta.Title == nil {
		t.Fatalf("meta = %+v", meta)
	}
	if got := meta.Title.Locales; len(got) != 2 || got[0].Text != "Team" || got[1].Language != "fr" || got[1].Text != "Équipe" {
		t.Fatalf("title = %+v", got)
	}
}

// TestPluginMetaReportsAnUnexportedLocale keeps the resource diagnostic inside
// the metadata result.
func TestPluginMetaReportsAnUnexportedLocale(t *testing.T) {
	f := newMetaFixture(t)
	// The map exports the English resource only.
	f.manifest(map[string]any{"./locale/en.json": "./locale/en.json"}, nil)
	f.dictionary("en", map[string]any{"meta": map[string]any{"title": "Team"}})
	f.dictionary("fr", map[string]any{"meta": map[string]any{"title": "Équipe"}})
	meta := f.packages().MetaOf("localized", "")
	if meta == nil || !strings.Contains(meta.Error, "is not exported by its package") {
		t.Fatalf("meta = %+v", meta)
	}
}
