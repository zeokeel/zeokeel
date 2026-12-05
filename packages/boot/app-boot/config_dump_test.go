// Tests for the config dump composition (DSH packages/boot/app-boot/tests/
// config-dump.spec.ts): the offline composition equals what boot mounts (same
// parser, same patch algorithm), `!!js` expressions print verbatim, source-file
// runs are separated by comment lines while staying one loadable YAML document,
// and skipped patches are reported instead of failing.
//
// The rendered bytes deviate from DSH in one documented way (see
// config_dump.go): mapping keys print in a canonical order because Go's Loader
// entry maps are unordered. Every assertion is therefore made on the document's
// VALUE, plus the comment lines and the connection-order guarantees.

package appboot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

const dumpBinName = "zeokeel-test-bin"

// writeDumpFile writes one fixture file and returns its path.
func writeDumpFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// parseDump parses the rendered dump as an entry list.
func parseDump(t *testing.T, dump string) []any {
	t.Helper()
	parsed, err := include.ParseEntryYAML(dump)
	if err != nil {
		t.Fatalf("the dump is not loadable YAML: %v\n%s", err, dump)
	}
	list, ok := loader.AsSlice(parsed)
	if !ok {
		t.Fatalf("the dump is not a top-level list:\n%s", dump)
	}
	return list
}

func TestRenderConfigDumpComposesLayersAndLabelsSources(t *testing.T) {
	dir := t.TempDir()
	base := writeDumpFile(t, dir, "base.yml", strings.Join([]string{
		"- id: shared",
		"  name: ./noop.mjs",
		"  config:",
		"    value: base",
		"    key: !!js process.env.ZEOKEEL_DUMP_SPEC",
		"- id: untouched",
		"  name: ./noop.mjs",
		"",
	}, "\n"))
	surface := writeDumpFile(t, dir, "surface.yml", strings.Join([]string{
		"- id: shared",
		"  config:",
		"    value: surface",
		"    key: !!js process.env.ZEOKEEL_DUMP_SPEC",
		"- insert:",
		"    - id: surface-extra",
		"      name: ./noop.mjs",
		"",
	}, "\n"))
	user := writeDumpFile(t, dir, "user.yml", strings.Join([]string{
		"- id: surface-extra",
		"  config:",
		"    value: user",
		"",
	}, "\n"))
	surfacePatches, err := LoadOverlayPatches(dumpBinName, surface)
	if err != nil {
		t.Fatal(err)
	}
	userPatches, err := LoadOverlayPatches(dumpBinName, user)
	if err != nil {
		t.Fatal(err)
	}
	dump, err := RenderConfigDump(dumpBinName, base, []ConfigDumpLayer{
		{Label: "surface.yml", Patches: surfacePatches},
		{Label: "user.yml", Patches: userPatches},
	}, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	list := parseDump(t, dump)
	if len(list) != 3 {
		t.Fatalf("dump holds %d rows:\n%s", len(list), dump)
	}
	shared, _ := loader.AsMap(list[0])
	if shared["id"] != "shared" || shared["name"] != "./noop.mjs" {
		t.Fatalf("row 0: %v", shared)
	}
	config, _ := loader.AsMap(shared["config"])
	if config["value"] != "surface" {
		t.Fatalf("surface layer did not win: %v", config)
	}
	expr, ok := config["key"].(loader.JsExpr)
	if !ok || expr.Expr != "process.env.ZEOKEEL_DUMP_SPEC" {
		t.Fatalf("expression did not round-trip: %#v", config["key"])
	}
	if !strings.Contains(dump, "!!js process.env.ZEOKEEL_DUMP_SPEC") {
		t.Fatalf("the dump does not print the expression verbatim:\n%s", dump)
	}
	untouched, _ := loader.AsMap(list[1])
	if untouched["id"] != "untouched" {
		t.Fatalf("row 1: %v", untouched)
	}
	extra, _ := loader.AsMap(list[2])
	if extra["id"] != "surface-extra" || !strings.HasPrefix(errString(extra["name"]), "file://") {
		t.Fatalf("inserted row: %v", extra)
	}
	if extraConfig, _ := loader.AsMap(extra["config"]); extraConfig["value"] != "user" {
		t.Fatalf("inserted row config: %v", extra["config"])
	}
	// Source separators: origin file, plus every layer that changed the row; an
	// inserted row carries the inserting layer as its origin.
	for _, want := range []string{
		"# == base.yml, patched by surface.yml",
		"# == base.yml\n- id: untouched",
		"# == surface.yml, patched by user.yml\n- id: surface-extra",
	} {
		if !strings.Contains(dump, want) {
			t.Fatalf("dump lost %q:\n%s", want, dump)
		}
	}
	if strings.Index(dump, "# == base.yml, patched by surface.yml") > strings.Index(dump, "# == base.yml\n- id: untouched") {
		t.Fatalf("sections are out of order:\n%s", dump)
	}
}

// errString renders any value as a string for assertions.
func errString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func TestRenderConfigDumpGroupsContiguousRowsUnderOneSeparator(t *testing.T) {
	dir := t.TempDir()
	base := writeDumpFile(t, dir, "base.yml", "- id: a\n  name: ./noop.mjs\n- id: b\n  name: ./noop.mjs\n")
	dump, err := RenderConfigDump(dumpBinName, base, nil, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(dump, "# == base.yml"); got != 1 {
		t.Fatalf("separators: %d\n%s", got, dump)
	}
	if !strings.Contains(dump, "# == base.yml\n- id: a") {
		t.Fatalf("dump:\n%s", dump)
	}
}

func TestRenderConfigDumpComposesOneFlattenedListLikeBoot(t *testing.T) {
	// boot() flattens every layer into ONE patch call. Children supplied by a
	// group `config` replacement join the id index, so a later layer can patch
	// them, and the dump lists that layer on the group row.
	dir := t.TempDir()
	base := writeDumpFile(t, dir, "base.yml", "- id: g\n  name: ./group.mjs\n  group: true\n  config: []\n")
	var warnings []string
	dump, err := RenderConfigDump(dumpBinName, base, []ConfigDumpLayer{
		{Label: "a.yml", Patches: []include.PatchOptions{{"id": "g", "config": []any{
			map[string]any{"id": "child", "name": "./noop.mjs", "config": map[string]any{"v": float64(1)}},
		}}}},
		{Label: "b.yml", Patches: []include.PatchOptions{{"id": "child", "config": map[string]any{"v": float64(2)}}}},
	}, func(line string) { warnings = append(warnings, line) })
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings: %v", warnings)
	}
	list := parseDump(t, dump)
	group, _ := loader.AsMap(list[0])
	children, _ := loader.AsSlice(group["config"])
	if len(children) != 1 {
		t.Fatalf("children: %v", group["config"])
	}
	child, _ := loader.AsMap(children[0])
	childConfig, _ := loader.AsMap(child["config"])
	if childConfig["v"] != float64(2) {
		t.Fatalf("child config: %v", child["config"])
	}
	if !strings.Contains(dump, "# == base.yml, patched by a.yml, b.yml\n- id: g") {
		t.Fatalf("dump:\n%s", dump)
	}
}

func TestRenderConfigDumpKeepsGeneratedIDsAndTheCallersPatches(t *testing.T) {
	dir := t.TempDir()
	base := writeDumpFile(t, dir, "base.yml", "- id: g\n  name: ./group.mjs\n  group: true\n  config: []\n- id: other\n  name: ./noop.mjs\n")
	patches := []include.PatchOptions{{"id": "g", "config": []any{map[string]any{"name": "./noop.mjs"}}}}
	dump, err := RenderConfigDump(dumpBinName, base, []ConfigDumpLayer{
		{Label: "a.yml", Patches: patches},
		{Label: "b.yml", Patches: []include.PatchOptions{{"id": "other", "disabled": true}}},
	}, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# == base.yml, patched by a.yml\n- id: g",
		"# == base.yml, patched by b.yml\n- id: other",
	} {
		if !strings.Contains(dump, want) {
			t.Fatalf("dump lost %q:\n%s", want, dump)
		}
	}
	// The caller's patch list keeps the anonymous child it supplied: the
	// composition works on copies.
	children, _ := loader.AsSlice(patches[0]["config"])
	child, _ := loader.AsMap(children[0])
	if len(child) != 1 || child["name"] != "./noop.mjs" {
		t.Fatalf("the caller's patch gained keys: %v", child)
	}
}

func TestRenderConfigDumpReportsSkippedPatchesThroughTheSink(t *testing.T) {
	dir := t.TempDir()
	base := writeDumpFile(t, dir, "base.yml", "- id: present\n  name: ./noop.mjs\n")
	var warnings []string
	if _, err := RenderConfigDump(dumpBinName, base, []ConfigDumpLayer{
		{Label: "overlay.yml", Patches: []include.PatchOptions{{"id": "absent", "config": map[string]any{"v": true}}}},
	}, func(line string) { warnings = append(warnings, line) }); err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], dumpBinName+" - no such file") && !strings.HasPrefix(warnings[0], dumpBinName+": [overlay.yml] ") {
		t.Fatalf("warnings: %v", warnings)
	}
	if !strings.Contains(warnings[0], "absent") {
		t.Fatalf("warning does not name the row: %v", warnings)
	}
}

