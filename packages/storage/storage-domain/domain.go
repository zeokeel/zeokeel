// Port of DSH packages/storage/storage-domain/src/domain.ts.
//
// Runtime of one open domain: authoritative in-memory state, the single
// per-domain write chain, and change-event emission. Reads are synchronous
// from memory; every write queues on the chain, awaits backend durability
// FIRST, then mutates memory, then emits `domain/changed` — a rejected
// backend write leaves memory untouched unless the backend reports
// `unknown-state`, which quarantines the domain: reads and later writes fail
// until close.

package storagedomain

import (
	"errors"
	"fmt"
	"slices"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/storage/storage"
)

// Domain is one open domain (DSH DomainImpl behind the Domain interface).
type Domain struct {
	// Name is the domain name from the spec.
	Name string

	ctx      cordis.Context
	unit     storage.KvUnit
	onClosed func()

	tables      map[string]*KvTable
	globalValue any
	global      *DomainGlobal

	// mu guards the chain tail, flags, the global value and table records.
	mu        sync.RWMutex
	tail      chan struct{}
	disposing bool
	failure   *storage.StorageError
	closed    bool
	disposal  chan struct{}
	closeOnce sync.Once
}

// DomainGlobal is the handle on a domain's global singleton.
type DomainGlobal struct{ d *Domain }

// TableEntry is one `[key, record]` pair.
type TableEntry struct {
	Key   string
	Value any
}

// KvTable is the handle on one declared table. Records are plain immutable
// data: returned values are the stored values themselves and must not be
// mutated in place — replace via Put/Update.
type KvTable struct {
	d    *Domain
	name string
	keys []string
	recs map[string]any
}

func newDomain(ctx cordis.Context, spec DomainSpec, unit storage.KvUnit, records map[string][]TableEntry, globalValue any, onClosed func()) *Domain {
	tail := make(chan struct{})
	close(tail)
	d := &Domain{Name: spec.Name, ctx: ctx, unit: unit, onClosed: onClosed, tables: map[string]*KvTable{}, tail: tail}
	for _, tableSpec := range spec.Tables {
		table := &KvTable{d: d, name: tableSpec.Name, recs: map[string]any{}}
		for _, entry := range records[tableSpec.Name] {
			table.set(entry.Key, entry.Value)
		}
		d.tables[tableSpec.Name] = table
	}
	if spec.Global != nil {
		d.globalValue = globalValue
		d.global = &DomainGlobal{d}
	}
	return d
}

// Global returns the global singleton handle; a spec that declares no
// global is a caller bug and fails.
func (d *Domain) Global() (*DomainGlobal, error) {
	if d.global == nil {
		return nil, fmt.Errorf("domain '%s' declares no global", d.Name)
	}
	return d.global, nil
}

// Table resolves one declared table handle (stable across calls); an
// undeclared name is a caller bug and fails.
func (d *Domain) Table(name string) (*KvTable, error) {
	table, ok := d.tables[name]
	if !ok {
		return nil, fmt.Errorf("domain '%s' declares no table '%s'", d.Name, name)
	}
	return table, nil
}

// Close rejects new writes immediately, drains already-queued writes (their
// events still emit), releases the backend unit, then frees the domain name.
// Idempotent — repeated calls share one teardown.
func (d *Domain) Close() error {
	d.closeOnce.Do(func() {
		d.mu.Lock()
		d.disposing = true
		tail := d.tail
		d.disposal = make(chan struct{})
		d.mu.Unlock()
		go func() {
			<-tail
			_ = d.unit.Close()
			d.mu.Lock()
			d.closed = true
			d.mu.Unlock()
			d.onClosed()
			close(d.disposal)
		}()
	})
	<-d.disposal
	return nil
}

// emitChanged dispatches one post-durability change notification,
// containing observer failures: the write is already committed.
func (d *Domain) emitChanged(change DomainChanged) {
	defer func() {
		if recovered := recover(); recovered != nil {
			d.ctx.Logger().Warn(fmt.Sprintf("domain '%s': domain/changed listener failed: %v", d.Name, recovered), nil)
		}
	}()
	d.ctx.Emit(EventChanged, change)
}

func (d *Domain) closedError() error {
	return &DomainError{Code: CodeClosed, Message: fmt.Sprintf("domain '%s' is closed", d.Name)}
}

