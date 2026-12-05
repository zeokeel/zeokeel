// Port of the "frame layout conversion" boundary cases of DSH
// session-persistence-sqlite/tests/schema.spec.ts: a version 1 frame whose
// recorded range differs from its lines, the event time a stand-in row keeps,
// a frame-merge build that dropped a trigger and the trace index, the two
// refusals of an inconsistent version 1 Segment ancestry, an orphaned frame,
// a frame with damaged events around readable ones, a Session whose only frame
// is set aside, the absence of the set-aside table when every frame is
// readable, the provider log of each set-aside frame, and a failed upgrade that
// leaves the database unchanged and runs again in a later store.
//
// The fixture writes the version 1 layout itself (`writeFrameLayout`), as
// schema.spec.ts does, so each case can damage one stored row exactly where the
// frame layout would have read it.

package sessionpersistencesqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// frameLayout is DSH schema.spec.ts's `framed` fixture: a root Session with a
// fork at 3, that fork's fork at 4, and a separate tool log. Each event's JSON
// carries its Session sequence; frame ranges are Segment-local.
type frameLayout struct {
	root  []string
	child []string
	grand []string
	tools []string
}

// layoutHistory is the Session history each Segment contributes: the child
// shares the root's first three events, the grandchild shares the child's
// first event on top of them.
func (f frameLayout) history() map[string][]string {
	shared := f.root[:3]
	return map[string][]string{
		"root":  f.root,
		"child": append(append([]string{}, shared...), f.child...),
		"grand": append(append(append([]string{}, shared...), f.child[0]), f.grand...),
	}
}

// layoutTurns builds the turn/start and turn/end pair the root history uses.
func layoutTurns() (start, end string) {
	return `{"type":"turn/start","seq":3,"time":13,"data":{"turn":2}}`,
		`{"type":"turn/end","seq":4,"time":14,"data":{"turn":2,"reason":{"kind":"completed"}}}`
}

func framedLayout(t *testing.T) frameLayout {
	t.Helper()
	start, end := layoutTurns()
	return frameLayout{
		root: []string{
			schemaEvent(0),
			schemaEvent(1),
			schemaUser(2, strings.Repeat("large ", 400), ""),
			start,
			end,
		},
		child: []string{schemaMarker(3), schemaUser(4, "child only", `,"sourceEventSeqs":[2],"ignorable":true`)},
		grand: []string{schemaMarker(4)},
		// The tool log is an independent Session no damage below touches; its
		// events are plain turns because only its readability is asserted.
		tools: []string{schemaEvent(0), schemaEvent(1), schemaEvent(2)},
	}
}

// writeFrameLayout stores the version 1 database at path from the schema its
// release created, then lets damage change stored rows with the frame triggers
// lifted, as a fault outside SQLite would.
func writeFrameLayout(t *testing.T, path string, damage func(*sql.DB)) frameLayout {
	t.Helper()
	layout := framedLayout(t)
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	db := openRaw(t, path)
	_, err := db.Exec(SqlFiles{}.Text("schema/v1"))
	must(t, err)
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := db.Exec(query, args...)
		must(t, err)
	}
	frame := func(uuid string, start int, batch []string, compressed bool) {
		t.Helper()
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
	exec("INSERT INTO segments VALUES (?, ?, ?, ?)", "seg-tools", nil, nil, 0)
	// A later trace row holds an earlier Segment, so Session order and Segment
	// order differ.
	header := func(id string) string {
		if id == "root" {
			return `{"version":4,"id":"root","createdAt":0,"isSeeded":false,"cwd":"/work","delegationDepth":0}`
		}
		return `{"version":4,"id":"` + id + `","createdAt":0,"isSeeded":true,"delegationDepth":0}`
	}
	exec("INSERT INTO traces VALUES (?, ?, ?, ?)", "tools", header("tools"), "seg-tools", 0)
	exec("INSERT INTO traces VALUES (?, ?, ?, ?)", "grand", header("grand"), "seg-grand", 4)
	exec("INSERT INTO traces VALUES (?, ?, ?, ?)", "child", header("child"), "seg-child", 3)
	exec("INSERT INTO traces VALUES (?, ?, ?, ?)", "root", header("root"), "seg-root", 0)
	frame("seg-root", 0, layout.root[:3], true)
	frame("seg-root", 3, layout.root[3:], false)
	frame("seg-child", 0, layout.child, false)
	frame("seg-grand", 0, layout.grand, true)
	frame("seg-tools", 0, layout.tools, true)
	if damage != nil {
		exec("DROP TRIGGER IF EXISTS frames_no_update")
		exec("DROP TRIGGER IF EXISTS frames_no_delete")
		damage(db)
	}
	must(t, db.Close())
	return layout
}

