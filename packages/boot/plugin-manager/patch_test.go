// Port of DSH packages/boot/plugin-manager/tests/patch.spec.ts: profile patch
// edits preserve user-authored syntax and are idempotent.

package pluginmanager

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/third_party/include"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// toolRow is the row the fixture's bundle inserts.
var toolRow = map[string]any{"id": "tool", "name": "package"}

// patchFixture creates a profile whose patch file holds text (none when nil)
// and whose one selected bundle inserts rows.
func patchFixture(t *testing.T, text *string, rows ...map[string]any) *PluginManager {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, "profile")
	if err := appboot.InitProfile(dir, []string{"bundle"}); err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(dir, "node_modules", "bundle")
	mustPath(t, os.MkdirAll(bundle, 0o755))
	mustPath(t, os.WriteFile(filepath.Join(bundle, "package.json"), []byte(`{"name":"bundle","version":"1.0.0","dsh":{"bundle":{"patch":"./cordis.patch.yml"}}}`), 0o644))
	insert := []any{}
	for _, row := range rows {
		insert = append(insert, row)
	}
	body, _ := json.Marshal([]any{map[string]any{"insert": insert}})
	mustPath(t, os.WriteFile(filepath.Join(bundle, "cordis.patch.yml"), body, 0o644))
	patchPath := filepath.Join(dir, appboot.ProfilePatchFilename)
	if text == nil {
		mustPath(t, os.Remove(patchPath))
	} else {
		mustPath(t, os.WriteFile(patchPath, []byte(*text), 0o644))
	}
	profile := &appboot.ProfileContext{
		Name: "test", Dir: dir, PatchPath: patchPath, InstallAnchor: filepath.Join(home, "package.json"),
		Cwd: home, Home: home, StartedBundles: []string{"bundle"}, OverlayPaths: []string{},
		Options: appboot.ProfileOptions{Bundles: fstest.MapFS{}},
	}
	return &PluginManager{profile: profile}
}

func mustPath(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// patches reads the profile patch file back through app-boot.
func patches(t *testing.T, manager *PluginManager) []include.PatchOptions {
	t.Helper()
	read, err := appboot.LoadOptionalPatches("test", manager.profile.PatchPath)
	if err != nil {
		t.Fatal(err)
	}
	return read
}

// patchesJSON renders the patch list compactly, with object keys sorted so a
// comparison does not depend on map iteration order (Go maps have none).
func patchesJSON(t *testing.T, manager *PluginManager) string {
	t.Helper()
	data, err := json.Marshal(plainPatches(patches(t, manager)))
	if err != nil {
		t.Fatal(err)
	}
	return canonical(t, string(data))
}

// plainPatches renders patch values for a JSON comparison: a config object read
// from YAML is an ordered session-format object (D12), which has no Go JSON
// spelling of its own.
func plainPatches(list []include.PatchOptions) []map[string]any {
	out := make([]map[string]any, len(list))
	for i, patch := range list {
		row := make(map[string]any, len(patch))
		for key, value := range patch {
			row[key] = plainValue(value)
		}
		out[i] = row
	}
	return out
}

func plainValue(value any) any {
	switch typed := value.(type) {
	case *sf.Object:
		if typed == nil {
			return nil
		}
		out := make(map[string]any, typed.Len())
		typed.Range(func(key string, item sf.Value) bool {
			out[key] = plainValue(item)
			return true
		})
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = plainValue(item)
		}
		return out
	}
	return value
}

