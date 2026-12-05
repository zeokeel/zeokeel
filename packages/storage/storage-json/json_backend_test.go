// Port of DSH packages/storage/storage-json/tests/json-backend.spec.ts
// (selected json-backend specifics and per-record layout cases) and of the
// unknown-state case of tests/per-record-batch.spec.ts, plus DSH↔Go
// byte-compatibility fixtures (testdata/dsh, generated with JSON.stringify
// exactly as DSH format.ts serializes).

package storagejson

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/winsafe"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
)

var shapeDescriptor = storage.KvUnitDescriptor{Name: "shape", Version: 1, Tables: []string{"t"}, HasGlobal: true}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeText(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPublishesPrettyPrintedFile(t *testing.T) {
	root := t.TempDir()
	backend := NewJSONStorageBackend(root)
	unit := open(t, backend, shapeDescriptor)
	if _, err := os.Stat(filepath.Join(root, "shape.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("materialized before first write")
	}
	ok(t, unit.PutRecord("t", "k", map[string]any{"hello": "world"}))
	want := "{\n  \"unit\": {\n    \"name\": \"shape\",\n    \"version\": 1\n  },\n  \"global\": null,\n  \"tables\": {\n    \"t\": {\n      \"k\": {\n        \"hello\": \"world\"\n      }\n    }\n  }\n}\n"
	if got := readText(t, filepath.Join(root, "shape.json")); got != want {
		t.Fatalf("%q", got)
	}
	info, err := os.Stat(filepath.Join(root, "shape.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v %v", info.Mode(), err)
	}
	ok(t, backend.Close())
}

func TestRejectsMalformedMedia(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "shape.json")
	backend := NewJSONStorageBackend(root)
	cases := []struct {
		text string
		code storage.StorageErrorCode
	}{
		{"not json at all", storage.CodeMalformedMedium},
		{`{"unit":{"name":"other","version":1},"global":null,"tables":{}}`, storage.CodeMalformedMedium},
		{`{"unit":{"name":"shape","version":1},"global":null,"tables":{"t":["not","an","object"]}}`, storage.CodeMalformedMedium},
		{`{"unit":{"name":"shape","version":9},"global":null,"tables":{}}`, storage.CodeVersionMismatch},
		{`{"unit":{"name":"shape","version":1},"global":null}`, storage.CodeMalformedMedium},
		{`"just a string"`, storage.CodeMalformedMedium},
		{`[{"t":{"k":1}}]`, storage.CodeMalformedMedium},
		{`{"unit":{"name":"shape","version":1},"global":null,"tables":[{"t":{"k":{"hello":"world"}}}]}`, storage.CodeMalformedMedium},
	}
	for _, c := range cases {
		writeText(t, path, c.text)
		_, err := backend.KV().Open(shapeDescriptor)
		expectCode(t, err, c.code)
	}
	_, err := backend.KV().Open(shapeDescriptor)
	if err == nil || err.Error() != "unit 'shape': tables is not an object" {
		t.Fatal(err)
	}
	ok(t, backend.Close())
}

func TestDoubleOpenAndNames(t *testing.T) {
	backend := NewJSONStorageBackend(t.TempDir())
	open(t, backend, shapeDescriptor)
	if _, err := backend.KV().Open(shapeDescriptor); err == nil || !strings.Contains(err.Error(), "already open") {
		t.Fatal(err)
	}
	bad := shapeDescriptor
	bad.Name = "Bad-Name"
	_, err := backend.KV().Open(bad)
	expectCode(t, err, storage.CodeMalformedMedium)
	bad = shapeDescriptor
	bad.Name = "other"
	bad.Tables = []string{"ok", "not ok"}
	_, err = backend.KV().Open(bad)
	expectCode(t, err, storage.CodeMalformedMedium)
	ok(t, backend.Close())
	_, err = backend.KV().Open(shapeDescriptor)
	expectCode(t, err, storage.CodeClosed)
}

func TestRollsBackMemoryWhenPublishFails(t *testing.T) {
	root := t.TempDir()
	backend := NewJSONStorageBackend(root)
	original := open(t, backend, shapeDescriptor)
	ok(t, original.PutRecord("t", "k", raw(`{"v":"committed"}`)))
	ok(t, original.PutRecord("t", "kept", raw(`{"v":"also committed"}`)))
	ok(t, original.SetGlobal(raw(`{"g":"committed"}`)))
	ok(t, original.Close())
	unit := open(t, backend, with(shapeDescriptor, 2, 1))
	path := filepath.Join(root, "shape.json")
	backup := filepath.Join(root, "shape.committed.json")
	ok(t, os.Rename(path, backup))
	ok(t, os.Mkdir(path, 0o700))
	writeText(t, filepath.Join(path, "occupied"), "")
	for _, err := range []error{
		unit.PutRecord("t", "k", raw(`{"v":"rejected"}`)),
		unit.PutRecord("t", "k2", raw(`{"v":"also rejected"}`)),
		unit.DeleteRecord("t", "k"),
		unit.DeleteRecords("t", []string{"k", "kept", "missing", "k"}),
		unit.SetGlobal(raw(`{"g":"rejected"}`)),
	} {
		if err == nil {
			t.Fatal("expected publish failure")
		}
	}
	ok(t, os.RemoveAll(path))
	ok(t, os.Rename(backup, path))
	snapshot := must[storage.Snapshot](t)(unit.LoadAll())
	if got := dump(snapshot, []string{"t"}); got != `{"tables":{"t":{"k":{"v":"committed"},"kept":{"v":"also committed"}}},"global":{"g":"committed"}}` {
		t.Fatal(got)
	}
	ok(t, unit.PutRecord("t", "k3", raw(`{"v":"later"}`)))
	text := readText(t, path)
	if strings.Contains(text, "rejected") || !strings.Contains(text, "\"version\": 2") {
		t.Fatal(text)
	}
	entries, _ := os.ReadDir(root)
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatal("temp file left behind", entry.Name())
		}
	}
	ok(t, backend.Close())
}

