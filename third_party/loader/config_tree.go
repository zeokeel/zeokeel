// Port of vendor/loader/src/config/tree.ts (@deepseek-ai/cordis-plugin-loader).
//
// `import()` resolves names through the compile-time registry instead of
// Node's ESM loader; source positions are not ported (see PARITY.md).
package loader

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/internal/registry"
)

// Sep separates nested tree ids (`EntryTree.sep`).
const Sep = ":"

// EntryChange is one tree-side mutation, reported to EntryTree.Commit
// synchronously after it has been applied to `entry.options` / `group.data`.
//
//   - Options absent (nil): the entry was removed from Group.
//   - Legacy absent (nil): the entry was created in Group.
//   - both present: the entry was updated and now lives in Group; From is the
//     group it left if the update moved it within the same tree. A move to
//     another tree reports a removal to the source tree and a creation to the
//     destination tree.
//
// ID is local to the receiving tree; Entry.ID prefixes it with the parent
// tree's path. Only EntryTree mutation methods report changes; file-driven
// EntryGroup reconciliation does not.
type EntryChange struct {
	ID      string
	Group   *EntryGroup
	From    *EntryGroup
	Options EntryOptions
	Legacy  EntryOptions
}

// EntryTree is a mutable tree of loader entries.
type EntryTree struct {
	loader *Loader
	ctx    cordis.Context
	// owner is the entry whose fiber hosts this tree (nil for the root loader).
	owner *Entry

	// BaseDir is the directory relative names and `baseUrl` resolve against
	// (DSH `ctx.baseUrl`).
	BaseDir string
	// EnableLogs enables apply/reload/unload logs.
	EnableLogs bool
	// Root is the tree's top-level group.
	Root *EntryGroup
	// Commit receives each applied mutation synchronously (DSH
	// `EntryTree.commit`). Nil is the in-memory no-op the Loader root uses.
	Commit func(EntryChange)
	// locationFn resolves an entry value to the source position that writes it
	// (nil for an in-memory tree; Include installs one).
	locationFn TreeLocation

	// mutations serializes tree mutations against a file-driven reconcile. DSH
	// reconciles in the microtask queue, so a mutation never interleaves with
	// it; a Go tree can reconcile on a worker goroutine, and an interleaved
	// mutation would be overwritten by the reconcile's options.
	mutations sync.Mutex
	// seq is the tree's mutation sequence: it advances on every change the tree
	// commits, so a snapshot of the tree and a committed change can be ordered
	// against each other (see TreeCarrier.UpdateConfig). It is atomic because a
	// commit must not take the loader lock (a file-backed tree journals the
	// change from the hook, outside it).
	seq atomic.Uint64

	store map[string]*Entry
	order []string
}

// Seq is the tree's mutation sequence, read before a snapshot of the tree is
// taken (see TreeCarrier.UpdateConfig).
func (t *EntryTree) Seq() uint64 { return t.seq.Load() }

// commit reports one applied mutation to the tree's persistence hook.
//
// The sequence advances only after the hook returns, i.e. once the change is
// part of the tree's history: a file-backed tree journals it inside the hook,
// and a delivery (which reads the sequence together with the journal snapshot)
// must never see the new sequence with a journal that does not contain the
// change yet — that delivery would look newer than the write and could roll it
// back. Advancing afterwards makes the two reads disagree only in the safe
// direction (a delivery is then judged older than the write and dropped).
func (t *EntryTree) commit(change EntryChange) {
	if t.Commit != nil {
		t.Commit(change)
	}
	t.seq.Add(1)
}

func newEntryTree(loader *Loader, ctx cordis.Context, owner *Entry, baseDir string) *EntryTree {
	t := &EntryTree{loader: loader, ctx: ctx, owner: owner, BaseDir: baseDir, store: map[string]*Entry{}}
	t.Root = newEntryGroup(ctx, t, owner)
	if owner != nil {
		loader.mu.Lock()
		owner.subtree = t
		loader.mu.Unlock()
	}
	return t
}

// NewSubtree creates a nested tree hosted by owner's fiber context (Include).
func NewSubtree(owner *Entry, ctx cordis.Context, baseDir string) *EntryTree {
	t := newEntryTree(owner.loader, ctx, owner, baseDir)
	t.EnableLogs = owner.tree().EnableLogs
	return t
}