// enqueue runs job at its slot on the single write chain.
func (d *Domain) enqueue(job func() error) error {
	d.mu.Lock()
	if d.disposing {
		d.mu.Unlock()
		return d.closedError()
	}
	previous := d.tail
	done := make(chan struct{})
	d.tail = done
	d.mu.Unlock()
	defer close(done)
	<-previous
	// A poisoned unit makes in-memory state unverifiable: reject before the
	// job runs, including jobs queued before the failure surfaced.
	d.mu.RLock()
	failure := d.failure
	d.mu.RUnlock()
	if failure != nil {
		return failure
	}
	err := job()
	var storageErr *storage.StorageError
	if errors.As(err, &storageErr) && storageErr.Code == storage.CodeUnknownState {
		d.mu.Lock()
		d.failure = storageErr
		d.mu.Unlock()
	}
	return err
}

// assertReadable must be called with mu held (read or write).
func (d *Domain) assertReadable() error {
	// Close wins: the KvUnit contract reports `closed` after teardown.
	if d.closed {
		return d.closedError()
	}
	if d.failure != nil {
		return d.failure
	}
	return nil
}

// Get returns the current value, synchronously from memory. Before the
// first Set this is the spec's Initial.
func (g *DomainGlobal) Get() (any, error) {
	g.d.mu.RLock()
	defer g.d.mu.RUnlock()
	if err := g.d.assertReadable(); err != nil {
		return nil, err
	}
	return g.d.globalValue, nil
}

// Set replaces the value durably; the first Set materializes the global.
// The value is not re-checked against the schema here.
func (g *DomainGlobal) Set(value any) error {
	d := g.d
	return d.enqueue(func() error {
		if err := d.unit.SetGlobal(value); err != nil {
			return err
		}
		d.mu.Lock()
		d.globalValue = value
		d.mu.Unlock()
		d.emitChanged(DomainChanged{Domain: d.Name, Operation: OperationPut, Value: value})
		return nil
	})
}

func (t *KvTable) set(key string, value any) {
	if _, ok := t.recs[key]; !ok {
		t.keys = append(t.keys, key)
	}
	t.recs[key] = value
}

func (t *KvTable) remove(key string) {
	if _, ok := t.recs[key]; !ok {
		return
	}
	delete(t.recs, key)
	t.keys = slices.DeleteFunc(t.keys, func(k string) bool { return k == key })
}

// Get reads one record from memory; ok is false when absent.
func (t *KvTable) Get(key string) (value any, ok bool, err error) {
	t.d.mu.RLock()
	defer t.d.mu.RUnlock()
	if err := t.d.assertReadable(); err != nil {
		return nil, false, err
	}
	value, ok = t.recs[key]
	return value, ok, nil
}

// Entries returns a snapshot of the `[key, record]` pairs.
func (t *KvTable) Entries() ([]TableEntry, error) {
	t.d.mu.RLock()
	defer t.d.mu.RUnlock()
	if err := t.d.assertReadable(); err != nil {
		return nil, err
	}
	out := make([]TableEntry, len(t.keys))
	for i, key := range t.keys {
		out[i] = TableEntry{key, t.recs[key]}
	}
	return out, nil
}

// Keys returns a snapshot of the keys.
func (t *KvTable) Keys() ([]string, error) {
	t.d.mu.RLock()
	defer t.d.mu.RUnlock()
	if err := t.d.assertReadable(); err != nil {
		return nil, err
	}
	return append([]string{}, t.keys...), nil
}

// Size is the current record count.
func (t *KvTable) Size() (int, error) {
	t.d.mu.RLock()
	defer t.d.mu.RUnlock()
	if err := t.d.assertReadable(); err != nil {
		return 0, err
	}
	return len(t.keys), nil
}

func (t *KvTable) has(key string) bool {
	t.d.mu.RLock()
	defer t.d.mu.RUnlock()
	_, ok := t.recs[key]
	return ok
}

// Put inserts or overwrites one record durably (no partial merge).
func (t *KvTable) Put(key string, value any) error {
	return t.d.enqueue(func() error {
		if err := t.d.unit.PutRecord(t.name, key, value); err != nil {
			return err
		}
		t.d.mu.Lock()
		t.set(key, value)
		t.d.mu.Unlock()
		t.emitPut(key, value)
		return nil
	})
}