// frameFixture is one version 1 fixture with its root, path and inspection
// handles, mirroring schema.spec.ts's `fixture()`.
type frameFixture struct {
	root   string
	path   string
	layout frameLayout
	warns  *[]string
	infos  *[]string
}

func newFrameFixture(t *testing.T, damage func(*sql.DB)) *frameFixture {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, ".segments", "sessions.sqlite")
	layout := writeFrameLayout(t, path, damage)
	return &frameFixture{root: root, path: path, layout: layout}
}

// start opens the fixture with a logger that records warnings and upgrade
// notices, returning the persistence instance.
func (f *frameFixture) start(t *testing.T) *SqliteSessionPersistence {
	t.Helper()
	warns := &[]string{}
	infos := &[]string{}
	f.warns, f.infos = warns, infos
	persistence, err := NewSqliteSessionPersistence(Config{Root: f.root}, nopJsonl{}, frameLogger{warns, infos})
	must(t, err)
	t.Cleanup(func() { _ = persistence.Close() })
	return persistence
}

// bareVersionOneFixture writes a version 1 database that holds no frame-layout
// table, as schema.spec.ts does for the "without the frame tables" cases.
func bareVersionOneFixture(t *testing.T) *frameFixture {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, ".segments", "sessions.sqlite")
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	db := openRaw(t, path)
	_, err := db.Exec(`CREATE TABLE notes (body TEXT); INSERT INTO notes VALUES ('kept'); PRAGMA application_id = ` +
		itoa(ApplicationID) + `; PRAGMA user_version = 1`)
	must(t, err)
	must(t, db.Close())
	return &frameFixture{root: root, path: path}
}

// frameLogger records the persistence provider's notices without failing.
type frameLogger struct {
	warns *[]string
	infos *[]string
}

func (l frameLogger) Info(message string)  { *l.infos = append(*l.infos, message) }
func (l frameLogger) Warn(message string)  { *l.warns = append(*l.warns, message) }
func (l frameLogger) Error(message string) { *l.warns = append(*l.warns, message) }

// rowsOf runs one inspection query against the fixture database.
func rowsOf(t *testing.T, path, query string, args ...any) []map[string]any {
	t.Helper()
	db := openRaw(t, path)
	defer func() { _ = db.Close() }()
	rows, err := db.Query(query, args...)
	must(t, err)
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	must(t, err)
	var out []map[string]any
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for index := range values {
			pointers[index] = &values[index]
		}
		must(t, rows.Scan(pointers...))
		row := map[string]any{}
		for index, column := range columns {
			row[column] = values[index]
		}
		out = append(out, row)
	}
	must(t, rows.Err())
	return out
}

// countRows runs one COUNT query.
func countRows(t *testing.T, path, query string, args ...any) int64 {
	t.Helper()
	rows := rowsOf(t, path, query, args...)
	if len(rows) != 1 {
		t.Fatalf("%s returned %d rows", query, len(rows))
	}
	for _, value := range rows[0] {
		switch number := value.(type) {
		case int64:
			return number
		case float64:
			return int64(number)
		}
	}
	t.Fatalf("%s returned no count: %v", query, rows[0])
	return 0
}

// readAllop reads one Session through the persistence instance.
func readThrough(t *testing.T, persistence *SqliteSessionPersistence, id string, offset, length int) ([]session.SessionEvent, error) {
	t.Helper()
	reader, err := persistence.Open(bg, session.SessionID(id), sessionpersistence.AccessRead)
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()
	result, err := reader.Read(bg, offset, length)
	if err != nil {
		return nil, err
	}
	return result.Events, nil
}

