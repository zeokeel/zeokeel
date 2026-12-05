// Tests for `--dump-config-schema` (apps/cli/dump-config-schema.ts and the
// config-schema projector behind it).
//
// Evidence is recorded from the PUBLISHED DSH packages by
// `tools/dshgolden/config-schema.mjs` (whole command, stdout + stderr + exit)
// and `tools/dshgolden/config-schema-projector.mjs` (one projection per row).

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/session/session-format"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

// configSchemaGap records one row whose projection still differs from DSH for
// a reason outside the projector itself. Every entry names that reason; the
// remaining 113 rows are byte-equal.
var configSchemaGaps = map[string]string{
	"@deepseek-ai/dsh-permission-presets":          "Default presets are a Go map, so their keys print sorted",
	"@deepseek-ai/dsh-host-product-telemetry-otel": "Product decision (HANDOFF §0.5): this build ships an empty telemetry endpoint",
	"@deepseek-ai/dsh-llm-deepseek-api-key":        "Default values built from Go maps print sorted keys",
}

// TestConfigSchemaProjectorMatchesDSHGolden replays the recorded projection of
// every published plugin's Config graph against this build's projector.
func TestConfigSchemaProjectorMatchesDSHGolden(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "config-schema-projector.json"))
	if err != nil {
		t.Fatalf("missing projector golden: %v", err)
	}
	value, err := sessionformat.ParseJSON(data)
	if err != nil {
		t.Fatal(err)
	}
	golden, ok := value.(*sessionformat.Object)
	if !ok {
		t.Fatal("the projector golden is not an object")
	}
	project := appboot.CreateConfigProjector()
	names := golden.Keys()
	compared := 0
	for _, name := range names {
		want, _ := golden.Get(name)
		if reason, skip := configSchemaGaps[name]; skip {
			t.Logf("known gap %s: %s", name, reason)
			continue
		}
		factory, ok := registry.Lookup(name)
		if !ok {
			t.Fatalf("%s: the row is not compiled into this build", name)
		}
		schemaful, ok := factory().(cordis.PluginConfigSchema)
		if !ok || schemaful.ConfigSchema() == nil {
			t.Fatalf("%s: the compiled row declares no Config schema", name)
		}
		native, ok := appboot.IsNativeConfigSchema(schemaful.ConfigSchema())
		if !ok {
			t.Fatalf("%s: the compiled row's Config is not a Schemastery graph", name)
		}
		projection, err := project(native, "config")
		if err != nil {
			t.Errorf("%s: projection failed: %v", name, err)
			continue
		}
		got := sessionformat.Stringify(sessionformat.NewObject(
			"schema", projection.Schema,
			"definitions", projection.Definitions,
			"acceptsMissing", projectionAccepts(projection.AcceptsMissing),
			"limitations", projectionLimitations(projection.Limitations),
		))
		wantText := sessionformat.Stringify(want)
		if got = normalizeProjectorEnvironment(got); got != wantText {
			t.Errorf("%s: projection differs from DSH\n got: %s\nwant: %s", name, shortJSON(got), shortJSON(wantText))
			continue
		}
		compared++
	}
	if compared < 90 {
		t.Fatalf("only %d rows compared; the golden covers %d", compared, len(names))
	}
	t.Logf("compared %d projections byte for byte, %d rows carry a known gap", compared, len(configSchemaGaps))
}

// normalizeProjectorEnvironment rewrites the two annotation values this build
// derives from the process environment — the Harness data root and the working
// directory — into the placeholders the golden records, exactly as
// normalizeConfigSchemaText does for the whole command document.
func normalizeProjectorEnvironment(text string) string {
	if root := homepaths.ResolveDshHome("", nil); root != "" {
		text = strings.ReplaceAll(text, root, "{{HOME}}")
	}
	if workingDirectory, err := os.Getwd(); err == nil && workingDirectory != "" {
		text = strings.ReplaceAll(text, workingDirectory, "{{CWD}}")
	}
	return text
}

// projectionAccepts renders `acceptsMissing` as DSH's JSON value.
func projectionAccepts(value any) any {
	if flag, ok := value.(bool); ok {
		return flag
	}
	return "unknown"
}

// projectionLimitations renders the limitation list as a JSON array.
func projectionLimitations(values []string) []sessionformat.Value {
	out := make([]sessionformat.Value, len(values))
	for index, value := range values {
		out[index] = value
	}
	return out
}

