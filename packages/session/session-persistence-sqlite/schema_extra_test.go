// Port of the segmente-path and schema-refusal sections of DSH
// session-persistence-sqlite/tests/schema.spec.ts that do not need a version-1
// fixture: a foreign or damaged database is refused with the storage-format
// error and read again on the next attempt, Segment paths carry each ancestor
// up to its cut, the ancestry is immutable, each Session reads through its path
// in one join, and session_summary reports the member columns with the event
// count and last event time.
//
// The version-1 frame-layout conversion of the same spec is covered by
// migration_test.go.

package sessionpersistencesqlite

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// schemaDatabase opens the fixture's database for inspection and damage.
func schemaDatabase(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	must(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// databaseSnapshot is everything a refused open must leave as it found it:
// the schema objects, both pragmas and every table's rows (DSH's `contents()`).
func databaseSnapshot(t *testing.T, path string) string {
	t.Helper()
	db := schemaDatabase(t, path)
	var out strings.Builder
	rows, err := db.Query("SELECT type, name, sql FROM sqlite_schema ORDER BY name")
	must(t, err)
	var tables []string
	for rows.Next() {
		var kind, name string
		var sqlText sql.NullString
		must(t, rows.Scan(&kind, &name, &sqlText))
		fmt.Fprintf(&out, "schema %s %s %s\n", kind, name, sqlText.String)
		if kind == "table" && !strings.HasPrefix(name, "sqlite_") {
			tables = append(tables, name)
		}
	}
	must(t, rows.Err())
	must(t, rows.Close())
	var version, application int
	must(t, db.QueryRow("PRAGMA user_version").Scan(&version))
	must(t, db.QueryRow("PRAGMA application_id").Scan(&application))
	fmt.Fprintf(&out, "version %d application %d\n", version, application)
	for _, table := range tables {
		values, err := db.Query(`SELECT * FROM "` + table + `"`)
		must(t, err)
		columns, err := values.Columns()
		must(t, err)
		for values.Next() {
			cells := make([]any, len(columns))
			pointers := make([]any, len(columns))
			for index := range cells {
				pointers[index] = &cells[index]
			}
			must(t, values.Scan(pointers...))
			fmt.Fprintf(&out, "%s %v\n", table, cells)
		}
		must(t, values.Err())
		must(t, values.Close())
	}
	return out.String()
}

// openRefusal starts the store and returns the refusal, requiring the storage
// format code and the reason.
func openRefusal(t *testing.T, store *SqliteStore, reason string) error {
	t.Helper()
	failure := store.Start()
	if failure == nil {
		t.Fatalf("store accepted a database it must refuse (%s)", reason)
	}
	if HarnessCode(failure) != "SESSION_STORAGE_FORMAT" {
		t.Fatalf("refusal %v (%s), want SESSION_STORAGE_FORMAT", failure, HarnessCode(failure))
	}
	if !strings.Contains(failure.Error(), reason) || !strings.Contains(failure.Error(), store.Path) {
		t.Fatalf("refusal %q, want the reason %q for %s", failure.Error(), reason, store.Path)
	}
	return failure
}

func TestSchemaRefusesForeignDatabasesAndJudgesThemAgain(t *testing.T) {
	cases := []struct {
		label    string
		reason   string
		populate func(db *sql.DB)
	}{
		{"an unrelated database", "is not a Session database", func(db *sql.DB) {
			_, err := db.Exec("CREATE TABLE notes (body TEXT); INSERT INTO notes VALUES ('kept')")
			must(t, err)
		}},
		{"a foreign application id", "belongs to another application", func(db *sql.DB) {
			_, err := db.Exec(fmt.Sprintf("CREATE TABLE notes (body TEXT); PRAGMA application_id = 1; PRAGMA user_version = %d", SchemaVersion))
			must(t, err)
		}},
		{"an application id without a version", "has schema version 0, which this build cannot upgrade", func(db *sql.DB) {
			_, err := db.Exec(fmt.Sprintf("PRAGMA application_id = %d", ApplicationID))
			must(t, err)
		}},
		{"a version without an application id", "belongs to another application", func(db *sql.DB) {
			_, err := db.Exec(fmt.Sprintf("PRAGMA user_version = %d", SchemaVersion))
			must(t, err)
		}},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.label, func(t *testing.T) {
			root := t.TempDir()
			// DSH starts from an empty database file, not from an initialized one.
			path := root + "/foreign.sqlite"
			db := schemaDatabase(t, path)
			var ignore int
			must(t, db.QueryRow("PRAGMA user_version").Scan(&ignore))
			tc.populate(db)
			before := databaseSnapshot(t, path)

			refused := newRawStore(t, root, nil)
			refused.Path = path
			first := openRefusal(t, refused, tc.reason)
			// A refusal is not retained: the second attempt reads the database again.
			_, second := refused.Stat(bg, "absent")
			if second == nil || second == first {
				t.Fatalf("second refusal %v, want a fresh refusal", second)
			}
			if !strings.Contains(second.Error(), tc.reason) {
				t.Fatalf("second refusal %q", second.Error())
			}
			if after := databaseSnapshot(t, path); after != before {
				t.Fatalf("refusal changed the database")
			}
		})
	}
}

func TestSchemaRefusesItsOwnDamagedDatabase(t *testing.T) {
	cases := []struct {
		label  string
		reason string
		damage func(db *sql.DB)
	}{
		{"a newer version", fmt.Sprintf("has schema version %d, newer than version %d of this build", SchemaVersion+1, SchemaVersion), func(db *sql.DB) {
			_, err := db.Exec(fmt.Sprintf("PRAGMA user_version = %d", SchemaVersion+1))
			must(t, err)
		}},
		{"a current version missing a table", fmt.Sprintf("has schema version %d without its tables", SchemaVersion), func(db *sql.DB) {
			_, err := db.Exec("DROP TABLE segment_paths")
			must(t, err)
		}},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.label, func(t *testing.T) {
			root := t.TempDir()
			store := newRawStore(t, root, nil)
			writer, err := store.Create(bg, persistencetest.Meta("kept", ""), nil)
			must(t, err)
			must(t, writer.Append(bg, coldBatch(t, 2)))
			must(t, writer.Close())
			must(t, store.Close())
			db := schemaDatabase(t, store.Path)
			tc.damage(db)
			before := databaseSnapshot(t, store.Path)

			refused := newRawStore(t, root, nil)
			openRefusal(t, refused, tc.reason)
			if after := databaseSnapshot(t, store.Path); after != before {
				t.Fatalf("refusal changed the database")
			}
		})
	}
}

