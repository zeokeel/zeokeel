// Port of DSH session-persistence-sqlite/tests/schema.spec.ts ("schema
// creation" and "frame layout conversion"): a version 1 frame-layout
// database upgrades in place to version 3 and reads back identically.

package sessionpersistencesqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

func schemaEvent(seq int) string {
	if seq%2 == 0 {
		return `{"type":"turn/start","seq":` + itoa(seq) + `,"time":` + itoa(10+seq) + `,"data":{"turn":` + itoa(seq/2+1) + `}}`
	}
	return `{"type":"turn/end","seq":` + itoa(seq) + `,"time":` + itoa(10+seq) + `,"data":{"turn":` + itoa((seq+1)/2) + `,"reason":{"kind":"completed"}}}`
}

func schemaUser(seq int, text string, extra string) string {
	return `{"type":"user/message","surfaceOp":"append","seq":` + itoa(seq) + `,"time":` + itoa(10+seq) +
		`,"data":{"id":"user-` + itoa(seq) + `","role":"user","content":[{"type":"text","text":` + sf.Stringify(text) + `}],"source":{"kind":"user"}}` + extra + `}`
}

func schemaMarker(seq int) string {
	return `{"type":"session/end-seed","seq":` + itoa(seq) + `,"time":` + itoa(10+seq) + `,"data":{"inherited":true}}`
}