func TestRenderConfigDumpRefusesBadInput(t *testing.T) {
	dir := t.TempDir()
	if _, err := RenderConfigDump(dumpBinName, filepath.Join(dir, "missing.yml"), nil, func(string) {}); err == nil ||
		!strings.HasPrefix(err.Error(), dumpBinName+": failed to read config ") {
		t.Fatalf("missing file: %v", err)
	}
	broken := writeDumpFile(t, dir, "broken.yml", "- id: [\n")
	if _, err := RenderConfigDump(dumpBinName, broken, nil, func(string) {}); err == nil ||
		!strings.HasPrefix(err.Error(), dumpBinName+": failed to parse config "+broken+": ") {
		t.Fatalf("broken file: %v", err)
	}
	scalar := writeDumpFile(t, dir, "scalar.yml", "id: nope\n")
	if _, err := RenderConfigDump(dumpBinName, scalar, nil, func(string) {}); err == nil ||
		!strings.Contains(err.Error(), "must be a top-level YAML array of entries") {
		t.Fatalf("scalar root: %v", err)
	}
}

func TestRenderConfigDumpRendersEmptyRootAsAnEmptyList(t *testing.T) {
	dir := t.TempDir()
	base := writeDumpFile(t, dir, "cordis.yml", "[]\n")
	dump, err := RenderConfigDump(dumpBinName, base, nil, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	// An empty composition renders the document terminator alone, as DSH's
	// `lines.join('\n') + '\n'` does.
	if dump != "\n" {
		t.Fatalf("dump of an empty root: %q", dump)
	}
}
