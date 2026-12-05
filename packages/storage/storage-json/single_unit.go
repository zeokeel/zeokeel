// Port of DSH packages/storage/storage-json/src/single-unit.ts.
//
// One opened JSON unit in `single` layout: the whole unit is one document at
// `<root>/<name>.json`. The in-memory state is authoritative; every write
// primitive mutates it and republishes the whole file atomically, including
// a batch delete, which changes several records but publishes once. Writes
// are NOT ordered here — write ordering belongs to the caller (the domain
// layer's write chain); a mutex only keeps concurrent Go calls memory-safe
// and lets Close drain the in-flight publish.

package storagejson

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/zeokeel/zeokeel/packages/storage/storage"
)

// openSingleUnit opens (loads or lazily creates) one `single`-layout unit
// under root.
func openSingleUnit(descriptor storage.KvUnitDescriptor, root string, onClose func()) (storage.KvUnit, error) {
	path := filepath.Join(root, descriptor.Name+".json")
	text, err := os.ReadFile(path)
	var state *unitState
	switch {
	case err == nil:
		if state, err = parse(text, descriptor); err != nil {
			return nil, err
		}
	case errors.Is(err, fs.ErrNotExist):
		// Missing file = empty unit; materialization defers to the first write.
		state = newState(descriptor)
	default:
		return nil, err
	}
	// Opening leaves the file untouched; the next atomic publish uses the
	// current stamp.
	state.version = descriptor.Version
	return &singleJSONUnit{descriptor: descriptor, path: path, state: state, onClose: onClose}, nil
}

type singleJSONUnit struct {
	descriptor storage.KvUnitDescriptor
	path       string
	onClose    func()

	// mu serializes state access and publishes; Close takes it to drain.
	mu      sync.Mutex
	state   *unitState
	closed  atomic.Bool
	closing sync.Once
}

func (u *singleJSONUnit) assertOpen() error {
	if u.closed.Load() {
		return storage.NewStorageError(storage.CodeClosed, fmt.Sprintf("unit '%s' is closed", u.descriptor.Name), nil)
	}
	return nil
}

func (u *singleJSONUnit) LoadAll() (storage.Snapshot, error) {
	if err := u.assertOpen(); err != nil {
		return storage.Snapshot{}, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	snapshot := storage.Snapshot{Tables: map[string][]storage.Entry{}, Global: u.state.global}
	for table, records := range u.state.tables {
		snapshot.Tables[table] = records.entries()
	}
	return snapshot, nil
}

func (u *singleJSONUnit) records(table string) (*records, error) {
	records, ok := u.state.tables[table]
	if !ok {
		return nil, fmt.Errorf("unit '%s' does not declare table '%s'", u.descriptor.Name, table)
	}
	return records, nil
}

func (u *singleJSONUnit) PutRecord(table, key string, value any) error {
	if err := u.assertOpen(); err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	records, err := u.records(table)
	if err != nil {
		return err
	}
	normalized, err := storage.Normalize(value)
	if err != nil {
		return err
	}
	// Roll back on a failed publish: memory is authoritative, so a rejected
	// write must not survive in memory (or ride along with the next publish).
	previous := records.clone()
	records.set(key, normalized)
	if err := u.publish(); err != nil {
		u.state.tables[table] = previous
		return err
	}
	return nil
}

func (u *singleJSONUnit) DeleteRecord(table, key string) error {
	return u.DeleteRecords(table, []string{key})
}

func (u *singleJSONUnit) DeleteRecords(table string, keys []string) error {
	if err := u.assertOpen(); err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	records, err := u.records(table)
	if err != nil {
		return err
	}
	previous := records.clone()
	removed := 0
	for _, key := range keys {
		if !records.has(key) {
			continue
		}
		records.delete(key)
		removed++
	}
	if removed == 0 {
		return nil
	}
	// One atomic publish applies the whole batch; a failed publish restores
	// every removed entry so memory and the medium stay together.
	if err := u.publish(); err != nil {
		u.state.tables[table] = previous
		return err
	}
	return nil
}

func (u *singleJSONUnit) SetGlobal(value any) error {
	if err := u.assertOpen(); err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.descriptor.HasGlobal {
		return fmt.Errorf("unit '%s' does not declare a global slot", u.descriptor.Name)
	}
	normalized, err := storage.Normalize(value)
	if err != nil {
		return err
	}
	if string(normalized) == "null" {
		normalized = nil
	}
	previous := u.state.global
	u.state.global = normalized
	if err := u.publish(); err != nil {
		u.state.global = previous
		return err
	}
	return nil
}

func (u *singleJSONUnit) Close() error {
	u.closed.Store(true)
	// Taking the lock drains the in-flight publish.
	u.mu.Lock()
	u.mu.Unlock() //nolint:staticcheck // drain barrier
	u.closing.Do(u.onClose)
	return nil
}

func (u *singleJSONUnit) publish() error {
	return writeAtomic(u.path, serialize(u.descriptor.Name, u.descriptor.Tables, u.state))
}
