// Port of the remaining DSH
// session-persistence-sqlite/tests/schema.spec.ts sections: planner statistics
// after a write, a database this build itself wrote reopening unchanged, the
// current schema's exact objects and columns, and the ordered upgrade-step
// machinery (one step per version, stored-version skipping, the step notice,
// unreadable versions, missing tables and the wrapped step failure).

package sessionpersistencesqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

func TestSchemaPlannerStatisticsAfterAWrite(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	writer, err := store.Create(bg, persistencetest.Meta("statistics", ""), nil)
	must(t, err)
	for seq := 0; seq < 200; seq++ {
		event := persistencetest.Events(t, fmt.Sprintf(`{"type":"tool/call","seq":%d,"time":%d,"data":{"turn":1,"step":0,"callId":"call-%d","name":"read_file","arguments":"{}"}}`, seq, seq, seq))[0]
		must(t, writer.Append(bg, []session.SessionEvent{event}))
	}
	must(t, writer.Flush(bg))
	must(t, writer.Close())
	must(t, store.Close())

	db := schemaDatabase(t, store.Path)
	rows, err := db.Query(`SELECT tbl, stat FROM sqlite_stat1`)
	must(t, err)
	defer rows.Close()
	statistics := map[string]string{}
	for rows.Next() {
		var table, stat string
		must(t, rows.Scan(&table, &stat))
		statistics[table] = stat
	}
	must(t, rows.Err())
	for _, table := range []string{"events", "tool_calls"} {
		if stat, ok := statistics[table]; !ok || !strings.HasPrefix(stat, "200") {
			t.Fatalf("%s statistics %q (all %v)", table, stat, statistics)
		}
	}
	var calls int
	must(t, db.QueryRow(`SELECT COUNT(*) FROM tool_calls`).Scan(&calls))
	if calls != 200 {
		t.Fatalf("tool_calls rows %d", calls)
	}
}

func schemaLayout(t *testing.T, path string) []string {
	t.Helper()
	db := schemaDatabase(t, path)
	rows, err := db.Query(`SELECT m.type, m.name,
		(SELECT group_concat(c.name, ' ') FROM pragma_table_xinfo(m.name) c) AS columns
		FROM sqlite_schema m WHERE m.name NOT LIKE 'sqlite_%' ORDER BY m.type, m.name`)
	must(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var kind, name string
		var columns sql.NullString
		must(t, rows.Scan(&kind, &name, &columns))
		out = append(out, fmt.Sprintf("%s %s [%s]", kind, name, columns.String))
	}
	must(t, rows.Err())
	return out
}

