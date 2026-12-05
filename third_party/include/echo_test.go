// Sequence-ordered config deliveries: a reconcile that mounts a snapshot older
// than this tree's own last write is an echo and must be dropped, while a
// snapshot newer than that write wins even when it restores an earlier value
// (an A -> B -> A re-enable). DSH needs none of this: it reconciles in the
// microtask queue, so a composition computed before a route can never be
// applied after it (PARITY.md 4e).
package include

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/third_party/loader"
)

// nestedFixture mounts a parent Include over root.json whose only row hosts a
// nested Include over inner.json, and returns parent, child and both files.
func nestedFixture(t *testing.T, inner []any) (*journalApp, *Include, string) {
	t.Helper()
	app := journalFixture(t, []any{})
	innerFile := filepath.Join(app.dir, "inner.json")
	encoded, err := json.Marshal(inner)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(innerFile, encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	app.edit([]any{nestedRow(nil)})
	if err := app.include.Refresh(); err != nil {
		t.Fatal(err)
	}
	child := includeOf(t, app.loader, app.includeID+loader.Sep+"child")
	if got, want := child.Filename, innerFile; got != want {
		t.Fatalf("child file %q, want %q", got, want)
	}
	return app, child, innerFile
}

// nestedRow is the parent file's nested Include row with the given patches.
func nestedRow(patches []any) map[string]any {
	config := map[string]any{"path": "./inner.json"}
	if patches != nil {
		config["patches"] = patches
	}
	return map[string]any{"id": "child", "name": "cordis:include", "config": config}
}

// disabledRow is the patch that switches a file row off inside a nested file.
func disabledSwitch(disabled bool) map[string]any {
	return map[string]any{"id": "a", "disabled": disabled}
}

// TestIncludeAppliesALegitimateRollbackAfterItsOwnWrite is the A -> B -> A
// case: the user disables a row and enables it again. Enabling writes the same
// patch list the file had before the disable, and that list must be applied —
// dropping it as an "echo of an older config" left the row disabled forever.
func TestIncludeAppliesALegitimateRollbackAfterItsOwnWrite(t *testing.T) {
	app, child, _ := nestedFixture(t, []any{map[string]any{"id": "a", "name": "cordis:example"}})
	rowOf := func() *loader.Entry {
		entry, ok := child.Tree().Store("a")
		if !ok {
			t.Fatal("row a is missing")
		}
		return entry
	}
	if rowOf().Disabled() {
		t.Fatal("row a starts disabled")
	}

	// A -> B: the profile disables the row (a patch of the parent file).
	app.edit([]any{nestedRow([]any{disabledSwitch(true)})})
	if err := app.include.Refresh(); err != nil {
		t.Fatal(err)
	}
	if !rowOf().Disabled() {
		t.Fatal("row a is still enabled after the disable")
	}

	// B -> A: enabling again writes the patch list the file had before, which is
	// byte for byte the one the child replaced. It must win: it comes from a
	// snapshot the parent tree took after the child's last write.
	app.edit([]any{nestedRow(nil)})
	if err := app.include.Refresh(); err != nil {
		t.Fatal(err)
	}
	entry := rowOf()
	if entry.Disabled() {
		t.Fatal("the re-enabled row stayed disabled: a legitimate rollback was dropped as an echo")
	}
	if fiber := entry.Fiber(); fiber == nil || !entry.Active() {
		t.Fatalf("the re-enabled row has no active fiber: %+v", entry)
	}
}

// TestIncludeDropsAConfigOlderThanItsOwnLastWrite pins the structural rule: a
// delivery carries the sequence of the snapshot it was computed from, and a
// snapshot older than this tree's last local write is an echo, while the same
// config delivered at the sequence of that write is taken.
func TestIncludeDropsAConfigOlderThanItsOwnLastWrite(t *testing.T) {
	app, child, _ := nestedFixture(t, []any{map[string]any{"id": "a", "name": "cordis:example"}})
	// Give the row a patch-owned key, so a runtime change is routed into the
	// child's own patch list and published through the parent entry.
	app.edit([]any{nestedRow([]any{map[string]any{
		"id": "a", "config": map[string]any{"value": 1.0},
	}})})
	if err := app.include.Refresh(); err != nil {
		t.Fatal(err)
	}
	child = includeOf(t, app.loader, app.includeID+loader.Sep+"child")
	if err := child.Tree().Update("a", loader.EntryOptions{"config": map[string]any{"value": 2.0}}); err != nil {
		t.Fatal(err)
	}
	if err := child.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := app.include.Flush(); err != nil {
		t.Fatal(err)
	}
	value := func() any {
		entry, ok := child.Tree().Store("a")
		if !ok {
			t.Fatal("row a is missing")
		}
		return entry.ActiveConfig().(map[string]any)["value"]
	}
	if got := value(); got != 2.0 {
		t.Fatalf("the routed change did not reach the row: %#v", got)
	}
	// seq is the parent tree's sequence right after the child's write.
	seq := app.subtree().Seq()
	if seq == 0 {
		t.Fatal("the write did not advance the parent tree's sequence")
	}
	older := map[string]any{"path": "./inner.json", "patches": []any{map[string]any{
		"id": "a", "config": map[string]any{"value": 1.0},
	}}}
	// A snapshot taken before the write: dropped, the row keeps what it routed.
	if err := child.UpdateConfig(older, seq-1); err != nil {
		t.Fatal(err)
	}
	if got := value(); got != 2.0 {
		t.Fatalf("a stale delivery was applied: row a holds %#v", got)
	}
	if err := child.Flush(); err != nil {
		t.Fatal(err)
	}
	// The same config computed at the write's own sequence is a genuine value.
	if err := child.UpdateConfig(older, seq); err != nil {
		t.Fatal(err)
	}
	if got := value(); got != 1.0 {
		t.Fatalf("a delivery at the write's sequence was dropped: row a holds %#v", got)
	}
}

// TestIncludeKeepsFlushedAppendsThroughConcurrentReconciles alternates a
// journaled append with a reconcile that runs while the append is being
// flushed. The append is durable before the next round starts, and no round may
// swallow it (a read that consumes the write's turn is the failure mode).
func TestIncludeKeepsFlushedAppendsThroughConcurrentReconciles(t *testing.T) {
	app := journalFixture(t, []any{})
	const rounds = 12
	for i := 0; i < rounds; i++ {
		id := fmt.Sprintf("r%02d", i)
		created := make(chan error, 1)
		go func(value float64) {
			_, err := app.subtree().Create(row(id, value), "", -1)
			created <- err
		}(float64(i))
		// The append is journaled: the reconcile below now races the flush that
		// persists it. Nothing sleeps; the handshake is the visibility point.
		if err := <-created; err != nil {
			t.Fatalf("round %d create: %v", i, err)
		}
		refreshed := make(chan error, 1)
		go func() { refreshed <- app.include.Refresh() }()
		if err := app.include.Flush(); err != nil {
			t.Fatalf("round %d flush: %v", i, err)
		}
		if err := <-refreshed; err != nil {
			t.Fatalf("round %d refresh: %v", i, err)
		}
	}
	if pending := len(app.include.Journal()); pending != 0 {
		t.Fatalf("%d change(s) left unsaved", pending)
	}
	want := make([]any, rounds)
	for i := 0; i < rounds; i++ {
		want[i] = row(fmt.Sprintf("r%02d", i), float64(i))
	}
	if got := app.read(); !reflect.DeepEqual(got, want) {
		t.Fatalf("file %#v, want %#v", got, want)
	}
}
