// Port of DSH packages/storage/storage-json/src/per-record-unit.ts.
//
// One opened JSON unit in `per-record` layout: the unit is a directory at
// `dir`, holding one document per record under `<dir>/<table>/<key>.json`
// plus `global.json` for the global slot. The directory is the state — this
// unit holds NO in-memory state of its own: LoadAll re-reads the tree, each
// put or delete touches one durable document, and a batch delete renames its
// documents out of the readable set before unlinking them.
//
// Per-record contract: a record document that is malformed or stamped with a
// version outside the accepted set reads as an absent record. Record keys
// become path segments, so they must be path-safe (`[a-zA-Z0-9_-]+`); an
// unsafe key rejects at write.
//
// Legacy bootstrap: when the new tree has no declared table directory or
// global document, a whole-unit file `<root>/<name>.json` seeds per-record
// documents, provided its stored unit version is in the accepted set. The
// legacy file is never changed or deleted.

package storagejson

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeokeel/zeokeel/packages/storage/storage"
)

// safeKeyRE: keys become path segments in this layout; this set is path-safe
// on every OS.
// Test seams for the batch staging protocol (DSH's per-record-batch spec
// mocks node:fs/promises the same way).
var (
	renameFile    = os.Rename
	syncDirectory = fsyncDirectory
)

var safeKeyRE = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

const safeKeySource = `/^[a-zA-Z0-9_-]+$/`

// openPerRecordUnit opens one `per-record`-layout unit under root: the unit
// directory is `<root>/<name>/`. Opening touches nothing on the medium.
func openPerRecordUnit(descriptor storage.KvUnitDescriptor, root string, onClose func()) (storage.KvUnit, error) {
	return &perRecordJSONUnit{descriptor: descriptor, dir: filepath.Join(root, descriptor.Name), onClose: onClose}, nil
}

// acceptedStamps are the version stamps this unit reads as its own.
func acceptedStamps(descriptor storage.KvUnitDescriptor) []int {
	return append([]int{descriptor.Version}, descriptor.CompatibleVersions...)
}

// loadPerRecordState reads every record document under the unit directory.
// A missing directory is the empty unit; a foreign document reads as absent.
func loadPerRecordState(descriptor storage.KvUnitDescriptor, dir string) (*unitState, error) {
	versions := acceptedStamps(descriptor)
	state := newState(descriptor)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	// Missing directory = empty unit; the legacy bootstrap below still runs
	// (the fresh-upgrade shape is exactly an absent new tree).
	hasNewState := false
	for _, entry := range entries {
		if entry.IsDir() {
			if records, ok := state.tables[entry.Name()]; ok {
				if err := loadTableRecords(records, versions, filepath.Join(dir, entry.Name())); err != nil {
					return nil, err
				}
				hasNewState = true
				continue
			}
		}
		if entry.Name() == "global.json" && descriptor.HasGlobal {
			if global, ok := readRecord(filepath.Join(dir, entry.Name()), versions); ok {
				if string(global) == "null" {
					global = nil
				}
				state.global = global
			}
			hasNewState = true
		}
	}
	if !hasNewState {
		if err := bootstrapLegacyUnit(descriptor, dir, state); err != nil {
			return nil, err
		}
	}
	return state, nil
}

