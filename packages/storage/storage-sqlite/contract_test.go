// Port of DSH packages/storage/storage/tests/contract.ts (the shared KV
// backend conformance suite), run against the SQLite backend as DSH's
// tests/sqlite-backend.spec.ts does (copied from storage-json/contract_test.go: Go test helpers are package-local).

package storagesqlite

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/storage/storage"
)

var contractDescriptor = storage.KvUnitDescriptor{Name: "contract_unit", Version: 3, Tables: []string{"alpha", "beta"}, HasGlobal: true}

type harness struct {
	path    string
	backend *SqliteStorageBackend
}

// The contract's reopen() needs a surviving medium, so the harness binds a
// real file.
func newHarness(t *testing.T) *harness {
	path := filepath.Join(t.TempDir(), "storage.db")
	h := &harness{path: path, backend: NewSqliteStorageBackend(Config{Path: path})}
	t.Cleanup(func() { _ = h.backend.Close() })
	return h
}

func (h *harness) reopen() *SqliteStorageBackend {
	return NewSqliteStorageBackend(Config{Path: h.path})
}

// dump renders a snapshot as compact JS JSON `{"tables":{...},"global":...}`.
func dump(snapshot storage.Snapshot, tables []string) string {
	tableObject := storage.NewObject()
	for _, table := range tables {
		records := storage.NewObject()
		for _, entry := range snapshot.Tables[table] {
			records.Set(entry.Key, entry.Value)
		}
		tableObject.Set(table, records)
	}
	document := storage.NewObject()
	document.Set("tables", tableObject)
	if snapshot.Global == nil {
		document.Set("global", nil)
	} else {
		document.Set("global", snapshot.Global)
	}
	return storage.Stringify(document, "")
}