func TestSchemaOpensADatabaseOnceTheRefusingContentIsGone(t *testing.T) {
	root := t.TempDir()
	path := root + "/notes.sqlite"
	db := schemaDatabase(t, path)
	_, err := db.Exec("CREATE TABLE notes (body TEXT)")
	must(t, err)
	reopened := newRawStore(t, root, nil)
	reopened.Path = path
	openRefusal(t, reopened, "is not a Session database")
	_, err = db.Exec("DROP TABLE notes")
	must(t, err)
	must(t, reopened.Start())
	var version int
	must(t, db.QueryRow("PRAGMA user_version").Scan(&version))
	if version != SchemaVersion {
		t.Fatalf("user_version %d, want %d", version, SchemaVersion)
	}
}

// forkFixture lays out DSH's Segment family: root with four events, a child cut
// at 3, a grandchild cut at 4, and an early fork cut at 1 in root.
type forkFixture struct {
	store *SqliteStore
	db    *sql.DB
}

func markerEvent(t *testing.T, seq int) session.SessionEvent {
	t.Helper()
	return persistencetest.Events(t, fmt.Sprintf(`{"type":"session/end-seed","seq":%d,"time":0,"data":{"inherited":true}}`, seq))[0]
}

func newForkFixture(t *testing.T) *forkFixture {
	t.Helper()
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	rootHandle, err := store.Create(bg, persistencetest.Meta("root", ""), nil)
	must(t, err)
	rootEvents := coldBatch(t, 4)
	must(t, rootHandle.Append(bg, rootEvents))
	must(t, rootHandle.Close())

	fork := func(id, parent string, inherited int, events []session.SessionEvent) {
		cut := session.SessionLogOffset(inherited)
		header := session.SessionHeader{Version: session.SessionFormatVersion, ID: session.SessionID(id), CreatedAt: 0, IsSeeded: true}
		handle, err := store.Create(bg, header, &sessionpersistence.SessionPersistenceCreateOptions{
			InheritedEventCount: &cut,
			ParentSource: &sessionpersistence.ParentSource{
				SessionID: session.SessionID(parent),
				EndSeq:    cut,
				Events:    events,
			},
		})
		must(t, err)
		must(t, handle.Close())
	}
	childEvents := append(append([]session.SessionEvent{}, rootEvents[:3]...), markerEvent(t, 3))
	fork("child", "root", 3, childEvents)
	grandchildEvents := append(append([]session.SessionEvent{}, childEvents...), markerEvent(t, 4))
	fork("grandchild", "child", 4, grandchildEvents)
	earlyEvents := append(append([]session.SessionEvent{}, rootEvents[:1]...), markerEvent(t, 1))
	fork("early", "child", 1, earlyEvents)
	return &forkFixture{store: store, db: schemaDatabase(t, store.Path)}
}

