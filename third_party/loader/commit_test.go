// Port of DSH scripts/cordis-entry-commit.spec.ts ("Loader tree mutation
// reports"): every applied tree mutation is reported synchronously with the
// options the tree now holds.
//
// The spec's Fiber-save and self-disposal reports (case 2) come from Cordis'
// `internal/commit` / `internal/plugin` hooks, which the Go kernel does not
// emit; see PARITY.md.
package loader

import (
	"reflect"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/internal/registry"
)

func commitFixture(t *testing.T) (cordis.Context, *Loader, *[]EntryChange) {
	t.Helper()
	plugins := map[string]func() cordis.Plugin{
		"example": func() cordis.Plugin { return &testPlugin{name: "example", probe: &probe{configs: map[string][]any{}}} },
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	l, _, err := Start(root, Options{
		Lookup: func(name string) (registry.Factory, bool) {
			f, ok := plugins[name]
			return f, ok
		},
		Builtins: map[string]registry.Factory{"group": NewGroup, "example": plugins["example"]},
	})
	if err != nil {
		t.Fatal(err)
	}
	changes := &[]EntryChange{}
	l.Commit = func(change EntryChange) { *changes = append(*changes, change) }
	return root, l, changes
}

func TestCommitReportsCreateUpdateMoveAndRemove(t *testing.T) {
	_, l, changes := commitFixture(t)
	id, err := l.Create(EntryOptions{"name": "cordis:example", "config": map[string]any{"value": 1.0}}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	if len(*changes) != 1 {
		t.Fatalf("create reported %d changes", len(*changes))
	}
	entry, ok := l.Store(id)
	if !ok {
		t.Fatalf("entry %s missing", id)
	}
	created := (*changes)[0]
	if created.ID != id || created.ID == "" {
		t.Fatalf("created id %q, want %q", created.ID, id)
	}
	if created.Group != l.Root || created.Legacy != nil || !reflect.DeepEqual(created.Options, entry.Options()) {
		t.Fatalf("create report %#v", created)
	}

	groupID, err := l.Create(EntryOptions{"name": "cordis:group", "group": true, "config": []any{}}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	*changes = nil

	if err := l.UpdateAt(id, EntryOptions{"config": map[string]any{"value": 2.0}}, &groupID, -1); err != nil {
		t.Fatal(err)
	}
	if len(*changes) != 1 {
		t.Fatalf("move reported %d changes", len(*changes))
	}
	moved := (*changes)[0]
	target, err := l.ResolveGroup(groupID)
	if err != nil {
		t.Fatal(err)
	}
	if moved.ID != id || moved.Group != target || moved.From != l.Root {
		t.Fatalf("move report %#v", moved)
	}
	if !reflect.DeepEqual(moved.Legacy["config"], map[string]any{"value": 1.0}) {
		t.Fatalf("legacy config %#v", moved.Legacy["config"])
	}
	if !reflect.DeepEqual(moved.Options["config"], map[string]any{"value": 2.0}) {
		t.Fatalf("new config %#v", moved.Options["config"])
	}
	// The report carries what the tree now holds. It owns a snapshot instead of
	// aliasing the live map: the commit hook journals it outside the loader lock
	// while another goroutine may still store a config on the same entry (DSH
	// hands over the one object; see PARITY).
	if !reflect.DeepEqual(moved.Options, entry.Options()) {
		t.Fatalf("the report does not carry the new options: %#v", moved.Options)
	}

	*changes = nil
	if err := l.Update(id, EntryOptions{"config": map[string]any{"value": 3.0}}); err != nil {
		t.Fatal(err)
	}
	if len(*changes) != 1 || (*changes)[0].From != nil {
		t.Fatalf("in-place update report %#v", *changes)
	}

	*changes = nil
	legacy := entry.options
	if err := l.Remove(id); err != nil {
		t.Fatal(err)
	}
	if len(*changes) != 1 {
		t.Fatalf("remove reported %d changes", len(*changes))
	}
	removed := (*changes)[0]
	if removed.ID != id || removed.Group != target || removed.Options != nil || !reflect.DeepEqual(removed.Legacy, EntryOptions(legacy)) {
		t.Fatalf("remove report %#v", removed)
	}
	if _, disabled := legacy["disabled"]; disabled {
		t.Fatal("the removal report mutated the legacy options")
	}
}

func TestCommitIgnoresAdoptionFileReconciliationAndOwnerTeardown(t *testing.T) {
	root, l, changes := commitFixture(t)
	if err := l.Root.Update([]any{
		map[string]any{"id": "g", "name": "cordis:group", "group": true, "config": []any{}},
		map[string]any{"id": "x", "name": "cordis:example"},
	}); err != nil {
		t.Fatal(err)
	}
	target, err := l.ResolveGroup("g")
	if err != nil {
		t.Fatal(err)
	}
	adopted, ok := l.Store("x")
	if !ok {
		t.Fatal("x missing")
	}
	options := adopted.options
	// The group adopts an entry the tree already holds: it is pushed into the
	// group's list, so the group creates an entry for it instead of a new one.
	l.mu.Lock()
	target.data = append(target.data, options)
	l.mu.Unlock()
	if _, err := target.Create(options); err != nil {
		t.Fatal(err)
	}
	l.Root.Remove("x", false)
	if got := adopted.Parent(); got != target {
		t.Fatalf("x moved to %p, want %p", got, target)
	}
	if !adopted.Active() {
		t.Fatal("x did not stay active")
	}
	if err := target.Update([]any{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := l.Store("x"); ok {
		t.Fatal("x is still registered")
	}
	if len(*changes) != 0 {
		t.Fatalf("adoption and file-driven removal reported %#v", *changes)
	}
	if err := root.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	if len(*changes) != 0 {
		t.Fatalf("owner teardown reported %#v", *changes)
	}
}

func TestCommitReportsCrossTreeMoveAsRemovalAndCreation(t *testing.T) {
	_, l, changes := commitFixture(t)
	id, err := l.Create(EntryOptions{"name": "cordis:example", "config": map[string]any{"value": 1.0}}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	// A nested tree hosted by an entry of this tree, like an Include.
	host, err := l.Create(EntryOptions{"id": "host", "name": "cordis:example"}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	hostEntry, _ := l.Store(host)
	subtree := NewSubtree(hostEntry, hostEntry.Parent().Context(), "")
	subtreeChanges := &[]EntryChange{}
	subtree.Commit = func(change EntryChange) { *subtreeChanges = append(*subtreeChanges, change) }
	if _, err := subtree.Create(EntryOptions{"id": "g", "name": "cordis:group", "group": true, "config": []any{}}, "", -1); err != nil {
		t.Fatal(err)
	}
	*changes = nil
	*subtreeChanges = nil
	if err := l.UpdateAt(id, EntryOptions{"config": map[string]any{"value": 2.0}}, stringPtr(host+":g"), -1); err != nil {
		t.Fatal(err)
	}
	if len(*changes) != 1 || (*changes)[0].Options != nil || (*changes)[0].Legacy == nil {
		t.Fatalf("source tree report %#v", *changes)
	}
	if len(*subtreeChanges) != 1 || (*subtreeChanges)[0].Legacy != nil || (*subtreeChanges)[0].Options == nil {
		t.Fatalf("destination tree report %#v", *subtreeChanges)
	}
	if _, ok := l.Store(id); ok {
		t.Fatal("the moved entry is still registered in the source tree")
	}
	if moved, ok := subtree.Store(id); !ok || moved.Parent() == nil {
		t.Fatal("the moved entry is not registered in the destination tree")
	}
}
func stringPtr(value string) *string { return &value }