func openRaw(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	must(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func names(t *testing.T, db *sql.DB, kind string) []string {
	t.Helper()
	rows, err := db.Query(`SELECT name FROM sqlite_schema WHERE type = ? AND name NOT LIKE 'sqlite_%' ORDER BY name`, kind)
	must(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		must(t, rows.Scan(&name))
		out = append(out, name)
	}
	return out
}

func TestSchemaCreation(t *testing.T) {
	root := t.TempDir()
	m := mount(t, root, nil)
	handle, err := m.persistence.Create(bg, persistencetest.Meta("fresh", "/work"), nil)
	must(t, err)
	must(t, handle.Close())
	must(t, m.root.DisposeAll())
	db := openRaw(t, filepath.Join(root, ".segments", "sessions.sqlite"))
	var version, application, pageSize int
	must(t, db.QueryRow("PRAGMA user_version").Scan(&version))
	must(t, db.QueryRow("PRAGMA application_id").Scan(&application))
	must(t, db.QueryRow("PRAGMA page_size").Scan(&pageSize))
	if version != SchemaVersion || application != ApplicationID {
		t.Fatalf("version %d application %#x", version, application)
	}
	t.Logf("page_size %d", pageSize)
	wantTables := []string{"cold_segments", "compactions", "derivations", "events", "llm_calls", "segment_paths", "segments", "sessions", "tool_calls", "tool_results"}
	if got := names(t, db, "table"); !reflect.DeepEqual(got, wantTables) {
		t.Fatalf("tables %v", got)
	}
}

func TestFrameLayoutConversion(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".segments", "sessions.sqlite")
	headers := map[string]string{
		"root":  `{"version":4,"id":"root","createdAt":0,"isSeeded":false,"cwd":"/work","delegationDepth":0}`,
		"child": `{"version":4,"id":"child","createdAt":0,"isSeeded":true,"delegationDepth":0}`,
		"grand": `{"version":4,"id":"grand","createdAt":0,"isSeeded":true,"delegationDepth":0}`,
	}
	rootEvents := []string{schemaEvent(0), schemaEvent(1), schemaUser(2, strings.Repeat("large ", 400), ""), `{"type":"turn/start","seq":3,"time":13,"data":{"turn":2}}`,
		`{"type":"turn/end","seq":4,"time":14,"data":{"turn":2,"reason":{"kind":"completed"}}}`}
	childEvents := []string{schemaMarker(3), schemaUser(4, "child only", `,"sourceEventSeqs":[2],"ignorable":true`)}
	grandEvents := []string{schemaMarker(4)}
	{
		must(t, os.MkdirAll(filepath.Dir(path), 0o700))
		db := openRaw(t, path)
		_, err := db.Exec(SqlFiles{}.Text("schema/v1"))
		must(t, err)
		exec := func(q string, args ...any) {
			t.Helper()
			_, err := db.Exec(q, args...)
			must(t, err)
		}
		frame := func(uuid string, start int, batch []string, compressed bool) {
			text := []byte(strings.Join(batch, "\n"))
			codec := 0
			if compressed {
				text = zstdRowEncoder().EncodeAll(text, nil)
				codec = 1
			}
			exec("INSERT INTO frames VALUES (?, ?, ?, ?, ?)", uuid, start, start+len(batch), codec, text)
		}
		exec("INSERT INTO segments VALUES (?, ?, ?, ?)", "seg-root", nil, nil, 0)
		exec("INSERT INTO segments VALUES (?, ?, ?, ?)", "seg-child", "seg-root", 3, 3)
		exec("INSERT INTO segments VALUES (?, ?, ?, ?)", "seg-grand", "seg-child", 1, 4)
		exec("INSERT INTO traces VALUES (?, ?, ?, ?)", "grand", headers["grand"], "seg-grand", 4)
		exec("INSERT INTO traces VALUES (?, ?, ?, ?)", "child", headers["child"], "seg-child", 3)
		exec("INSERT INTO traces VALUES (?, ?, ?, ?)", "root", headers["root"], "seg-root", 0)
		frame("seg-root", 0, rootEvents[:3], true)
		frame("seg-root", 3, rootEvents[3:], false)
		frame("seg-child", 0, childEvents, false)
		frame("seg-grand", 0, grandEvents, true)
		must(t, db.Close())
	}
	var upgrades []string
	persistence, err := NewSqliteSessionPersistence(Config{Root: root}, nopJsonl{}, testLogger{t, func(m string) {
		if strings.HasPrefix(m, "Upgrading the Session database") {
			upgrades = append(upgrades, m)
		}
	}})
	must(t, err)
	t.Cleanup(func() { _ = persistence.Close() })
	must(t, persistence.Start())
	if !reflect.DeepEqual(upgrades, []string{
		"Upgrading the Session database from schema version 1 to 2; Sessions open when it finishes",
		"Upgrading the Session database from schema version 2 to 3; Sessions open when it finishes"}) {
		t.Fatalf("upgrade logs %v", upgrades)
	}
	inspect := openRaw(t, path)
	var version int
	must(t, inspect.QueryRow("PRAGMA user_version").Scan(&version))
	if version != SchemaVersion {
		t.Fatalf("user_version %d", version)
	}
	if got := names(t, inspect, "trigger"); !reflect.DeepEqual(got, []string{"events_no_delete", "events_no_update", "paths_no_delete", "paths_no_update", "segments_index_paths", "segments_no_reparent"}) {
		t.Fatalf("triggers %v", got)
	}
	shared := rootEvents[:3]
	history := map[string][]string{
		"root":  rootEvents,
		"child": append(append([]string{}, shared...), childEvents...),
		"grand": append(append(append([]string{}, shared...), childEvents[0]), grandEvents...),
	}
	inherited := map[string]session.SessionLogOffset{"root": 0, "child": 3, "grand": 4}
	for name, want := range history {
		snapshot, err := persistence.Stat(bg, session.SessionID(name))
		must(t, err)
		if snapshot == nil || *snapshot.EventCount != 5 || snapshot.FormatStatus != "current" {
			t.Fatalf("%s snapshot %+v", name, snapshot)
		}
		reader, err := persistence.Open(bg, session.SessionID(name), sessionpersistence.AccessRead)
		must(t, err)
		var gotHeader, wantHeader any
		must(t, json.Unmarshal([]byte(headers[name]), &wantHeader))
		must(t, json.Unmarshal(mustJSON(reader.Header().ToObject()), &gotHeader))
		if !reflect.DeepEqual(gotHeader, wantHeader) {
			t.Fatalf("%s header %v", name, gotHeader)
		}
		if reader.InheritedEventCount() != inherited[name] {
			t.Fatalf("%s inherited %d", name, reader.InheritedEventCount())
		}
		result, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
		must(t, err)
		if !persistencetest.EqualEvents(result.Events, persistencetest.Events(t, want...)) {
			t.Fatalf("%s events differ", name)
		}
		part, err := reader.Read(bg, 2, 2)
		must(t, err)
		if !persistencetest.EqualEvents(part.Events, persistencetest.Events(t, want[2:4]...)) {
			t.Fatalf("%s slice differs", name)
		}
		must(t, reader.Close())
	}
}

type nopJsonl struct{}

func (nopJsonl) Stat(context.Context, session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	return nil, nil
}
func (nopJsonl) HasStoredJsonl(session.SessionID) (bool, error) { return false, nil }
func (nopJsonl) Prepare(context.Context, session.SessionID) (func(func(jsonl.LegacySessionSnapshot) error) error, error) {
	return func(func(jsonl.LegacySessionSnapshot) error) error { return nil }, nil
}
func (nopJsonl) List(context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
	return nil, nil
}

type testLogger struct {
	t      testing.TB
	record func(string)
}

func (l testLogger) Info(m string)  { l.record(m) }
func (l testLogger) Warn(m string)  { l.record(m); l.t.Log(m) }
func (l testLogger) Error(m string) { l.record(m); l.t.Log(m) }
