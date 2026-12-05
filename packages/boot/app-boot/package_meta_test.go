// Port of DSH packages/boot/app-boot/tests/package-meta.spec.ts (selected
// cases): plugin locale display metadata resolves independently of entry
// execution, and package display fields are read only for a package-root
// specifier.

package appboot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	pm "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

// metaFixture writes one package under `<root>/node_modules/localized`.
type metaFixture struct {
	t    *testing.T
	root string
	dir  string
}

func newMetaFixture(t *testing.T) *metaFixture {
	t.Helper()
	root := t.TempDir()
	f := &metaFixture{t: t, root: root, dir: filepath.Join(root, "node_modules", "localized")}
	f.manifest(map[string]any{"./locale/*.json": "./locale/*.json"}, map[string]any{
		"name": "localized", "type": "module", "description": "Not local display text.",
	})
	// Metadata must never execute the plugin.
	f.file("index.js", "throw new Error('metadata must not execute the plugin')\n")
	return f
}

func (f *metaFixture) file(rel, content string) {
	f.t.Helper()
	target := filepath.Join(f.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *metaFixture) manifest(exports map[string]any, extra map[string]any) {
	f.t.Helper()
	value := map[string]any{"exports": exports}
	for key, item := range extra {
		value[key] = item
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		f.t.Fatal(err)
	}
	f.file("package.json", string(encoded))
}

func (f *metaFixture) dictionary(language string, contents any) {
	f.t.Helper()
	encoded, err := json.Marshal(contents)
	if err != nil {
		f.t.Fatal(err)
	}
	f.file(filepath.Join("locale", language+".json"), string(encoded))
}

func (f *metaFixture) packages() *PluginPackages {
	f.t.Helper()
	return NewPluginPackages(f.root, ProfileOptions{})
}

func TestPluginMetaOmitsAbsentResourcesAndFields(t *testing.T) {
	f := newMetaFixture(t)
	packages := f.packages()
	// The fixture does not export `./package.json`, so its manifest text is not
	// readable display metadata: nothing is listed.
	if meta := packages.MetaOf("localized", ""); meta != nil {
		t.Fatalf("absent metadata = %+v", meta)
	}
	if meta := packages.MetaOf("absent", ""); meta != nil {
		t.Fatalf("absent package = %+v", meta)
	}
	if meta := packages.MetaOf("fs", ""); meta != nil {
		t.Fatalf("builtin package = %+v", meta)
	}
	if meta := packages.MetaOf("./local.js", ""); meta != nil {
		t.Fatalf("relative specifier = %+v", meta)
	}
	f.dictionary("en", map[string]any{"other": map[string]any{"title": "Not metadata"}})
	if meta := packages.MetaOf("localized", ""); meta != nil {
		t.Fatalf("non-meta content = %+v", meta)
	}
	f.dictionary("en", map[string]any{"meta": map[string]any{}})
	if meta := packages.MetaOf("localized", ""); meta != nil {
		t.Fatalf("empty meta = %+v", meta)
	}
}

func TestPluginMetaReadsTranslationsAndIgnoresOtherLocaleContent(t *testing.T) {
	f := newMetaFixture(t)
	f.dictionary("en", map[string]any{"meta": map[string]any{"title": "Team", "description": "Work together"}})
	f.dictionary("zh", map[string]any{"meta": map[string]any{"title": "团队"}})
	f.dictionary("pt-BR", map[string]any{"meta": map[string]any{"description": "Trabalhar juntos"}})
	f.file(filepath.Join("locale", "ignored.txt"), "not JSON")
	meta := f.packages().MetaOf("localized", "")
	if meta == nil || meta.Error != "" {
		t.Fatalf("meta = %+v", meta)
	}
	wantTitle := []pm.LocaleText{{Language: "en", Text: "Team"}, {Language: "zh", Text: "团队"}}
	wantDescription := []pm.LocaleText{{Language: "en", Text: "Work together"}, {Language: "pt-br", Text: "Trabalhar juntos"}}
	if meta.Title == nil || !equalLocales(meta.Title.Locales, wantTitle) {
		t.Fatalf("title = %+v", meta.Title)
	}
	if meta.Description == nil || !equalLocales(meta.Description.Locales, wantDescription) {
		t.Fatalf("description = %+v", meta.Description)
	}
}

func TestPluginMetaFallsBackToTheManifestAndModuleName(t *testing.T) {
	f := newMetaFixture(t)
	f.dictionary("en", map[string]any{"meta": map[string]any{"description": "About it"}})
	meta := f.packages().MetaOf("localized", "")
	if meta == nil || meta.Title != nil {
		t.Fatalf("description-only meta = %+v", meta)
	}
	if meta.Description == nil || !equalLocales(meta.Description.Locales, []pm.LocaleText{{Language: "en", Text: "About it"}}) {
		t.Fatalf("description = %+v", meta.Description)
	}
	f.dictionary("zh", map[string]any{"meta": map[string]any{"title": "标题"}})
	meta = f.packages().MetaOf("localized", "")
	if meta == nil || meta.Title == nil {
		t.Fatalf("translated meta = %+v", meta)
	}
	// The English fallback of a translated title without an English value is
	// the module name.
	want := []pm.LocaleText{{Language: "en", Text: "localized"}, {Language: "zh", Text: "标题"}}
	if !equalLocales(meta.Title.Locales, want) {
		t.Fatalf("title = %+v", meta.Title)
	}
}

func TestPluginMetaNeverReadsTheManifestForASubpathSpecifier(t *testing.T) {
	f := newMetaFixture(t)
	f.manifest(map[string]any{"./search/locale/*.json": "./locale/*.json", "./icon": "./missing.svg"}, map[string]any{
		"name": "localized", "type": "module", "description": "Plain bundle",
	})
	f.dictionary("en", map[string]any{"meta": map[string]any{"title": "Search"}})
	meta := f.packages().MetaOf("localized/search", "")
	if meta == nil || meta.Title == nil {
		t.Fatalf("subpath meta = %+v", meta)
	}
	if meta.Description != nil || meta.Icon != "" {
		t.Fatalf("subpath meta must not read the manifest: %+v", meta)
	}
}

func TestPluginMetaReadsAConfiguredIconInsideItsPackage(t *testing.T) {
	f := newMetaFixture(t)
	f.dictionary("en", map[string]any{"meta": map[string]any{"title": "Team"}})
	f.file("icon.svg", "<svg xmlns='http://www.w3.org/2000/svg'/>")
	f.manifest(map[string]any{"./icon": "./icon.svg"}, map[string]any{
		"name": "localized", "type": "module", "icon": "icon.svg",
	})
	meta := f.packages().MetaOf("localized", "")
	if meta == nil || meta.Error != "" {
		t.Fatalf("meta = %+v", meta)
	}
	if len(meta.Icon) < len("data:image/svg+xml;base64,") || meta.Icon[:len("data:image/svg+xml;base64,")] != "data:image/svg+xml;base64," {
		t.Fatalf("icon = %q", meta.Icon)
	}
}

func TestPluginMetaReportsAnIconThatEscapesItsPackage(t *testing.T) {
	f := newMetaFixture(t)
	f.dictionary("en", map[string]any{"meta": map[string]any{"title": "Team"}})
	f.manifest(map[string]any{"./package.json": "./package.json", "./locale/*.json": "./locale/*.json"}, map[string]any{
		"name": "localized", "type": "module", "icon": "../outside.svg",
	})
	meta := f.packages().MetaOf("localized", "")
	if meta == nil || meta.Error == "" {
		t.Fatalf("meta = %+v", meta)
	}
	// The display text survives the icon diagnostic.
	if meta.Title == nil || !equalLocales(meta.Title.Locales, []pm.LocaleText{{Language: "en", Text: "Team"}}) {
		t.Fatalf("title = %+v", meta.Title)
	}
	if !contains(meta.Error, "icon must remain inside its manifest directory") {
		t.Fatalf("error = %q", meta.Error)
	}
}

func TestPluginMetaRejectsAMalformedLocaleName(t *testing.T) {
	f := newMetaFixture(t)
	f.dictionary("en", map[string]any{"meta": map[string]any{"title": "Team"}})
	f.file(filepath.Join("locale", "not a language.json"), "{}")
	meta := f.packages().MetaOf("localized", "")
	if meta == nil || !contains(meta.Error, "must use a language id as its filename") {
		t.Fatalf("meta = %+v", meta)
	}
}

// equalLocales compares two translation lists.
func equalLocales(got, want []pm.LocaleText) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// contains reports a substring.
func contains(value, substring string) bool {
	return len(substring) == 0 || len(value) >= len(substring) && indexOf(value, substring) >= 0
}

// indexOf reports the first index of substring.
func indexOf(value, substring string) int {
	for i := 0; i+len(substring) <= len(value); i++ {
		if value[i:i+len(substring)] == substring {
			return i
		}
	}
	return -1
}