// Delete deletes one record durably; it reports whether the record existed
// (no write and no event when it was already absent).
func (t *KvTable) Delete(key string) (bool, error) {
	existed := false
	err := t.d.enqueue(func() error {
		// Existence is decided at this job's chain slot, not at call time.
		if !t.has(key) {
			return nil
		}
		if err := t.d.unit.DeleteRecord(t.name, key); err != nil {
			return err
		}
		t.d.mu.Lock()
		t.remove(key)
		t.d.mu.Unlock()
		t.emitDeleted(key)
		existed = true
		return nil
	})
	return existed, err
}

// DeleteMany deletes several records durably in one write slot and returns
// the number of keys that existed and were removed. Memory reaches the
// committed batch state before any `domain/changed` listener runs.
func (t *KvTable) DeleteMany(keys []string) (int, error) {
	count := 0
	err := t.d.enqueue(func() error {
		present := []string{}
		for _, key := range keys {
			if !slices.Contains(present, key) && t.has(key) {
				present = append(present, key)
			}
		}
		if len(present) == 0 {
			return nil
		}
		if err := t.d.unit.DeleteRecords(t.name, present); err != nil {
			return err
		}
		t.d.mu.Lock()
		for _, key := range present {
			t.remove(key)
		}
		t.d.mu.Unlock()
		for _, key := range present {
			t.emitDeleted(key)
		}
		count = len(present)
		return nil
	})
	return count, err
}

// Update is an atomic read-modify-write on the domain's write chain: fn sees
// the value current at its queue slot. A missing key fails with
// `missing-key`. It returns the stored next record.
func (t *KvTable) Update(key string, fn func(current any) any) (any, error) {
	return t.UpdateE(key, func(current any) (any, error) { return fn(current), nil })
}

// UpdateE is Update whose fn may fail (DSH: the update fn throws): an error
// aborts the slot without writing or emitting and is returned as is.
func (t *KvTable) UpdateE(key string, fn func(current any) (any, error)) (any, error) {
	var next any
	err := t.d.enqueue(func() error {
		t.d.mu.RLock()
		current, ok := t.recs[key]
		t.d.mu.RUnlock()
		if !ok {
			return &DomainError{Code: CodeMissingKey, Message: fmt.Sprintf("domain '%s' table '%s' has no record '%s' to update", t.d.Name, t.name, key)}
		}
		var err error
		if next, err = fn(current); err != nil {
			return err
		}
		if err := t.d.unit.PutRecord(t.name, key, next); err != nil {
			return err
		}
		t.d.mu.Lock()
		t.set(key, next)
		t.d.mu.Unlock()
		t.emitPut(key, next)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return next, nil
}

func (t *KvTable) emitPut(key string, value any) {
	t.d.emitChanged(DomainChanged{Domain: t.d.Name, Table: t.name, Key: key, Operation: OperationPut, Value: value})
}

func (t *KvTable) emitDeleted(key string) {
	t.d.emitChanged(DomainChanged{Domain: t.d.Name, Table: t.name, Key: key, Operation: OperationDeleted})
}

// Typed is a typed view of a table whose schema yields V values (Go-only
// convenience for DSH's spec-typed `KvTable<K, V>`).
type Typed[V any] struct{ *KvTable }

// TypedTable wraps a table handle.
func TypedTable[V any](table *KvTable) Typed[V] { return Typed[V]{table} }

// Get reads one typed record.
func (t Typed[V]) Get(key string) (V, bool, error) {
	var zero V
	value, ok, err := t.KvTable.Get(key)
	if err != nil || !ok {
		return zero, ok, err
	}
	typed, _ := value.(V)
	return typed, true, nil
}

// Put stores one typed record.
func (t Typed[V]) Put(key string, value V) error { return t.KvTable.Put(key, value) }

// Update runs a typed read-modify-write.
func (t Typed[V]) Update(key string, fn func(current V) V) (V, error) {
	next, err := t.KvTable.Update(key, func(current any) any {
		typed, _ := current.(V)
		return fn(typed)
	})
	typed, _ := next.(V)
	return typed, err
}