// bootstrapLegacyUnit bootstraps an unmaterialized per-record tree from a
// legacy whole-unit file (`<root>/<name>.json`). A missing, foreign,
// malformed, or non-unit legacy file is left alone, and so is one whose
// stored unit version is outside the accepted set. Other read failures
// propagate.
func bootstrapLegacyUnit(descriptor storage.KvUnitDescriptor, dir string, state *unitState) error {
	legacyPath := filepath.Join(filepath.Dir(dir), descriptor.Name+".json")
	text, err := os.ReadFile(legacyPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	parsed, err := storage.ParseJSON(text)
	if err != nil {
		return nil // Malformed legacy file: not ours to interpret or delete.
	}
	document, ok := parsed.(*storage.Object)
	if !ok {
		return nil
	}
	unitValue, _ := document.Get("unit")
	unit, ok := unitValue.(*storage.Object)
	if !ok {
		return nil
	}
	if name, _ := unit.Get("name"); name != descriptor.Name {
		return nil
	}
	stampedValue, _ := unit.Get("version")
	stamped, ok := stampedValue.(float64)
	if !ok || !accepts(descriptor, stamped) {
		return nil
	}
	tablesValue, _ := document.Get("tables")
	var tableKeys []string
	var tableValue func(string) any
	switch tables := tablesValue.(type) {
	case *storage.Object:
		tableKeys = tables.Keys()
		tableValue = func(key string) any { v, _ := tables.Get(key); return v }
	case []any:
		// Object.entries of an array enumerates its indices; none is a
		// declared table name.
		return nil
	default:
		return nil
	}
	for _, table := range tableKeys {
		target, ok := state.tables[table]
		if !ok {
			continue
		}
		if tableValue(table) == nil {
			return errors.New("Cannot convert undefined or null to object")
		}
		recordObject, ok := tableValue(table).(*storage.Object)
		if !ok {
			// Object.entries of a primitive or array: arrays enumerate index
			// keys; primitives none.
			if items, isArray := tableValue(table).([]any); isArray {
				for index, item := range items {
					if err := bootstrapRecord(descriptor, dir, table, fmt.Sprint(index), item, target); err != nil {
						return err
					}
				}
			} else if s, isString := tableValue(table).(string); isString {
				for index, r := range []rune(s) {
					if err := bootstrapRecord(descriptor, dir, table, fmt.Sprint(index), string(r), target); err != nil {
						return err
					}
				}
			}
			continue
		}
		for _, key := range recordObject.Keys() {
			value, _ := recordObject.Get(key)
			if err := bootstrapRecord(descriptor, dir, table, key, value, target); err != nil {
				return err
			}
		}
	}
	return nil
}

func bootstrapRecord(descriptor storage.KvUnitDescriptor, dir, table, key string, value any, target *records) error {
	raw := json.RawMessage(storage.Stringify(value, ""))
	path := filepath.Join(dir, table, key+".json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := writeAtomic(path, serializeRecord(descriptor.Version, raw)); err != nil {
		return err
	}
	target.set(key, raw)
	return nil
}

// loadTableRecords reads one declared table's record documents.
func loadTableRecords(target *records, versions []int, dir string) error {
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, file := range files {
		name := file.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		key := strings.TrimSuffix(name, ".json")
		if !safeKeyRE.MatchString(key) {
			continue
		}
		if record, ok := readRecord(filepath.Join(dir, name), versions); ok {
			target.set(key, record)
		}
	}
	return nil
}

// readRecord reads one record document; a foreign (unreadable or stale) one
// reads as absent.
func readRecord(path string, versions []int) (json.RawMessage, bool) {
	text, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	return parseRecord(text, versions)
}

// perRecordJSONUnit is one opened `per-record`-layout unit. Stateless by
// design: the directory is the medium and the domain layer owns the live
// memory.
type perRecordJSONUnit struct {
	descriptor storage.KvUnitDescriptor
	dir        string
	onClose    func()

	// mu serializes medium operations; Close takes it to drain.
	mu       sync.Mutex
	closed   atomic.Bool
	unusable atomic.Pointer[storage.StorageError]
	closing  sync.Once
}

func (u *perRecordJSONUnit) assertOpen() error {
	if u.closed.Load() {
		return storage.NewStorageError(storage.CodeClosed, fmt.Sprintf("unit '%s' is closed", u.descriptor.Name), nil)
	}
	if unusable := u.unusable.Load(); unusable != nil {
		return unusable
	}
	return nil
}

// LoadAll re-reads the tree: the directory is the authoritative state.
func (u *perRecordJSONUnit) LoadAll() (storage.Snapshot, error) {
	if err := u.assertOpen(); err != nil {
		return storage.Snapshot{}, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	state, err := loadPerRecordState(u.descriptor, u.dir)
	if err != nil {
		return storage.Snapshot{}, err
	}
	snapshot := storage.Snapshot{Tables: map[string][]storage.Entry{}, Global: state.global}
	for table, records := range state.tables {
		snapshot.Tables[table] = records.entries()
	}
	return snapshot, nil
}

// PutRecord durably replaces one record: its own document, atomically.
func (u *perRecordJSONUnit) PutRecord(table, key string, value any) error {
	if err := u.assertOpen(); err != nil {
		return err
	}
	if err := assertSafeKey(u.descriptor.Name, key); err != nil {
		return err
	}
	dir, err := u.tableDir(table)
	if err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.writeDocument(filepath.Join(dir, key+".json"), value)
}

// DeleteRecord durably deletes one record. Idempotent.
func (u *perRecordJSONUnit) DeleteRecord(table, key string) error {
	return u.DeleteRecords(table, []string{key})
}

// DeleteRecords durably deletes many records as one batch: documents are
// renamed out of the readable set (`<key>.json.deleting`) first; only after
// the whole batch is staged and the directory synced are the staged copies
// unlinked. A failure while staging restores the documents it moved; when
// that restoration itself fails the unit is poisoned with `unknown-state`.
func (u *perRecordJSONUnit) DeleteRecords(table string, keys []string) error {
	if err := u.assertOpen(); err != nil {
		return err
	}
	dir, err := u.tableDir(table)
	if err != nil {
		return err
	}
	unique := []string{}
	for _, key := range keys {
		if !slices.Contains(unique, key) {
			unique = append(unique, key)
		}
	}
	for _, key := range unique {
		if err := assertSafeKey(u.descriptor.Name, key); err != nil {
			return err
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.removeDocuments(dir, unique)
}

type stagedDocument struct{ from, to string }

func (u *perRecordJSONUnit) removeDocuments(dir string, keys []string) error {
	var staged []stagedDocument
	stage := func() error {
		for _, key := range keys {
			from := filepath.Join(dir, key+".json")
			to := from + ".deleting"
			if err := renameFile(from, to); err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				return err
			}
			staged = append(staged, stagedDocument{from, to})
		}
		if len(staged) > 0 {
			return syncDirectory(dir)
		}
		return nil
	}
	if err := stage(); err != nil {
		var restoreFailures []error
		for _, document := range staged {
			if restoreErr := renameFile(document.to, document.from); restoreErr != nil {
				restoreFailures = append(restoreFailures, restoreErr)
			}
		}
		if len(staged) > 0 {
			if restoreErr := syncDirectory(dir); restoreErr != nil {
				restoreFailures = append(restoreFailures, restoreErr)
			}
		}
		if len(restoreFailures) == 0 {
			return err
		}
		unusable := storage.NewStorageError(storage.CodeUnknownState,
			fmt.Sprintf("unit '%s' could not restore a failed batch delete; its state is unknown", u.descriptor.Name),
			&aggregateError{message: "batch delete failed and restoration failed", errors: append([]error{err}, restoreFailures...)})
		u.unusable.Store(unusable)
		return unusable
	}
	// The renames already removed the batch from the readable set; unlinking
	// is cleanup, and a failed unlink leaves an unreadable file rather than
	// an entry.
	for _, document := range staged {
		_ = os.RemoveAll(document.to)
	}
	return nil
}

// aggregateError is DSH's AggregateError.
type aggregateError struct {
	message string
	errors  []error
}

func (e *aggregateError) Error() string   { return e.message }
func (e *aggregateError) Unwrap() []error { return e.errors }

// BackupRecord moves one record's document aside as
// `<key>.json.bak.<YYYYMMDDHHmm>` (local time). The moved file no longer
// ends in `.json`, so every later read ignores it.
func (u *perRecordJSONUnit) BackupRecord(table, key string) (string, error) {
	if err := u.assertOpen(); err != nil {
		return "", err
	}
	if err := assertSafeKey(u.descriptor.Name, key); err != nil {
		return "", err
	}
	dir, err := u.tableDir(table)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, key+".json")
	moved := path + ".bak." + time.Now().Format("200601021504")
	u.mu.Lock()
	defer u.mu.Unlock()
	if err := os.Rename(path, moved); err != nil {
		return "", err
	}
	return moved, nil
}

// SetGlobal durably replaces the global singleton. Only valid when declared.
func (u *perRecordJSONUnit) SetGlobal(value any) error {
	if err := u.assertOpen(); err != nil {
		return err
	}
	if !u.descriptor.HasGlobal {
		return fmt.Errorf("unit '%s' does not declare a global slot", u.descriptor.Name)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.writeDocument(filepath.Join(u.dir, "global.json"), value)
}

// Close drains in-flight writes and releases the unit. Idempotent.
func (u *perRecordJSONUnit) Close() error {
	u.closed.Store(true)
	u.mu.Lock()
	u.mu.Unlock() //nolint:staticcheck // drain barrier
	u.closing.Do(u.onClose)
	return nil
}

func (u *perRecordJSONUnit) tableDir(table string) (string, error) {
	if !slices.Contains(u.descriptor.Tables, table) {
		return "", fmt.Errorf("unit '%s' does not declare table '%s'", u.descriptor.Name, table)
	}
	return filepath.Join(u.dir, table), nil
}

func (u *perRecordJSONUnit) writeDocument(path string, value any) error {
	normalized, err := storage.Normalize(value)
	if err != nil {
		return err
	}
	text := serializeRecord(u.descriptor.Version, normalized)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeAtomic(path, text)
}

func assertSafeKey(unit, key string) error {
	if !safeKeyRE.MatchString(key) {
		return fmt.Errorf("unit '%s': per-record key '%s' is not path-safe (must match %s)", unit, key, safeKeySource)
	}
	return nil
}
