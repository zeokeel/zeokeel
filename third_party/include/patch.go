// Port of vendor/include/src/patch.ts (@deepseek-ai/cordis-plugin-include):
// `applyPatches` (ApplyPatches), `ensureIds`, `ensureInsertIds`, `PatchIndex`
// and `routeJournal` (RouteJournal).
package include

import (
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// PatchOptions is one patch row: an `insert` list (optionally into the group
// `id`), or an override of the keys of the entry `id`.
type PatchOptions map[string]any

// AsMap returns the patch as a plain map (shared, not copied).
func (p PatchOptions) AsMap() map[string]any { return map[string]any(p) }

// Warn receives skipped-patch diagnostics in DSH's format (`%C` placeholders).
type Warn func(format string, args ...any)

func entryList(v any) ([]loader.EntryOptions, bool) {
	list, ok := loader.AsSlice(v)
	if !ok {
		return nil, false
	}
	out := make([]loader.EntryOptions, 0, len(list))
	for _, item := range list {
		if opts, ok := loader.ToEntryOptions(item); ok {
			out = append(out, opts)
		}
	}
	return out, true
}

// EnsureIDs gives every entry (nested groups included) an id, in place.
func EnsureIDs(entries []any, used func(id string) bool) {
	for _, item := range entries {
		entry, ok := loader.ToEntryOptions(item)
		if !ok {
			continue
		}
		if entry.ID() == "" {
			entry["id"] = randomID(used)
		}
		if entry.IsGroup() {
			if children, ok := loader.AsSlice(entry["config"]); ok {
				EnsureIDs(children, used)
			}
		}
	}
}

func randomID(used func(id string) bool) string {
	for {
		id := loader.RandomID()
		if used == nil || !used(id) {
			return id
		}
	}
}

// EnsureInsertIDs gives every inserted entry an id: runtime changes are routed
// back to an inserted entry by its id, so every insert needs one.
func EnsureInsertIDs(patches []PatchOptions, used func(id string) bool) {
	for _, patch := range patches {
		if insert, ok := loader.AsSlice(patch["insert"]); ok {
			EnsureIDs(insert, used)
		}
	}
}

// OwnerType says who supplies an entry or one key of it.
type OwnerType string

const (
	// OwnerFile is the included file.
	OwnerFile OwnerType = "file"
	// OwnerPatch is a patch that overrides that key.
	OwnerPatch OwnerType = "patch"
	// OwnerEmbedded is an entry written in `patches[Index][Key]`.
	OwnerEmbedded OwnerType = "embedded"
)

// EntryOwner is who supplies an entry, or one key of it, in the patched tree:
// the file, a patch that overrides that key, or the patch the entry is written in.
type EntryOwner struct {
	Type OwnerType
	// Index into the patch list (patch, embedded).
	Index int
	// Key is `insert` or `config` (embedded).
	Key string
}

var fileOwner = EntryOwner{Type: OwnerFile}

// PatchIndex records where every entry and key of a patched tree comes from.
type PatchIndex struct {
	owners map[string]EntryOwner
	keys   map[string]map[string]int
}

// Entry is the owner of the entry as a whole.
func (x *PatchIndex) Entry(id string) EntryOwner {
	if owner, ok := x.owners[id]; ok {
		return owner
	}
	return fileOwner
}

// Key is the owner of one key of an entry.
func (x *PatchIndex) Key(id, key string) EntryOwner {
	if index, ok := x.keys[id][key]; ok {
		return EntryOwner{Type: OwnerPatch, Index: index}
	}
	return x.Entry(id)
}

// FileOwned reports whether the entry (key "") or key is supplied by the file.
func (x *PatchIndex) FileOwned(id, key string) bool {
	if key == "" {
		return x.Entry(id).Type == OwnerFile
	}
	return x.Key(id, key).Type == OwnerFile
}

// PatchResult is the composed entry list and the owner index.
type PatchResult struct {
	// Data is the composed list as entries; rows that are not mappings are left
	// out (see Rows).
	Data []loader.EntryOptions
	// Rows is the composed list as it is mounted: non-mapping rows a patch
	// inserted are kept, so the group that receives them rejects them as DSH
	// does ("entry must be an object").
	Rows  []any
	Index *PatchIndex
}

// ApplyPatches overlays patches onto a fresh clone of data. Entry lists from
// patches are cloned too, so the tree owns every entry it mounts. The index is
// built in the same pass, so a patch that does not apply owns nothing.
//
// It writes generated ids for anonymous entries of a replaced group config
// into the patch itself, so callers that keep their patches unchanged pass
// clones (DSH `applyEntryPatches`).
func ApplyPatches(data []loader.EntryOptions, patches []PatchOptions, warn Warn) PatchResult {
	if warn == nil {
		warn = func(string, ...any) {}
	}
	top := make([]any, len(data))
	for i, e := range data {
		top[i] = loader.Clone(e)
	}
	entries := map[string]loader.EntryOptions{}
	owners := map[string]EntryOwner{}
	keys := map[string]map[string]int{}

	var mount func(list []any, owner EntryOwner)
	mount = func(list []any, owner EntryOwner) {
		for _, item := range list {
			options, ok := loader.ToEntryOptions(item)
			if !ok {
				continue
			}
			if id := options.ID(); id != "" {
				entries[id] = options
				owners[id] = owner
				// earlier overrides were aimed at the entry this one replaces
				delete(keys, id)
			}
			if options.IsGroup() {
				if children, ok := loader.AsSlice(options["config"]); ok {
					mount(children, owner)
				}
			}
		}
	}

	var unmount func(list []any)
	unmount = func(list []any) {
		for _, item := range list {
			options, ok := loader.ToEntryOptions(item)
			if !ok {
				continue
			}
			if id := options.ID(); id != "" {
				delete(entries, id)
				delete(owners, id)
				delete(keys, id)
			}
			if options.IsGroup() {
				if children, ok := loader.AsSlice(options["config"]); ok {
					unmount(children)
				}
			}
		}
	}

	mount(top, fileOwner)

	for index, patch := range patches {
		id, _ := patch["id"].(string)
		insert, hasInsert := patch["insert"]
		name, _ := patch["name"].(string)
		var target loader.EntryOptions
		if id != "" {
			target = entries[id]
		}

		if hasInsert && insert != nil {
			if id != "" && target == nil {
				warn("patch insert: entry %C not found", id)
				continue
			}
			if target != nil && !target.IsGroup() {
				warn("patch insert: entry %C is not a group", id)
				continue
			}
			list, _ := loader.AsSlice(loader.Clone(insert))
			if target != nil {
				existing, ok := loader.AsSlice(target["config"])
				if !ok {
					existing = []any{}
				}
				target["config"] = append(existing, list...)
			} else {
				top = append(top, list...)
			}
			mount(list, EntryOwner{Type: OwnerEmbedded, Index: index, Key: "insert"})
			continue
		}

		if id == "" {
			warn("patch: id is required for non-insert patches")
			continue
		}
		if target == nil {
			warn("patch: entry %C not found", id)
			continue
		}
		if name != "" && name != target.Name() {
			warn("patch: name mismatch for %C (expected %C, got %C), skipping", id, target.Name(), name)
			continue
		}

		_, hasConfig := patch["config"]
		// the entries of a group config the patch replaces go away with it
		if hasConfig && target.IsGroup() {
			if children, ok := loader.AsSlice(target["config"]); ok {
				unmount(children)
			}
		}

		overridden := keys[id]
		if overridden == nil {
			overridden = map[string]int{}
			keys[id] = overridden
		}
		for key, value := range patch {
			if key == "id" || key == "insert" || key == "name" {
				continue
			}
			target[key] = value
			overridden[key] = index
		}

		// entries of a group config the patch supplies can be patched in turn
		if hasConfig && target.IsGroup() {
			if children, ok := loader.AsSlice(target["config"]); ok {
				// ids go on the patch itself, before the tree takes its own copy
				EnsureIDs(children, func(id string) bool { _, ok := entries[id]; return ok })
				cloned, _ := loader.AsSlice(loader.Clone(children))
				target["config"] = cloned
				mount(cloned, EntryOwner{Type: OwnerEmbedded, Index: index, Key: "config"})
			}
		}
	}

	out := make([]loader.EntryOptions, 0, len(top))
	for _, item := range top {
		if options, ok := loader.ToEntryOptions(item); ok {
			out = append(out, options)
		}
	}
	return PatchResult{Data: out, Rows: top, Index: &PatchIndex{owners: owners, keys: keys}}
}

// indexData rebuilds the owner index of data + patches without keeping the
// composed copy (DSH `applyPatches(data, patches).index`).
func indexData(data []any, patches []PatchOptions) *PatchIndex {
	entries := make([]loader.EntryOptions, 0, len(data))
	for _, item := range data {
		if options, ok := loader.ToEntryOptions(item); ok {
			entries = append(entries, options)
		}
	}
	return ApplyPatches(entries, patches, nil).Index
}

// RouteJournal routes the journal back into the entry list and the patch list
// it belongs to: changes of file-owned keys go into data, changes of
// patch-owned keys into that patch, and changes of patch-inserted entries into
// the patch that inserted them (DSH `routeJournal`). It reports whether any
// patch changed, so the caller persists them through the parent entry.
func RouteJournal(journal Journal, data []any, patches []PatchOptions, warn Warn) (bool, []any) {
	if warn == nil {
		warn = func(string, ...any) {}
	}
	index := indexData(data, patches)
	patched := false
	reindex := func() { index = indexData(data, patches) }

	// container is the entry list an entry is written in and the group its top
	// level belongs to (DSH `container`).
	container := func(owner EntryOwner) ([]any, string) {
		if owner.Type == OwnerFile {
			return data, ""
		}
		patch := patches[owner.Index]
		list, _ := loader.AsSlice(patch[owner.Key])
		parent, _ := patch["id"].(string)
		return list, parent
	}

	// containerSetter writes a splice of a patch list back into its patch.
	containerSetter := func(owner EntryOwner) func([]any) {
		return func(next []any) {
			if owner.Type != OwnerFile && owner.Key != "" {
				patches[owner.Index][owner.Key] = next
			}
		}
	}

	// childrenSlot is the list holding the entries of a group, when a patch
	// supplies it (DSH `children`).
	childrenSlot := func(parent string) ([]any, func([]any), bool) {
		owner := index.Key(parent, "config")
		switch owner.Type {
		case OwnerFile:
			return nil, nil, false
		case OwnerPatch:
			list, _ := loader.AsSlice(patches[owner.Index]["config"])
			return list, func(next []any) { patches[owner.Index]["config"] = next }, true
		}
		list, _ := container(owner)
		group, found := Flatten(list, "", nil)[parent]
		if !found {
			return nil, nil, false
		}
		children, ok := loader.AsSlice(group.Options["config"])
		if !ok {
			children = []any{}
		}
		group.Options["config"] = children
		return children, func(next []any) { group.Options["config"] = next }, true
	}

	placeAt := func(options loader.EntryOptions, parent string, position int) {
		if parent != "" {
			if list, set, ok := childrenSlot(parent); ok {
				set(insertAt(list, position, options))
				patched = true
				return
			}
		}
		var placed bool
		if data, placed = Place(data, options, parent, position); !placed {
			warn("cannot place entry %C: group %C not found", options.ID(), parent)
		}
	}

	for id, record := range journal {
		owner := index.Entry(id)
		list, base := container(owner)
		embedded := owner.Type == OwnerEmbedded

		if record.Kind == JournalRemove {
			if embedded {
				containerSetter(owner)(Detach(list, id))
				patched = true
			} else {
				data = Detach(list, id)
			}
			reindex()
			continue
		}

		current, found := Flatten(list, "", nil)[id]
		if !found {
			options := loader.EntryOptions{"id": id}
			ApplyChanges(options, record.Changes, nil)
			parent := ""
			if record.HasParent {
				parent = record.Parent
			}
			placeAt(options, parent, record.Position)
			reindex()
			continue
		}

		// an entry at the top of a patch list belongs to the group the patch
		// targets
		if record.HasParent && (current.Parent != record.Parent || (current.Parent == "" && base != record.Parent && current.Parent != base)) {
			// moving across owners: carry the full options over
			if embedded {
				containerSetter(owner)(Detach(list, id))
				patched = true
			} else {
				data = Detach(list, id)
			}
			ApplyChanges(current.Options, record.Changes, nil)
			placeAt(current.Options, record.Parent, record.Position)
			reindex()
			continue
		}

		patchChanges := map[int]map[string]any{}
		ApplyChanges(current.Options, record.Changes, func(key string) bool {
			keyOwner := index.Key(id, key)
			if keyOwner.Type != OwnerPatch {
				return true
			}
			if patchChanges[keyOwner.Index] == nil {
				patchChanges[keyOwner.Index] = map[string]any{}
			}
			patchChanges[keyOwner.Index][key] = record.Changes[key]
			return false
		})
		if embedded {
			patched = true
		}
		for patchIndex, changes := range patchChanges {
			ApplyChanges(loader.EntryOptions(patches[patchIndex]), changes, nil)
			patched = true
		}
	}
	return patched, data
}