// segment returns the head Segment of one Session.
func (f *forkFixture) segment(t *testing.T, id session.SessionID) int64 {
	t.Helper()
	var head int64
	must(t, f.db.QueryRow("SELECT head_segment_id FROM sessions WHERE session_id = ?", string(id)).Scan(&head))
	return head
}

// paths returns the member Segment and end sequence of each path row, highest last.
func (f *forkFixture) paths(t *testing.T, id session.SessionID) []string {
	t.Helper()
	rows, err := f.db.Query("SELECT member_id, end_seq FROM segment_paths WHERE segment_id = ? ORDER BY end_seq DESC", f.segment(t, id))
	must(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var member, end int64
		must(t, rows.Scan(&member, &end))
		out = append(out, fmt.Sprintf("%d:%d", member, end))
	}
	must(t, rows.Err())
	return out
}

func TestSchemaSegmentPathsCarryEachAncestorToItsCut(t *testing.T) {
	f := newForkFixture(t)
	unbounded := int64(session.MaxSafeInteger)
	if got := f.paths(t, "root"); len(got) != 1 || got[0] != fmt.Sprintf("%d:%d", f.segment(t, "root"), unbounded) {
		t.Fatalf("root paths %v", got)
	}
	child := fmt.Sprintf("%d:%d,%d:%d", f.segment(t, "child"), unbounded, f.segment(t, "root"), 3)
	if got := strings.Join(f.paths(t, "child"), ","); got != child {
		t.Fatalf("child paths %v, want %s", got, child)
	}
	grandchild := fmt.Sprintf("%d:%d,%d:%d,%d:%d",
		f.segment(t, "grandchild"), unbounded, f.segment(t, "child"), 4, f.segment(t, "root"), 3)
	if got := strings.Join(f.paths(t, "grandchild"), ","); got != grandchild {
		t.Fatalf("grandchild paths %v, want %s", got, grandchild)
	}
	early := fmt.Sprintf("%d:%d,%d:%d", f.segment(t, "early"), unbounded, f.segment(t, "root"), 1)
	if got := strings.Join(f.paths(t, "early"), ","); got != early {
		t.Fatalf("early paths %v, want %s", got, early)
	}
}

func TestSchemaSegmentAncestryIsImmutable(t *testing.T) {
	f := newForkFixture(t)
	for _, statement := range []string{
		"UPDATE segments SET base_seq = 9",
		"UPDATE segment_paths SET end_seq = 0",
		"DELETE FROM segment_paths",
	} {
		if _, err := f.db.Exec(statement); err == nil || !strings.Contains(err.Error(), "segment ancestry is immutable") {
			t.Fatalf("%s: %v, want the immutable-ancestry refusal", statement, err)
		}
	}
}