// TestFrameLayoutCarriesReadablePrefixOfLongerFrame pins DSH's "carries over
// the readable prefix of a frame recorded longer than its lines": the prefix a
// frame layout served is kept, the recorded range past it stands in, and the
// frame is set aside once.
func TestFrameLayoutCarriesReadablePrefixOfLongerFrame(t *testing.T) {
	layout := framedLayout(t)
	fixture := newFrameFixture(t, func(db *sql.DB) {
		_, err := db.Exec(`UPDATE frames SET codec = 0, end_seq = 8, payload = ? WHERE segment_uuid = 'seg-root' AND start_seq = 3`,
			[]byte(strings.Join(layout.root[3:], "\n")))
		must(t, err)
	})
	persistence := fixture.start(t)
	must(t, persistence.Start())
	if got := *fixture.warns; len(got) != 1 || !strings.Contains(got[0], "frame at 3 of Segment seg-root") {
		t.Fatalf("set-aside logs %v", got)
	}
	if kept := countRows(t, fixture.path, "SELECT COUNT(*) FROM frames_set_aside"); kept != 1 {
		t.Fatalf("frames_set_aside %d", kept)
	}
	events, err := readThrough(t, persistence, "root", 0, 5)
	must(t, err)
	if !persistencetest.EqualEvents(events, persistencetest.Events(t, layout.root...)) {
		t.Fatal("the readable prefix changed")
	}
	if _, err := readThrough(t, persistence, "root", 0, sessionpersistence.ReadAll); err == nil ||
		!strings.Contains(err.Error(), "stored event at index 5 is invalid") {
		t.Fatalf("a read past the prefix: %v", err)
	}
}

// TestFrameLayoutDropsLinesBeyondRecordedRange pins DSH's "drops the lines of a
// frame recorded shorter than its lines, as the frame layout never read them".
func TestFrameLayoutDropsLinesBeyondRecordedRange(t *testing.T) {
	layout := framedLayout(t)
	fixture := newFrameFixture(t, func(db *sql.DB) {
		_, err := db.Exec(`UPDATE frames SET codec = 0, end_seq = 2, payload = ? WHERE segment_uuid = 'seg-root' AND start_seq = 0`,
			[]byte(strings.Join(layout.root[:3], "\n")))
		must(t, err)
	})
	persistence := fixture.start(t)
	must(t, persistence.Start())
	if got := *fixture.warns; len(got) != 0 {
		t.Fatalf("unexpected set-aside logs %v", got)
	}
	if standIns := countRows(t, fixture.path, "SELECT COUNT(*) FROM events WHERE type = 'storage/unreadable'"); standIns != 0 {
		t.Fatalf("%d stand-in rows", standIns)
	}
	events, err := readThrough(t, persistence, "root", 0, 2)
	must(t, err)
	if !persistencetest.EqualEvents(events, persistencetest.Events(t, layout.root[:2]...)) {
		t.Fatal("the stored events changed")
	}
}

// TestFrameLayoutKeepsRealEventTimeInStandInRow pins DSH's "keeps a real event
// time in the row that stands in for an unreadable event".
func TestFrameLayoutKeepsRealEventTimeInStandInRow(t *testing.T) {
	layout := framedLayout(t)
	fixture := newFrameFixture(t, func(db *sql.DB) {
		lines := layout.root[:3]
		damaged := []string{lines[0], "{bad", lines[2]}
		_, err := db.Exec(`UPDATE frames SET codec = 0, payload = ? WHERE segment_uuid = 'seg-root' AND start_seq = 0`,
			[]byte(strings.Join(damaged, "\n")))
		must(t, err)
	})
	persistence := fixture.start(t)
	must(t, persistence.Start())
	rows := rowsOf(t, fixture.path, "SELECT time FROM events WHERE seq = 1 AND type = 'storage/unreadable'")
	if len(rows) != 1 {
		t.Fatalf("stand-in rows %v", rows)
	}
	if time := rows[0]["time"].(int64); time != 10 {
		t.Fatalf("stand-in time %d, want the nearest readable event's time 10", time)
	}
}

// TestFrameLayoutUpgradesADatabaseMissingATriggerAndTheTraceIndex pins DSH's
// "upgrades a version 1 database whose frame-merge build dropped a trigger and
// the trace index".
func TestFrameLayoutUpgradesADatabaseMissingATriggerAndTheTraceIndex(t *testing.T) {
	fixture := newFrameFixture(t, func(db *sql.DB) {
		_, err := db.Exec(`DROP INDEX exclusive_trace_head`)
		must(t, err)
	})
	persistence := fixture.start(t)
	must(t, persistence.Start())
	if version := countRows(t, fixture.path, "PRAGMA user_version"); version != int64(SchemaVersion) {
		t.Fatalf("user_version %d", version)
	}
	stored := countRows(t, fixture.path,
		"SELECT COUNT(*) FROM events WHERE segment_id = (SELECT segment_id FROM segments WHERE segment_uuid = 'seg-root')")
	if stored != 5 {
		t.Fatalf("root events %d", stored)
	}
}

