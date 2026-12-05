// Port of DSH packages/session/session-persistence-sqlite/src/derive.ts.
//
// Derived tables: narrow, rebuildable tables of facts read out of events,
// keyed by the event they describe. A Derivation declares one table and a
// pure function from an event to that table's row; DerivedTables owns the
// key columns, the per-Session view, versioning and rebuilding. Events
// remain the only authority: a derived table can be dropped and refilled.

package sessionpersistencesqlite

import (
	"fmt"
	"regexp"
	"strings"
	"sync"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// DerivedValue is a value a derivation stores in one column: string, a JSON
// number (float64, bound as an integer when integral), or nil.
type DerivedValue = any

// Column is one derived column name with its SQLite type and constraints.
type Column struct{ Name, Type string }

// View is one further view: name and SELECT body (read lazily).
type View struct {
	Name   string
	Select func() string
}

// Derivation is one derived table and the events it is read from. A
// derivation is trusted package code: its column types and view statements
// become SQL text unchanged.
type Derivation struct {
	// Name is the table name; the store also creates the view `session_<name>`.
	Name string
	// Version changes whenever Types, Columns, Indexes, Views or Derive change.
	Version int
	// Types are the event types this derivation reads.
	Types []string
	// Columns in stored order.
	Columns []Column
	// Indexes are secondary indexes, each a list of this table's columns.
	Indexes [][]string
	// Views are further views over this table and earlier derivations.
	Views []View
	// Derive reads one row out of an event (the stored envelope). ok false
	// yields no row; an error skips the row and is reported.
	Derive func(event *sf.Object) (values []DerivedValue, ok bool, err error)
}

// DerivationFailure is one failure that left derived tables without a row,
// or stopped their rebuild. Kind is `row`, `event` or `rebuild`.
type DerivationFailure struct {
	Kind       string
	Derivation string
	Seq        int64
	Segment    *int64
	EventNo    int64
	Err        error
}

// derivedRow is one derivation's values for one event.
type derivedRow struct {
	derivation *Derivation
	values     []DerivedValue
}

var identifierRE = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// rebuildChunkEvents bounds the events one rebuild transaction reads.
const rebuildChunkEvents = 500

func identifier(value string) {
	if !identifierRE.MatchString(value) {
		panic(fmt.Sprintf(`derived table identifier "%s" must be lowercase snake case`, value))
	}
}

func indexName(d *Derivation, columns []string) string {
	return d.Name + "_by_" + strings.Join(columns, "_")
}

// objects lists every SQLite object one derivation owns.
func objects(d *Derivation) []string {
	out := []string{d.Name, "session_" + d.Name}
	for _, columns := range d.Indexes {
		out = append(out, indexName(d, columns))
	}
	for _, view := range d.Views {
		out = append(out, view.Name)
	}
	return out
}

// DerivedTables is the derived tables of one store.
type DerivedTables struct {
	derivations []*Derivation
	report      func(DerivationFailure)
	sql         SqlFiles
	byType      map[string][]*Derivation
	mu          sync.Mutex
	reported    map[string]bool
}

// NewDerivedTables validates every identifier (panics like DSH's TypeError).
func NewDerivedTables(derivations []*Derivation, report func(DerivationFailure), sql SqlFiles) *DerivedTables {
	t := &DerivedTables{derivations: derivations, report: report, sql: sql, byType: map[string][]*Derivation{}, reported: map[string]bool{}}
	for _, d := range derivations {
		identifier(d.Name)
		for _, column := range d.Columns {
			identifier(column.Name)
		}
		for _, index := range d.Indexes {
			for _, column := range index {
				identifier(column)
			}
		}
		for _, view := range d.Views {
			identifier(view.Name)
		}
		for _, typ := range d.Types {
			t.byType[typ] = append(t.byType[typ], d)
		}
	}
	return t
}

func (t *DerivedTables) fail(failure DerivationFailure) {
	key := failure.Kind
	if failure.Kind == "row" {
		key = "row " + failure.Derivation
	}
	t.mu.Lock()
	seen := t.reported[key]
	t.reported[key] = true
	t.mu.Unlock()
	if !seen {
		t.report(failure)
	}
}

func (t *DerivedTables) names() string {
	names := make([]any, len(t.derivations))
	for i, d := range t.derivations {
		names[i] = d.Name
	}
	return sf.Stringify(names)
}

// install creates every missing table, view and index, schedules a rebuild
// for each table that is missing or whose stored version differs, and marks
// each stored table without a derivation here as behind, inside the
// caller's write transaction.
func (t *DerivedTables) install(db *conn, populated bool) error {
	if _, err := db.exec(t.sql.Text("derived/create-registry")); err != nil {
		return err
	}
	if _, err := db.run(t.sql.Text("derived/mark-unmaintained-behind"), t.names()); err != nil {
		return err
	}
	registered, err := db.all(t.sql.Text("derived/registered-versions"))
	if err != nil {
		return err
	}
	stored := map[string]int64{}
	for _, r := range registered {
		name, ok1 := r["name"].(string)
		version, ok2 := r.int("version")
		if !ok1 || !ok2 {
			return &zodIssue{"derivations", "invalid registry row"}
		}
		stored[name] = version
	}
	objectRows, err := db.all(t.sql.Text("store/object-names"))
	if err != nil {
		return err
	}
	present := map[string]bool{}
	for _, r := range objectRows {
		name, _ := r.str("name")
		present[name] = true
	}
	var stale []*Derivation
	for _, d := range t.derivations {
		version, ok := stored[d.Name]
		complete := true
		for _, name := range objects(d) {
			if !present[name] {
				complete = false
			}
		}
		if !ok || version != int64(d.Version) || !complete {
			stale = append(stale, d)
		}
	}
	for i := len(stale) - 1; i >= 0; i-- {
		d := stale[i]
		for j := len(d.Views) - 1; j >= 0; j-- {
			if _, err := db.exec("DROP VIEW IF EXISTS " + d.Views[j].Name); err != nil {
				return err
			}
		}
		if _, err := db.exec("DROP VIEW IF EXISTS session_" + d.Name); err != nil {
			return err
		}
		for _, index := range d.Indexes {
			if _, err := db.exec("DROP INDEX IF EXISTS " + indexName(d, index)); err != nil {
				return err
			}
		}
		if _, err := db.exec("DROP TABLE IF EXISTS " + d.Name); err != nil {
			return err
		}
	}
	for _, d := range stale {
		name := d.Name
		columns := make([]string, len(d.Columns))
		for i, column := range d.Columns {
			columns[i] = column.Name + " " + column.Type + ","
		}
		indexes := make([]string, len(d.Indexes))
		for i, index := range d.Indexes {
			indexes[i] = "CREATE INDEX " + indexName(d, index) + " ON " + name + "(" + strings.Join(index, ", ") + ");"
		}
		views := make([]string, len(d.Views))
		for i, view := range d.Views {
			views[i] = "CREATE VIEW " + view.Name + " AS " + view.Select() + ";"
		}
		// Same text as DSH's template literal, whitespace included.
		ddl := "CREATE TABLE " + name + " (\n" +
			"        segment_id INTEGER NOT NULL, seq INTEGER NOT NULL,\n" +
			"        " + strings.Join(columns, " ") + "\n" +
			"        PRIMARY KEY(segment_id, seq)) STRICT, WITHOUT ROWID;\n" +
			"        " + strings.Join(indexes, " ") + "\n" +
			"        CREATE VIEW session_" + name + " AS SELECT p.session_id, d.* FROM session_segments p\n" +
			"          JOIN " + name + " d ON d.segment_id = p.segment_id AND d.seq < p.end_seq;\n" +
			"        " + strings.Join(views, " ")
		if _, err := db.exec(ddl); err != nil {
			return err
		}
		var cursor any
		if populated {
			cursor = int64(0)
		}
		if _, err := db.run(t.sql.Text("derived/record-derivation"), name, d.Version, cursor); err != nil {
			return err
		}
	}
	statistics, err := db.get(t.sql.Text("store/has-statistics"))
	if err != nil {
		return err
	}
	if statistics == nil {
		if _, err := db.exec(t.sql.Text("store/analyze")); err != nil {
			return err
		}
	}
	return nil
}

// rows derives the rows of one event before its transaction.
func (t *DerivedTables) rows(event *sf.Object, segment *int64, wanted func(*Derivation) bool) []derivedRow {
	var out []derivedRow
	typ, _ := event.At("type").(string)
	seq, _ := sf.AsNumber(event.At("seq"))
	for _, d := range t.byType[typ] {
		if wanted != nil && !wanted(d) {
			continue
		}
		values, ok, err := d.Derive(event)
		if err != nil {
			t.fail(DerivationFailure{Kind: "row", Derivation: d.Name, Seq: int64(seq), Segment: segment, Err: err})
			continue
		}
		if ok {
			out = append(out, derivedRow{derivation: d, values: values})
		}
	}
	return out
}

func bindValue(v DerivedValue) any {
	if f, ok := v.(float64); ok && f == float64(int64(f)) {
		return int64(f)
	}
	return v
}

// insert stores derived rows beside their event, replacing a row a rebuild
// already wrote. A refused row is reported and skipped; an error that ended
// the transaction propagates.
func (t *DerivedTables) insert(db *conn, segment, seq int64, rows []derivedRow) error {
	for _, r := range rows {
		bound := []any{segment, seq}
		for _, v := range r.values {
			bound = append(bound, bindValue(v))
		}
		query := "INSERT OR REPLACE INTO " + r.derivation.Name + " VALUES (?, ?" + strings.Repeat(", ?", len(r.derivation.Columns)) + ")"
		if _, err := db.run(query, bound...); err != nil {
			if !db.isTransaction() {
				return err
			}
			s := segment
			t.fail(DerivationFailure{Kind: "row", Derivation: r.derivation.Name, Seq: seq, Segment: &s, Err: err})
		}
	}
	return nil
}

// rebuild derives one bounded run of stored events for the tables that are
// behind, inside the caller's write transaction; it reports whether any
// table is still behind.
func (t *DerivedTables) rebuild(db *conn) (bool, error) {
	trailing, err := db.all(t.sql.Text("derived/tables-behind"))
	if err != nil {
		return false, err
	}
	behind := map[*Derivation]int64{}
	var minimum int64 = -1
	for _, r := range trailing {
		name, _ := r["name"].(string)
		cursor, ok := r.int("cursor")
		if !ok {
			return false, &zodIssue{"cursor", "expected integer"}
		}
		for _, d := range t.derivations {
			if d.Name == name {
				behind[d] = cursor
				if minimum < 0 || cursor < minimum {
					minimum = cursor
				}
			}
		}
	}
	if len(behind) == 0 {
		return false, nil
	}
	types := make([]any, 0, len(t.byType))
	for _, d := range t.derivations {
		for _, typ := range d.Types {
			if !containsAny(types, typ) {
				types = append(types, typ)
			}
		}
	}
	stored, err := db.all(t.sql.Text("derived/events-after"), minimum, sf.Stringify(types), rebuildChunkEvents)
	if err != nil {
		return false, err
	}
	var scanned int64
	for _, raw := range stored {
		eventNo, _ := raw.int("event_no")
		segment, _ := raw.int("segment_id")
		r, err := parseEventRow(raw)
		if err != nil {
			return false, err
		}
		scanned = eventNo
		value, err := decodeRow(r)
		var event *sf.Object
		if err == nil {
			event, err = decodeEnvelope(value)
		}
		if err != nil {
			t.fail(DerivationFailure{Kind: "event", EventNo: eventNo, Err: err})
			continue
		}
		due := func(d *Derivation) bool {
			cursor, ok := behind[d]
			return ok && cursor < eventNo
		}
		seg := segment
		if err := t.insert(db, segment, r.Seq, t.rows(event, &seg, due)); err != nil {
			return false, err
		}
	}
	caughtUp := len(stored) < rebuildChunkEvents
	for d, cursor := range behind {
		var next any
		if !caughtUp {
			next = max(scanned, cursor)
		}
		if _, err := db.run(t.sql.Text("derived/advance-cursor"), next, d.Name); err != nil {
			return false, err
		}
	}
	return !caughtUp, nil
}

func containsAny(values []any, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}
