// Port of vendor/include/src/journal.ts (@deepseek-ai/cordis-plugin-include):
// the journal of tree-side changes that have not reached the file yet, and its
// three-way reconciliation against a re-read file.
package include

import (
	"reflect"

	"github.com/zeokeel/zeokeel/third_party/loader"
)

// JournalRecordKind discriminates a journal record.
type JournalRecordKind string

const (
	// JournalRemove is a removal that has not reached the file.
	JournalRemove JournalRecordKind = "remove"
	// JournalUpsert is a creation, update or move that has not reached the file.
	JournalUpsert JournalRecordKind = "upsert"
)

// JournalRecord is one tree-side mutation that has not reached the file yet,
// keyed by entry id.
type JournalRecord struct {
	Kind JournalRecordKind
	// Created is true when the entry did not exist when the tree first
	// reported it (upsert only).
	Created bool
	// Parent is the group the tree placed the entry in ("" for the root); it
	// is only meaningful when HasParent is set (upsert only).
	Parent string
	// HasParent reports whether the tree relocated the entry; an update that
	// only changed fields keeps it false.
	HasParent bool
	// Position is the index within Parent; only meaningful alongside HasParent.
	Position int
	// Changes is the per-key delta relative to the options the entry had when
	// the change was reported; a nil value deletes the key. It is collected at
	// report time: the live tree is reconciled asynchronously and may lag
	// behind the file.
	Changes map[string]any
}

// Journal maps entry ids to their pending mutation.
type Journal map[string]*JournalRecord

func cloneRecord(record *JournalRecord) *JournalRecord {
	if record == nil {
		return nil
	}
	out := *record
	out.Changes = make(map[string]any, len(record.Changes))
	for key, value := range record.Changes {
		out.Changes[key] = value
	}
	return &out
}

func cloneJournal(journal Journal) Journal {
	out := make(Journal, len(journal))
	for id, record := range journal {
		out[id] = cloneRecord(record)
	}
	return out
}

// DiffOptions is the per-key delta between two option sets, `id` aside.
func DiffOptions(legacy, options loader.EntryOptions) map[string]any {
	changes := map[string]any{}
	seen := map[string]bool{"id": true}
	for key := range legacy {
		seen[key] = true
	}
	for key := range options {
		seen[key] = true
	}
	for key := range seen {
		if key == "id" {
			continue
		}
		if loader.DeepEqual(legacy[key], options[key]) {
			continue
		}
		changes[key] = options[key]
	}
	return changes
}

// omitID is `omit(options, ['id'])`.
func omitID(options loader.EntryOptions) map[string]any {
	out := make(map[string]any, len(options))
	for key, value := range options {
		if key == "id" {
			continue
		}
		out[key] = value
	}
	return out
}

// MergeRecords folds a later record into an earlier one for the same entry; a
// nil result means the entry leaves no trace.
func MergeRecords(older *JournalRecord, newer *JournalRecord) *JournalRecord {
	if older == nil {
		return newer
	}
	if newer.Kind == JournalRemove {
		// an entry created and removed before ever being written leaves no trace
		if older.Kind == JournalUpsert && older.Created {
			return nil
		}
		return newer
	}
	if older.Kind == JournalRemove {
		merged := *newer
		merged.Created = false
		return &merged
	}
	merged := *older
	if newer.HasParent {
		merged.Parent, merged.HasParent, merged.Position = newer.Parent, true, newer.Position
	}
	changes := make(map[string]any, len(older.Changes)+len(newer.Changes))
	for key, value := range older.Changes {
		changes[key] = value
	}
	for key, value := range newer.Changes {
		changes[key] = value
	}
	merged.Kind = JournalUpsert
	merged.Changes = changes
	return &merged
}

// Merge folds a record into the journal for one entry id.
func Merge(journal Journal, id string, record *JournalRecord) {
	merged := MergeRecords(journal[id], record)
	if merged != nil {
		journal[id] = merged
	} else {
		delete(journal, id)
	}
}