func tableDump(t *testing.T, unit storage.KvUnit, table string) string {
	t.Helper()
	snapshot, err := unit.LoadAll()
	if err != nil {
		t.Fatal(err)
	}
	records := storage.NewObject()
	for _, entry := range snapshot.Tables[table] {
		records.Set(entry.Key, entry.Value)
	}
	return storage.Stringify(records, "")
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func raw(s string) json.RawMessage { return json.RawMessage(s) }

func expectCode(t *testing.T, err error, code storage.StorageErrorCode) {
	t.Helper()
	if !storage.IsCode(err, code) {
		t.Fatalf("expected %s, got %v", code, err)
	}
}

func open(t *testing.T, b *SqliteStorageBackend, d storage.KvUnitDescriptor) storage.KvUnit {
	t.Helper()
	return must[storage.KvUnit](t)(b.KV().Open(d))
}

func with(d storage.KvUnitDescriptor, version int, compat ...int) storage.KvUnitDescriptor {
	d.Version = version
	d.CompatibleVersions = compat
	return d
}

type throwing struct{}

func (throwing) MarshalJSON() ([]byte, error) { return nil, errors.New("serialization failed") }

func TestContractOpensMissingUnitEmpty(t *testing.T) {
	h := newHarness(t)
	unit := open(t, h.backend, contractDescriptor)
	snapshot := must[storage.Snapshot](t)(unit.LoadAll())
	if got := dump(snapshot, contractDescriptor.Tables); got != `{"tables":{"alpha":{},"beta":{}},"global":null}` {
		t.Fatal(got)
	}
	ok(t, h.backend.Close())
}

func TestContractRoundTripAcrossReopen(t *testing.T) {
	h := newHarness(t)
	unit := open(t, h.backend, contractDescriptor)
	ok(t, unit.PutRecord("alpha", "k1", map[string]any{"n": 1}))
	ok(t, unit.PutRecord("alpha", "k2", raw(`{"n":2}`)))
	ok(t, unit.PutRecord("beta", "weird key / with:stuff", map[string]any{"ok": true}))
	ok(t, unit.SetGlobal(map[string]any{"counter": 7}))
	ok(t, h.backend.Close())

	reopened := h.reopen()
	snapshot := must[storage.Snapshot](t)(open(t, reopened, contractDescriptor).LoadAll())
	if got := dump(snapshot, contractDescriptor.Tables); got != `{"tables":{"alpha":{"k1":{"n":1},"k2":{"n":2}},"beta":{"weird key / with:stuff":{"ok":true}}},"global":{"counter":7}}` {
		t.Fatal(got)
	}
	ok(t, reopened.Close())
}

func TestContractOverwriteAndIdempotentDelete(t *testing.T) {
	h := newHarness(t)
	unit := open(t, h.backend, contractDescriptor)
	ok(t, unit.PutRecord("alpha", "k", raw(`{"v":"old"}`)))
	ok(t, unit.PutRecord("alpha", "k", raw(`{"v":"new"}`)))
	ok(t, unit.DeleteRecord("alpha", "k"))
	ok(t, unit.DeleteRecord("alpha", "k"))
	ok(t, unit.DeleteRecord("alpha", "never-existed"))
	if got := tableDump(t, unit, "alpha"); got != `{}` {
		t.Fatal(got)
	}
	ok(t, h.backend.Close())
}

func TestContractDeleteRecordsBatch(t *testing.T) {
	h := newHarness(t)
	unit := open(t, h.backend, contractDescriptor)
	for i, k := range []string{"k1", "k2", "k3"} {
		ok(t, unit.PutRecord("alpha", k, map[string]any{"n": i + 1}))
	}
	ok(t, unit.PutRecord("beta", "b1", map[string]any{"n": 4}))
	ok(t, unit.DeleteRecords("alpha", []string{"k1", "k3", "missing", "k1"}))
	ok(t, unit.DeleteRecords("alpha", nil))
	want := `{"tables":{"alpha":{"k2":{"n":2}},"beta":{"b1":{"n":4}}},"global":null}`
	if got := dump(must[storage.Snapshot](t)(unit.LoadAll()), contractDescriptor.Tables); got != want {
		t.Fatal(got)
	}
	ok(t, h.backend.Close())
	reopened := h.reopen()
	if got := dump(must[storage.Snapshot](t)(open(t, reopened, contractDescriptor).LoadAll()), contractDescriptor.Tables); got != want {
		t.Fatal(got)
	}
	ok(t, reopened.Close())
}

func TestContractRejectsForeignVersion(t *testing.T) {
	for _, version := range []int{2, 4} {
		h := newHarness(t)
		ok(t, open(t, h.backend, contractDescriptor).PutRecord("alpha", "k", raw(`{"v":1}`)))
		ok(t, h.backend.Close())
		reopened := h.reopen()
		_, err := reopened.KV().Open(with(contractDescriptor, version))
		expectCode(t, err, storage.CodeVersionMismatch)
		if got := tableDump(t, open(t, reopened, contractDescriptor), "alpha"); got != `{"k":{"v":1}}` {
			t.Fatal(got)
		}
		ok(t, reopened.Close())
	}
}

func TestContractReadsAcceptedOlderVersion(t *testing.T) {
	h := newHarness(t)
	original := open(t, h.backend, contractDescriptor)
	ok(t, original.PutRecord("alpha", "k", raw(`{"v":1}`)))
	ok(t, original.SetGlobal(raw(`{"counter":1}`)))
	ok(t, h.backend.Close())
	reader := h.reopen()
	snapshot := must[storage.Snapshot](t)(open(t, reader, with(contractDescriptor, 4, 3)).LoadAll())
	if got := dump(snapshot, contractDescriptor.Tables); got != `{"tables":{"alpha":{"k":{"v":1}},"beta":{}},"global":{"counter":1}}` {
		t.Fatal(got)
	}
	ok(t, reader.Close())
	unchanged := h.reopen()
	if got := tableDump(t, open(t, unchanged, contractDescriptor), "alpha"); got != `{"k":{"v":1}}` {
		t.Fatal(got)
	}
	ok(t, unchanged.Close())
}

func TestContractNoOpKeepsOlderStamp(t *testing.T) {
	for _, operation := range []string{"deleteRecord", "deleteRecords", "emptyBatch"} {
		h := newHarness(t)
		ok(t, open(t, h.backend, contractDescriptor).PutRecord("alpha", "saved", raw(`{"v":1}`)))
		ok(t, h.backend.Close())
		writer := h.reopen()
		unit := open(t, writer, with(contractDescriptor, 4, 3))
		switch operation {
		case "deleteRecord":
			ok(t, unit.DeleteRecord("alpha", "missing"))
		case "emptyBatch":
			ok(t, unit.DeleteRecords("alpha", []string{}))
		default:
			ok(t, unit.DeleteRecords("alpha", []string{"missing", "missing"}))
		}
		ok(t, writer.Close())
		unchanged := h.reopen()
		if got := tableDump(t, open(t, unchanged, contractDescriptor), "alpha"); got != `{"saved":{"v":1}}` {
			t.Fatal(operation, got)
		}
		ok(t, unchanged.Close())
	}
}

func TestContractSerializationFailureRestores(t *testing.T) {
	h := newHarness(t)
	ok(t, open(t, h.backend, contractDescriptor).PutRecord("alpha", "saved", raw(`{"v":1}`)))
	ok(t, h.backend.Close())
	current := with(contractDescriptor, 4, 3)
	writer := h.reopen()
	unit := open(t, writer, current)
	if err := unit.PutRecord("alpha", "broken", throwing{}); err == nil || !strings.Contains(err.Error(), "serialization failed") {
		t.Fatal(err)
	}
	if got := tableDump(t, unit, "alpha"); got != `{"saved":{"v":1}}` {
		t.Fatal(got)
	}
	ok(t, unit.PutRecord("alpha", "retry", raw(`{"v":2}`)))
	ok(t, writer.Close())
	restarted := h.reopen()
	if got := tableDump(t, open(t, restarted, current), "alpha"); got != `{"saved":{"v":1},"retry":{"v":2}}` {
		t.Fatal(got)
	}
	ok(t, restarted.Close())
}

func TestContractWritesCommitCurrentStamp(t *testing.T) {
	for _, operation := range []string{"putRecord", "deleteRecord", "deleteRecords", "setGlobal"} {
		h := newHarness(t)
		original := open(t, h.backend, contractDescriptor)
		ok(t, original.PutRecord("alpha", "k", raw(`{"v":1}`)))
		ok(t, original.PutRecord("beta", "untouched", raw(`{"saved":true}`)))
		ok(t, original.SetGlobal(raw(`{"counter":1}`)))
		other := contractDescriptor
		other.Name = "other_unit"
		ok(t, open(t, h.backend, other).PutRecord("alpha", "saved", raw(`{"v":1}`)))
		ok(t, h.backend.Close())

		current := with(contractDescriptor, 4, 3)
		writer := h.reopen()
		unit := open(t, writer, current)
		if err := unit.PutRecord("alpha", "k", throwing{}); err == nil {
			t.Fatal("expected serialization failure")
		}
		ok(t, writer.Close())
		afterFailure := h.reopen()
		if got := tableDump(t, open(t, afterFailure, contractDescriptor), "alpha"); got != `{"k":{"v":1}}` {
			t.Fatal(got)
		}
		ok(t, afterFailure.Close())

		retry := h.reopen()
		writable := open(t, retry, current)
		ok(t, writable.DeleteRecord("alpha", "missing"))
		ok(t, writable.DeleteRecords("alpha", nil))
		switch operation {
		case "putRecord":
			ok(t, writable.PutRecord("alpha", "k", raw(`{"v":2}`)))
		case "deleteRecord":
			ok(t, writable.DeleteRecord("alpha", "k"))
		case "deleteRecords":
			ok(t, writable.DeleteRecords("alpha", []string{"k", "missing", "k"}))
		default:
			ok(t, writable.SetGlobal(raw(`{"counter":2}`)))
		}
		ok(t, retry.Close())

		restarted := h.reopen()
		_, err := restarted.KV().Open(contractDescriptor)
		expectCode(t, err, storage.CodeVersionMismatch)
		saved := must[storage.Snapshot](t)(open(t, restarted, current).LoadAll())
		alpha := `{"k":{"v":1}}`
		global := `{"counter":1}`
		switch operation {
		case "putRecord":
			alpha = `{"k":{"v":2}}`
		case "deleteRecord", "deleteRecords":
			alpha = `{}`
		default:
			global = `{"counter":2}`
		}
		if got := dump(saved, contractDescriptor.Tables); got != `{"tables":{"alpha":`+alpha+`,"beta":{"untouched":{"saved":true}}},"global":`+global+`}` {
			t.Fatal(operation, got)
		}
		if got := tableDump(t, open(t, restarted, other), "alpha"); got != `{"saved":{"v":1}}` {
			t.Fatal(got)
		}
		ok(t, restarted.Close())
	}
}

func TestContractHistoricalValues(t *testing.T) {
	for _, writeV2 := range []bool{false, true} {
		h := newHarness(t)
		v1 := with(contractDescriptor, 1)
		v2 := with(contractDescriptor, 2, 1)
		v3 := with(contractDescriptor, 3, 1)
		if writeV2 {
			v3 = with(contractDescriptor, 3, 2)
		}
		original := open(t, h.backend, v1)
		ok(t, original.PutRecord("alpha", "untouched", raw(`{"label":"Keep"}`)))
		ok(t, original.PutRecord("alpha", "edited", raw(`{"label":"Edit"}`)))
		ok(t, h.backend.Close())
		if writeV2 {
			second := h.reopen()
			ok(t, open(t, second, v2).PutRecord("alpha", "edited", raw(`{"title":"Edit"}`)))
			ok(t, second.Close())
		}
		third := h.reopen()
		latest := open(t, third, v3)
		want := `{"untouched":{"label":"Keep"},"edited":{"label":"Edit"}}`
		if writeV2 {
			want = `{"untouched":{"label":"Keep"},"edited":{"title":"Edit"}}`
		}
		if got := tableDump(t, latest, "alpha"); got != want {
			t.Fatal(got)
		}
		ok(t, latest.PutRecord("alpha", "edited", raw(`{"title":"Edit","addedInV3":true}`)))
		ok(t, third.Close())
		restarted := h.reopen()
		_, err := restarted.KV().Open(v2)
		expectCode(t, err, storage.CodeVersionMismatch)
		if got := tableDump(t, open(t, restarted, v3), "alpha"); got != `{"untouched":{"label":"Keep"},"edited":{"title":"Edit","addedInV3":true}}` {
			t.Fatal(got)
		}
		ok(t, restarted.Close())
	}
}

func TestContractClosedUnit(t *testing.T) {
	h := newHarness(t)
	unit := open(t, h.backend, contractDescriptor)
	ok(t, unit.Close())
	ok(t, unit.Close())
	expectCode(t, unit.PutRecord("alpha", "k", raw(`{}`)), storage.CodeClosed)
	_, err := unit.LoadAll()
	expectCode(t, err, storage.CodeClosed)
	expectCode(t, unit.DeleteRecords("alpha", []string{"k"}), storage.CodeClosed)
	ok(t, h.backend.Close())
	ok(t, h.backend.Close())
}
