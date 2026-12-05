// Ports of DSH scripts/cordis-entry-yaml.spec.ts ("Include YAML dialect"),
// the YAML parts of scripts/cordis-loader-rc9.spec.ts ("Include 1.2.0 config
// files") and the Include read path.
package include

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/internal/registry"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

func TestReadsJsScalarsAsExpressionNodes(t *testing.T) {
	parsed, err := ParseEntryYAML("- id: a\n  name: example\n  disabled: !!js process.env.OFF\n")
	if err != nil {
		t.Fatal(err)
	}
	// ParseEntryYAML is `parseEntryYaml`: a mapping is a JavaScript object, so
	// the row keeps its document member order (D12).
	rows, ok := parsed.([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("got %#v", parsed)
	}
	row, ok := rows[0].(*sf.Object)
	if !ok {
		t.Fatalf("row is %T", rows[0])
	}
	if got := row.Keys(); !reflect.DeepEqual(got, []string{"id", "name", "disabled"}) {
		t.Fatalf("member order %v", got)
	}
	if id, _ := row.Get("id"); id != "a" {
		t.Fatalf("id %#v", id)
	}
	if name, _ := row.Get("name"); name != "example" {
		t.Fatalf("name %#v", name)
	}
	if disabled, _ := row.Get("disabled"); disabled != (loader.JsExpr{Expr: "process.env.OFF"}) {
		t.Fatalf("disabled %#v", disabled)
	}
}

func TestReadsScalarsUnderTheYAML12CoreSchema(t *testing.T) {
	parsed, err := ParseEntryYAML("- 0b101\n- 0o17\n- 0x1F\n- yes\n- 2001-01-01\n- ~\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []any{"0b101", 15.0, 31.0, "yes", "2001-01-01", nil}
	if !reflect.DeepEqual(parsed, want) {
		t.Fatalf("got %#v", parsed)
	}
	if v, err := ParseEntryYAML(""); v != nil || err != nil {
		t.Fatalf("empty document: %#v %v", v, err)
	}
}

func TestRejectsUnknownTags(t *testing.T) {
	for _, src := range []string{"- !!binary aGVsbG8=\n", "- !custom value\n"} {
		if _, err := ParseEntryYAML(src); err == nil || !strings.Contains(err.Error(), "Unresolved tag") {
			t.Fatalf("%q: %v", src, err)
		}
	}
}

func TestLocatesParseErrors(t *testing.T) {
	_, err := ParseEntryYAML("- id: a\n  name: [\n")
	// DSH (yaml package) reports 3:1; yaml.v3 reports the line it stopped on.
	if line, _, ok := EntryYAMLErrorPosition(err); !ok || line < 2 {
		t.Fatalf("position of %v: %d %v", err, line, ok)
	}
	if _, _, ok := EntryYAMLErrorPosition(errors.New("other")); ok {
		t.Fatal("unrelated error has a position")
	}
	if _, err := ParseEntryYAML("- id: a\n  config: *missing\n"); err == nil || err.Error() != "Unresolved alias: *missing" {
		t.Fatalf("alias: %v", err)
	}
	if _, err := ParseEntryYAML("- id: a\n  config: *later\n- id: b\n  config: &later {}\n"); err == nil || err.Error() != "Alias *later must follow its anchor" {
		t.Fatalf("alias order: %v", err)
	}
}

func TestParsesYAML12CoreScalarsInConfig(t *testing.T) {
	parsed, err := ParseEntryYAML("- id: typed\n  name: cordis:typed\n  config:\n    value: 0x10\n")
	if err != nil {
		t.Fatal(err)
	}
	row := parsed.([]any)[0].(*sf.Object)
	cfg, ok := row.At("config").(*sf.Object)
	if !ok {
		t.Fatalf("config %#v", row.At("config"))
	}
	if got := cfg.Keys(); !reflect.DeepEqual(got, []string{"value"}) {
		t.Fatalf("member order %v", got)
	}
	if value, _ := cfg.Get("value"); value != 16.0 {
		t.Fatalf("got %#v", value)
	}
}

func TestRejectsAFileWithANonMappingEntry(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rows.yml")
	if err := os.WriteFile(path, []byte("- id: ok\n  name: cordis:example\n- id: g\n  name: cordis:group\n  group: true\n  config:\n    - plain\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := ReadEntryFile(path, nil)
	var cfe *ConfigFileError
	if !errors.As(err, &cfe) || cfe.Stage != "validate" || len(cfe.Issues) != 1 || cfe.Issues[0].Message != "entry must be an object" {
		t.Fatalf("got %v", err)
	}
}

func TestParsePatchListRejectsNonArrays(t *testing.T) {
	if _, err := ParsePatchList("x.yml", "id: a\n"); err == nil || !strings.Contains(err.Error(), "must be a top-level YAML array") {
		t.Fatalf("got %v", err)
	}
	if _, err := ParsePatchList("x.yml", "- 1\n"); err == nil || !strings.Contains(err.Error(), "must be a mapping") {
		t.Fatalf("got %v", err)
	}
}

type recorder struct {
	name    string
	configs *[]any
}

func (r recorder) Name() string { return r.name }
func (r recorder) Activate(_ cordis.Context, config cordis.Value) error {
	*r.configs = append(*r.configs, config)
	return nil
}

func TestIncludeMountsFileWithPatches(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "inner.yml"), []byte("- id: a\n  name: example\n  config:\n    value: 1\n- id: b\n  name: missing-plugin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var configs []any
	root := cordis.Root()
	defer func() { _ = root.DisposeAll() }()
	l, _, err := loader.Start(root, loader.Options{
		BaseDir: dir,
		Lookup: func(name string) (registry.Factory, bool) {
			if name == "example" {
				return func() cordis.Plugin { return recorder{name: "example", configs: &configs} }, true
			}
			return nil, false
		},
		Builtins: map[string]registry.Factory{"include": New},
	})
	if err != nil {
		t.Fatal(err)
	}
	id, err := l.Create(loader.EntryOptions{"name": "cordis:include", "config": map[string]any{
		"path": "./inner.yml",
		"patches": []any{
			map[string]any{"id": "a", "config": map[string]any{"value": loader.JsExpr{Expr: "Number('2')"}}},
			map[string]any{"insert": []any{map[string]any{"id": "c", "name": "example"}}},
		},
	}}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	a, err := l.Resolve(id + ":a")
	if err != nil {
		t.Fatal(err)
	}
	if !a.Active() || len(configs) != 2 || !reflect.DeepEqual(configs[0], map[string]any{"value": 2.0}) {
		t.Fatalf("a active=%v configs=%#v", a.Active(), configs)
	}
	unresolved := l.Unresolved()
	if len(unresolved) != 1 || unresolved[0].ID != id+":b" || unresolved[0].Name != "missing-plugin" {
		t.Fatalf("unresolved %#v", unresolved)
	}
	var ids []string
	for _, e := range l.Entries() {
		ids = append(ids, e.ID())
	}
	if want := []string{id, id + ":a", id + ":b", id + ":c"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("entries %v, want %v", ids, want)
	}
}