// TestFrameLayoutRefusesChildNotAtParentEnd pins DSH's "refuses a version 1
// Segment that does not start where its parent ends".
func TestFrameLayoutRefusesChildNotAtParentEnd(t *testing.T) {
	fixture := newFrameFixture(t, func(db *sql.DB) {
		_, err := db.Exec(`DROP TRIGGER segments_no_reparent; UPDATE segments SET base_seq = 4 WHERE segment_uuid = 'seg-child'`)
		must(t, err)
	})
	persistence := fixture.start(t)
	err := persistence.Start()
	if err == nil || HarnessCode(err) != "SESSION_STORAGE_UPGRADE" {
		t.Fatalf("upgrade refusal %v", err)
	}
	if cause := errors.Unwrap(err); cause == nil ||
		!strings.Contains(cause.Error(), `Segment "seg-child" starts at 4, not at its parent's end 3`) {
		t.Fatalf("refusal cause %v", errors.Unwrap(err))
	}
	if version := countRows(t, fixture.path, "PRAGMA user_version"); version != 1 {
		t.Fatalf("user_version %d after a refused upgrade", version)
	}
}

// TestFrameLayoutRefusesMissingNamedParent pins DSH's "refuses a version 1
// Segment whose named parent is not stored".
func TestFrameLayoutRefusesMissingNamedParent(t *testing.T) {
	fixture := newFrameFixture(t, func(db *sql.DB) {
		_, err := db.Exec(`DROP TRIGGER segments_no_reparent`)
		must(t, err)
		_, err = db.Exec(`PRAGMA foreign_keys = OFF`)
		must(t, err)
		_, err = db.Exec(`UPDATE segments SET parent_segment_uuid = 'absent' WHERE segment_uuid = 'seg-grand'`)
		must(t, err)
	})
	persistence := fixture.start(t)
	err := persistence.Start()
	if err == nil || HarnessCode(err) != "SESSION_STORAGE_UPGRADE" {
		t.Fatalf("upgrade refusal %v", err)
	}
	if cause := errors.Unwrap(err); cause == nil ||
		!strings.Contains(cause.Error(), `Segment "seg-grand" names parent "absent", which is not stored`) {
		t.Fatalf("refusal cause %v", errors.Unwrap(err))
	}
}

// TestFrameLayoutSetsAsideAnOrphanFrame pins DSH's "sets aside a version 1
// frame whose Segment row is absent".
func TestFrameLayoutSetsAsideAnOrphanFrame(t *testing.T) {
	fixture := newFrameFixture(t, func(db *sql.DB) {
		_, err := db.Exec(`PRAGMA foreign_keys = OFF`)
		must(t, err)
		_, err = db.Exec(`INSERT INTO frames VALUES ('ghost', 0, 1, 0, ?)`, []byte(schemaMarker(0)))
		must(t, err)
	})
	persistence := fixture.start(t)
	must(t, persistence.Start())
	if got := *fixture.warns; len(got) != 1 || !strings.Contains(got[0], "frame at 0 of Segment ghost") {
		t.Fatalf("set-aside logs %v", got)
	}
	rows := rowsOf(t, fixture.path, "SELECT segment_uuid, start_seq FROM frames_set_aside")
	if len(rows) != 1 || rows[0]["segment_uuid"] != "ghost" || rows[0]["start_seq"].(int64) != 0 {
		t.Fatalf("frames_set_aside %v", rows)
	}
}

