// Port of DSH packages/storage/storage/src/backend.ts.
//
// Backend-facing vocabulary of the storage hub: a backend owns one medium (a
// file-tree root, a database file) and exposes operation groups over it.
// This file defines the normative contract for backend implementers; the
// shared conformance suite (contract.go, RunKvBackendContract) checks every
// rule.

package storage

import (
	"encoding/json"
	"regexp"
)

// UnitNameRE is the allowed format for unit and table names: safe as a file
// name and as a SQL identifier segment without escaping.
var UnitNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// UnitNameSource is UnitNameRE rendered as the DSH regex literal (messages).
const UnitNameSource = `/^[a-z][a-z0-9_]*$/`

// StorageBackend is one registered backend. A backend owns exactly one
// medium and shares its lifecycle across all facets; a backend that cannot
// serve a data kind returns nil from that facet accessor.
type StorageBackend interface {
	// KV is the key-value facet; nil when this backend cannot serve it.
	KV() KvFacet
	// Close drains in-flight writes across all open units and releases the
	// medium. Idempotent; concurrent and repeated calls return once teardown
	// finishes.
	Close() error
}

// KvFacet is the key-value data shape: whole-unit snapshots plus per-record
// durable writes.
type KvFacet interface {
	// Open opens one unit, creating it when the medium holds no trace of it
	// yet (materialization may defer to the first write, but LoadAll must
	// immediately serve the empty shape). Backends with a unit-wide stamp
	// reject an existing version outside Version and CompatibleVersions with
	// `version-mismatch`; document-based per-record layouts read an
	// unaccepted document as absent. A medium that cannot be parsed as this
	// unit rejects with `malformed-medium`. Opening the same unit name twice
	// without closing is a caller bug and rejects.
	Open(descriptor KvUnitDescriptor) (KvUnit, error)
}

// Unit layouts (KvUnitDescriptor.Layout).
const (
	LayoutSingle    = "single"
	LayoutPerRecord = "per-record"
)

// KvUnitDescriptor is the static identity and shape of one KV unit,
// projected from its owner's spec.
type KvUnitDescriptor struct {
	// Name must match UnitNameRE; also the file-name / SQL-identifier segment.
	Name string `json:"name"`
	// Version is the current unit format version: a non-negative integer
	// stamped on initial materialization and subsequent mutations.
	Version int `json:"version"`
	// Tables are the table names; each must match UnitNameRE.
	Tables []string `json:"tables"`
	// HasGlobal reports whether this unit carries the global singleton slot.
	HasGlobal bool `json:"hasGlobal"`
	// Layout is `single` (the default, also when empty) or `per-record`.
	Layout string `json:"layout,omitempty"`
	// CompatibleVersions are older unit versions whose stored records are
	// also readable under the owner's current schemas.
	CompatibleVersions []int `json:"compatibleVersions,omitempty"`
}

// Entry is one stored record: its key and its opaque JSON value.
type Entry struct {
	Key   string
	Value json.RawMessage
}

// Snapshot is a full unit read: every declared table's records in
// JavaScript own-key order (DSH `Record<string, unknown>`), plus the global
// singleton (nil when never written or not declared).
type Snapshot struct {
	Tables map[string][]Entry
	Global json.RawMessage
}

// KvUnit is one opened unit. Values are opaque JSON to this layer: no
// schema, no events, no domain meaning. The unit does NOT order concurrent
// writes — write ordering is the caller's responsibility (the domain layer
// runs one write chain per unit); Go implementations serialize calls only
// for memory safety. Whole-document and row-store calls are atomic on the
// medium; a per-record batch interrupted before returning can be partially
// applied. Returned writes are durable; per-record deletions sync directory
// changes on POSIX before returning. Any call after Close fails with
// `closed`.
//
// A value passed to PutRecord / SetGlobal is any Go value encoding/json can
// marshal (a json.RawMessage keeps its key order; a struct uses field order;
// a Go map sorts its keys); it is normalized to JavaScript JSON.parse /
// JSON.stringify semantics before it reaches the medium.
type KvUnit interface {
	// LoadAll reads the full current snapshot.
	LoadAll() (Snapshot, error)
	// PutRecord upserts one record durably (overwrite semantics). In the
	// `per-record` layout a key becomes a path segment and must match
	// `[a-zA-Z0-9_-]+`; in the `single` layout keys stay opaque.
	PutRecord(table, key string, value any) error
	// DeleteRecord deletes one record durably. Idempotent: a missing key is a
	// no-op and does not advance the version stamp.
	DeleteRecord(table, key string) error
	// DeleteRecords deletes several records durably as one batch (see the
	// DSH contract: a backend that cannot establish or restore the batch's
	// state fails with `unknown-state` and poisons the unit until Close).
	DeleteRecords(table string, keys []string) error
	// SetGlobal writes the global singleton durably. Only valid when the
	// descriptor declared HasGlobal.
	SetGlobal(value any) error
	// Close drains this unit's in-flight writes and releases it. Idempotent.
	Close() error
}

// RecordBackuper is the optional KvUnit member `backupRecord`: move one
// record's stored document out of the unit's readable set, preserving its
// bytes. Backends with no per-record document to move do not implement it.
type RecordBackuper interface {
	// BackupRecord returns the medium location the document was moved to.
	BackupRecord(table, key string) (string, error)
}
