// Go-only: DSH↔Go compatibility of the storage database. testdata/dsh/
// storage.db is written by tools/dshgolden/storage-sqlite.mjs with DSH's
// exact statements over node:sqlite (the DSH package is not published).
//
//   - DSH → Go: Go opens the DSH database and loads every value.
//   - Layout: Go writing the same values produces the same sqlite_master SQL,
//     pragmas and byte-identical `value` texts.
//   - Go → DSH: node reads the Go database the DSH way (skipped without node).

package storagesqlite

import (
	"github.com/zeokeel/zeokeel/internal/testenv"

	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/packages/storage/storage"
)

type goldenValues struct {
	Records map[string]json.RawMessage `json:"records"`
	Global  json.RawMessage            `json:"global"`
}

func loadGoldenValues(t *testing.T) goldenValues {
	t.Helper()
	data, err := os.ReadFile("testdata/dsh/values.json")
	ok(t, err)
	var values goldenValues
	ok(t, json.Unmarshal(data, &values))
	return values
}

func jsText(t *testing.T, raw []byte) string {
	t.Helper()
	value, err := storage.ParseJSON(raw)
	ok(t, err)
	return storage.Stringify(value, "")
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	data, err := os.ReadFile(from)
	ok(t, err)
	ok(t, os.WriteFile(to, data, 0o600))
}

type storedLayout struct {
	Version int
	Schema  map[string]string
	Values  map[string]string
	Globals map[string]string
}

func readLayout(t *testing.T, path string) storedLayout {
	t.Helper()
	db := observer(t, path)
	out := storedLayout{Version: db.intOf(t, "PRAGMA user_version"), Schema: map[string]string{}, Values: map[string]string{}, Globals: map[string]string{}}
	collect := func(query string, into map[string]string) {
		rows, err := db.conn.QueryContext(context.Background(), query)
		ok(t, err)
		defer rows.Close()
		for rows.Next() {
			var key, value string
			ok(t, rows.Scan(&key, &value))
			into[key] = value
		}
		ok(t, rows.Err())
	}
	collect("SELECT name, sql FROM sqlite_master WHERE sql IS NOT NULL", out.Schema)
	collect(`SELECT key, value FROM "u_specimen_records"`, out.Values)
	collect("SELECT unit, value FROM unit_globals", out.Globals)
	return out
}

func TestGoldenGoReadsDshDatabase(t *testing.T) {
	values := loadGoldenValues(t)
	path := freshDBPath(t)
	copyFile(t, "testdata/dsh/storage.db", path)
	b := backendAt(t, path)
	snapshot, err := open(t, b, specimen).LoadAll()
	ok(t, err)
	got := map[string]string{}
	for _, entry := range snapshot.Tables["records"] {
		got[entry.Key] = jsText(t, entry.Value)
	}
	want := map[string]string{}
	for key, value := range values.Records {
		want[key] = jsText(t, value)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("records\n got %v\nwant %v", got, want)
	}
	if jsText(t, snapshot.Global) != jsText(t, values.Global) {
		t.Fatalf("global %s", snapshot.Global)
	}
}

// writeGolden writes the golden values through the Go backend.
func writeGolden(t *testing.T, values goldenValues) string {
	t.Helper()
	path := freshDBPath(t)
	b := NewSqliteStorageBackend(Config{Path: path})
	unit := open(t, b, specimen)
	for key, value := range values.Records {
		parsed, err := storage.ParseJSON(value)
		ok(t, err)
		ok(t, unit.PutRecord("records", key, parsed))
	}
	parsed, err := storage.ParseJSON(values.Global)
	ok(t, err)
	ok(t, unit.SetGlobal(parsed))
	ok(t, b.Close())
	return path
}

func TestGoldenGoLayoutMatchesDsh(t *testing.T) {
	path := writeGolden(t, loadGoldenValues(t))
	dsh := t.TempDir()
	copyFile(t, "testdata/dsh/storage.db", filepath.Join(dsh, "storage.db"))
	got, want := readLayout(t, path), readLayout(t, filepath.Join(dsh, "storage.db"))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("layout\n got %#v\nwant %#v", got, want)
	}
}

func TestGoldenDshReadsGoDatabase(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		testenv.SkipDependency(t, "node", err)
	}
	script, _ := filepath.Abs("../../../tools/dshgolden/storage-sqlite.mjs")
	values := loadGoldenValues(t)
	path := writeGolden(t, values)
	out, err := exec.Command(node, script, "verify", path).Output()
	if err != nil {
		t.Fatalf("node verify: %v\n%s", err, out)
	}
	var read struct {
		UserVersion int `json:"user_version"`
		Units       []struct {
			Name    string
			Version int
		}
		Globals map[string]json.RawMessage
		Records map[string]json.RawMessage
	}
	ok(t, json.Unmarshal(out, &read))
	if read.UserVersion != StorageSqliteSchemaVersion || len(read.Units) != 1 || read.Units[0].Name != "specimen" || read.Units[0].Version != 1 {
		t.Fatalf("DSH read %s", out)
	}
	for key, value := range values.Records {
		if jsText(t, read.Records[key]) != jsText(t, value) {
			t.Fatalf("record %q: %s", key, read.Records[key])
		}
	}
	if len(read.Records) != len(values.Records) || jsText(t, read.Globals["specimen"]) != jsText(t, values.Global) {
		t.Fatalf("DSH read %s", out)
	}
}
