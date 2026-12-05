// A mutation addressed through a nested id (`host:child`) lands in the nested
// tree, so its delivery must be ordered by that tree's sequence and serialized
// by that tree's mutation lock: a file-driven reconcile of the nested tree
// (Include) reads both to tell a genuine value from a stale one.
package loader

import (
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/internal/registry"
)

// seqCarrier is a plugin with a config it patches in place, recording the
// sequence each delivery carries (loader.TreeCarrier).
type seqCarrier struct {
	mu   sync.Mutex
	seqs []uint64
}

func (*seqCarrier) Name() string { return "seq-carrier" }

func (*seqCarrier) Activate(cordis.Context, cordis.Value) error { return nil }

func (c *seqCarrier) UpdateConfig(_ any, seq uint64) error {
	c.mu.Lock()
	c.seqs = append(c.seqs, seq)
	c.mu.Unlock()
	return nil
}

func (c *seqCarrier) delivered() []uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]uint64(nil), c.seqs...)
}

// TestUpdateThroughANestedIDIsOrderedByTheOwningTree pins that a nested id is
// addressed in the tree that owns the entry: the config delivery carries that
// tree's sequence, not the sequence of the tree the caller happens to call
// Update on.
func TestUpdateThroughANestedIDIsOrderedByTheOwningTree(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	carrier := &seqCarrier{}
	l, _, err := Start(root, Options{
		Lookup: func(name string) (registry.Factory, bool) {
			if name == "seq-carrier" {
				return func() cordis.Plugin { return carrier }, true
			}
			return nil, false
		},
		Builtins: map[string]registry.Factory{"example": func() cordis.Plugin { return &testPlugin{name: "example", probe: &probe{configs: map[string][]any{}}} }},
	})
	if err != nil {
		t.Fatal(err)
	}
	hostID, err := l.Create(EntryOptions{"id": "host", "name": "cordis:example"}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	host, ok := l.Store(hostID)
	if !ok {
		t.Fatalf("host entry %s missing", hostID)
	}
	// A nested tree hosted by an entry of the root tree, like an Include.
	subtree := NewSubtree(host, host.Parent().Context(), "")
	if _, err := subtree.Create(EntryOptions{"id": "c", "name": "seq-carrier", "config": map[string]any{"value": 1.0}}, "", -1); err != nil {
		t.Fatal(err)
	}
	// Move the two sequences apart, so a delivery carrying the wrong one is
	// visible rather than a coincidence.
	if err := l.UpdateAt(hostID, EntryOptions{"config": map[string]any{"value": 1.0}}, nil, -1); err != nil {
		t.Fatal(err)
	}
	nestedSeq := subtree.Seq()
	if nestedSeq == l.EntryTree.Seq() {
		t.Fatalf("the trees share the sequence %d", nestedSeq)
	}
	if err := l.EntryTree.Update(hostID+Sep+"c", EntryOptions{"config": map[string]any{"value": 2.0}}); err != nil {
		t.Fatalf("update through the nested id: %v", err)
	}
	delivered := carrier.delivered()
	if len(delivered) != 1 {
		t.Fatalf("deliveries = %v, want one", delivered)
	}
	if delivered[0] != nestedSeq {
		t.Fatalf("delivery sequence = %d, want the owning tree's %d (root tree at %d)", delivered[0], nestedSeq, l.EntryTree.Seq())
	}
	if got := subtree.Seq(); got != nestedSeq+1 {
		t.Fatalf("nested tree sequence = %d, want %d", got, nestedSeq+1)
	}
}