// Record journals one tree-side change; parent is the group id it was placed
// in ("" for the root).
func Record(journal Journal, change loader.EntryChange, parent string) {
	id := change.ID
	if change.Options == nil {
		Merge(journal, id, &JournalRecord{Kind: JournalRemove})
		return
	}
	position := -1
	if change.Group != nil {
		position = change.Group.Position(change.Options)
	}
	if position < 0 {
		position = 0
	}
	if change.Legacy == nil {
		Merge(journal, id, &JournalRecord{
			Kind: JournalUpsert, Created: true, Parent: parent, HasParent: true,
			Position: position, Changes: omitID(change.Options),
		})
		return
	}
	Merge(journal, id, &JournalRecord{
		Kind:      JournalUpsert,
		Created:   false,
		Parent:    parent,
		HasParent: change.From != nil,
		Position:  position,
		Changes:   DiffOptions(change.Legacy, change.Options),
	})
}

// FlatEntry is one entry of a nested entry list, with where it is written.
type FlatEntry struct {
	// Parent is the group id holding the entry ("" for the root).
	Parent string
	// Position is its index within the holding list.
	Position int
	Options  loader.EntryOptions
	// List is the list holding the entry (shared, not copied).
	List []any
	// Owner is the group options whose `config` is List (nil for the tree data).
	Owner loader.EntryOptions
}

// Flatten indexes every entry (including nested group members) by id.
func Flatten(data []any, parent string, result map[string]FlatEntry) map[string]FlatEntry {
	return flattenInto(data, parent, nil, result)
}

func flattenInto(data []any, parent string, owner loader.EntryOptions, result map[string]FlatEntry) map[string]FlatEntry {
	if result == nil {
		result = map[string]FlatEntry{}
	}
	for position, item := range data {
		options, ok := loader.ToEntryOptions(item)
		if !ok {
			continue
		}
		if id := options.ID(); id != "" {
			result[id] = FlatEntry{Parent: parent, Position: position, Options: options, List: data, Owner: owner}
		}
		if options.IsGroup() {
			if children, ok := loader.AsSlice(options["config"]); ok {
				flattenInto(children, options.ID(), options, result)
			}
		}
	}
	return result
}

// ApplyChanges applies a per-key delta in place; a nil value deletes its key.
func ApplyChanges(options loader.EntryOptions, changes map[string]any, filter func(key string) bool) {
	for key, value := range changes {
		if filter != nil && !filter(key) {
			continue
		}
		if value == nil {
			delete(options, key)
		} else {
			options[key] = value
		}
	}
}

// removeAt returns list without the element at index.
func removeAt(list []any, index int) []any {
	return append(list[:index:index], list[index+1:]...)
}

// insertAt returns list with value inserted at position (clamped).
func insertAt(list []any, position int, value any) []any {
	if position > len(list) {
		position = len(list)
	}
	if position < 0 {
		position = 0
	}
	return append(list[:position:position], append([]any{value}, list[position:]...)...)
}

// Detach removes an entry from the list holding it and returns the tree data
// (replaced when the entry sits at the top level). The entry options stay
// alive: they are what a moved entry is re-placed with.
func Detach(data []any, id string) []any {
	flat, ok := Flatten(data, "", nil)[id]
	if !ok {
		return data
	}
	index := SameListIndex(flat.List, flat.Options)
	if index < 0 {
		return data
	}
	if flat.Owner == nil {
		return removeAt(data, index)
	}
	flat.Owner["config"] = removeAt(flat.List, index)
	return data
}

// SameListIndex is the identity index of options within list, or -1.
func SameListIndex(list []any, options loader.EntryOptions) int {
	for index, item := range list {
		if candidate, ok := loader.ToEntryOptions(item); ok && sameOptions(candidate, options) {
			return index
		}
	}
	return -1
}

func sameOptions(a, b loader.EntryOptions) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return reflect.ValueOf(map[string]any(a)).Pointer() == reflect.ValueOf(map[string]any(b)).Pointer()
}

// Place inserts options under parent ("" for the root) at position, clamped to
// the group's length. It returns the tree data (replaced for the root) and
// false when the parent group does not exist.
func Place(data []any, options loader.EntryOptions, parent string, position int) ([]any, bool) {
	if parent == "" {
		return insertAt(data, position, options), true
	}
	group, ok := Flatten(data, "", nil)[parent]
	if !ok || !group.Options.IsGroup() {
		return data, false
	}
	children, ok := loader.AsSlice(group.Options["config"])
	if !ok {
		children = []any{}
	}
	group.Options["config"] = insertAt(children, position, options)
	return data, true
}