func TestCallerErrors(t *testing.T) {
	backend := NewJSONStorageBackend(t.TempDir())
	unit := open(t, backend, storage.KvUnitDescriptor{Name: "shape", Version: 1, Tables: []string{"t"}})
	if err := unit.PutRecord("undeclared", "k", raw(`{}`)); err == nil || !strings.Contains(err.Error(), "does not declare table") {
		t.Fatal(err)
	}
	if err := unit.SetGlobal(raw(`{}`)); err == nil || !strings.Contains(err.Error(), "does not declare a global slot") {
		t.Fatal(err)
	}
	ok(t, backend.Close())
}

func TestOpensFileMissingDeclaredTable(t *testing.T) {
	root := t.TempDir()
	writeText(t, filepath.Join(root, "contract_unit.json"), `{"unit":{"name":"contract_unit","version":3},"global":null,"tables":{"alpha":{"k":1}}}`)
	backend := NewJSONStorageBackend(root)
	if got := dump(must[storage.Snapshot](t)(open(t, backend, contractDescriptor).LoadAll()), contractDescriptor.Tables); got != `{"tables":{"alpha":{"k":1},"beta":{}},"global":null}` {
		t.Fatal(got)
	}
	ok(t, backend.Close())
}

func TestPropagatesNonENOENTReadFailures(t *testing.T) {
	root := t.TempDir()
	ok(t, os.Mkdir(filepath.Join(root, "shape.json"), 0o700))
	backend := NewJSONStorageBackend(root)
	if _, err := backend.KV().Open(shapeDescriptor); err == nil || storage.IsCode(err, storage.CodeMalformedMedium) {
		t.Fatal(err)
	}
	ok(t, backend.Close())
}

