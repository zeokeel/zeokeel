// Port of DSH packages/boot/app-boot/tests/compatibility-preflight.spec.ts
// (the decision half): admission of profile composition rows before the Loader
// imports any plugin code.
//
// Deviation: the DSH spec observes which plugin modules were imported by having
// each fixture append to a file. This build links its plugins at compile time
// and imports no JavaScript, so the port asserts the decision itself — the
// denied rows, the untouched siblings, the denial wording and the exemption
// bookkeeping — which is what the admission layer owns.

package appboot

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// preflightFixture is one temporary profile with local plugin packages.
type preflightFixture struct {
	t        *testing.T
	dir      string
	profile  *ProfileContext
	ctx      cordis.Context
	base     string
	warnings []string
}

// newPreflightFixture builds a profile directory and a context carrying its
// `profileContext`.
func newPreflightFixture(t *testing.T) *preflightFixture {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		dir = t.TempDir()
	}
	f := &preflightFixture{t: t, dir: dir}
	f.profile = &ProfileContext{
		Name: "preflight", Dir: dir, PatchPath: filepath.Join(dir, ProfilePatchFilename),
		InstallAnchor: filepath.Join(dir, "package.json"), Cwd: dir, Home: dir,
	}
	f.base = fileURL(dir) + "/"
	f.writeCompatibility(map[string]any{})
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	f.ctx = root
	if _, err := f.ctx.Provide(ProfileContextKey, f.profile); err != nil {
		t.Fatal(err)
	}
	return f
}

// plugin writes one local plugin package.
func (f *preflightFixture) plugin(name string, peer string) {
	f.t.Helper()
	manifest := map[string]any{"name": name, "version": "1.0.0", "type": "module", "exports": "./index.mjs"}
	if peer != "" {
		manifest["peerDependencies"] = map[string]any{"@deepseek-ai/dsh-test": peer}
	}
	f.writeJSON(filepath.Join("node_modules", name, "package.json"), manifest)
	f.write(filepath.Join("node_modules", name, "index.mjs"), "export function apply() {}\n")
}

// writeCompatibility writes the profile's compatibility file.
func (f *preflightFixture) writeCompatibility(value any) {
	f.t.Helper()
	f.writeJSON(ProfileCompatibilityFilename, value)
}

// writeJSON writes one JSON document under the fixture directory.
func (f *preflightFixture) writeJSON(rel string, value any) {
	f.t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		f.t.Fatal(err)
	}
	f.write(rel, string(encoded))
}

// write writes one file under the fixture directory.
func (f *preflightFixture) write(rel, content string) {
	f.t.Helper()
	target := filepath.Join(f.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// rows builds an entry list from names.
func rows(ids ...string) []any {
	out := make([]any, 0, len(ids))
	for index, id := range ids {
		out = append(out, map[string]any{"id": "row-" + strconv.Itoa(index), "name": id})
	}
	return out
}

// prepare runs admission and records every report.
func (f *preflightFixture) prepare(entries []any) ([]any, error) {
	f.t.Helper()
	var prepared []any
	var err error
	f.captureStderr(func() {
		prepared, err = PrepareProfileEntries(f.ctx, entries, f.base, "dsh", func(_ map[string]any, label, reason string) {
			f.warnings = append(f.warnings, label+": "+reason)
		})
	})
	return prepared, err
}

// captureStderr runs fn while capturing os.Stderr, where composition-stage
// diagnostics go (DSH writes them from preflight itself, before any
// plugin-owned logger exporter exists), and journals each line.
func (f *preflightFixture) captureStderr(fn func()) {
	f.t.Helper()
	original := os.Stderr
	reader, writer, err := os.Pipe()
	if err != nil {
		f.t.Fatal(err)
	}
	os.Stderr = writer
	done := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(reader)
		done <- string(data)
	}()
	defer func() { os.Stderr = original }()
	fn()
	_ = writer.Close()
	os.Stderr = original
	text := <-done
	_ = reader.Close()
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if line != "" {
			f.warnings = append(f.warnings, line)
		}
	}
}