// NewDetachedTree creates a tree in ctx whose entries are owned by owner (ids
// prefixed with owner's id; owner's `disabled` chain applies) without owner
// adopting it as its subtree, so the tree stays out of the Loader's own entry
// listing (DSH agent-preset-registry `PresetTree`, which restores
// `owner.subtree`/`owner.subgroup` after `super(ctx)`). owner may be nil.
func NewDetachedTree(l *Loader, ctx cordis.Context, owner *Entry, baseDir string) *EntryTree {
	t := &EntryTree{loader: l, ctx: ctx, owner: owner, BaseDir: baseDir, store: map[string]*Entry{}}
	t.Root = newEntryGroup(ctx, t, owner)
	if owner != nil {
		t.EnableLogs = owner.tree().EnableLogs
	}
	return t
}

// Context is the tree's cordis context.
func (t *EntryTree) Context() cordis.Context { return t.ctx }

// Owner is the entry hosting this tree (nil for the root loader).
func (t *EntryTree) Owner() *Entry { return t.owner }

// Loader is the loader owning this tree.
func (t *EntryTree) Loader() *Loader { return t.loader }

// BaseURL is the `file://` URL of BaseDir with a trailing slash.
func (t *EntryTree) BaseURL() string {
	if t.BaseDir == "" {
		return ""
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(t.BaseDir)}
	s := u.String()
	if !strings.HasSuffix(s, "/") {
		s += "/"
	}
	return s
}

// Entries iterates entries in this tree and any nested subtrees, in creation order.
func (t *EntryTree) Entries() []*Entry {
	t.loader.mu.Lock()
	defer t.loader.mu.Unlock()
	return t.entriesLocked()
}

func (t *EntryTree) entriesLocked() []*Entry {
	var out []*Entry
	for _, id := range t.order {
		entry := t.store[id]
		out = append(out, entry)
		if entry.subtree != nil {
			out = append(out, entry.subtree.entriesLocked()...)
		}
	}
	return out
}

func (t *EntryTree) register(id string, entry *Entry) {
	t.loader.mu.Lock()
	defer t.loader.mu.Unlock()
	t.registerLocked(id, entry)
}

func (t *EntryTree) registerLocked(id string, entry *Entry) {
	if _, ok := t.store[id]; !ok {
		t.order = append(t.order, id)
	}
	t.store[id] = entry
}

func (t *EntryTree) unregister(id string) {
	t.loader.mu.Lock()
	defer t.loader.mu.Unlock()
	t.unregisterLocked(id)
}

func (t *EntryTree) unregisterLocked(id string) {
	if _, ok := t.store[id]; !ok {
		return
	}
	delete(t.store, id)
	for i, x := range t.order {
		if x == id {
			t.order = append(t.order[:i:i], t.order[i+1:]...)
			break
		}
	}
}

// Store returns the tree-local entry for id.
func (t *EntryTree) Store(id string) (*Entry, bool) {
	t.loader.mu.Lock()
	defer t.loader.mu.Unlock()
	e, ok := t.store[id]
	return e, ok
}

// EnsureID assigns a random tree-local id when `options.id` is absent and
// returns the existing or generated id. Explicit ids may contain Sep.
func (t *EntryTree) EnsureID(options EntryOptions) string {
	t.loader.mu.Lock()
	defer t.loader.mu.Unlock()
	return t.ensureIDLocked(options)
}

func (t *EntryTree) ensureIDLocked(options EntryOptions) string {
	if options.ID() == "" {
		var id string
		for {
			id = RandomID()
			if _, ok := t.store[id]; !ok {
				break
			}
		}
		options["id"] = id
	}
	return options.ID()
}

// RandomID is `Math.random().toString(16).slice(2, 10)`: eight hex digits.
func RandomID() string {
	return fmt.Sprintf("%08x", rand.Uint32())
}

// Resolve resolves an entry by id, including nested ids separated by Sep.
func (t *EntryTree) Resolve(id string) (*Entry, error) {
	t.loader.mu.Lock()
	defer t.loader.mu.Unlock()
	return t.resolveLocked(id)
}

func (t *EntryTree) resolveLocked(id string) (*Entry, error) {
	parts := strings.Split(id, Sep)
	final := parts[len(parts)-1]
	tree := t
	for _, part := range parts[:len(parts)-1] {
		entry := tree.store[part]
		if entry == nil || entry.subtree == nil {
			return nil, fmt.Errorf("cannot resolve entry %s", id)
		}
		tree = entry.subtree
	}
	entry := tree.store[final]
	if entry == nil {
		return nil, fmt.Errorf("cannot resolve entry %s", id)
	}
	return entry, nil
}

