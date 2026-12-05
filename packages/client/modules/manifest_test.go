// Host-relevant cases of DSH packages/client/modules/tests/entries.client.spec.ts
// and loader.client.spec.ts for the shared manifest parser
// (src/client/manifest.ts); the module-table behaviour is browser code.

package modules

import (
	"strings"
	"testing"
)

func TestExactPackageSpecifierAndClientSuffix(t *testing.T) {
	for in, want := range map[string]string{
		"@scope/name": "@scope/name", "plain": "plain", "@scope/name/sub": "", "plain/sub": "",
		"cordis:include": "", "@scope": "", "@/x": "@/x", "@scope/": "", "": "", "node:path": "",
	} {
		if got := ExactPackageSpecifier(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	if StripClientSuffix("@a/b/client") != "@a/b" || StripClientSuffix("@a/b") != "@a/b" {
		t.Fatal("strip")
	}
}

func TestParseDshClient(t *testing.T) {
	decl, err := ParseDshClient("p", map[string]any{"platform": "web", "inject": []any{"a"}, "immediately": true}, true)
	if err != nil || decl.Platform != "web" || decl.Inject[0] != "a" || decl.External != nil || !*decl.Immediately {
		t.Fatalf("%+v %v", decl, err)
	}
	if decl, err := ParseDshClient("p", nil, false); decl != nil || err != nil {
		t.Fatal("absent")
	}
	for value, message := range map[string]any{
		"client-modules: p has a non-object dsh.client declaration":    "web",
		"client-modules: p dsh.client.platform must be a string":       map[string]any{},
		"client-modules: p dsh.client.inject must be a string array":   map[string]any{"platform": "web", "inject": []any{1}},
		"client-modules: p dsh.client.immediately must be a boolean":   map[string]any{"platform": "web", "immediately": "yes"},
		"client-modules: p dsh.client.external must be a string array": map[string]any{"platform": "web", "external": "x"},
	} {
		if _, err := ParseDshClient("p", message, true); err == nil || err.Error() != value {
			t.Errorf("%s: %v", value, err)
		}
	}
}

func TestParseBootManifestRejectsMalformedGraphs(t *testing.T) {
	base := func() map[string]any {
		return map[string]any{
			"rev": "r",
			"entries": []any{
				map[string]any{"id": "a", "url": "plugins/??a/client.js&rev=1", "rev": "1"},
			},
			"batches": []any{
				map[string]any{"phase": "application", "url": "plugins/??a/client.js&rev=b", "rev": "b", "entries": []any{"a"}},
			},
		}
	}
	m, err := ParseBootManifest(base())
	if err != nil || m.Modules[0].InitialURL != "plugins/??a/client.js&rev=b" || len(m.Modules[0].Inject) != 0 {
		t.Fatalf("%+v %v", m, err)
	}
	cases := map[string]func(g map[string]any){
		"client-modules: boot manifest rev must be a string":     func(g map[string]any) { g["rev"] = 1.0 },
		"client-modules: boot manifest entries must be an array": func(g map[string]any) { delete(g, "entries") },
		"client-modules: duplicate graph entry \"a\"":            func(g map[string]any) { g["entries"] = append(g["entries"].([]any), g["entries"].([]any)[0]) },
		"client-modules: boot manifest application batch names unknown entry \"z\"": func(g map[string]any) {
			g["batches"].([]any)[0].(map[string]any)["entries"] = []any{"z"}
		},
		"client-modules: boot manifest entry \"a\" belongs to no initial-load batch": func(g map[string]any) { g["batches"] = []any{} },
		"client-modules: boot manifest release must carry a string version and an optional string commit": func(g map[string]any) {
			g["release"] = map[string]any{"version": 1.0}
		},
	}
	for want, mutate := range cases {
		g := base()
		mutate(g)
		if _, err := ParseBootManifest(g); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}
