// SaveConfig is the Go seam for DSH's fiber config save: a tree that writes its
// own configuration back (Include's patch list) commits it through the parent
// entry. The commit hook runs without the loader lock, so the report it gets
// must own its data — EntryGroup.Create/update and syncOwnerLocked keep writing
// `entry.options` under that lock.
package loader

import (
	"fmt"
	"reflect"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/internal/registry"
)

// commitRecorder is a commit hook shaped like a file-backed journal: it walks
// every key of the report, outside the loader lock.
type commitRecorder struct {
	mu      sync.Mutex
	changes []EntryChange
	keys    int
}

func (r *commitRecorder) commit(change EntryChange) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.changes = append(r.changes, change)
	for range change.Options {
		r.keys++
	}
	for range change.Legacy {
		r.keys++
	}
}

func (r *commitRecorder) last() EntryChange {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.changes) == 0 {
		return EntryChange{}
	}
	return r.changes[len(r.changes)-1]
}

func (r *commitRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.keys
}

// saveConfigFixture mounts one `cordis:example` row and records its commits.
func saveConfigFixture(t *testing.T) (*Loader, *commitRecorder, *Entry) {
	t.Helper()
	plugin := func() cordis.Plugin { return &testPlugin{name: "example", probe: &probe{configs: map[string][]any{}}} }
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	l, _, err := Start(root, Options{
		Lookup: func(string) (registry.Factory, bool) { return nil, false },
		Builtins: map[string]registry.Factory{
			"group":   NewGroup,
			"example": plugin,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	recorder := &commitRecorder{}
	l.Commit = recorder.commit
	id, err := l.Create(EntryOptions{"id": "row", "name": "cordis:example", "config": map[string]any{"value": 1.0}}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := l.Store(id)
	if !ok {
		t.Fatalf("entry %s missing", id)
	}
	return l, recorder, entry
}

// TestSaveConfigReportsItsOwnOptions pins the invariant that keeps the commit
// hook off the live map: the report is a snapshot, so a later in-place update of
// the entry's options cannot rewrite a change that was already journaled.
func TestSaveConfigReportsItsOwnOptions(t *testing.T) {
	l, recorder, entry := saveConfigFixture(t)
	entry.SaveConfig(map[string]any{"value": 2.0})
	report := recorder.last()
	if report.ID != "row" || report.Legacy == nil {
		t.Fatalf("save report %#v", report)
	}
	if report.Options == nil {
		t.Fatal("the save reported no options")
	}
	if sameMap(report.Options, entry.options) {
		t.Fatal("the report aliases the live options map")
	}
	if got, want := report.Options["config"], any(map[string]any{"value": 2.0}); !reflect.DeepEqual(got, want) {
		t.Fatalf("reported config %#v, want %#v", got, want)
	}
	if got, want := report.Legacy["config"], any(map[string]any{"value": 1.0}); !reflect.DeepEqual(got, want) {
		t.Fatalf("reported legacy config %#v, want %#v", got, want)
	}
	// An in-place option update after the save must not reach the report.
	if err := l.Update(report.ID, EntryOptions{"inject": []any{"late-service"}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := report.Options["inject"]; ok {
		t.Fatal("the report picked up a later option update")
	}
}

// TestSaveConfigRunsSafelyAgainstConcurrentEntryUpdates is the race that made
// `-race -count=20` red: the journal walked the options the save had just
// stored (outside the loader lock) while an entry update filled the same map in
// (under it). The commit hook reads every key, so the detector sees the
// unsynchronized pair.
func TestSaveConfigRunsSafelyAgainstConcurrentEntryUpdates(t *testing.T) {
	l, recorder, entry := saveConfigFixture(t)
	const rounds = 200
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			entry.SaveConfig(map[string]any{"value": float64(i)})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			if err := l.Update("row", EntryOptions{"inject": []any{fmt.Sprint(i)}}); err != nil {
				t.Errorf("update %d: %v", i, err)
				return
			}
		}
	}()
	wg.Wait()
	if recorder.count() == 0 {
		t.Fatal("the commit hook never read a report")
	}
}