// TestFrameLayoutCarriesReadableEventsAroundDamagedOnes pins DSH's "carries
// over the readable events of a frame in which other events are damaged, so
// reads that avoid those still succeed".
func TestFrameLayoutCarriesReadableEventsAroundDamagedOnes(t *testing.T) {
	layout := framedLayout(t)
	fixture := newFrameFixture(t, func(db *sql.DB) {
		lines := layout.root[:3]
		damaged := []string{lines[0], `{"type":`, schemaMarker(9)}
		_, err := db.Exec(`UPDATE frames SET codec = 0, payload = ? WHERE segment_uuid = 'seg-root' AND start_seq = 0`,
			[]byte(strings.Join(damaged, "\n")))
		must(t, err)
	})
	persistence := fixture.start(t)
	must(t, persistence.Start())
	if got := *fixture.warns; len(got) != 1 || !strings.Contains(got[0], "frame at 0 of Segment seg-root") {
		t.Fatalf("set-aside logs %v", got)
	}
	standIns := rowsOf(t, fixture.path, `SELECT group_concat(seq) AS stand_ins FROM (SELECT seq FROM events
		WHERE type = 'storage/unreadable' AND segment_id = (SELECT segment_id FROM segments WHERE segment_uuid = 'seg-root')
		ORDER BY seq)`)
	if len(standIns) != 1 || standIns[0]["stand_ins"] != "1,2" {
		t.Fatalf("stand-in sequences %v", standIns)
	}
	if stored := countRows(t, fixture.path,
		"SELECT COUNT(*) FROM events WHERE segment_id = (SELECT segment_id FROM segments WHERE segment_uuid = 'seg-root')"); stored != 5 {
		t.Fatalf("root events %d", stored)
	}
	if kept := countRows(t, fixture.path, "SELECT COUNT(*) FROM frames_set_aside"); kept != 1 {
		t.Fatalf("frames_set_aside %d", kept)
	}
	first, err := readThrough(t, persistence, "root", 0, 1)
	must(t, err)
	if !persistencetest.EqualEvents(first, persistencetest.Events(t, layout.root[0])) {
		t.Fatal("the first event changed")
	}
	tail, err := readThrough(t, persistence, "root", 3, 2)
	must(t, err)
	if !persistencetest.EqualEvents(tail, persistencetest.Events(t, layout.root[3:]...)) {
		t.Fatal("the events past the damage changed")
	}
	if _, err := readThrough(t, persistence, "root", 0, sessionpersistence.ReadAll); err == nil ||
		!strings.Contains(err.Error(), "stored event at index 1 is invalid") {
		t.Fatalf("a read through the damage: %v", err)
	}
}

