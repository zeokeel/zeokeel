// Regression: a configuration snapshot must never observe a half-applied
// Include tree. DSH reconciles the profile in the microtask queue, so a
// describe pass cannot interleave with it; the Go reconcile runs on a worker
// goroutine, so Configuration takes the tree's mutation lock. Without it, an
// entry that a reconcile is replacing vanishes from the snapshot for one pass,
// which settings.Describe reads as a removal (settings revision +1, then +1
// again when the entry returns: the boot trace showed revision 2 instead of 0).

package configeditor

import (
	"testing"
	"time"
)

func TestConfigurationWaitsForTreeReconcile(t *testing.T) {
	f := editorProfile(t, fixtureOptions{bundle: baseBundle()})
	tree := f.editor.rootTree()
	if tree == nil {
		t.Fatal("no root include tree")
	}

	tree.Mutation().Lock()
	type snapshot struct {
		rows []Row
		err  error
	}
	done := make(chan snapshot, 1)
	go func() {
		rows, err := f.editor.Configuration()
		done <- snapshot{rows: rows, err: err}
	}()

	select {
	case result := <-done:
		tree.Mutation().Unlock()
		t.Fatalf("Configuration returned %d rows while the tree was being reconciled (err %v)", len(result.rows), result.err)
	case <-time.After(50 * time.Millisecond):
	}
	tree.Mutation().Unlock()

	select {
	case result := <-done:
		if result.err != nil {
			t.Fatal(result.err)
		}
		if len(result.rows) != len(f.ids()) {
			t.Fatalf("rows %d, want %d", len(result.rows), len(f.ids()))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Configuration did not return after the reconcile finished")
	}
}
