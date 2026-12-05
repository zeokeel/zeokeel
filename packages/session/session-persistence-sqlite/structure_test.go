// Port of selected cases from DSH
// session-persistence-sqlite/tests/structure.spec.ts: a later insert failure
// rolls back the whole appended batch and its cursor, an incompatible schema
// version is refused with the schema and event rows retained, and a long
// history reads back across the store's row-decode groups.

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

func structureStore(t *testing.T) *SqliteStore {
	t.Helper()
	return newRawStore(t, t.TempDir(), nil)
}

func TestStructureRollsBackTheWholeBatchWhenALaterInsertFails(t *testing.T) {
	store := structureStore(t)
	handle, err := store.Create(bg, persistencetest.Meta("selected", ""), nil)
	must(t, err)
	first := persistencetest.Events(t, `{"type":"turn/start","seq":0,"time":0,"data":{"turn":1}}`)[0]
	user := persistencetest.Events(t, `{"type":"user/message","seq":1,"time":0,"data":{"id":"m1","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"event 1"}]},"surfaceOp":"append"}`)[0]
	end := persistencetest.Events(t, `{"type":"turn/end","seq":2,"time":0,"data":{"turn":1,"reason":{"kind":"completed"}}}`)[0]
	must(t, handle.Append(bg, []session.SessionEvent{first}))

	db, err := sql.Open("sqlite", "file:"+store.Path)
	must(t, err)
	db.SetMaxOpenConns(1)
	defer db.Close()
	db2, err := store.database()
	must(t, err)
	head, err := db2.get("SELECT head_segment_id AS head FROM sessions WHERE session_id = ?", "selected")
	must(t, err)
	headID, _ := head.int("head")
	before, err := db2.get("SELECT * FROM sessions WHERE session_id = ?", "selected")
	must(t, err)
	if _, err := db.Exec("CREATE TRIGGER reject_fixture BEFORE INSERT ON events WHEN NEW.seq = 2 BEGIN SELECT RAISE(ABORT, 'fixture insert failure'); END"); err != nil {
		t.Fatal(err)
	}
	err = handle.Append(bg, []session.SessionEvent{user, end})
	if err == nil || !strings.Contains(err.Error(), "fixture insert failure") {
		t.Fatalf("append: %v", err)
	}
	// Only the first event's row survived; the Session metadata is untouched.
	rows, err := db.Query("SELECT seq FROM events WHERE segment_id = ? ORDER BY seq", headID)
	must(t, err)
	var seqs []int
	for rows.Next() {
		var seq int
		must(t, rows.Scan(&seq))
		seqs = append(seqs, seq)
	}
	must(t, rows.Err())
	rows.Close()
	if fmt.Sprint(seqs) != fmt.Sprint([]int{0}) {
		t.Fatalf("stored rows %v", seqs)
	}
	after, err := db2.get("SELECT * FROM sessions WHERE session_id = ?", "selected")
	must(t, err)
	if fmt.Sprint(before) != fmt.Sprint(after) {
		t.Fatalf("metadata changed: %v -> %v", before, after)
	}
	must(t, handle.Flush(bg))
	must(t, handle.Close())
	if _, err := db.Exec("DROP TRIGGER reject_fixture"); err != nil {
		t.Fatal(err)
	}
	restored, err := store.Open(bg, "selected", sessionpersistence.AccessWrite, nil)
	must(t, err)
	must(t, restored.Append(bg, []session.SessionEvent{user}))
	read, err := restored.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if len(read.Events) != 2 {
		t.Fatalf("restored history %d", len(read.Events))
	}
	must(t, restored.Close())
}

func TestStructureRefusesAnIncompatibleDatabaseVersion(t *testing.T) {
	store := structureStore(t)
	handle, err := store.Create(bg, persistencetest.Meta("selected", ""), nil)
	must(t, err)
	must(t, handle.Append(bg, persistencetest.Events(t, `{"type":"turn/start","seq":0,"time":0,"data":{"turn":1}}`)))
	must(t, handle.Close())
	must(t, store.Close())

	db, err := sql.Open("sqlite", "file:"+store.Path)
	must(t, err)
	var before int
	must(t, db.QueryRow("SELECT count(*) FROM events").Scan(&before))
	if _, err := db.Exec("PRAGMA user_version = " + itoa(SchemaVersion+1)); err != nil {
		t.Fatal(err)
	}
	db.Close()

	refused := newRawStore(t, store.opts.LegacyRoot, nil)
	if _, err := refused.Stat(bg, "selected"); HarnessCode(err) != "SESSION_STORAGE_FORMAT" {
		t.Fatalf("stat: %T %v", err, err)
	}
	must(t, refused.Close())

	// The schema and every event row are retained, with the raised version.
	inspect, err := sql.Open("sqlite", "file:"+store.Path)
	must(t, err)
	defer inspect.Close()
	var version, after int
	must(t, inspect.QueryRow("PRAGMA user_version").Scan(&version))
	if version != SchemaVersion+1 {
		t.Fatalf("user_version %d", version)
	}
	must(t, inspect.QueryRow("SELECT count(*) FROM events").Scan(&after))
	if after != before {
		t.Fatalf("event rows %d -> %d", before, after)
	}
}

func TestStructureReadsLongHistoriesAcrossDecodeGroups(t *testing.T) {
	store := structureStore(t)
	handle, err := store.Create(bg, persistencetest.Meta("long", ""), nil)
	must(t, err)
	const turns = 200
	var batch []session.SessionEvent
	for turn := 1; turn <= turns; turn++ {
		batch = append(batch, persistencetest.Events(t,
			fmt.Sprintf(`{"type":"turn/start","seq":%d,"time":0,"data":{"turn":%d}}`, (turn-1)*2, turn),
			fmt.Sprintf(`{"type":"turn/end","seq":%d,"time":0,"data":{"turn":%d,"reason":{"kind":"completed"}}}`, (turn-1)*2+1, turn),
		)...)
	}
	must(t, handle.Append(bg, batch))
	// More than one codec group: the rows are written from 256-event chunks.
	reader, err := store.Open(bg, "long", sessionpersistence.AccessRead, nil)
	must(t, err)
	defer reader.Close()
	read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if len(read.Events) != turns*2 {
		t.Fatalf("read %d events", len(read.Events))
	}
	for index, event := range read.Events {
		if int(event.Seq) != index {
			t.Fatalf("event %d has seq %d", index, event.Seq)
		}
	}
	// A midpoint slice reads the same coordinates.
	slice, err := reader.Read(bg, 257, 3)
	must(t, err)
	if len(slice.Events) != 3 || slice.Events[0].Seq != 257 || slice.Events[2].Seq != 259 {
		t.Fatalf("slice %v", slice.Events)
	}
	must(t, handle.Close())
}