// ApplyJournal overlays a journal onto data in place. The filter restricts
// which changes apply; key "" asks about the entry as a whole (creation,
// removal, relocation).
func ApplyJournal(data []any, journal Journal, filter func(id, key string) bool, warn Warn) []any {
	if filter == nil {
		filter = func(string, string) bool { return true }
	}
	if warn == nil {
		warn = func(string, ...any) {}
	}
	for id, record := range journal {
		if !filter(id, "") {
			continue
		}
		if record.Kind == JournalRemove {
			data = Detach(data, id)
			continue
		}
		flat, found := Flatten(data, "", nil)[id]
		if !found {
			options := loader.EntryOptions{"id": id}
			ApplyChanges(options, record.Changes, func(key string) bool { return filter(id, key) })
			parent := ""
			if record.HasParent {
				parent = record.Parent
			}
			var placed bool
			if data, placed = Place(data, options, parent, record.Position); !placed {
				warn("cannot place entry %C: group %C not found", id, parent)
			}
			continue
		}
		ApplyChanges(flat.Options, record.Changes, func(key string) bool { return filter(id, key) })
		if record.HasParent && flat.Parent != record.Parent {
			data = Detach(data, id)
			var placed bool
			if data, placed = Place(data, flat.Options, record.Parent, record.Position); !placed {
				warn("cannot move entry %C: group %C not found", id, record.Parent)
				data, _ = Place(data, flat.Options, flat.Parent, flat.Position)
			}
		}
	}
	return data
}

// Conflict is one journal change the file overrode.
type Conflict struct {
	ID     string
	Reason string
}

// Reconcile is the three-way reconciliation of a journal against a new file
// state. The file wins every conflict: conflicting keys are dropped from the
// journal so the tree follows the file, and every drop is reported.
//
// fileOwned scopes the check to what the file can actually express
// (patch-owned keys and patch-inserted entries live elsewhere).
func Reconcile(journal Journal, base, theirs map[string]FlatEntry, fileOwned func(id, key string) bool) []Conflict {
	var conflicts []Conflict
	for id, record := range journal {
		if !fileOwned(id, "") {
			continue
		}
		b, hasBase := base[id]
		t, hasTheirs := theirs[id]
		if record.Kind == JournalRemove {
			if !hasTheirs {
				delete(journal, id)
			} else if !hasBase || !loader.DeepEqual(t.Options, b.Options) {
				reason := "added in file, removed at runtime"
				if hasBase {
					reason = "modified in file, removed at runtime"
				}
				conflicts = append(conflicts, Conflict{ID: id, Reason: reason})
				delete(journal, id)
			}
			continue
		}
		if !hasTheirs {
			if hasBase {
				conflicts = append(conflicts, Conflict{ID: id, Reason: "removed in file, modified at runtime"})
				delete(journal, id)
			}
			// else: created at runtime, nothing in the file to conflict with
			continue
		}
		if record.Created {
			record.Created = false
		}
		for key := range record.Changes {
			if !fileOwned(id, key) {
				continue
			}
			var baseValue any
			if hasBase {
				baseValue = b.Options[key]
			}
			theirsValue := t.Options[key]
			if loader.DeepEqual(baseValue, theirsValue) || loader.DeepEqual(theirsValue, record.Changes[key]) {
				continue
			}
			conflicts = append(conflicts, Conflict{ID: id, Reason: `key "` + key + `" modified both in file and at runtime`})
			delete(record.Changes, key)
		}
		if record.HasParent && hasBase && t.Parent != b.Parent && t.Parent != record.Parent {
			conflicts = append(conflicts, Conflict{ID: id, Reason: "moved both in file and at runtime"})
			record.HasParent = false
		}
		moved := record.HasParent && record.Parent != t.Parent
		if len(record.Changes) == 0 && !moved {
			delete(journal, id)
		}
	}
	return conflicts
}
