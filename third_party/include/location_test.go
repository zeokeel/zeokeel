// Port of the source-position half of DSH scripts/cordis-loader-rc9.spec.ts
// ("Include 1.2.0 config files"): every diagnostic points at the line and
// column that writes the value, including values a patch or an insert supplies
// and values a parent file supplies to a nested include.
package include

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// yamlApp writes files into a temp dir and mounts an Include over root.yml.
type yamlApp struct {
	t        *testing.T
	root     cordis.Context
	loader   *loader.Loader
	include  *Include
	entryID  string
	filename string
	dir      string
}

func yamlFixture(t *testing.T, files map[string]string) *yamlApp {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	l, _, err := loader.Start(root, loader.Options{
		BaseDir: dir,
		Lookup: func(name string) (registry.Factory, bool) {
			return nil, false
		},
		Builtins: map[string]registry.Factory{
			"include": New,
			"group":   loader.NewGroup,
			"example": func() cordis.Plugin { return &countingPlugin{counter: &countedPlugins{}, name: "example"} },
			"typed": func() cordis.Plugin {
				return &schemaPlugin{name: "typed", schema: schemastery.Object(
					schemastery.Field("value", schemastery.Number().Required()),
				)}
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	id, err := l.Create(loader.EntryOptions{"name": "cordis:include", "config": map[string]any{"path": "./root.yml"}}, "", -1)
	app := &yamlApp{t: t, root: root, loader: l, entryID: id, dir: dir, filename: filepath.Join(dir, "root.yml")}
	entry, ok := l.Store(id)
	if !ok {
		t.Fatalf("include entry %s missing after create (create error %v)", id, err)
	}
	if entry.Subtree() == nil {
		t.Fatalf("include did not mount a subtree (create error %v)", err)
	}
	app.include = includeOf(t, l, id)
	return app
}

// schemaPlugin declares a config schema so a value can be rejected by path.
type schemaPlugin struct {
	name   string
	schema *schemastery.Schema
}

func (p *schemaPlugin) Name() string { return p.name }

func (p *schemaPlugin) ConfigSchema() cordis.ConfigSchema { return p.schema }

func (p *schemaPlugin) Activate(cordis.Context, cordis.Value) error { return nil }

// nested returns the subtree of a nested Include entry (tree-local id).
func (a *yamlApp) nested(id string) *loader.EntryTree {
	a.t.Helper()
	tree := a.subtreeOf(a.include.Tree(), id)
	if tree == nil {
		a.t.Fatalf("entry %s has no subtree", id)
	}
	return tree
}

func (a *yamlApp) subtreeOf(parent *loader.EntryTree, id string) *loader.EntryTree {
	entries := parent.Entries()
	for _, entry := range entries {
		if entry.LocalID() == id && entry.Subtree() != nil {
			return entry.Subtree()
		}
	}
	return nil
}

func TestGetLocationOfFileValues(t *testing.T) {
	app := yamlFixture(t, map[string]string{"root.yml": strings.Join([]string{
		"- id: bad",
		"  name: cordis:example",
		"  disabled: 1",
		"- id: typed",
		"  name: cordis:typed",
		"  config:",
		"    value: text",
		"",
	}, "\n")})
	tree := app.include.Tree()
	if location := tree.GetLocation("bad", []any{"disabled"}); location == nil ||
		*location != (loader.SourceLocation{Filename: app.filename, Line: 3, Column: 13}) {
		t.Fatalf("disabled position %#v", location)
	}
	if location := tree.GetLocation("typed", []any{"config", "value"}); location == nil ||
		*location != (loader.SourceLocation{Filename: app.filename, Line: 7, Column: 12}) {
		t.Fatalf("value position %#v", location)
	}
	// a collection is represented by the key that holds it, an unknown path by
	// its deepest written ancestor
	if location := tree.GetLocation("typed", []any{"config"}); location == nil ||
		*location != (loader.SourceLocation{Filename: app.filename, Line: 6, Column: 3}) {
		t.Fatalf("config position %#v", location)
	}
	if location := tree.GetLocation("typed", []any{"config", "unknown", "deep"}); location == nil ||
		*location != (loader.SourceLocation{Filename: app.filename, Line: 6, Column: 3}) {
		t.Fatalf("deepest ancestor position %#v", location)
	}
	if location := tree.GetLocation("typed", nil); location == nil ||
		*location != (loader.SourceLocation{Filename: app.filename, Line: 4, Column: 3}) {
		t.Fatalf("entry position %#v", location)
	}
}

func TestInvalidEntriesAndValuesAreLocated(t *testing.T) {
	app := yamlFixture(t, map[string]string{"root.yml": strings.Join([]string{
		"- id: bad",
		"  name: cordis:example",
		"  disabled: 1",
		"- id: typed",
		"  name: cordis:typed",
		"  config:",
		"    value: text",
		"",
	}, "\n")})
	// every issue of a rejected entry names the option and its position
	entry, err := app.loader.Resolve(app.entryID + ":" + "typed")
	if err != nil {
		t.Fatal(err)
	}
	activation := entry.ActivationError()
	if activation == nil {
		t.Fatal("an invalid config value was accepted")
	}
	message := activation.Error()
	if !strings.Contains(message, "(at value, "+app.filename+":7:12)") {
		t.Fatalf("config error %q lacks the value position", message)
	}
	// a non-mapping entry is located at the value that writes it
	nonMapping := strings.Join([]string{
		"- id: ok",
		"  name: cordis:example",
		"- id: g",
		"  name: cordis:group",
		"  group: true",
		"  config:",
		"    - plain",
		"",
	}, "\n")
	path := filepath.Join(app.dir, "bad.yml")
	if err := os.WriteFile(path, []byte(nonMapping), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = ParseEntryFile(path, nonMapping)
	var configErr *ConfigFileError
	if !errors.As(err, &configErr) {
		t.Fatalf("error is %v, want *ConfigFileError", err)
	}
	if len(configErr.Issues) != 1 {
		t.Fatalf("issues %#v", configErr.Issues)
	}
	issue := configErr.Issues[0]
	if issue.Message != "entry must be an object" ||
		issue.Location != (loader.SourceLocation{Filename: path, Line: 7, Column: 7}) {
		t.Fatalf("issue %#v", issue)
	}
}

func TestGetLocationFollowsPatchesIntoTheParentFile(t *testing.T) {
	app := yamlFixture(t, map[string]string{
		"root.yml": strings.Join([]string{
			"- id: inner",
			"  name: cordis:include",
			"  config:",
			"    path: ./inner.yml",
			"    patches:",
			"      - id: typed",
			"        config:",
			"          value: text",
			"",
		}, "\n"),
		"inner.yml": strings.Join([]string{
			"- id: typed",
			"  name: cordis:typed",
			"  config:",
			"    value: 1",
			"",
		}, "\n"),
	})
	inner := app.nested("inner")
	// the override lives in the parent file, at `config.value` of the patch
	location := inner.GetLocation("typed", []any{"config", "value"})
	if location == nil || location.Filename != app.filename || location.Line != 8 {
		t.Fatalf("patch override position %#v", location)
	}
}

func TestGetLocationFollowsAnInsertIntoTheParentFile(t *testing.T) {
	app := yamlFixture(t, map[string]string{
		"root.yml": strings.Join([]string{
			"- id: inner",
			"  name: cordis:include",
			"  config:",
			"    path: ./inner.yml",
			"    patches:",
			"      - insert:",
			"          - id: typed",
			"            name: cordis:typed",
			"            config:",
			"              value: text",
			"",
		}, "\n"),
		"inner.yml": "[]\n",
	})
	inner := app.nested("inner")
	location := inner.GetLocation("typed", []any{"config", "value"})
	if location == nil || location.Filename != app.filename || location.Line != 10 {
		t.Fatalf("inserted value position %#v", location)
	}
}

func TestGetLocationSkipsRuntimeChanges(t *testing.T) {
	app := yamlFixture(t, map[string]string{"root.yml": strings.Join([]string{
		"- id: typed",
		"  name: cordis:typed",
		"  config:",
		"    value: 1",
		"",
	}, "\n")})
	tree := app.include.Tree()
	entry, err := app.loader.Resolve(app.entryID + ":typed")
	if err != nil {
		t.Fatal(err)
	}
	if location := tree.GetLocation("typed", []any{"config", "value"}); location == nil {
		t.Fatal("a written value has no position")
	}
	// A value changed at runtime is not written anywhere yet. The file is made
	// read-only so the change stays in memory: this is DSH's read-only case
	// (deviation 4a), and it keeps the assertion independent of when a
	// background write would land.
	if err := os.Chmod(app.filename, 0o444); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(app.filename, 0o644) }()
	if err := app.loader.Update(entry.ID(), loader.EntryOptions{"config": map[string]any{"value": 2.0}}); err != nil {
		t.Fatal(err)
	}
	if err := app.include.Flush(); err == nil || !strings.Contains(err.Error(), "unsaved change") {
		t.Fatalf("flush of a read-only file: %v", err)
	}
	if location := tree.GetLocation("typed", []any{"config", "value"}); location != nil {
		t.Fatalf("a pending change kept its old position: %#v", location)
	}
	// and a removed entry has none at all
	if err := app.loader.Remove(entry.ID()); err != nil {
		t.Fatal(err)
	}
	if err := app.include.Flush(); err == nil || !strings.Contains(err.Error(), "unsaved change") {
		t.Fatalf("flush after removal: %v", err)
	}
	if location := tree.GetLocation("typed", nil); location != nil {
		t.Fatalf("a removed entry kept its position: %#v", location)
	}
}

func TestPathChangeRestartsTheInclude(t *testing.T) {
	app := yamlFixture(t, map[string]string{
		"root.yml": strings.Join([]string{
			"- id: inner",
			"  name: cordis:include",
			"  config:",
			"    path: ./one.yml",
			"",
		}, "\n"),
		"one.yml": "- id: a\n  name: cordis:example\n",
		"two.yml": "- id: b\n  name: cordis:example\n",
	})
	innerEntry, err := app.loader.Resolve(app.entryID + ":inner")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := innerEntry.Subtree().Store("a"); !ok {
		t.Fatal("the first file's entry did not mount")
	}
	// a new path cannot be taken in place: the entry restarts and reads it
	if err := app.loader.Update(innerEntry.ID(), loader.EntryOptions{"config": map[string]any{"path": "./two.yml"}}); err != nil {
		t.Fatal(err)
	}
	restarted, err := app.loader.Resolve(app.entryID + ":inner")
	if err != nil {
		t.Fatal(err)
	}
	subtree := restarted.Subtree()
	if subtree == nil {
		t.Fatal("the restarted include has no subtree")
	}
	if _, ok := subtree.Store("b"); !ok {
		t.Fatalf("the new file's entry did not mount: %#v", subtree.Entries())
	}
	if _, ok := subtree.Store("a"); ok {
		t.Fatal("the old file's entry survived the restart")
	}
}
