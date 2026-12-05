// Port of DSH packages/storage/storage-json/src/format.ts.
//
// On-disk JSON unit format: the file is always the current net state, kept
// human-readable (pretty-printed, stable key order from insertion) — that
// legibility is this backend's reason to exist. `single`-layout units are one
// document with a unit header; `per-record`-layout units are a directory with
// one version-stamped document per record (`<table>/<key>.json`) plus a
// `global.json` for the global slot.

package storagejson

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/zeokeel/zeokeel/packages/storage/storage"
)

// unitState is the in-memory authoritative state of one unit; the file is
// its projection. global is nil until first written.
type unitState struct {
	version int
	global  json.RawMessage
	// tables holds each declared table's records in insertion order.
	tables map[string]*records
}

// records is an insertion-ordered map (DSH `Map<string, unknown>`).
type records struct {
	keys   []string
	values map[string]json.RawMessage
}

func newRecords() *records { return &records{values: map[string]json.RawMessage{}} }

func (r *records) has(key string) bool { _, ok := r.values[key]; return ok }

func (r *records) set(key string, value json.RawMessage) {
	if _, ok := r.values[key]; !ok {
		r.keys = append(r.keys, key)
	}
	r.values[key] = value
}

func (r *records) delete(key string) {
	if _, ok := r.values[key]; !ok {
		return
	}
	delete(r.values, key)
	r.keys = slices.DeleteFunc(r.keys, func(k string) bool { return k == key })
}

func (r *records) clone() *records {
	out := &records{keys: append([]string(nil), r.keys...), values: make(map[string]json.RawMessage, len(r.values))}
	for k, v := range r.values {
		out.values[k] = v
	}
	return out
}

// entries projects the map like `Object.fromEntries(map)`.
func (r *records) entries() []storage.Entry {
	out := make([]storage.Entry, 0, len(r.keys))
	for _, key := range r.keys {
		out = append(out, storage.Entry{Key: key, Value: r.values[key]})
	}
	return storage.OrderEntries(out)
}

func (r *records) object() *storage.Object {
	object := storage.NewObject()
	for _, key := range r.keys {
		object.Set(key, r.values[key])
	}
	return object
}

func newState(descriptor storage.KvUnitDescriptor) *unitState {
	state := &unitState{version: descriptor.Version, tables: map[string]*records{}}
	for _, table := range descriptor.Tables {
		state.tables[table] = newRecords()
	}
	return state
}

// serialize renders a unit state as file content: a pretty-printed JSON
// document with a trailing newline.
func serialize(name string, tableOrder []string, state *unitState) string {
	tables := storage.NewObject()
	for _, table := range tableOrder {
		tables.Set(table, state.tables[table].object())
	}
	unit := storage.NewObject()
	unit.Set("name", name)
	unit.Set("version", float64(state.version))
	document := storage.NewObject()
	document.Set("unit", unit)
	if state.global == nil {
		document.Set("global", nil)
	} else {
		document.Set("global", state.global)
	}
	document.Set("tables", tables)
	return storage.Stringify(document, "  ") + "\n"
}

func malformed(descriptor storage.KvUnitDescriptor, detail string, cause error) error {
	return storage.NewStorageError(storage.CodeMalformedMedium, fmt.Sprintf("unit '%s': %s", descriptor.Name, detail), cause)
}

func accepts(descriptor storage.KvUnitDescriptor, version float64) bool {
	if float64(descriptor.Version) == version {
		return true
	}
	for _, compat := range descriptor.CompatibleVersions {
		if float64(compat) == version {
			return true
		}
	}
	return false
}

// parse parses file content into unit state, validating shape and version.
func parse(text []byte, descriptor storage.KvUnitDescriptor) (*unitState, error) {
	document, err := storage.ParseJSON(text)
	if err != nil {
		return nil, malformed(descriptor, "file is not valid JSON", err)
	}
	object, ok := document.(*storage.Object)
	if !ok {
		if _, isArray := document.([]any); !isArray {
			return nil, malformed(descriptor, "file is not a JSON object", nil)
		}
		// An array is a JS object without a unit header.
		return nil, malformed(descriptor, "missing or foreign unit header", nil)
	}
	unitValue, _ := object.Get("unit")
	unit, ok := unitValue.(*storage.Object)
	var name, version any
	if ok {
		name, _ = unit.Get("name")
		version, _ = unit.Get("version")
	}
	if !ok || name != descriptor.Name {
		return nil, malformed(descriptor, "missing or foreign unit header", nil)
	}
	stamped, isNumber := version.(float64)
	if !isNumber {
		return nil, malformed(descriptor, "missing or foreign unit header", nil)
	}
	if !accepts(descriptor, stamped) {
		return nil, storage.NewStorageError(storage.CodeVersionMismatch,
			fmt.Sprintf("unit '%s': stored version %s is not accepted by version %d", descriptor.Name, storage.FormatNumber(stamped), descriptor.Version), nil)
	}
	// `typeof` alone admits an array: reading one as a table map reports every
	// declared table as absent, and the next publish replaces the file with
	// that empty view, discarding records this reader could not see.
	tablesValue, _ := object.Get("tables")
	tables, ok := tablesValue.(*storage.Object)
	if !ok {
		return nil, malformed(descriptor, "tables is not an object", nil)
	}
	state := &unitState{version: int(stamped), tables: map[string]*records{}}
	if global, ok := object.Get("global"); ok && global != nil {
		state.global = json.RawMessage(storage.Stringify(global, ""))
	}
	for _, table := range descriptor.Tables {
		recordsValue, present := tables.Get(table)
		target := newRecords()
		state.tables[table] = target
		if !present {
			continue
		}
		recordObject, ok := recordsValue.(*storage.Object)
		if !ok {
			return nil, malformed(descriptor, fmt.Sprintf("table '%s' is not an object", table), nil)
		}
		for _, key := range recordObject.Keys() {
			value, _ := recordObject.Get(key)
			target.set(key, json.RawMessage(storage.Stringify(value, "")))
		}
	}
	return state, nil
}

// serializeRecord renders one per-record document: the unit's version stamp
// plus the record value, pretty-printed like the whole-unit document.
func serializeRecord(version int, value json.RawMessage) string {
	document := storage.NewObject()
	document.Set("version", float64(version))
	if value == nil {
		document.Set("record", nil)
	} else {
		document.Set("record", value)
	}
	return storage.Stringify(document, "  ") + "\n"
}

// parseRecord parses one per-record document, validating its version stamp.
// A document that is malformed or stamped with an unaccepted version is
// FOREIGN and reads as absent (ok false). A document without `record` reads
// as `undefined` and is absent too.
func parseRecord(text []byte, versions []int) (json.RawMessage, bool) {
	document, err := storage.ParseJSON(text)
	if err != nil {
		return nil, false
	}
	var object *storage.Object
	switch d := document.(type) {
	case *storage.Object:
		object = d
	case []any:
		return nil, false // no numeric `version` member
	default:
		return nil, false
	}
	stampedValue, _ := object.Get("version")
	stamped, ok := stampedValue.(float64)
	if !ok || !slices.ContainsFunc(versions, func(v int) bool { return float64(v) == stamped }) {
		return nil, false
	}
	record, present := object.Get("record")
	if !present {
		return nil, false
	}
	return json.RawMessage(storage.Stringify(record, "")), true
}