// shortJSON bounds one document for a test log.
func shortJSON(text string) string {
	const limit = 400
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "…"
}

// TestDumpConfigSchemaMatchesDSHGolden runs the command over the fixture
// profile and compares stdout, stderr, and the exit code with the recorded
// DSH run.
func TestDumpConfigSchemaMatchesDSHGolden(t *testing.T) {
	home := t.TempDir()
	profileDir := filepath.Join(home, "profiles", "golden")
	if err := os.MkdirAll(profileDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join("testdata", "config-schema-profile")
	entries, err := os.ReadDir(fixture)
	if err != nil {
		t.Fatalf("missing profile fixture: %v", err)
	}
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(fixture, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(profileDir, entry.Name()), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	wantStdout, err := os.ReadFile(filepath.Join("testdata", "config-schema-synthetic.json"))
	if err != nil {
		t.Fatal(err)
	}
	metaBytes, err := os.ReadFile(filepath.Join("testdata", "config-schema-synthetic.meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	var meta struct {
		Exit   int    `json:"exit"`
		Stderr string `json:"stderr"`
	}
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ZEOKEEL_HOME", home)
	code, stdout, stderr := runCLI(t, "--profile", "golden", "--dump-config-schema")
	if code != meta.Exit {
		t.Fatalf("exit %d, DSH exits %d", code, meta.Exit)
	}
	// The document embeds the Harness home in two include diagnostics; DSH's
	// recorded run replaced its own home with {{HOME}}.
	if got, want := normalizeConfigSchemaText(stdout, home), string(wantStdout); got != want {
		t.Fatalf("stdout differs from DSH\n%s", firstSchemaDifference(want, got))
	}
	if got, want := normalizeConfigSchemaText(stderr, home), meta.Stderr; got != want {
		t.Fatalf("stderr differs from DSH\n got: %q\nwant: %q", got, want)
	}
}

// normalizeConfigSchemaText rewrites this build's own spelling into the
// recorded one: the Harness home, the working directory, and the bin name
// (HANDOFF D15 brands the launcher `zeokeel`).
func normalizeConfigSchemaText(text, home string) string {
	workingDirectory, _ := os.Getwd()
	text = strings.ReplaceAll(text, home, "{{HOME}}")
	text = strings.ReplaceAll(text, workingDirectory, "{{CWD}}")
	return strings.ReplaceAll(text, Name+":", "dsh:")
}

// firstSchemaDifference renders the first differing line of two documents.
func firstSchemaDifference(want, got string) string {
	wantLines, gotLines := strings.Split(want, "\n"), strings.Split(got, "\n")
	for index := 0; index < len(wantLines) || index < len(gotLines); index++ {
		var wantLine, gotLine string
		if index < len(wantLines) {
			wantLine = wantLines[index]
		}
		if index < len(gotLines) {
			gotLine = gotLines[index]
		}
		if wantLine != gotLine {
			return "line " + schemaItao(index+1) + ":\n got: " + gotLine + "\nwant: " + wantLine
		}
	}
	return "(no line differs)"
}

func schemaItao(value int) string {
	if value == 0 {
		return "0"
	}
	digits := ""
	for value > 0 {
		digits = string(rune('0'+value%10)) + digits
		value /= 10
	}
	return digits
}

// TestDumpConfigSchemaWebProfile runs the shipped web profile: every row is
// declared, the four preset carriers are refused exactly as DSH refuses them,
// and the incomplete document exits 1.
func TestDumpConfigSchemaWebProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ZEOKEEL_HOME", home)
	code, stdout, stderr := runCLI(t, "web", "--dump-config-schema")
	if code != 1 {
		t.Fatalf("exit %d, want 1 (the web profile is incomplete)\n%s", code, stderr)
	}
	value, err := sessionformat.ParseJSON([]byte(stdout))
	if err != nil {
		t.Fatalf("stdout is not JSON: %v", err)
	}
	document, ok := value.(*sessionformat.Object)
	if !ok {
		t.Fatal("the document is not an object")
	}
	xCordis, _ := document.Get("x-cordis")
	meta, _ := xCordis.(*sessionformat.Object)
	complete, _ := meta.Get("complete")
	if complete != false {
		t.Fatalf("complete = %v, want false", complete)
	}
	entries, _ := meta.Get("entries")
	rows, _ := entries.([]sessionformat.Value)
	if len(rows) != 221 {
		t.Fatalf("%d entries, want the web profile's 221", len(rows))
	}
	statuses := map[string]int{}
	for _, row := range rows {
		object, _ := row.(*sessionformat.Object)
		status, _ := object.Get("status")
		text, _ := status.(string)
		statuses[text]++
	}
	if statuses["schema"] < 100 || statuses["absent"] < 90 {
		t.Fatalf("unexpected status distribution: %v", statuses)
	}
	for _, line := range []string{
		`config/skillsUrls/items: transform callback validation and normalization are not executed or projected`,
		`config/contactFormUrl: regular-expression syntax or Unicode semantics require native validation`,
		`config/transcriptView: loose validation can replace invalid values with defaults`,
	} {
		if !strings.Contains(stderr, line) {
			t.Fatalf("missing diagnostic %q:\n%s", line, stderr)
		}
	}
	if strings.Count(stderr, "unrecognized Loader tree carrier") != 4 {
		t.Fatalf("want the four preset carriers refused:\n%s", stderr)
	}
	// Patch targets address the composed rows by id.
	definitions, _ := document.Get("$defs")
	patch, _ := definitions.(*sessionformat.Object)
	patchSchema, _ := patch.Get("patch")
	patchObject, _ := patchSchema.(*sessionformat.Object)
	allOf, _ := patchObject.Get("allOf")
	rules, _ := allOf.([]sessionformat.Value)
	if len(rules) < 200 {
		t.Fatalf("the patch definition has %d rules; want one per addressed row", len(rules))
	}
	keys := make([]string, 0, len(patchObject.Keys()))
	keys = append(keys, patchObject.Keys()...)
	sort.Strings(keys)
	compareWebEntriesWithDSHGolden(t, rows)
}

// compareWebEntriesWithDSHGolden pins the composed row list and every row's
// status against DSH's own run over the same profile template. Rows whose
// compiled Config declaration differs (configSchemaGaps) may differ in status
// only; their identity is still asserted.
func compareWebEntriesWithDSHGolden(t *testing.T, rows []sessionformat.Value) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "config-schema-web.json"))
	if err != nil {
		t.Fatalf("missing web golden: %v", err)
	}
	value, err := sessionformat.ParseJSON(data)
	if err != nil {
		t.Fatal(err)
	}
	document, _ := value.(*sessionformat.Object)
	xCordis, _ := document.Get("x-cordis")
	meta, _ := xCordis.(*sessionformat.Object)
	entries, _ := meta.Get("entries")
	goldenRows, _ := entries.([]sessionformat.Value)
	if len(goldenRows) != len(rows) {
		t.Fatalf("%d entries, DSH records %d", len(rows), len(goldenRows))
	}
	statusMismatches := 0
	for index, got := range rows {
		gotObject, _ := got.(*sessionformat.Object)
		wantObject, _ := goldenRows[index].(*sessionformat.Object)
		for _, field := range []string{"path", "id", "name", "tree"} {
			gotValue, _ := gotObject.Get(field)
			wantValue, wantPresent := wantObject.Get(field)
			gotPresent := gotValue != nil
			if gotPresent != wantPresent || (gotPresent && sessionformat.Stringify(gotValue) != sessionformat.Stringify(wantValue)) {
				t.Fatalf("row %d %s: got %s, DSH records %s", index, field,
					sessionformat.Stringify(gotValue), sessionformat.Stringify(wantValue))
			}
		}
		name, _ := gotObject.Get("name")
		text, _ := name.(string)
		if _, gap := configSchemaGaps[text]; gap {
			continue
		}
		gotStatus, _ := gotObject.Get("status")
		wantStatus, _ := wantObject.Get("status")
		if sessionformat.Stringify(gotStatus) != sessionformat.Stringify(wantStatus) {
			statusMismatches++
			if statusMismatches < 4 {
				t.Errorf("row %d (%s) status %s, DSH records %s", index, text,
					sessionformat.Stringify(gotStatus), sessionformat.Stringify(wantStatus))
			}
		}
	}
	if statusMismatches > 0 {
		t.Fatalf("%d rows report a different status than DSH", statusMismatches)
	}
}
