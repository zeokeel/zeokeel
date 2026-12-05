// Port of DSH scripts/cordis-include-journal.spec.ts: file reconciliation and
// persistence results through real Loader entries.
package include

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// row is one `cordis:example` row with a numeric value.
func row(id string, value float64) map[string]any {
	return map[string]any{"id": id, "name": "cordis:example", "config": map[string]any{"value": value}}
}

type countedPlugins struct {
	mu      sync.Mutex
	applies int
}

func (c *countedPlugins) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.applies
}

func (c *countedPlugins) plugin(name string) cordis.Plugin {
	return &countingPlugin{counter: c, name: name}
}

type countingPlugin struct {
	counter *countedPlugins
	name    string
}

func (p *countingPlugin) Name() string { return p.name }

func (p *countingPlugin) Activate(cordis.Context, cordis.Value) error {
	p.counter.mu.Lock()
	p.counter.applies++
	p.counter.mu.Unlock()
	return nil
}

type journalApp struct {
	t         *testing.T
	root      cordis.Context
	loader    *loader.Loader
	include   *Include
	includeID string
	filename  string
	dir       string
	counted   *countedPlugins
}

// journalFixture writes data to root.json and mounts an Include over it.
func journalFixture(t *testing.T, data []any) *journalApp {
	t.Helper()
	dir := t.TempDir()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	counted := &countedPlugins{}
	l, _, err := loader.Start(root, loader.Options{
		BaseDir: dir,
		Lookup: func(name string) (registry.Factory, bool) {
			return nil, false
		},
		Builtins: map[string]registry.Factory{
			"include": New,
			"group":   loader.NewGroup,
			"example": func() cordis.Plugin { return counted.plugin("example") },
			"counted": func() cordis.Plugin { return counted.plugin("counted") },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(dir, "root.json")
	encoded, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	id, err := l.Create(loader.EntryOptions{"name": "cordis:include", "config": map[string]any{"path": "./root.json"}}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := l.Store(id)
	if !ok {
		t.Fatalf("include entry %s missing", id)
	}
	subtree := entry.Subtree()
	if subtree == nil {
		t.Fatal("include did not mount a subtree")
	}
	app := &journalApp{t: t, root: root, loader: l, includeID: id, filename: filename, dir: dir, counted: counted}
	app.include = includeOf(t, l, id)
	return app
}

// includeOf returns the live Include plugin of an entry.
func includeOf(t *testing.T, l *loader.Loader, id string) *Include {
	t.Helper()
	entry, err := l.Resolve(id)
	if err != nil {
		t.Fatalf("include entry %s: %v", id, err)
	}
	plugin, ok := entry.Plugin().(*Include)
	if !ok {
		t.Fatalf("entry %s does not host an Include", id)
	}
	return plugin
}

func (a *journalApp) subtree() *loader.EntryTree {
	entry, _ := a.loader.Store(a.includeID)
	return entry.Subtree()
}

func (a *journalApp) read() []any {
	a.t.Helper()
	content, err := os.ReadFile(a.filename)
	if err != nil {
		a.t.Fatal(err)
	}
	var data any
	if err := json.Unmarshal(content, &data); err != nil {
		a.t.Fatalf("read %s: %v", content, err)
	}
	list, _ := data.([]any)
	return list
}

func (a *journalApp) edit(data []any) {
	a.t.Helper()
	encoded, err := json.Marshal(data)
	if err != nil {
		a.t.Fatal(err)
	}
	if err := os.WriteFile(a.filename, encoded, 0o644); err != nil {
		a.t.Fatal(err)
	}
}

func (a *journalApp) update(id string, value float64) {
	a.t.Helper()
	if err := a.subtree().Update(id, loader.EntryOptions{"config": map[string]any{"value": value}}); err != nil {
		a.t.Fatalf("update %s: %v", id, err)
	}
}

// activeValue reads the `value` member of an entry's active config.
func activeValue(entry *loader.Entry) any {
	config, _ := loader.AsMap(entry.ActiveConfig())
	return config["value"]
}

func (a *journalApp) value(id string) any {
	a.t.Helper()
	entry, ok := a.subtree().Store(id)
	if !ok {
		a.t.Fatalf("entry %s missing", id)
	}
	config, _ := loader.AsMap(entry.ActiveConfig())
	return config["value"]
}
func TestJournalMergesIndependentFileAndRuntimeEdits(t *testing.T) {
	for _, order := range []string{"refresh-first", "update-first"} {
		t.Run(order, func(t *testing.T) {
			app := journalFixture(t, []any{row("a", 1), row("b", 1)})
			app.edit([]any{row("a", 1), row("b", 3)})
			// DSH runs both in the microtask queue, so either order converges;
			// the Go port's reads and mutations are serialized against each
			// other (EntryTree.Mutation) and drained by Flush.
			if order == "refresh-first" {
				if err := app.include.Refresh(); err != nil {
					t.Fatal(err)
				}
				app.update("a", 2)
			} else {
				app.update("a", 2)
				if err := app.include.Refresh(); err != nil {
					t.Fatal(err)
				}
			}
			if err := app.include.Flush(); err != nil {
				t.Fatal(err)
			}
			if got := app.value("a"); got != 2.0 {
				t.Fatalf("a holds %#v", got)
			}
			if got := app.value("b"); got != 3.0 {
				t.Fatalf("b holds %#v", got)
			}
			if got, want := app.read(), []any{row("a", 2), row("b", 3)}; !reflect.DeepEqual(got, want) {
				t.Fatalf("file %#v, want %#v", got, want)
			}
		})
	}
}

func TestJournalLetsTheFileWinAConflictingEdit(t *testing.T) {
	app := journalFixture(t, []any{row("a", 1)})
	app.edit([]any{row("a", 3)})
	app.update("a", 2)
	if err := app.include.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := app.value("a"); got != 3.0 {
		t.Fatalf("a holds %#v", got)
	}
	if got, want := app.read(), []any{row("a", 3)}; !reflect.DeepEqual(got, want) {
		t.Fatalf("file %#v, want %#v", got, want)
	}
}

func TestJournalRetainsUnsavedEditsAcrossAMissingOrInvalidFile(t *testing.T) {
	app := journalFixture(t, []any{row("a", 1)})
	if err := os.Remove(app.filename); err != nil {
		t.Fatal(err)
	}
	app.update("a", 2)
	if err := app.include.Flush(); err == nil || !strings.Contains(err.Error(), "unsaved change") {
		t.Fatalf("flush after a missing file: %v", err)
	}
	if _, err := os.ReadFile(app.filename); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the missing file was recreated: %v", err)
	}
	if got := app.value("a"); got != 2.0 {
		t.Fatalf("a holds %#v", got)
	}
	if err := os.WriteFile(app.filename, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := app.include.Refresh(); err == nil || !strings.Contains(err.Error(), "failed to parse") {
		t.Fatalf("refresh of an invalid file: %v", err)
	}
	content, err := os.ReadFile(app.filename)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "{" {
		t.Fatalf("the invalid file was rewritten: %q", content)
	}
	app.edit([]any{row("a", 1), row("b", 1)})
	if err := app.include.Refresh(); err != nil {
		t.Fatal(err)
	}
	if err := app.include.Flush(); err != nil {
		t.Fatal(err)
	}
	if got, want := app.read(), []any{row("a", 2), row("b", 1)}; !reflect.DeepEqual(got, want) {
		t.Fatalf("file %#v, want %#v", got, want)
	}
}

func TestJournalRoutesPatchOwnedFieldsAndInsertedRowsIntoTheParentFile(t *testing.T) {
	app := journalFixture(t, []any{})
	inner := filepath.Join(app.dir, "inner.json")
	original := `[{"id":"a","name":"cordis:example","config":{"value":1}}]`
	if err := os.WriteFile(inner, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	id, err := app.subtree().Create(loader.EntryOptions{"name": "cordis:include", "config": map[string]any{
		"path": "./inner.json",
		"patches": []any{
			map[string]any{"id": "a", "disabled": true},
			map[string]any{"insert": []any{row("b", 1)}},
		},
	}}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	child := includeOf(t, app.loader, id)
	childTree := child.Tree()
	if err := childTree.Update("a", loader.EntryOptions{"disabled": false}); err != nil {
		t.Fatal(err)
	}
	// A mutation is serialized against the reconcile, but a pending write is
	// drained explicitly before the next one.
	if err := child.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := childTree.Update("b", loader.EntryOptions{"config": map[string]any{"value": 2.0}}); err != nil {
		t.Fatal(err)
	}
	if err := child.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := app.include.Flush(); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(inner)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != original {
		t.Fatalf("the child file changed: %s", content)
	}
	read := app.read()
	if len(read) != 1 {
		t.Fatalf("parent file %#v", read)
	}
	config, _ := read[0].(map[string]any)["config"].(map[string]any)
	want := map[string]any{
		"path": "./inner.json",
		"patches": []any{
			map[string]any{"id": "a", "disabled": false},
			map[string]any{"insert": []any{row("b", 2)}},
		},
	}
	if !reflect.DeepEqual(config, want) {
		t.Fatalf("parent config %#v, want %#v", config, want)
	}
	a, _ := childTree.Store("a")
	if got := activeValue(a); got != 1.0 {
		t.Fatalf("a holds %#v", got)
	}
	b, _ := childTree.Store("b")
	if got := activeValue(b); got != 2.0 {
		t.Fatalf("b holds %#v", got)
	}
}

func TestJournalRetainsReadOnlyFileChangesUntilAWritableRetry(t *testing.T) {
	app := journalFixture(t, []any{row("a", 1)})
	if err := os.Chmod(app.filename, 0o444); err != nil {
		t.Fatal(err)
	}
	app.update("a", 2)
	if err := app.include.Flush(); err == nil || !strings.Contains(err.Error(), "unsaved change") {
		t.Fatalf("flush of a read-only file: %v", err)
	}
	if got, want := app.read(), []any{row("a", 1)}; !reflect.DeepEqual(got, want) {
		t.Fatalf("file %#v, want %#v", got, want)
	}
	if got := app.value("a"); got != 2.0 {
		t.Fatalf("a holds %#v", got)
	}
	if err := os.Chmod(app.filename, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := app.include.Flush(); err != nil {
		t.Fatal(err)
	}
	if got, want := app.read(), []any{row("a", 2)}; !reflect.DeepEqual(got, want) {
		t.Fatalf("file %#v, want %#v", got, want)
	}
}

func TestJournalPreservesFileTextOnFileDrivenRemovalAndDrainsBeforeShutdown(t *testing.T) {
	app := journalFixture(t, []any{row("a", 1), row("b", 1)})
	edited := `[{"id":"a","name":"cordis:example","config":{"value":1}}]` + "\n"
	if err := os.WriteFile(app.filename, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := app.include.Refresh(); err != nil {
		t.Fatal(err)
	}
	if _, ok := app.subtree().Store("b"); ok {
		t.Fatal("the file-driven removal kept b")
	}
	content, err := os.ReadFile(app.filename)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != edited {
		t.Fatalf("the file changed: %q", content)
	}
	app.update("a", 2)
	app.include.stop()
	if got, want := app.read(), []any{row("a", 2)}; !reflect.DeepEqual(got, want) {
		t.Fatalf("file %#v, want %#v", got, want)
	}
}

func TestJournalKeepsPersistedRuntimeEditsWhenTheIncludeConfigChanges(t *testing.T) {
	app := journalFixture(t, []any{row("a", 1)})
	if err := app.subtree().Update("a", loader.EntryOptions{"disabled": true}); err != nil {
		t.Fatal(err)
	}
	if err := app.include.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := app.loader.Update(app.includeID, loader.EntryOptions{"config": map[string]any{
		"path": "./root.json", "enableLogs": true,
	}}); err != nil {
		t.Fatal(err)
	}
	if err := app.include.Flush(); err != nil {
		t.Fatal(err)
	}
	entry, ok := app.subtree().Store("a")
	if !ok {
		t.Fatal("a disappeared")
	}
	if entry.Fiber() != nil && entry.Fiber().State() == cordis.Active {
		t.Fatal("the disabled entry is active")
	}
	want := []any{map[string]any{"id": "a", "name": "cordis:example", "config": map[string]any{"value": 1.0}, "disabled": true}}
	if got := app.read(); !reflect.DeepEqual(got, want) {
		t.Fatalf("file %#v, want %#v", got, want)
	}
}

func TestJournalKeepsGeneratedIDsAndFibersForAnonymousRows(t *testing.T) {
	app := journalFixture(t, []any{map[string]any{"name": "cordis:example", "config": map[string]any{"value": 1.0}}})
	config := map[string]any{
		"path":    "./root.json",
		"patches": []any{map[string]any{"insert": []any{map[string]any{"name": "cordis:example", "config": map[string]any{"value": 2.0}}}}},
	}
	if err := app.loader.Update(app.includeID, loader.EntryOptions{"config": config}); err != nil {
		t.Fatal(err)
	}
	if err := app.include.Flush(); err != nil {
		t.Fatal(err)
	}
	fibers := func() map[string]*cordis.Fiber {
		out := map[string]*cordis.Fiber{}
		for _, entry := range app.subtree().Entries() {
			out[entry.LocalID()] = entry.Fiber()
		}
		return out
	}
	before := fibers()
	if len(before) != 2 {
		t.Fatalf("entries %#v", before)
	}
	if err := app.loader.Update(app.includeID, loader.EntryOptions{"config": map[string]any{
		"path": "./root.json", "enableLogs": true,
		"patches": config["patches"],
	}}); err != nil {
		t.Fatal(err)
	}
	if err := app.include.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := app.include.Refresh(); err != nil {
		t.Fatal(err)
	}
	after := fibers()
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("fibers changed: %#v -> %#v", before, after)
	}
}

func TestJournalPersistsARowMovedIntoTheIncludeAsACompleteCreation(t *testing.T) {
	app := journalFixture(t, []any{map[string]any{"id": "g", "name": "cordis:group", "group": true, "config": []any{}}})
	id, err := app.loader.Create(loader.EntryOptions{"name": "cordis:counted", "config": map[string]any{"value": 1.0}}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	source, _ := app.loader.Store(id)
	target := app.includeID + ":g"
	if err := app.loader.UpdateAt(id, loader.EntryOptions{"config": map[string]any{"value": 2.0}}, &target, -1); err != nil {
		t.Fatal(err)
	}
	if err := app.include.Flush(); err != nil {
		t.Fatal(err)
	}
	moved, ok := app.subtree().Store(id)
	if !ok || moved != source {
		t.Fatal("the moved entry is not the same entry inside the Include")
	}
	if _, ok := app.loader.Store(id); ok {
		t.Fatal("the moved entry is still registered in the loader tree")
	}
	if app.counted.count() != 2 {
		t.Fatalf("the plugin started %d times", app.counted.count())
	}
	if got := moved.Fiber().State(); got != cordis.Active {
		t.Fatalf("the moved entry is %v", got)
	}
	want := []any{map[string]any{"id": "g", "name": "cordis:group", "group": true, "config": []any{
		map[string]any{"id": id, "name": "cordis:counted", "config": map[string]any{"value": 2.0}},
	}}}
	if got := app.read(); !reflect.DeepEqual(got, want) {
		t.Fatalf("file %#v, want %#v", got, want)
	}
}

func TestJournalRejectsACrossTreeMoveOntoAnExistingID(t *testing.T) {
	app := journalFixture(t, []any{map[string]any{"id": "g", "name": "cordis:group", "group": true, "config": []any{row("x", 1)}}})
	if _, err := app.loader.Create(loader.EntryOptions{"id": "x", "name": "cordis:example", "config": map[string]any{"value": 2.0}}, "", -1); err != nil {
		t.Fatal(err)
	}
	target := app.includeID + ":g"
	err := app.loader.UpdateAt("x", loader.EntryOptions{}, &target, -1)
	if err == nil || !strings.Contains(err.Error(), "already exists in the target tree") {
		t.Fatalf("move onto an existing id: %v", err)
	}
	if _, ok := app.loader.Store("x"); !ok {
		t.Fatal("the rejected move removed the source entry")
	}
	if got := app.value("x"); got != 1.0 {
		t.Fatalf("the destination x holds %#v", got)
	}
	if err := app.include.Flush(); err != nil {
		t.Fatal(err)
	}
	want := []any{map[string]any{"id": "g", "name": "cordis:group", "group": true, "config": []any{row("x", 1)}}}
	if got := app.read(); !reflect.DeepEqual(got, want) {
		t.Fatalf("file %#v, want %#v", got, want)
	}
}

func TestJournalTransfersTheMembersOfAMovedGroup(t *testing.T) {
	app := journalFixture(t, []any{map[string]any{"id": "g", "name": "cordis:group", "group": true, "config": []any{}}})
	outer, err := app.loader.Create(loader.EntryOptions{"name": "cordis:group", "group": true, "config": []any{}}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	inner, err := app.loader.Create(loader.EntryOptions{"name": "cordis:counted", "config": map[string]any{"value": 1.0}}, outer, -1)
	if err != nil {
		t.Fatal(err)
	}
	group, _ := app.loader.Store(outer)
	member, _ := app.loader.Store(inner)
	target := app.includeID + ":g"
	if err := app.loader.UpdateAt(outer, loader.EntryOptions{}, &target, -1); err != nil {
		t.Fatal(err)
	}
	if err := app.include.Flush(); err != nil {
		t.Fatal(err)
	}
	movedGroup, ok := app.subtree().Store(outer)
	if !ok || movedGroup != group {
		t.Fatal("the moved group is not the same entry")
	}
	movedMember, ok := app.subtree().Store(inner)
	if !ok || movedMember != member {
		t.Fatal("the moved member is not the same entry")
	}
	if _, ok := app.loader.Store(outer); ok {
		t.Fatal("the moved group is still registered in the loader tree")
	}
	if _, ok := app.loader.Store(inner); ok {
		t.Fatal("the moved member is still registered in the loader tree")
	}
	if counted := app.counted.count(); counted != 1 {
		t.Fatalf("the plugin started %d times", counted)
	}
	want := []any{map[string]any{"id": "g", "name": "cordis:group", "group": true, "config": []any{
		map[string]any{"id": outer, "name": "cordis:group", "group": true, "config": []any{
			map[string]any{"id": inner, "name": "cordis:counted", "config": map[string]any{"value": 1.0}},
		}},
	}}}
	if got := app.read(); !reflect.DeepEqual(got, want) {
		t.Fatalf("file %#v, want %#v", got, want)
	}
	if err := app.loader.Remove(app.includeID + ":" + outer); err != nil {
		t.Fatal(err)
	}
	if err := app.include.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := member.Fiber(); got != nil && got.State() == cordis.Active {
		t.Fatal("the removed member is still active")
	}
}

func TestJournalDrainsAWriteRequestedAlongsideARead(t *testing.T) {
	app := journalFixture(t, []any{row("a", 1), row("b", 1)})
	for i := 0; i < 32; i++ {
		app.update("a", float64(i+2))
		// Refresh asks for a read in the same worker round as the pending
		// write. The read finds the file's text unchanged, so it has nothing to
		// merge and must not swallow the write request: flush would otherwise
		// report the persisted edit as unsaved.
		if err := app.include.Refresh(); err != nil {
			t.Fatalf("iteration %d: %v", i, err)
		}
		want := []any{row("a", float64(i+2)), row("b", 1)}
		if got := app.read(); !reflect.DeepEqual(got, want) {
			t.Fatalf("iteration %d: file %#v, want %#v", i, got, want)
		}
	}
}

func TestIncludeSameConfigComparesPatchRows(t *testing.T) {
	base, err := ParseConfig(map[string]any{"path": "./root.json", "patches": []any{
		map[string]any{"id": "a", "disabled": true},
		map[string]any{"insert": []any{row("b", 1)}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	// the same config as the Loader hands it back (patches cloned through the
	// entry options, so the host shapes differ from the parsed ones)
	cloned := clonePatches(base.Patches)
	rows := make([]any, len(cloned))
	for index, patch := range cloned {
		rows[index] = map[string]any(patch)
	}
	same, err := ParseConfig(map[string]any{"path": "./root.json", "patches": rows})
	if err != nil {
		t.Fatal(err)
	}
	if !sameConfig(base, same) {
		t.Fatal("equal configs compared unequal")
	}
	// the guard must still tell a stale config from the newer one it replaced
	newer, err := ParseConfig(map[string]any{"path": "./root.json", "patches": []any{
		map[string]any{"id": "a", "disabled": false},
		map[string]any{"insert": []any{row("b", 1)}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if sameConfig(base, newer) {
		t.Fatal("different configs compared equal")
	}
}