func TestSchemaCurrentObjectsAndColumns(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	writer, err := store.Create(bg, persistencetest.Meta("fresh", "/work"), nil)
	must(t, err)
	must(t, writer.Append(bg, coldBatch(t, 1)))
	must(t, writer.Close())
	must(t, store.Close())
	// DSH's "derived tables aside": the derived tables and their views are
	// installed by BuiltinDerivations at open, so this layout skips them.
	derived := map[string]bool{
		"compactions": true, "derivations": true, "llm_calls": true, "tool_calls": true, "tool_results": true,
		"tool_results_by_segment_id_call_seq": true, "session_compactions": true, "session_llm_calls": true,
		"session_tool_calls": true, "session_tool_results": true, "session_tools": true,
	}
	var got []string
	for _, line := range schemaLayout(t, store.Path) {
		fields := strings.Fields(line)
		if len(fields) > 1 && derived[fields[1]] {
			continue
		}
		got = append(got, line)
	}
	want := []string{
		"index events_by_type []",
		"index segments_by_parent []",
		"table cold_segments [segment_id archive sha256 bytes]",
		"table events [event_no segment_id seq type time surface_op source_seqs ignorable codec data]",
		"table segment_paths [segment_id member_id end_seq]",
		"table segments [segment_id segment_uuid parent_id base_seq]",
		"table sessions [session_key session_id header head_segment_id inherited_count created_at cwd parent_session origin agent_preset last_opened_at]",
		"trigger events_no_delete []",
		"trigger events_no_update []",
		"trigger paths_no_delete []",
		"trigger paths_no_update []",
		"trigger segments_index_paths []",
		"trigger segments_no_reparent []",
		"view segment_extents [segment_id segment_uuid parent_id base_seq event_count]",
		"view session_events [session_id seq type time surface_op source_seqs ignorable codec data segment_id event_no]",
		"view session_heads [session_id header head_segment_id head_segment_uuid inherited_count base_seq event_count]",
		"view session_segments [session_id segment_id end_seq]",
		"view session_summary [session_id created_at cwd parent_session origin agent_preset inherited_count event_count last_event_time]",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("layout:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestSchemaAcceptsItsOwnDatabaseAgain(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	writer, err := store.Create(bg, persistencetest.Meta("kept", ""), nil)
	must(t, err)
	must(t, writer.Append(bg, coldBatch(t, 2)))
	must(t, writer.Close())
	must(t, store.Close())
	before := schemaLayout(t, store.Path)

	reopened := newRawStore(t, root, nil)
	snapshot, err := reopened.Stat(bg, "kept")
	must(t, err)
	if snapshot == nil || snapshot.EventCount == nil || *snapshot.EventCount != 2 {
		t.Fatalf("snapshot %+v", snapshot)
	}
	must(t, reopened.Close())
	after := schemaLayout(t, store.Path)
	if strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Fatalf("reopening changed the schema:\n%s\n->\n%s", strings.Join(before, "\n"), strings.Join(after, "\n"))
	}
}

// migrationDB opens a database file and stamps it with version and the current
// application id, so the upgrade-step cases start from a known stored version.
func migrationDB(t *testing.T, path string, version int) *conn {
	t.Helper()
	must(t, ensureParentDirectory(path))
	db, err := sql.Open("sqlite", path)
	must(t, err)
	defer func() { _ = db.Close() }()
	_, err = db.Exec(SqlFiles{}.Text(fmt.Sprintf("schema/v%d", SchemaVersion)))
	must(t, err)
	_, err = db.Exec(fmt.Sprintf("PRAGMA application_id = %d; PRAGMA user_version = %d", ApplicationID, version))
	must(t, err)
	connection, err := openConn(path, 0)
	must(t, err)
	t.Cleanup(func() { connection.close() })
	return connection
}

func ensureParentDirectory(path string) error {
	return os.MkdirAll(filepath.Dir(path), 0o700)
}

func migrationOptions(path string, onStep func(Migration)) MigrationOptions {
	return MigrationOptions{Path: path, Compression: CompressionNone, SQL: SqlFiles{}, OnStep: onStep,
		OnSetAside: func(string, error) {}}
}

func TestSchemaOneStepPerVersion(t *testing.T) {
	var steps [][2]int
	for _, migration := range Migrations {
		steps = append(steps, [2]int{migration.From, migration.To})
	}
	if len(steps) != SchemaVersion-1 {
		t.Fatalf("steps %v for version %d", steps, SchemaVersion)
	}
	for index, step := range steps {
		if step[0] != index+1 || step[1] != index+2 {
			t.Fatalf("step %d is %v", index, step)
		}
	}
}

func TestSchemaAppliesStepsInOrder(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "sessions.sqlite")
	db := migrationDB(t, path, 0)
	var seen []int
	steps := []Migration{
		{From: 1, To: 2, Apply: func(*conn, MigrationOptions) error { seen = append(seen, 1); return nil }},
		{From: 0, To: 1, Apply: func(*conn, MigrationOptions) error { seen = append(seen, 0); return nil }},
		{From: 2, To: 3, Apply: func(*conn, MigrationOptions) error { seen = append(seen, 2); return nil }},
	}
	must(t, prepareSchema(db, migrationOptions(path, func(Migration) {}), steps))
	if fmt.Sprint(seen) != "[0 1 2]" {
		t.Fatalf("steps ran in order %v", seen)
	}
	if stored := storedVersion(t, path); stored != SchemaVersion {
		t.Fatalf("stored version %d", stored)
	}
}

func TestSchemaSkipsStepsBelowTheStoredVersion(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "sessions.sqlite")
	db := migrationDB(t, path, 1)
	var seen []int
	steps := []Migration{
		{From: 0, To: 1, Apply: func(*conn, MigrationOptions) error { seen = append(seen, 0); return nil }},
		{From: 1, To: 2, Apply: func(*conn, MigrationOptions) error { seen = append(seen, 1); return nil }},
		{From: 2, To: 3, Apply: func(*conn, MigrationOptions) error { seen = append(seen, 2); return nil }},
	}
	must(t, prepareSchema(db, migrationOptions(path, func(Migration) {}), steps))
	if fmt.Sprint(seen) != "[1 2]" {
		t.Fatalf("steps %v", seen)
	}
	// Running it again at the current version runs nothing.
	must(t, prepareSchema(db, migrationOptions(path, func(Migration) {}), steps))
	if fmt.Sprint(seen) != "[1 2]" {
		t.Fatalf("second run %v", seen)
	}
}