// ResolveGroup resolves the root group ("") or a nested group.
func (t *EntryTree) ResolveGroup(id string) (*EntryGroup, error) {
	if id == "" {
		return t.Root, nil
	}
	entry, err := t.Resolve(id)
	if err != nil {
		return nil, err
	}
	t.loader.mu.Lock()
	defer t.loader.mu.Unlock()
	if entry.subgroup == nil {
		return nil, fmt.Errorf("entry %s is not a group", id)
	}
	return entry.subgroup, nil
}

// Mutation serializes tree mutations against a file-driven reconcile (see
// EntryTree.mutations). File-backed trees call it around their reconcile.
func (t *EntryTree) Mutation() *sync.Mutex { return &t.mutations }

// ErrStaleMount reports a mount computed from a snapshot the tree has already
// moved past: another mutation committed between the reconciler's read of the
// tree (its sequence and journal snapshot) and this call, so applying the list
// would re-apply the older config over the newer one — rolling back, for
// instance, a volatile commit made in between. DSH cannot receive such a mount
// (it reconciles in the microtask queue, where no mutation can interleave); the
// port reconciles on a worker goroutine, so the reconciler recomputes its list
// from the tree's current state and mounts that instead.
var ErrStaleMount = errors.New("loader: entry tree snapshot is out of date")

// Mount mounts an entry list a file-driven reconcile computed from the
// snapshot the tree was at seq (DSH `root.update(tree)`, which gets this for
// free from the microtask queue). Every child config is delivered with seq, so
// a nested file-backed tree can tell that the snapshot predates its own write.
//
// A list computed from a snapshot older than the tree's current sequence is
// refused with ErrStaleMount instead of applied: the mutations committed since
// the snapshot are part of the tree's history, and a delivery that never saw
// them must not overwrite them (DSH's microtask queue makes this state
// unreachable). The caller holds Mutation across the call, so the check and the
// mount are one step (see Mutation).
func (t *EntryTree) Mount(list []any, seq uint64) error {
	if current := t.Seq(); seq < current {
		return fmt.Errorf("%w: snapshot at %d, tree at %d", ErrStaleMount, seq, current)
	}
	return t.Root.updateAt(list, seq)
}

// Create creates an entry in the root group ("") or a nested group at
// position (-1 appends) and returns its full id.
func (t *EntryTree) Create(options EntryOptions, parent string, position int) (string, error) {
	group, err := t.ResolveGroup(parent)
	if err != nil {
		return "", err
	}
	// A nested group belongs to another tree: that tree owns the mutation lock
	// and the sequence this write is ordered by (see Mutation).
	tree := group.Tree
	tree.mutations.Lock()
	defer tree.mutations.Unlock()
	if issues := ValidateOptions(options, Sep, true); len(issues) > 0 {
		return "", NewEntryValidationError(issues)
	}
	t.loader.mu.Lock()
	group.Tree.ensureIDLocked(options)
	id := options.ID()
	if position < 0 || position > len(group.data) {
		position = len(group.data)
	}
	group.data = append(group.data[:position:position], append([]any{options}, group.data[position:]...)...)
	group.syncOwnerLocked()
	t.loader.mu.Unlock()
	group.Tree.commit(EntryChange{ID: id, Group: group, Options: entryOptionsSnapshot(options)})
	return group.createAt(options, group.Tree.Seq())
}

// Remove stops and removes an entry from its parent group.
func (t *EntryTree) Remove(id string) error {
	entry, err := t.Resolve(id)
	if err != nil {
		return err
	}
	group := entry.Parent()
	// The group's tree owns the mutation lock and the sequence (see Create).
	tree := group.Tree
	tree.mutations.Lock()
	defer tree.mutations.Unlock()
	t.loader.mu.Lock()
	legacy := entryOptionsSnapshot(entry.options)
	localID := legacy.ID()
	t.loader.mu.Unlock()
	group.Remove(localID, false)
	group.Tree.commit(EntryChange{ID: localID, Group: group, Legacy: legacy})
	return nil
}

// Update merges options into an entry and restarts it as needed, leaving it in
// its group.
func (t *EntryTree) Update(id string, options EntryOptions) error {
	return t.UpdateAt(id, options, nil, -1)
}

// members is the entry and the same-tree members of its group, recursively.
// The caller holds loader.mu.
func members(entry *Entry) []*Entry {
	tree := entry.parent.Tree
	result := []*Entry{entry}
	group := entry.subgroup
	if group == nil || group.Tree != tree {
		return result
	}
	for _, item := range group.data {
		options, ok := asMap(item)
		if !ok {
			continue
		}
		id, _ := options["id"].(string)
		member := tree.store[id]
		if member != nil && member.parent == group {
			result = append(result, members(member)...)
		}
	}
	return result
}