// canonical re-encodes JSON with sorted keys and no whitespace.
func canonical(t *testing.T, value string) string {
	t.Helper()
	var decoded any
	if err := json.Unmarshal([]byte(value), &decoded); err != nil {
		t.Fatalf("not JSON: %v: %s", err, value)
	}
	data, err := json.Marshal(decoded)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// js is the Go spelling app-boot keeps for a `!!js` expression.
func js(expr string) map[string]any { return map[string]any{"Expr": expr} }

func text(t *testing.T, manager *PluginManager) string {
	t.Helper()
	data, err := os.ReadFile(manager.profile.PatchPath)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func strPtr(s string) *string { return &s }

func TestWritePluginEnabledPreservesCommentsExpressionsAndTheLastOverride(t *testing.T) {
	manager := patchFixture(t, strPtr("# personal configuration\n- id: tool\n  config:\n    value: !!js process.platform\n- id: tool\n  disabled: false # availability\n"))
	if err := manager.writePluginEnabled("tool", "package", false); err != nil {
		t.Fatal(err)
	}
	body := text(t, manager)
	for _, want := range []string{"# personal configuration", "!!js process.platform", "# availability"} {
		if !contains(body, want) {
			t.Fatalf("patch lost %q:\n%s", want, body)
		}
	}
	if got, want := patchesJSON(t, manager), `[{"id":"tool","config":{"value":{"Expr":"process.platform"}}},{"id":"tool","disabled":true}]`; canonical(t, got) != canonical(t, want) {
		t.Fatalf("patches\n got %s\nwant %s", got, want)
	}
	before := body
	if err := manager.writePluginEnabled("tool", "package", false); err != nil {
		t.Fatal(err)
	}
	if after := text(t, manager); after != before {
		t.Fatalf("second disable rewrote the file:\n%s", after)
	}
	if err := manager.writePluginEnabled("tool", "package", true); err != nil {
		t.Fatal(err)
	}
}

func TestWritePluginEnabledCreatesAMissingPatchFileAndAppendsAfterInsertions(t *testing.T) {
	manager := patchFixture(t, nil)
	if err := manager.writePluginEnabled("tool", "package", false); err != nil {
		t.Fatal(err)
	}
	if got, want := patchesJSON(t, manager), `[{"id":"tool","disabled":true}]`; canonical(t, got) != canonical(t, want) {
		t.Fatalf("patches\n got %s\nwant %s", got, want)
	}
	mustPath(t, os.WriteFile(manager.profile.PatchPath, []byte("- insert:\n    - id: tool\n      name: package\n"), 0o644))
	if err := manager.writePluginEnabled("tool", "package", false); err != nil {
		t.Fatal(err)
	}
	if got, want := patchesJSON(t, manager), `[{"insert":[{"id":"tool","name":"package"}]},{"id":"tool","disabled":true}]`; canonical(t, got) != canonical(t, want) {
		t.Fatalf("patches\n got %s\nwant %s", got, want)
	}
}

func TestWritePluginEnabledRefusesMalformedDocuments(t *testing.T) {
	for _, malformed := range []string{"- id: [broken", "mapping: true\n"} {
		manager := patchFixture(t, strPtr(malformed))
		if err := manager.writePluginEnabled("tool", "package", true); err == nil {
			t.Fatalf("%q was accepted", malformed)
		}
		if body := text(t, manager); body != malformed {
			t.Fatalf("%q was overwritten with %q", malformed, body)
		}
	}
}

func TestWritePluginEnabledRetainsNameAssertingOverrides(t *testing.T) {
	manager := patchFixture(t, strPtr("- id: tool\n  name: another-package\n  disabled: false\n"))
	if err := manager.writePluginEnabled("tool", "package", false); err != nil {
		t.Fatal(err)
	}
	if got, want := patchesJSON(t, manager), `[{"id":"tool","name":"another-package","disabled":false},{"id":"tool","disabled":true}]`; canonical(t, got) != canonical(t, want) {
		t.Fatalf("patches\n got %s\nwant %s", got, want)
	}
	before := text(t, manager)
	if err := manager.writePluginEnabled("tool", "package", false); err != nil {
		t.Fatal(err)
	}
	if after := text(t, manager); after != before {
		t.Fatalf("second disable rewrote the file:\n%s", after)
	}
}

func TestWritePluginEnabledReportsReadFailures(t *testing.T) {
	manager := patchFixture(t, nil)
	mustPath(t, os.Mkdir(manager.profile.PatchPath, 0o755))
	if err := manager.writePluginEnabled("tool", "package", true); err == nil {
		t.Fatal("a directory read as a patch")
	}
}

func TestWritePluginEnabledUpdatesTheLastMatchingNamedOverride(t *testing.T) {
	manager := patchFixture(t, strPtr("- id: tool\n  disabled: true\n- id: tool\n  name: package\n  config:\n    value: !!js process.platform\n  disabled: true # availability\n- id: tool\n  name: another-package\n  disabled: true\n"))
	if err := manager.writePluginEnabled("tool", "package", true); err != nil {
		t.Fatal(err)
	}
	body := text(t, manager)
	for _, want := range []string{"!!js process.platform", "# availability"} {
		if !contains(body, want) {
			t.Fatalf("patch lost %q:\n%s", want, body)
		}
	}
	if got, want := patchesJSON(t, manager), `[{"id":"tool","disabled":true},{"id":"tool","name":"package","config":{"value":{"Expr":"process.platform"}},"disabled":false},{"id":"tool","name":"another-package","disabled":true}]`; canonical(t, got) != canonical(t, want) {
		t.Fatalf("patches\n got %s\nwant %s", got, want)
	}
	before := body
	if err := manager.writePluginEnabled("tool", "package", true); err != nil {
		t.Fatal(err)
	}
	if after := text(t, manager); after != before {
		t.Fatalf("second enable rewrote the file:\n%s", after)
	}
	if err := manager.writePluginEnabled("tool", "package", false); err != nil {
		t.Fatal(err)
	}
	if got := len(patches(t, manager)); got != 3 {
		t.Fatalf("patches = %d, want 3", got)
	}
}

func TestWritePluginEnabledRemovesOrOmitsAPlainSwitchRestatingTheBundle(t *testing.T) {
	manager := patchFixture(t, strPtr("# personal configuration\n- id: other\n  disabled: true\n- id: tool\n  disabled: true\n"), toolRow)
	if err := manager.writePluginEnabled("tool", "package", true); err != nil {
		t.Fatal(err)
	}
	if got, want := text(t, manager), "# personal configuration\n- id: other\n  disabled: true\n"; got != want {
		t.Fatalf("patch\n got %q\nwant %q", got, want)
	}
	if err := manager.writePluginEnabled("tool", "package", true); err != nil {
		t.Fatal(err)
	}
	if got, want := text(t, manager), "# personal configuration\n- id: other\n  disabled: true\n"; got != want {
		t.Fatalf("second enable changed the patch:\n%q", got)
	}
	if err := manager.writePluginEnabled("tool", "package", false); err != nil {
		t.Fatal(err)
	}
	if got, want := patchesJSON(t, manager), `[{"id":"other","disabled":true},{"id":"tool","disabled":true}]`; canonical(t, got) != canonical(t, want) {
		t.Fatalf("patches\n got %s\nwant %s", got, want)
	}
}

func TestWritePluginEnabledKeepsSwitchesWithOtherSettings(t *testing.T) {
	manager := patchFixture(t, strPtr("- id: tool\n  config: { value: 1 }\n  disabled: true\n"), toolRow)
	if err := manager.writePluginEnabled("tool", "package", true); err != nil {
		t.Fatal(err)
	}
	if got, want := patchesJSON(t, manager), `[{"id":"tool","config":{"value":1},"disabled":false}]`; canonical(t, got) != canonical(t, want) {
		t.Fatalf("patches\n got %s\nwant %s", got, want)
	}
	disabledRow := map[string]any{"id": "tool", "name": "package", "disabled": true}
	plain := patchFixture(t, strPtr("- id: tool\n  disabled: true\n"), disabledRow)
	if err := plain.writePluginEnabled("tool", "package", true); err != nil {
		t.Fatal(err)
	}
	if got, want := patchesJSON(t, plain), `[{"id":"tool","disabled":false}]`; canonical(t, got) != canonical(t, want) {
		t.Fatalf("patches\n got %s\nwant %s", got, want)
	}
}

func TestWritePluginEnabledKeepsTheCommentAboveARemovedSwitch(t *testing.T) {
	cases := []struct {
		name  string
		text  string
		rows  []map[string]any
		want  string
		empty string
	}{
		{
			name: "comment above the removed switch moves to the next item",
			text: "# header\n- id: tool\n  disabled: false\n# other\n- id: other\n  disabled: true\n",
			rows: []map[string]any{toolRow},
			want: "# header\n# other\n- id: other\n  disabled: true\n",
		},
		{
			name: "header stays when the first switch is removed",
			text: "# header\n- id: tool\n  disabled: true\n- id: other\n  disabled: true\n",
			rows: []map[string]any{toolRow},
			want: "# header\n- id: other\n  disabled: true\n",
		},
		{
			name: "an emptied sequence keeps its header",
			text: "# header\n- id: tool\n  disabled: true\n",
			rows: []map[string]any{toolRow},
			want: "# header\n[]\n",
		},
		{
			name: "a trailing comment follows the remaining items",
			text: "- id: other\n  disabled: true\n# about tool\n- id: tool\n  disabled: true\n",
			rows: []map[string]any{toolRow},
			want: "- id: other\n  disabled: true\n\n# about tool\n",
		},
		{
			name: "a trailing comment follows the moved comment",
			text: "- id: other\n  disabled: true\n# about tool\n- id: tool\n  disabled: true\n# tail\n",
			rows: []map[string]any{toolRow},
			want: "- id: other\n  disabled: true\n\n# about tool\n# tail\n",
		},
		{
			name: "header and tail surround the emptied sequence",
			text: "# header\n- id: tool\n  disabled: true\n# tail\n",
			rows: []map[string]any{toolRow},
			want: "# header\n[]\n\n# tail\n",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			manager := patchFixture(t, strPtr(test.text), test.rows...)
			if err := manager.writePluginEnabled("tool", "package", true); err != nil {
				t.Fatal(err)
			}
			if got := text(t, manager); got != test.want {
				t.Fatalf("patch\n got %q\nwant %q", got, test.want)
			}
			if got := len(patches(t, manager)); got != 0 && !contains(test.want, "other") {
				t.Fatalf("patches = %d, want none", got)
			}
		})
	}
	// A switch removed from the middle keeps its trailing comment.
	manager := patchFixture(t, strPtr("- id: tool\n  disabled: true # removed\n# tail\n"), toolRow)
	if err := manager.writePluginEnabled("tool", "package", true); err != nil {
		t.Fatal(err)
	}
	if !contains(text(t, manager), "# tail") {
		t.Fatalf("patch lost the trailing comment:\n%s", text(t, manager))
	}
}

func TestWritePluginEnabledTreatsInsertionsAsInherited(t *testing.T) {
	manager := patchFixture(t, strPtr("- insert:\n    - id: tool\n      name: package\n"))
	if err := manager.writePluginEnabled("tool", "package", true); err != nil {
		t.Fatal(err)
	}
	if got, want := patchesJSON(t, manager), `[{"insert":[{"id":"tool","name":"package"}]}]`; canonical(t, got) != canonical(t, want) {
		t.Fatalf("patches\n got %s\nwant %s", got, want)
	}
}

func TestWritePluginEnabledKeepsSwitchesOtherEntriesReference(t *testing.T) {
	cases := []struct {
		name   string
		text   string
		config string
	}{
		{
			name:   "a value",
			text:   "- id: &plugin tool\n  disabled: true\n- id: other\n  config: { target: *plugin }\n",
			config: `{"target":"tool"}`,
		},
		{
			name:   "the entry",
			text:   "- &plugin { id: tool, disabled: true }\n- id: other\n  config: { target: *plugin }\n",
			config: `{"target":{"id":"tool","disabled":false}}`,
		},
		{
			name:   "a key",
			text:   "- id: tool\n  &key disabled: true\n- id: other\n  config: { *key : 1 }\n",
			config: `{"disabled":1}`,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			manager := patchFixture(t, strPtr(test.text), toolRow)
			if err := manager.writePluginEnabled("tool", "package", true); err != nil {
				t.Fatal(err)
			}
			want := `[{"id":"tool","disabled":false},{"id":"other","config":` + test.config + `}]`
			if got := patchesJSON(t, manager); canonical(t, got) != canonical(t, want) {
				t.Fatalf("patches\n got %s\nwant %s", got, want)
			}
		})
	}
	// A switch whose value is an alias is rewritten as a literal.
	manager := patchFixture(t, strPtr("- id: other\n  config: { flag: &flag true }\n- id: tool\n  disabled: *flag\n"), toolRow)
	if err := manager.writePluginEnabled("tool", "package", true); err != nil {
		t.Fatal(err)
	}
	want := `[{"id":"other","config":{"flag":true}},{"id":"tool","disabled":false}]`
	if got := patchesJSON(t, manager); canonical(t, got) != canonical(t, want) {
		t.Fatalf("patches\n got %s\nwant %s", got, want)
	}
}

// contains is strings.Contains, kept local so the test reads like its spec.
func contains(haystack, needle string) bool {
	return len(needle) == 0 || (len(haystack) >= len(needle) && indexOf(haystack, needle) >= 0)
}

func indexOf(haystack, needle string) int {
	for index := 0; index+len(needle) <= len(haystack); index++ {
		if haystack[index:index+len(needle)] == needle {
			return index
		}
	}
	return -1
}