func TestSchemaNotifiesEachStepBeforeItRuns(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "sessions.sqlite")
	db := migrationDB(t, path, 0)
	var order []string
	steps := make([]Migration, 0, SchemaVersion)
	for from := 0; from < SchemaVersion; from++ {
		value := from
		steps = append(steps, Migration{From: value, To: value + 1, Apply: func(*conn, MigrationOptions) error {
			order = append(order, fmt.Sprintf("apply %d", value))
			return nil
		}})
	}
	options := migrationOptions(path, func(step Migration) { order = append(order, fmt.Sprintf("notice %d to %d", step.From, step.To)) })
	must(t, prepareSchema(db, options, steps))
	want := []string{"notice 0 to 1", "apply 0", "notice 1 to 2", "apply 1", "notice 2 to 3", "apply 2"}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("order %v", order)
	}
}

func TestSchemaRefusesAVersionNoStepReads(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "sessions.sqlite")
	db := migrationDB(t, path, 1)
	var seen []int
	steps := []Migration{{From: 0, To: 1, Apply: func(*conn, MigrationOptions) error { seen = append(seen, 0); return nil }}}
	err := prepareSchema(db, migrationOptions(path, func(Migration) {}), steps)
	if err == nil || harnessCode(err) != "SESSION_STORAGE_FORMAT" ||
		!strings.Contains(err.Error(), "has schema version 1, which this build cannot upgrade") {
		t.Fatalf("refusal %v", err)
	}
	if len(seen) != 0 {
		t.Fatalf("a step ran: %v", seen)
	}
	if stored := storedVersion(t, path); stored != 1 {
		t.Fatalf("stored version changed to %d", stored)
	}
}

func TestSchemaRefusesMissingTablesAtTheCurrentVersion(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "sessions.sqlite")
	db, err := openConn(path, 0)
	must(t, err)
	defer db.close()
	_, err = db.exec(`CREATE TABLE notes (body TEXT); PRAGMA application_id = ` + itoa(int(ApplicationID)) + `; PRAGMA user_version = 3`)
	must(t, err)
	steps := []Migration{{From: 2, To: 3, Apply: func(*conn, MigrationOptions) error { return nil }}}
	err = prepareSchema(db, migrationOptions(path, func(Migration) {}), steps[:0])
	if err == nil || harnessCode(err) != "SESSION_STORAGE_FORMAT" ||
		!strings.Contains(err.Error(), "has schema version 3 without its tables") {
		t.Fatalf("refusal %v", err)
	}
}

func TestSchemaWrapsAStepFailure(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "sessions.sqlite")
	db := migrationDB(t, path, 0)
	refused := errors.New("step refused")
	steps := []Migration{
		{From: 0, To: 1, Apply: func(*conn, MigrationOptions) error { return nil }},
		{From: 1, To: 2, Apply: func(*conn, MigrationOptions) error { return refused }},
	}
	// The caller's rollback leaves the stored version untouched.
	_, err := db.exec("BEGIN IMMEDIATE")
	must(t, err)
	failure := prepareSchema(db, migrationOptions(path, func(Migration) {}), steps)
	_, rollbackErr := db.exec("ROLLBACK")
	must(t, rollbackErr)
	if failure == nil || harnessCode(failure) != "SESSION_STORAGE_UPGRADE" || !errors.Is(failure, refused) {
		t.Fatalf("step failure %v", failure)
	}
	if !strings.Contains(failure.Error(), `from schema version 1 to 2 failed`) {
		t.Fatalf("step failure message %q", failure.Error())
	}
	if stored := storedVersion(t, path); stored != 0 {
		t.Fatalf("stored version %d", stored)
	}
}

func harnessCode(err error) string {
	code, _ := dsherror.CodeOf(err)
	return code
}

func storedVersion(t *testing.T, path string) int {
	t.Helper()
	db := schemaDatabase(t, path)
	var version int
	must(t, db.QueryRow(`PRAGMA user_version`).Scan(&version))
	return version
}

var _ = session.SessionFormatVersion
var _ = sessionpersistence.AccessRead