func TestRegistersOnHubAndClosesOnDispose(t *testing.T) {
	root := t.TempDir()
	ctx := cordis.Root()
	defer func() { _ = ctx.DisposeAll() }()
	if _, err := ctx.Plugin(storage.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	fiber, err := ctx.Plugin(Plugin{}, map[string]any{"root": root})
	if err != nil {
		t.Fatal(err)
	}
	hub, _ := ctx.Get(storage.Key)
	backend, err := hub.Backend.Get("json")
	if err != nil {
		t.Fatal(err)
	}
	if provided, okp := ctx.Get(storage.BackendServiceKey("json")); !okp || provided != backend {
		t.Fatal("lifecycle service")
	}
	unit := must[storage.KvUnit](t)(backend.KV().Open(shapeDescriptor))
	ok(t, unit.PutRecord("t", "k", raw(`{"v":1}`)))
	ok(t, fiber.Dispose())
	if _, err := hub.Backend.Get("json"); !storage.IsCode(err, storage.CodeBackendNotFound) {
		t.Fatal(err)
	}
	if _, okp := ctx.Get(storage.BackendServiceKey("json")); okp {
		t.Fatal("service still provided")
	}
	expectCode(t, unit.PutRecord("t", "x", raw(`{}`)), storage.CodeClosed)
	bad, err := ctx.Plugin(Plugin{}, map[string]any{})
	if err == nil && bad.Error() == nil && bad.IsActive() {
		t.Fatal("root is required")
	}
}

var perRecordDescriptor = storage.KvUnitDescriptor{Name: "recs", Version: 2, Layout: storage.LayoutPerRecord, Tables: []string{"t"}, HasGlobal: true}

func recordPath(root, key string) string { return filepath.Join(root, "recs", "t", key+".json") }

func TestPerRecordDocuments(t *testing.T) {
	root := t.TempDir()
	backend := NewJSONStorageBackend(root)
	unit := open(t, backend, perRecordDescriptor)
	if got := dump(must[storage.Snapshot](t)(unit.LoadAll()), []string{"t"}); got != `{"tables":{"t":{}},"global":null}` {
		t.Fatal(got)
	}
	ok(t, unit.PutRecord("t", "k1", raw(`{"v":1}`)))
	ok(t, unit.PutRecord("t", "k2", raw(`{"v":2}`)))
	ok(t, unit.SetGlobal("G"))
	if got := readText(t, recordPath(root, "k1")); got != "{\n  \"version\": 2,\n  \"record\": {\n    \"v\": 1\n  }\n}\n" {
		t.Fatalf("%q", got)
	}
	if got := readText(t, filepath.Join(root, "recs", "global.json")); got != "{\n  \"version\": 2,\n  \"record\": \"G\"\n}\n" {
		t.Fatalf("%q", got)
	}
	ok(t, unit.DeleteRecords("t", []string{"k1", "missing", "k1"}))
	names := []string{}
	entries, _ := os.ReadDir(filepath.Join(root, "recs", "t"))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if strings.Join(names, ",") != "k2.json" {
		t.Fatal(names)
	}
	if err := unit.PutRecord("t", "a/b", raw(`{}`)); err == nil || !strings.Contains(err.Error(), "not path-safe") {
		t.Fatal(err)
	}
	if err := unit.DeleteRecords("t", []string{"ok", "a/b"}); err == nil || !strings.Contains(err.Error(), "not path-safe") {
		t.Fatal(err)
	}
	ok(t, unit.Close())
	expectCode(t, unit.SetGlobal("x"), storage.CodeClosed)
	ok(t, backend.Close())
}

func TestPerRecordDiscardsForeignDocuments(t *testing.T) {
	root := t.TempDir()
	backend := NewJSONStorageBackend(root)
	unit := open(t, backend, perRecordDescriptor)
	ok(t, unit.PutRecord("t", "good", raw(`{"v":1}`)))
	ok(t, unit.Close())
	writeText(t, recordPath(root, "stale"), `{"version":1,"record":{"v":0}}`)
	writeText(t, recordPath(root, "broken"), `{oops`)
	writeText(t, recordPath(root, "scalar"), `5`)
	writeText(t, recordPath(root, "unsafe%2Fkey"), `{"version":2,"record":{"v":0}}`)
	writeText(t, filepath.Join(root, "recs", "t", "not-json.txt"), "ignored")
	writeText(t, filepath.Join(root, "recs", "global.json"), `{"version":1,"record":"old"}`)
	ok(t, os.MkdirAll(filepath.Join(root, "recs", "stray-dir"), 0o700))
	ok(t, os.MkdirAll(filepath.Join(root, "recs", "t", "locked.json"), 0o700))
	unit2 := open(t, backend, perRecordDescriptor)
	if got := dump(must[storage.Snapshot](t)(unit2.LoadAll()), []string{"t"}); got != `{"tables":{"t":{"good":{"v":1}}},"global":null}` {
		t.Fatal(got)
	}
	ok(t, backend.Close())
}

func TestPerRecordLegacyBootstrap(t *testing.T) {
	root := t.TempDir()
	legacy := `{"unit":{"name":"recs","version":2},"global":null,"tables":{"t":{"old1":{"v":1},"old2":{"v":2}},"undeclared":{"k":{"v":0}}}}`
	writeText(t, filepath.Join(root, "recs.json"), legacy)
	backend := NewJSONStorageBackend(root)
	unit := open(t, backend, perRecordDescriptor)
	want := `{"tables":{"t":{"old1":{"v":1},"old2":{"v":2}}},"global":null}`
	if got := dump(must[storage.Snapshot](t)(unit.LoadAll()), []string{"t"}); got != want {
		t.Fatal(got)
	}
	if readText(t, filepath.Join(root, "recs.json")) != legacy {
		t.Fatal("legacy file changed")
	}
	ok(t, unit.Close())

	// An unaccepted legacy version is left alone…
	root2 := t.TempDir()
	writeText(t, filepath.Join(root2, "recs.json"), `{"unit":{"name":"recs","version":3},"global":null,"tables":{"t":{"old":{"v":1}}}}`)
	backend2 := NewJSONStorageBackend(root2)
	if got := dump(must[storage.Snapshot](t)(open(t, backend2, perRecordDescriptor).LoadAll()), []string{"t"}); got != `{"tables":{"t":{}},"global":null}` {
		t.Fatal(got)
	}
	ok(t, backend2.Close())
	// …until declared compatible; migrated documents get the current stamp.
	backend3 := NewJSONStorageBackend(root2)
	unit3 := open(t, backend3, with(perRecordDescriptor, 4, 3))
	if got := dump(must[storage.Snapshot](t)(unit3.LoadAll()), []string{"t"}); got != `{"tables":{"t":{"old":{"v":1}}},"global":null}` {
		t.Fatal(got)
	}
	if got := readText(t, recordPath(root2, "old")); got != "{\n  \"version\": 4,\n  \"record\": {\n    \"v\": 1\n  }\n}\n" {
		t.Fatalf("%q", got)
	}
	ok(t, backend3.Close())
}

func TestPerRecordBackupRecord(t *testing.T) {
	root := t.TempDir()
	backend := NewJSONStorageBackend(root)
	unit := open(t, backend, perRecordDescriptor)
	ok(t, unit.PutRecord("t", "k", raw(`{"v":1}`)))
	moved, err := unit.(storage.RecordBackuper).BackupRecord("t", "k")
	ok(t, err)
	if !regexp.MustCompile(`k\.json\.bak\.\d{12}$`).MatchString(moved) {
		t.Fatal(moved)
	}
	if got := dump(must[storage.Snapshot](t)(unit.LoadAll()), []string{"t"}); got != `{"tables":{"t":{}},"global":null}` {
		t.Fatal(got)
	}
	ok(t, unit.Close())
	_, err = unit.(storage.RecordBackuper).BackupRecord("t", "k")
	expectCode(t, err, storage.CodeClosed)
	ok(t, backend.Close())
}

func TestPerRecordUnknownStateWhenRestoreFails(t *testing.T) {
	root := t.TempDir()
	backend := NewJSONStorageBackend(root)
	unit := open(t, backend, perRecordDescriptor)
	ok(t, unit.PutRecord("t", "k1", raw(`{"v":1}`)))
	ok(t, unit.PutRecord("t", "k2", raw(`{"v":2}`)))
	defer func() { renameFile = os.Rename }()
	calls := 0
	renameFile = func(from, to string) error {
		calls++
		if calls == 1 {
			return os.Rename(from, to)
		}
		return errors.New("rename failed")
	}
	err := unit.DeleteRecords("t", []string{"k1", "k2"})
	expectCode(t, err, storage.CodeUnknownState)
	renameFile = os.Rename
	_, err = unit.LoadAll()
	expectCode(t, err, storage.CodeUnknownState)
	ok(t, unit.Close())
	_, err = unit.LoadAll()
	expectCode(t, err, storage.CodeClosed)
	ok(t, backend.Close())

	// A failed staging whose restore works leaves the batch unapplied.
	root2 := t.TempDir()
	backend2 := NewJSONStorageBackend(root2)
	unit2 := open(t, backend2, perRecordDescriptor)
	ok(t, unit2.PutRecord("t", "k1", raw(`{"v":1}`)))
	ok(t, unit2.PutRecord("t", "k2", raw(`{"v":2}`)))
	ok(t, os.MkdirAll(recordPath(root2, "k2")+".deleting/occupied", 0o700))
	if err := unit2.DeleteRecords("t", []string{"k1", "k2"}); err == nil || storage.IsCode(err, storage.CodeUnknownState) {
		t.Fatal(err)
	}
	if got := dump(must[storage.Snapshot](t)(unit2.LoadAll()), []string{"t"}); got != `{"tables":{"t":{"k1":{"v":1},"k2":{"v":2}}},"global":null}` {
		t.Fatal(got)
	}
	ok(t, backend2.Close())
}

// --- DSH ↔ Go byte compatibility ---

func copyTree(t *testing.T, from, to string) {
	t.Helper()
	ok(t, filepath.WalkDir(from, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, path)
		// Committed names are Windows-safe escapes of DSH's (internal/winsafe).
		rel = filepath.FromSlash(winsafe.DecodeRel(rel))
		if entry.IsDir() {
			return os.MkdirAll(filepath.Join(to, rel), 0o700)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(to, rel), data, 0o600)
	}))
}