// UpdateAt merges options into an entry, optionally moving it to another group
// of this tree or of another tree (parent nil keeps the current group, "" is
// this tree's root), and restarts it as needed.
//
// The id may be nested (`root-include:child`), in which case the tree that owns
// the entry owns the mutation lock and the sequence the config is delivered
// with, exactly as it does for a direct child: a file-backed reconcile of that
// tree serializes against this write, and the delivery is ordered by the same
// history the reconcile reads.
func (t *EntryTree) UpdateAt(id string, options EntryOptions, parent *string, position int) error {
	entry, err := t.Resolve(id)
	if err != nil {
		return err
	}
	tree := entry.tree()
	tree.mutations.Lock()
	defer tree.mutations.Unlock()
	l := t.loader
	l.mu.Lock()
	source := entry.parent
	legacy := EntryOptions(Clone(entry.options).(EntryOptions))
	merged := Merge(EntryOptions(Clone(entry.options).(EntryOptions)), options)
	l.mu.Unlock()
	if issues := ValidateOptions(merged, Sep, true); len(issues) > 0 {
		return NewEntryValidationError(issues)
	}
	if parent != nil {
		target, err := t.ResolveGroup(*parent)
		if err != nil {
			return err
		}
		l.mu.Lock()
		var moved []*Entry
		if target.Tree != source.Tree {
			moved = members(entry)
			for _, member := range moved {
				if _, exists := target.Tree.store[member.options.ID()]; exists {
					l.mu.Unlock()
					return fmt.Errorf("entry %s already exists in the target tree", member.options.ID())
				}
			}
		}
		source.unlinkLocked(entry.options)
		if position < 0 || position > len(target.data) {
			position = len(target.data)
		}
		target.data = append(target.data[:position:position], append([]any{entry.options}, target.data[position:]...)...)
		target.syncOwnerLocked()
		entry.parent = target
		// The target tree owns the moved entries from now on, so that it adopts
		// them instead of creating new ones when it reconciles its source.
		for _, member := range moved {
			source.Tree.unregisterLocked(member.options.ID())
			target.Tree.registerLocked(member.options.ID(), member)
			if member.subgroup != nil && member.subgroup.Tree == source.Tree {
				member.subgroup.Tree = target.Tree
			}
		}
		l.mu.Unlock()
	}
	// entry.update assigns the new options before anything else, so the change
	// is fully visible to Commit once the call returns. The config is delivered
	// with the sequence the entry's tree is at now: a runtime update is computed
	// from the live tree, not from an older snapshot.
	err = entry.update(options, false, true, entry.tree().Seq())
	// The report owns its data: the commit hook journals it outside the loader
	// lock, and another goroutine may store a config on the same entry meanwhile.
	l.mu.Lock()
	reported := entryOptionsSnapshot(entry.options)
	l.mu.Unlock()
	if entry.Parent().Tree != source.Tree {
		// a move across trees removes the entry from the source tree and
		// creates it in the target tree
		source.Tree.commit(EntryChange{ID: legacy.ID(), Group: source, Legacy: legacy})
		entry.Parent().Tree.commit(EntryChange{ID: legacy.ID(), Group: entry.Parent(), Options: reported})
	} else {
		var from *EntryGroup
		if entry.Parent() != source {
			from = source
		}
		entry.Parent().Tree.commit(EntryChange{ID: legacy.ID(), Group: entry.Parent(), From: from, Options: reported, Legacy: legacy})
	}
	return err
}

// entryOptionsSnapshot is the options a change report owns. The report is
// journaled outside the loader lock, while Entry.update / SaveConfig keep
// writing the live map under it, so the report must not alias it.
func entryOptionsSnapshot(options EntryOptions) EntryOptions {
	return EntryOptions(Clone(options).(EntryOptions))
}

// importPlugin resolves a plugin implementation: `cordis:<name>` from the
// loader builtins, anything else from the compile-time registry.
func (t *EntryTree) importPlugin(name string) (registry.Factory, bool) {
	if builtin, ok := strings.CutPrefix(name, "cordis:"); ok {
		t.loader.mu.Lock()
		defer t.loader.mu.Unlock()
		f, ok := t.loader.Builtins[builtin]
		return f, ok && f != nil
	}
	f, ok := t.loader.lookup(name)
	return f, ok && f != nil
}

var errNoLoader = errors.New("loader is not available")