// denied reports whether the row at index is disabled.
func denied(t *testing.T, prepared []any, index int) bool {
	t.Helper()
	row, ok := prepared[index].(map[string]any)
	if !ok {
		t.Fatalf("row %d = %#v", index, prepared[index])
	}
	disabled, _ := row["disabled"].(bool)
	return disabled
}

// joined reports the recorded warning text.
func (f *preflightFixture) joined() string { return strings.Join(f.warnings, "\n") }

func TestPreflightBlocksAnIncompatiblePluginAndKeepsItsSibling(t *testing.T) {
	f := newPreflightFixture(t)
	f.plugin("denied-plugin", "^9.0.0")
	f.plugin("allowed-plugin", "")
	prepared, err := f.prepare(rows("allowed-plugin", "denied-plugin"))
	if err != nil {
		t.Fatal(err)
	}
	if denied(t, prepared, 0) {
		t.Fatalf("compatible sibling denied: %#v", prepared)
	}
	if !denied(t, prepared, 1) {
		t.Fatalf("incompatible row admitted: %#v", prepared)
	}
	if !strings.Contains(f.joined(), "denied-plugin@1.0.0") || !strings.Contains(f.joined(), "data loss") {
		t.Fatalf("warnings = %v", f.warnings)
	}
}

func TestPreflightAdmitsOnlyTheExactExemption(t *testing.T) {
	f := newPreflightFixture(t)
	f.plugin("denied-plugin", "^9.0.0")
	f.writeCompatibility(map[string]any{"denied-plugin@1.0.0": []any{testRuntimeVersion}})
	prepared, err := f.prepare(rows("denied-plugin"))
	if err != nil {
		t.Fatal(err)
	}
	if denied(t, prepared, 0) {
		t.Fatal("exempted row denied")
	}

	otherVersion := newPreflightFixture(t)
	otherVersion.plugin("denied-plugin", "^9.0.0")
	otherVersion.writeJSON(filepath.Join("node_modules", "denied-plugin", "package.json"), map[string]any{
		"name": "denied-plugin", "version": "2.0.0", "type": "module", "exports": "./index.mjs",
		"peerDependencies": map[string]any{"@deepseek-ai/dsh-test": "^9.0.0"},
	})
	otherVersion.writeCompatibility(map[string]any{"denied-plugin@1.0.0": []any{testRuntimeVersion}})
	prepared, err = otherVersion.prepare(rows("denied-plugin"))
	if err != nil {
		t.Fatal(err)
	}
	if !denied(t, prepared, 0) {
		t.Fatal("a different version was exempted")
	}

	otherRuntime := newPreflightFixture(t)
	otherRuntime.plugin("denied-plugin", "^9.0.0")
	otherRuntime.writeCompatibility(map[string]any{"denied-plugin@1.0.0": []any{"9.9.9"}})
	prepared, err = otherRuntime.prepare(rows("denied-plugin"))
	if err != nil {
		t.Fatal(err)
	}
	if !denied(t, prepared, 0) {
		t.Fatal("another runtime version was exempted")
	}
}

func TestPreflightBlocksEverySpecifierShape(t *testing.T) {
	cases := []struct {
		label     string
		specifier func(dir string) string
	}{
		{"a package name", func(string) string { return "denied-plugin" }},
		{"a relative module", func(string) string { return "./node_modules/denied-plugin/index.mjs" }},
		{"an absolute module", func(dir string) string {
			return filepath.Join(dir, "node_modules", "denied-plugin", "index.mjs")
		}},
		{"a file URL", func(dir string) string {
			return fileURL(filepath.Join(dir, "node_modules", "denied-plugin", "index.mjs"))
		}},
	}
	for _, test := range cases {
		f := newPreflightFixture(t)
		f.plugin("denied-plugin", "^9.0.0")
		prepared, err := f.prepare([]any{map[string]any{"id": "row", "name": test.specifier(f.dir)}})
		if err != nil {
			t.Fatal(err)
		}
		if !denied(t, prepared, 0) {
			t.Fatalf("%s was admitted", test.label)
		}
	}
}