var sampleDescriptor = storage.KvUnitDescriptor{Name: "sample", Version: 2, Tables: []string{"items", "meta"}, HasGlobal: true}

// The sample's record insertion order (DSH Map order before Object.fromEntries).
func writeSample(t *testing.T, unit storage.KvUnit) {
	ok(t, unit.PutRecord("items", "b", raw(`{"label":"Bee <tag> & \"quote\"","count":2,"tags":[],"nested":{}}`)))
	ok(t, unit.PutRecord("items", "a", struct {
		Label string  `json:"label"`
		Count float64 `json:"count"`
		Ratio float64 `json:"ratio"`
		Big   float64 `json:"big"`
		Small float64 `json:"small"`
		Int   int64   `json:"int"`
	}{"line\nsep para  tab\t ctl\u0001 emoji 🙂 中文", 0, 0.1, 1e21, 1.5e-7, 123456789012}))
	ok(t, unit.PutRecord("items", "10", raw(`{"z":1,"a":2,"5":"five","1":"one"}`)))
	ok(t, unit.PutRecord("items", "2", []any{1.0, "two", nil, true, false, map[string]any{"k": []any{}}}))
	ok(t, unit.PutRecord("items", "nul", nil))
	ok(t, unit.SetGlobal(raw(`{"theme":"dark","zoom":1.25}`)))
}

