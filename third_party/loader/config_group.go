// Port of vendor/loader/src/config/group.ts (@deepseek-ai/cordis-plugin-loader).
package loader

import (
	"reflect"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// EntryGroup is the runtime owner of a list of child loader entries.
type EntryGroup struct {
	ctx  cordis.Context
	Tree *EntryTree
	// owner is the entry whose fiber hosts the group (nil for the loader root).
	owner *Entry
	// ownsConfig is true when the group's list is the `config` of the entry
	// that hosts it (a `cordis:group` row). A tree's root group has an owner
	// too, but the entry's config is the tree's own plugin config there.
	ownsConfig bool
	data       []any
}

func newEntryGroup(ctx cordis.Context, tree *EntryTree, owner *Entry) *EntryGroup {
	return &EntryGroup{ctx: ctx, Tree: tree, owner: owner}
}

// Context is the context child entries are created in.
func (g *EntryGroup) Context() cordis.Context { return g.ctx }

// Owner is the entry hosting the group (nil for the loader root).
func (g *EntryGroup) Owner() *Entry { return g.owner }

// Data returns a deep copy of the group's raw entry list.
func (g *EntryGroup) Data() []any {
	g.Tree.loader.mu.Lock()
	defer g.Tree.loader.mu.Unlock()
	return Clone(g.data).([]any)
}

// Create creates or replaces the entry for options. Invalid options return an
// *EntryValidationError and dispose any entry already registered under their
// id. It returns the full entry id.
func (g *EntryGroup) Create(options any) (string, error) {
	return g.createAt(options, g.Tree.Seq())
}

// createAt is Create with the tree sequence the options were computed from,
// handed on to the entry's config delivery (see TreeCarrier.UpdateConfig).
func (g *EntryGroup) createAt(options any, seq uint64) (string, error) {
	if issues := ValidateOptions(options, Sep, false); len(issues) > 0 {
		return "", g.reject(options, issues)
	}
	opts, _ := ToEntryOptions(options)
	l := g.Tree.loader
	l.mu.Lock()
	id := g.Tree.ensureIDLocked(opts)
	entry := g.Tree.store[id]
	l.mu.Unlock()
	if entry == nil {
		entry = newEntry(l)
	}
	l.mu.Lock()
	g.Tree.registerLocked(id, entry)
	// Entry may be moved from another group,
	// so we need to update the parent reference.
	entry.parent = g
	l.mu.Unlock()
	// Use `create: true` to replace existing entry.options.
	err := entry.update(opts, true, true, seq)
	return entry.ID(), err
}

func (g *EntryGroup) reject(options any, issues []Issue) error {
	err := NewEntryValidationError(issues)
	opts, ok := ToEntryOptions(options)
	if !ok || opts.ID() == "" {
		return err
	}
	id := opts.ID()
	l := g.Tree.loader
	// unregistered first, so the disposal is not taken for a self-dispose
	l.mu.Lock()
	entry := g.Tree.store[id]
	if entry != nil {
		g.Tree.unregisterLocked(id)
	}
	l.mu.Unlock()
	if entry != nil {
		entry.disposeFiber()
		l.ctx.Emit("loader/partial-dispose", entry, entry.Options(), false)
	}
	// the tree may know where the rejected options are written
	return g.rejectOptions(id, err, issues)
}

func (g *EntryGroup) unlinkLocked(options EntryOptions) {
	for i, item := range g.data {
		if m, ok := asMap(item); ok && sameMap(m, options) {
			g.data = append(g.data[:i:i], g.data[i+1:]...)
			g.syncOwnerLocked()
			return
		}
	}
}

// syncOwnerLocked writes the group's entry list back to the entry that hosts
// it. DSH shares one array object between `entry.options.config` and
// `group.data`; a Go slice is a value, so every splice must be written back or
// the tree's options and the group diverge. The caller holds loader.mu.
func (g *EntryGroup) syncOwnerLocked() {
	if g.owner == nil || !g.ownsConfig {
		return
	}
	g.owner.options["config"] = g.data
}

// Position is the index of options in the group's entry list, or -1 when it is
// not a member (DSH `group.data.indexOf(options)`, by identity).
//
// A change report carries a snapshot of the options rather than the live map
// (the journal reads it outside the loader lock), so the identity scan falls
// back to the entry id: ids are unique within a group, which is the row DSH's
// indexOf finds.
func (g *EntryGroup) Position(options EntryOptions) int {
	g.Tree.loader.mu.Lock()
	defer g.Tree.loader.mu.Unlock()
	for i, item := range g.data {
		if m, ok := asMap(item); ok && sameMap(m, options) {
			return i
		}
	}
	id := options.ID()
	if id == "" {
		return -1
	}
	for i, item := range g.data {
		if m, ok := asMap(item); ok {
			if rowID, _ := m["id"].(string); rowID == id {
				return i
			}
		}
	}
	return -1
}

func sameMap(a map[string]any, b EntryOptions) bool {
	if a == nil || b == nil {
		return false
	}
	// identity: the same underlying map
	return reflect.ValueOf(a).Pointer() == reflect.ValueOf(map[string]any(b)).Pointer()
}

// Remove stops and deletes the entry id of this group. isDispose is set when
// the group itself is going away: the kernel then disposes the child fibers
// with their parent, so only the registration is dropped.
func (g *EntryGroup) Remove(id string, isDispose bool) {
	l := g.Tree.loader
	l.mu.Lock()
	entry := g.Tree.store[id]
	if entry == nil || entry.parent != g {
		l.mu.Unlock()
		return
	}
	// Unregister before disposal so Loader can distinguish removal from self-disposal.
	g.Tree.unregisterLocked(id)
	if !isDispose {
		g.unlinkLocked(entry.options)
	}
	l.mu.Unlock()
	if isDispose {
		l.mu.Lock()
		entry.fiber, entry.carrier = nil, nil
		l.mu.Unlock()
	} else {
		entry.disposeFiber()
	}
	l.ctx.Emit("loader/partial-dispose", entry, entry.Options(), false)
}

// Update reconciles the group with a new entry list at the tree's current
// sequence (a runtime creation, a restart); see updateAt.
func (g *EntryGroup) Update(config any) error {
	return g.updateAt(config, g.Tree.Seq())
}

// updateAt reconciles the group with a new entry list computed from the tree
// snapshot at seq: entries whose id disappeared are removed, every listed entry
// is created or updated. Entry errors are logged; siblings still start.
func (g *EntryGroup) updateAt(config any, seq uint64) error {
	list, _ := asSlice(config)
	l := g.Tree.loader
	// The id scan runs under the lock: a row of g.data is the entry's live
	// options map (the group stores what the entry stores), which Entry.update
	// and SaveConfig keep writing under the lock.
	l.mu.Lock()
	oldConfig := g.data
	g.data = list
	g.syncOwnerLocked()
	newIDs := map[string]bool{}
	for _, options := range list {
		if m, ok := asMap(options); ok {
			if id, _ := m["id"].(string); id != "" {
				newIDs[id] = true
			}
		}
	}
	var gone []string
	for _, options := range oldConfig {
		if m, ok := asMap(options); ok {
			if id, _ := m["id"].(string); id != "" && !newIDs[id] {
				gone = append(gone, id)
			}
		}
	}
	l.mu.Unlock()

	for _, id := range gone {
		g.Remove(id, false)
	}
	for _, options := range list {
		if _, err := g.createAt(options, seq); err != nil {
			l.logger().Error(err.Error(), nil)
		}
	}
	return nil
}

// Stop drops every entry of the group (the group is going away).
func (g *EntryGroup) Stop() {
	l := g.Tree.loader
	l.mu.Lock()
	data := append([]any(nil), g.data...)
	l.mu.Unlock()
	for _, options := range data {
		if m, ok := asMap(options); ok {
			if id, _ := m["id"].(string); id != "" {
				g.Remove(id, true)
			}
		}
	}
}

// Group is the plugin that mounts a nested loader entry group
// (`cordis:group`, @deepseek-ai/cordis-plugin-group). Its config is the child
// entry list.
type Group struct {
	entry *Entry
	group *EntryGroup
}

// NewGroup is the registry factory for Group.
func NewGroup() cordis.Plugin { return &Group{} }

// Name implements cordis.Plugin.
func (g *Group) Name() string { return "group" }

// BindEntry implements EntryAware.
func (g *Group) BindEntry(entry *Entry) { g.entry = entry }

// UpdateConfig implements TreeCarrier (DSH `internal/update` listener); seq is
// the tree sequence the new list was computed at.
func (g *Group) UpdateConfig(config any, seq uint64) error {
	if g.group == nil {
		return nil
	}
	return g.group.updateAt(config, seq)
}

// Activate implements cordis.Plugin.
func (g *Group) Activate(ctx cordis.Context, config cordis.Value) error {
	if g.entry == nil {
		return errNoLoader
	}
	l := g.entry.loader
	tree := g.entry.tree()
	g.group = newEntryGroup(ctx, tree, g.entry)
	g.group.ownsConfig = true
	l.mu.Lock()
	g.entry.subgroup = g.group
	l.mu.Unlock()
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(g.group.Stop)}
	}); err != nil {
		return err
	}
	return g.group.Update(config)
}