func TestPreflightBlocksAnIncompatiblePackageImportAlias(t *testing.T) {
	f := newPreflightFixture(t)
	f.writeJSON("aliased/package.json", map[string]any{
		"name": "denied-plugin", "version": "1.0.0", "type": "module", "exports": "./index.mjs",
		"peerDependencies": map[string]any{"@deepseek-ai/dsh-test": "^9.0.0"},
	})
	f.write("aliased/index.mjs", "export function apply() {}\n")
	f.writeJSON("package.json", map[string]any{
		"name": "preflight-profile", "private": true, "type": "module",
		"imports": map[string]any{"#denied": "./aliased/index.mjs"},
	})
	prepared, err := f.prepare(rows("#denied"))
	if err != nil {
		t.Fatal(err)
	}
	if !denied(t, prepared, 0) {
		t.Fatal("package-imports alias admitted")
	}
	if !strings.Contains(f.joined(), "denied-plugin@1.0.0") {
		t.Fatalf("warnings = %v", f.warnings)
	}
}

func TestPreflightBlocksAnIncompatibleGroupDescendant(t *testing.T) {
	f := newPreflightFixture(t)
	f.plugin("denied-plugin", "^9.0.0")
	f.plugin("allowed-plugin", "")
	prepared, err := f.prepare([]any{map[string]any{
		"id": "group", "name": "cordis:group", "group": true, "config": []any{
			map[string]any{"id": "allowed", "name": "allowed-plugin"},
			map[string]any{"id": "denied", "name": "denied-plugin"},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	group, _ := prepared[0].(map[string]any)
	children, _ := group["config"].([]any)
	if denied(t, children, 0) || !denied(t, children, 1) {
		t.Fatalf("group children = %#v", children)
	}
}

func TestPreflightDeniesANativeIncludeThatReachesADeniedPlugin(t *testing.T) {
	f := newPreflightFixture(t)
	f.plugin("denied-plugin", "^9.0.0")
	f.plugin("allowed-plugin", "")
	deniedList := filepath.Join(f.dir, "denied.cordis.yml")
	allowedList := filepath.Join(f.dir, "allowed.cordis.yml")
	f.write("denied.cordis.yml", "[{\"id\":\"denied\",\"name\":\"denied-plugin\"}]\n")
	f.write("allowed.cordis.yml", "[{\"id\":\"allowed\",\"name\":\"allowed-plugin\"}]\n")
	prepared, err := f.prepare([]any{
		map[string]any{"id": "denied-include", "name": "cordis:include", "config": map[string]any{"path": fileURL(deniedList)}},
		map[string]any{"id": "allowed-include", "name": "cordis:include", "config": map[string]any{"path": fileURL(allowedList)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !denied(t, prepared, 0) || denied(t, prepared, 1) {
		t.Fatalf("includes = %#v", prepared)
	}
	if !strings.Contains(f.joined(), "never rewritten") {
		t.Fatalf("warnings = %v", f.warnings)
	}
}

func TestPreflightLeavesAnUnresolvableRowToTheLoader(t *testing.T) {
	f := newPreflightFixture(t)
	prepared, err := f.prepare(rows("./missing.mjs"))
	if err != nil {
		t.Fatal(err)
	}
	if denied(t, prepared, 0) {
		t.Fatal("an unresolvable row was denied")
	}
	if len(f.warnings) != 0 {
		t.Fatalf("warnings = %v", f.warnings)
	}
}

func TestPreflightDeniesARowWhosePeerMetadataCannotBeValidated(t *testing.T) {
	f := newPreflightFixture(t)
	f.writeJSON(filepath.Join("node_modules", "malformed-plugin", "package.json"), map[string]any{
		"name": "malformed-plugin", "version": "1.0.0", "peerDependencies": []any{"@deepseek-ai/dsh"},
	})
	prepared, err := f.prepare(rows("malformed-plugin"))
	if err != nil {
		t.Fatal(err)
	}
	if !denied(t, prepared, 0) || !strings.Contains(f.joined(), "cannot be validated") {
		t.Fatalf("prepared = %#v, warnings = %v", prepared, f.warnings)
	}
}

func TestPreflightLeavesDisabledRowsAndNonProfileContextsAlone(t *testing.T) {
	f := newPreflightFixture(t)
	f.plugin("denied-plugin", "^9.0.0")
	prepared, err := f.prepare([]any{map[string]any{"id": "off", "name": "denied-plugin", "disabled": true}})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.warnings) != 0 {
		t.Fatalf("warnings = %v", f.warnings)
	}
	row, _ := prepared[0].(map[string]any)
	if _, present := row["disabled"]; !present {
		t.Fatalf("row = %#v", row)
	}

	unrelated := cordis.Root()
	t.Cleanup(func() { _ = unrelated.DisposeAll() })
	entries := rows("denied-plugin")
	prepared, err = PrepareProfileEntries(unrelated, entries, f.dir, "dsh", nil)
	if err != nil {
		t.Fatal(err)
	}
	if denied(t, prepared, 0) {
		t.Fatal("a non-profile context was judged")
	}
}

func TestPreflightReportsARejectedRecordWhileAcceptedOnesApply(t *testing.T) {
	f := newPreflightFixture(t)
	f.plugin("denied-plugin", "^9.0.0")
	f.plugin("allowed-plugin", "")
	f.writeCompatibility(map[string]any{
		"denied-plugin@1.0.0": []any{testRuntimeVersion}, "broken@*": []any{testRuntimeVersion},
	})
	prepared, err := f.prepare(rows("allowed-plugin", "denied-plugin"))
	if err != nil {
		t.Fatal(err)
	}
	if denied(t, prepared, 0) || denied(t, prepared, 1) {
		t.Fatalf("prepared = %#v", prepared)
	}
	if !strings.Contains(f.joined(), "is not an exact package-name@version key") {
		t.Fatalf("warnings = %v", f.warnings)
	}
}

func TestPreflightStartsWithNoExemptionsWhenThePermissionFileIsUnparsable(t *testing.T) {
	f := newPreflightFixture(t)
	f.plugin("denied-plugin", "^9.0.0")
	f.write(ProfileCompatibilityFilename, "{ not json")
	prepared, err := f.prepare(rows("denied-plugin"))
	if err != nil {
		t.Fatal(err)
	}
	if !denied(t, prepared, 0) {
		t.Fatal("an incompatible row was admitted")
	}
	if !strings.Contains(f.joined(), "is not valid JSON") || !strings.Contains(f.joined(), "is incompatible with dsh") {
		t.Fatalf("warnings = %v", f.warnings)
	}
}

func TestPreflightManifestResolution(t *testing.T) {
	t.Run("leaves rows with no resolvable manifest to the Loader", func(t *testing.T) {
		f := newPreflightFixture(t)
		f.write("standalone.mjs", "export function apply() {}\n")
		entries := []any{
			map[string]any{"id": "outside", "name": "./standalone.mjs"},
			map[string]any{"id": "builtin", "name": "node:fs"},
			map[string]any{"id": "missing", "name": "missing-package"},
		}
		prepared, err := f.prepare(entries)
		if err != nil {
			t.Fatal(err)
		}
		for index := range entries {
			if denied(t, prepared, index) {
				t.Fatalf("row %d denied: %#v", index, prepared)
			}
		}
	})

	t.Run("denies through the mounted package service when the launcher supplies one", func(t *testing.T) {
		f := newPreflightFixture(t)
		f.plugin("denied-plugin", "^9.0.0")
		if _, err := f.ctx.Provide(PluginPackagesKey, NewPluginPackages(f.dir, ProfileOptions{})); err != nil {
			t.Fatal(err)
		}
		prepared, err := f.prepare(rows("denied-plugin"))
		if err != nil {
			t.Fatal(err)
		}
		if !denied(t, prepared, 0) || !strings.Contains(f.joined(), "denied-plugin@1.0.0") {
			t.Fatalf("prepared = %#v, warnings = %v", prepared, f.warnings)
		}
	})

	t.Run("stops at a recursive include instead of recursing forever", func(t *testing.T) {
		f := newPreflightFixture(t)
		f.write("inner.cordis.yml", "- id: nested\n  name: cordis:include\n  config: { path: outer.cordis.yml }\n")
		f.write("outer.cordis.yml", "- id: outer\n  name: cordis:include\n  config: { path: inner.cordis.yml }\n")
		prepared, err := f.prepare([]any{map[string]any{
			"id": "cycle", "name": "cordis:include", "config": map[string]any{"path": fileURL(filepath.Join(f.dir, "inner.cordis.yml"))},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if denied(t, prepared, 0) {
			t.Fatalf("cyclic include denied: %#v", prepared)
		}
	})

	t.Run("leaves an include whose file is not an entry list undecided", func(t *testing.T) {
		f := newPreflightFixture(t)
		f.write("mapping.cordis.yml", "id: nested\nname: denied-plugin\n")
		prepared, err := f.prepare([]any{map[string]any{
			"id": "row", "name": "cordis:include",
			"config": map[string]any{"path": fileURL(filepath.Join(f.dir, "mapping.cordis.yml"))},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if denied(t, prepared, 0) {
			t.Fatalf("non-list include denied: %#v", prepared)
		}
	})

	t.Run("warns about ignored patches while the included rows still decide", func(t *testing.T) {
		f := newPreflightFixture(t)
		f.plugin("allowed-plugin", "")
		f.write("patched.cordis.yml", "- id: nested\n  name: allowed-plugin\n")
		f.ctx.LoggerService().ClearBuffer()
		prepared, err := f.prepare([]any{map[string]any{
			"id": "outer", "name": "cordis:include", "config": map[string]any{
				"path":    fileURL(filepath.Join(f.dir, "patched.cordis.yml")),
				"patches": []any{map[string]any{"id": "absent", "disabled": true}},
			},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if denied(t, prepared, 0) {
			t.Fatalf("include denied: %#v", prepared)
		}
		found := false
		for _, record := range f.ctx.LoggerService().Records() {
			if strings.Contains(record.Message, "absent") {
				found = true
			}
		}
		if !found {
			t.Fatalf("no patch warning: %+v", f.ctx.LoggerService().Records())
		}
	})

	t.Run("refuses a row whose unreadable manifest cannot be read", func(t *testing.T) {
		f := newPreflightFixture(t)
		f.plugin("denied-plugin", "")
		// A directory where the manifest belongs is unreadable, as DSH's
		// readFileSync throws EISDIR.
		manifest := filepath.Join(f.dir, "node_modules", "denied-plugin", "package.json")
		if err := os.Remove(manifest); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(manifest, 0o755); err != nil {
			t.Fatal(err)
		}
		prepared, err := f.prepare(rows("./node_modules/denied-plugin/index.mjs"))
		if err != nil {
			t.Fatal(err)
		}
		if !denied(t, prepared, 0) || !strings.Contains(f.joined(), "cannot be validated") {
			t.Fatalf("prepared = %#v, warnings = %v", prepared, f.warnings)
		}
	})

	t.Run("labels a denied row by its id, or by its module without one", func(t *testing.T) {
		f := newPreflightFixture(t)
		f.plugin("denied-plugin", "^9.0.0")
		base := f.base
		if _, err := PrepareProfileEntries(f.ctx, []any{map[string]any{
			"id": "row", "name": "./node_modules/denied-plugin/index.mjs",
		}}, base, "dsh", func(_ map[string]any, label, _ string) {
			f.warnings = append(f.warnings, label)
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := PrepareProfileEntries(f.ctx, []any{map[string]any{"name": "denied-plugin"}}, base, "dsh",
			func(_ map[string]any, label, _ string) {
				f.warnings = append(f.warnings, label)
			}); err != nil {
			t.Fatal(err)
		}
		if len(f.warnings) != 2 || f.warnings[0] != "row \"row\"" || f.warnings[1] != "denied-plugin" {
			t.Fatalf("labels = %#v", f.warnings)
		}
	})

	t.Run("denies a group-shaped row and clears its group flag", func(t *testing.T) {
		f := newPreflightFixture(t)
		f.plugin("denied-plugin", "^9.0.0")
		prepared, err := f.prepare([]any{map[string]any{
			"id": "row", "name": "denied-plugin", "group": true, "config": []any{},
		}})
		if err != nil {
			t.Fatal(err)
		}
		row, _ := prepared[0].(map[string]any)
		if row["disabled"] != true || row["group"] != false {
			t.Fatalf("row = %#v", row)
		}
	})

	t.Run("ignores an include whose path is not a literal YAML or JSON file", func(t *testing.T) {
		f := newPreflightFixture(t)
		for _, config := range []any{nil, map[string]any{"path": 7}, map[string]any{"path": "./plugin.mjs"}} {
			prepared, err := f.prepare([]any{map[string]any{"id": "row", "name": "cordis:include", "config": config}})
			if err != nil {
				t.Fatal(err)
			}
			if denied(t, prepared, 0) {
				t.Fatalf("config %#v denied", config)
			}
		}
	})

	t.Run("reads an absent literal include only when it declares initial entries", func(t *testing.T) {
		f := newPreflightFixture(t)
		f.plugin("denied-plugin", "^9.0.0")
		missing := filepath.Join(f.dir, "missing.cordis.yml")
		prepared, err := f.prepare([]any{map[string]any{
			"id": "row", "name": "cordis:include", "config": map[string]any{"path": missing},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if denied(t, prepared, 0) {
			t.Fatal("an absent include without initial entries was denied")
		}
		prepared, err = f.prepare([]any{map[string]any{
			"id": "row", "name": "cordis:include", "config": map[string]any{
				"path": missing, "initial": []any{map[string]any{"id": "denied", "name": "denied-plugin"}},
			},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if !denied(t, prepared, 0) || !strings.Contains(f.joined(), "never rewritten") {
			t.Fatalf("prepared = %#v, warnings = %v", prepared, f.warnings)
		}
	})

	t.Run("returns one insertion patch for the composition, and warns about an unmatched patch", func(t *testing.T) {
		f := newPreflightFixture(t)
		f.ctx.LoggerService().ClearBuffer()
		if patches, err := PrepareProfilePatches(f.ctx, nil, f.base, "dsh"); err != nil || len(patches) != 0 {
			t.Fatalf("empty composition = %v, %v", patches, err)
		}
		patches, err := PrepareProfilePatches(f.ctx, []include.PatchOptions{{"id": "absent", "disabled": true}}, f.base, "dsh")
		if err != nil || len(patches) != 0 {
			t.Fatalf("unmatched patch = %v, %v", patches, err)
		}
		found := false
		for _, record := range f.ctx.LoggerService().Records() {
			if strings.Contains(record.Message, "absent") {
				found = true
			}
		}
		if !found {
			t.Fatalf("no patch warning: %+v", f.ctx.LoggerService().Records())
		}
	})

	t.Run("returns a profile composition as one insertion patch", func(t *testing.T) {
		f := newPreflightFixture(t)
		f.plugin("denied-plugin", "^9.0.0")
		f.plugin("allowed-plugin", "")
		patches, err := PrepareProfilePatches(f.ctx, []include.PatchOptions{{"insert": []any{
			map[string]any{"id": "allowed", "name": "allowed-plugin"},
			map[string]any{"id": "denied", "name": "denied-plugin"},
		}}}, f.base, "dsh")
		if err != nil {
			t.Fatal(err)
		}
		if len(patches) != 1 {
			t.Fatalf("patches = %v", patches)
		}
		inserted, ok := loader.AsSlice(patches[0]["insert"])
		if !ok || len(inserted) != 2 {
			t.Fatalf("insert = %v", patches[0]["insert"])
		}
		for _, item := range inserted {
			row, _ := item.(map[string]any)
			want := row["id"] == "denied"
			disabled, _ := row["disabled"].(bool)
			if disabled != want {
				t.Fatalf("row %v disabled = %v", row["id"], disabled)
			}
		}
	})

	t.Run("keeps the patches of a composition without a profile context", func(t *testing.T) {
		unrelated := cordis.Root()
		t.Cleanup(func() { _ = unrelated.DisposeAll() })
		original := []include.PatchOptions{{"insert": []any{map[string]any{"id": "row", "name": "anything"}}}}
		patches, err := PrepareProfilePatches(unrelated, original, "/tmp/", "dsh")
		if err != nil || len(patches) != 1 || len(original) != 1 {
			t.Fatalf("patches = %v, %v", patches, err)
		}
	})

	t.Run("requires a resolution base for a profile composition", func(t *testing.T) {
		f := newPreflightFixture(t)
		_, err := PrepareProfileEntries(f.ctx, rows("allowed-plugin"), "", "dsh", nil)
		if err == nil || !strings.Contains(err.Error(), "requires a resolution base") {
			t.Fatalf("error = %v", err)
		}
	})
}