func TestSchemaSessionEventsReadThroughThePath(t *testing.T) {
	f := newForkFixture(t)
	seqs := func(id session.SessionID) []string {
		rows, err := f.db.Query("SELECT seq, type FROM session_events WHERE session_id = ? ORDER BY seq", string(id))
		must(t, err)
		defer func() { _ = rows.Close() }()
		var out []string
		for rows.Next() {
			var seq int64
			var kind string
			must(t, rows.Scan(&seq, &kind))
			out = append(out, fmt.Sprintf("%d:%s", seq, kind))
		}
		must(t, rows.Err())
		return out
	}
	want := map[session.SessionID]string{
		"root":       "0:turn/start,1:turn/end,2:turn/start,3:turn/end",
		"child":      "0:turn/start,1:turn/end,2:turn/start,3:session/end-seed",
		"grandchild": "0:turn/start,1:turn/end,2:turn/start,3:session/end-seed,4:session/end-seed",
		"early":      "0:turn/start,1:session/end-seed",
	}
	for id, expected := range want {
		if got := strings.Join(seqs(id), ","); got != expected {
			t.Fatalf("%s events %s, want %s", id, got, expected)
		}
		handle, err := f.store.Open(bg, id, sessionpersistence.AccessRead, nil)
		must(t, err)
		result, err := handle.Read(bg, 0, sessionpersistence.ReadAll)
		must(t, err)
		got := make([]string, len(result.Events))
		for index, event := range result.Events {
			got[index] = fmt.Sprintf("%d:%s", event.Seq, event.Type)
		}
		must(t, handle.Close())
		if strings.Join(got, ",") != expected {
			t.Fatalf("%s read %s, want %s", id, strings.Join(got, ","), expected)
		}
	}
}

func TestSchemaSessionSummaryReportsEachSession(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	cwd := t.TempDir()
	described := session.SessionHeader{Version: session.SessionFormatVersion, ID: "described", CreatedAt: 5, Cwd: cwd, ParentSession: "origin", Origin: "subagent", AgentPreset: "reviewer"}
	writer, err := store.Create(bg, described, nil)
	must(t, err)
	events := persistencetest.Events(t,
		`{"type":"turn/start","seq":0,"time":10,"data":{"turn":1}}`,
		`{"type":"turn/end","seq":1,"time":11,"data":{"turn":1,"reason":{"kind":"completed"}}}`,
		`{"type":"turn/start","seq":2,"time":12,"data":{"turn":2}}`,
	)
	must(t, writer.Append(bg, events))
	must(t, writer.Close())
	empty, err := store.Create(bg, session.SessionHeader{Version: session.SessionFormatVersion, ID: "empty", CreatedAt: 0}, nil)
	must(t, err)
	must(t, empty.Flush(bg))
	must(t, empty.Close())

	db := schemaDatabase(t, store.Path)
	rows, err := db.Query(`SELECT session_id, created_at, cwd, parent_session, origin, agent_preset,
		inherited_count, event_count, last_event_time FROM session_summary ORDER BY session_id`)
	must(t, err)
	defer func() { _ = rows.Close() }()
	type summary struct {
		id                          string
		createdAt, inherited, count int64
		cwd, parent, origin, preset sql.NullString
		lastEvent                   sql.NullInt64
	}
	var got []summary
	for rows.Next() {
		var value summary
		must(t, rows.Scan(&value.id, &value.createdAt, &value.cwd, &value.parent, &value.origin, &value.preset,
			&value.inherited, &value.count, &value.lastEvent))
		got = append(got, value)
	}
	must(t, rows.Err())
	if len(got) != 2 {
		t.Fatalf("summary rows %v", got)
	}
	first := got[0]
	if first.id != "described" || first.createdAt != 5 || first.cwd.String != cwd || first.parent.String != "origin" ||
		first.origin.String != "subagent" || first.preset.String != "reviewer" || first.count != 3 || first.lastEvent.Int64 != 12 {
		t.Fatalf("described summary %+v", first)
	}
	second := got[1]
	if second.id != "empty" || second.createdAt != 0 || second.cwd.Valid || second.count != 0 || second.lastEvent.Valid {
		t.Fatalf("empty summary %+v", second)
	}
	// Every listed Session reports the same event count as its summary row.
	entries, _, err := store.Scan(bg)
	must(t, err)
	for _, entry := range entries {
		var count int64
		must(t, db.QueryRow("SELECT event_count FROM session_summary WHERE session_id = ?", string(entry.Header.ID)).Scan(&count))
		if entry.EventCount == nil || int64(*entry.EventCount) != count {
			t.Fatalf("%q scan count %v, summary %d", entry.Header.ID, entry.EventCount, count)
		}
	}
}