// TestFrameLayoutRefusesASessionWhoseOnlyFrameIsSetAside pins DSH's "refuses a
// Session whose only frame is set aside instead of reading it as empty".
func TestFrameLayoutRefusesASessionWhoseOnlyFrameIsSetAside(t *testing.T) {
	fixture := newFrameFixture(t, func(db *sql.DB) {
		_, err := db.Exec(`UPDATE frames SET payload = ? WHERE segment_uuid = 'seg-grand'`, []byte("damaged"))
		must(t, err)
	})
	persistence := fixture.start(t)
	must(t, persistence.Start())
	snapshot, err := persistence.Stat(bg, "grand")
	must(t, err)
	if snapshot == nil || *snapshot.EventCount != 5 {
		t.Fatalf("grand snapshot %+v", snapshot)
	}
	if _, err := readThrough(t, persistence, "grand", 0, sessionpersistence.ReadAll); err == nil ||
		!strings.Contains(err.Error(), "stored event at index 4 is invalid") {
		t.Fatalf("a read of the set-aside Session: %v", err)
	}
	history := fixture.layout.history()
	events, err := readThrough(t, persistence, "child", 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(events, persistencetest.Events(t, history["child"]...)) {
		t.Fatal("the undamaged child changed")
	}
}

// TestFrameLayoutCreatesNoSetAsideTableWhenEveryFrameIsReadable pins DSH's
// "creates no set-aside table when every frame is readable".
func TestFrameLayoutCreatesNoSetAsideTableWhenEveryFrameIsReadable(t *testing.T) {
	fixture := newFrameFixture(t, nil)
	persistence := fixture.start(t)
	must(t, persistence.Start())
	db := openRaw(t, fixture.path)
	defer func() { _ = db.Close() }()
	for _, name := range names(t, db, "table") {
		if name == "frames_set_aside" {
			t.Fatal("the upgrade created frames_set_aside for a readable database")
		}
	}
}

// TestFrameLayoutLogsASetAsideFrameThroughTheProvider pins DSH's "logs each
// set-aside frame through the provider".
func TestFrameLayoutLogsASetAsideFrameThroughTheProvider(t *testing.T) {
	fixture := newFrameFixture(t, func(db *sql.DB) {
		_, err := db.Exec(`UPDATE frames SET end_seq = 6 WHERE segment_uuid = 'seg-root' AND start_seq = 3`)
		must(t, err)
	})
	persistence := fixture.start(t)
	must(t, persistence.Start())
	want := "The Session database upgrade set aside the frame at 3 of Segment seg-root, which holds data that cannot be read; " +
		"reads that reach it are refused: Error: SQLite frame at 3 holds 2 of its 3 recorded events"
	if got := *fixture.warns; len(got) != 1 || got[0] != want {
		t.Fatalf("set-aside log %q", got)
	}
}

// TestFrameLayoutAbortsWithoutTheFrameTables pins DSH's "aborts on a version 1
// database without the frame tables and leaves it unchanged".
func TestFrameLayoutAbortsWithoutTheFrameTables(t *testing.T) {
	fixture := bareVersionOneFixture(t)
	before := databaseContents(t, fixture.path)
	persistence := fixture.start(t)
	err := persistence.Start()
	if err == nil || HarnessCode(err) != "SESSION_STORAGE_UPGRADE" {
		t.Fatalf("upgrade refusal %v", err)
	}
	if cause := errors.Unwrap(err); cause == nil ||
		!strings.Contains(cause.Error(), "schema version 1 is stored without the tables of the frame layout") {
		t.Fatalf("refusal cause %v", errors.Unwrap(err))
	}
	if again := persistence.Start(); again == nil || again.Error() != err.Error() {
		t.Fatalf("the retained failure changed: %v", again)
	}
	if upgrades := upgradeNotices(*fixture.infos); !reflect.DeepEqual(upgrades, [][2]int{{1, 2}}) {
		t.Fatalf("upgrade notices %v", upgrades)
	}
	if after := databaseContents(t, fixture.path); !reflect.DeepEqual(after, before) {
		t.Fatal("a refused upgrade changed the database")
	}
}

// TestFrameLayoutRunsTheUpgradeAgainInANewStore pins DSH's "runs the upgrade
// again in a store constructed after the failed one".
func TestFrameLayoutRunsTheUpgradeAgainInANewStore(t *testing.T) {
	fixture := bareVersionOneFixture(t)
	first := fixture.start(t)
	if err := first.Start(); err == nil {
		t.Fatal("a version 1 database without the frame tables opened")
	}
	must(t, first.Close())
	drop := openRaw(t, fixture.path)
	_, err := drop.Exec(`DROP TABLE notes`)
	must(t, err)
	must(t, drop.Close())
	writeFrameLayout(t, fixture.path, nil)
	persistence, err := NewSqliteSessionPersistence(Config{Root: fixture.root}, nopJsonl{}, frameLogger{fixture.warns, fixture.infos})
	must(t, err)
	t.Cleanup(func() { _ = persistence.Close() })
	snapshot, err := persistence.Stat(bg, "root")
	must(t, err)
	if snapshot == nil || *snapshot.EventCount != 5 {
		t.Fatalf("root snapshot %+v", snapshot)
	}
	if upgrades := upgradeNotices(*fixture.infos); !reflect.DeepEqual(upgrades, [][2]int{{1, 2}, {1, 2}, {2, 3}}) {
		t.Fatalf("upgrade notices %v", upgrades)
	}
}

// upgradeNotices parses the provider's upgrade lines back into version pairs.
func upgradeNotices(infos []string) [][2]int {
	var out [][2]int
	for _, message := range infos {
		var from, to int
		if strings.HasPrefix(message, "Upgrading the Session database from schema version ") &&
			strings.Contains(message, " to ") {
			rest := strings.TrimPrefix(message, "Upgrading the Session database from schema version ")
			if _, err := fmt.Sscanf(rest, "%d to %d", &from, &to); err == nil {
				out = append(out, [2]int{from, to})
			}
		}
	}
	return out
}

// databaseContents collects everything a refused open must leave as it found
// it: the schema, the identity pragmas and every stored row.
func databaseContents(t *testing.T, path string) map[string]any {
	t.Helper()
	db := openRaw(t, path)
	defer func() { _ = db.Close() }()
	contents := map[string]any{}
	contents["schema"] = rowsOf(t, path, "SELECT type, name, sql FROM sqlite_schema ORDER BY name")
	var version, application int64
	must(t, db.QueryRow("PRAGMA user_version").Scan(&version))
	must(t, db.QueryRow("PRAGMA application_id").Scan(&application))
	contents["version"] = version
	contents["application"] = application
	for _, name := range names(t, db, "table") {
		contents["table:"+name] = rowsOf(t, path, `SELECT * FROM "`+name+`"`)
	}
	return contents
}