func TestGoWritesDSHBytesSingle(t *testing.T) {
	root := t.TempDir()
	backend := NewJSONStorageBackend(root)
	writeSample(t, open(t, backend, sampleDescriptor))
	ok(t, backend.Close())
	if got, want := readText(t, filepath.Join(root, "sample.json")), readText(t, "testdata/dsh/sample.json"); got != want {
		t.Fatalf("Go output differs from DSH\n%s\n---\n%s", got, want)
	}
}

func TestGoReadsAndRepublishesDSHSingle(t *testing.T) {
	root := t.TempDir()
	copyTree(t, "testdata/dsh", root)
	backend := NewJSONStorageBackend(root)
	unit := open(t, backend, sampleDescriptor)
	snapshot := must[storage.Snapshot](t)(unit.LoadAll())
	keys := []string{}
	for _, entry := range snapshot.Tables["items"] {
		keys = append(keys, entry.Key)
	}
	if strings.Join(keys, ",") != "2,10,b,a,nul" || string(snapshot.Global) != `{"theme":"dark","zoom":1.25}` {
		t.Fatal(keys, string(snapshot.Global))
	}
	// Re-put an existing record unchanged: the republished file is identical.
	ok(t, unit.PutRecord("items", "nul", nil))
	ok(t, backend.Close())
	if readText(t, filepath.Join(root, "sample.json")) != readText(t, "testdata/dsh/sample.json") {
		t.Fatal("republish changed DSH bytes")
	}
}

func TestPerRecordDSHCompatibility(t *testing.T) {
	descriptor := storage.KvUnitDescriptor{Name: "recs", Version: 3, Layout: storage.LayoutPerRecord, Tables: []string{"t"}, HasGlobal: true}
	// DSH → Go.
	root := t.TempDir()
	copyTree(t, "testdata/dsh", root)
	backend := NewJSONStorageBackend(root)
	snapshot := must[storage.Snapshot](t)(open(t, backend, descriptor).LoadAll())
	keys := []string{}
	for _, entry := range snapshot.Tables["t"] {
		keys = append(keys, entry.Key)
	}
	if strings.Join(keys, ",") != "2,10,a,b,nul" || string(snapshot.Global) != `"G"` {
		t.Fatal(keys, string(snapshot.Global))
	}
	ok(t, backend.Close())
	// Go → DSH: the same records written by Go are the same bytes.
	root2 := t.TempDir()
	backend2 := NewJSONStorageBackend(root2)
	unit := open(t, backend2, descriptor)
	for _, entry := range snapshot.Tables["t"] {
		ok(t, unit.PutRecord("t", entry.Key, entry.Value))
	}
	ok(t, unit.SetGlobal("G"))
	ok(t, backend2.Close())
	var files []string
	ok(t, filepath.WalkDir(filepath.Join("testdata/dsh/recs"), func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			files = append(files, path)
		}
		return err
	}))
	sort.Strings(files)
	for _, file := range files {
		rel, _ := filepath.Rel("testdata/dsh", file)
		rel = filepath.FromSlash(winsafe.DecodeRel(rel))
		if readText(t, filepath.Join(root2, rel)) != readText(t, file) {
			t.Fatalf("%s differs", rel)
		}
	}
}
