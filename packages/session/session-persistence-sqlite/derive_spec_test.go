// Port of the derivation cases of DSH
// session-persistence-sqlite/tests/derive.spec.ts: the built-in derivations
// read model calls, tool calls, tool results and compactions from the event
// they describe and yield no row without the members they need; the derived
// table machinery refuses non-snake-case identifiers, creates an extra
// derivation's table/indexes/views, and refills a table whose version changed.

package sessionpersistencesqlite

import (
	"reflect"
	"testing"
	"time"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// deriveRow runs one built-in derivation over one event literal.
func deriveRow(t *testing.T, name, event string) ([]DerivedValue, bool) {
	t.Helper()
	sql := SqlFiles{}
	var chosen *Derivation
	for _, derivation := range BuiltinDerivations(sql) {
		if derivation.Name == name {
			chosen = derivation
		}
	}
	if chosen == nil {
		t.Fatalf("missing derivation %s", name)
	}
	value, err := sf.ParseJSON([]byte(event))
	must(t, err)
	object, ok := sf.AsObject(value)
	if !ok {
		t.Fatalf("event %s is not an object", event)
	}
	values, hit, deriveErr := chosen.Derive(object)
	must(t, deriveErr)
	return values, hit
}

// TestDeriveBuiltinModelCalls ports DSH "reads a model call and its token usage
// from an assistant message and a compaction summary" and "yields no model call
// for a message without usage or a summary without its route".
func TestDeriveBuiltinModelCalls(t *testing.T) {
	values, ok := deriveRow(t, "llm_calls", `{"type":"assistant/message","seq":4,"time":104,"data":{"turn":1,"step":2,"stream":[],
		"usage":{"inputTokens":10,"outputTokens":5,"cacheReadTokens":3},
		"message":{"role":"assistant","id":"a4","content":[{"type":"text","text":"answer"}],"source":{"kind":"model","provider":"deepseek","model":"deepseek-chat"}}}}`)
	if !ok || !reflect.DeepEqual(values, []DerivedValue{104.0, "deepseek", "deepseek-chat", 1.0, 2.0, 10.0, 5.0, 3.0, nil, nil}) {
		t.Fatalf("assistant call %v %v", values, ok)
	}
	values, ok = deriveRow(t, "llm_calls", `{"type":"compaction/summary","seq":7,"time":70,"data":{"provider":"deepseek","model":"deepseek-reasoner",
		"usage":{"inputTokens":40,"outputTokens":8,"cacheWriteTokens":2,"reasoningTokens":6},
		"shadowedTokenCount":900,"shadowedRange":{"start":2,"end":9},"shadowedSeqs":[2,9]}}`)
	if !ok || !reflect.DeepEqual(values, []DerivedValue{70.0, "deepseek", "deepseek-reasoner", nil, nil, 40.0, 8.0, nil, 2.0, 6.0}) {
		t.Fatalf("summary call %v %v", values, ok)
	}
	// A message without usage yields no row.
	if _, ok := deriveRow(t, "llm_calls", `{"type":"assistant/message","seq":4,"time":104,"data":{"turn":1,"step":2,"stream":[],
		"message":{"role":"assistant","id":"a4","content":[],"source":{"kind":"model","provider":"deepseek","model":"deepseek-chat"}}}}`); ok {
		t.Fatal("unmetered message produced a row")
	}
	// A summary without its route yields no row.
	if _, ok := deriveRow(t, "llm_calls", `{"type":"compaction/summary","seq":7,"time":70,"data":{"model":"deepseek-reasoner",
		"usage":{"inputTokens":40,"outputTokens":8},"shadowedTokenCount":900,"shadowedRange":{"start":2,"end":9}}}`); ok {
		t.Fatal("routeless summary produced a row")
	}
	if _, ok := deriveRow(t, "llm_calls", `{"type":"compaction/summary","seq":7,"time":70,"data":null}`); ok {
		t.Fatal("null summary produced a row")
	}
}

// TestDeriveBuiltinToolCalls ports DSH "reads a tool call and yields none for a
// call without a name".
func TestDeriveBuiltinToolCalls(t *testing.T) {
	values, ok := deriveRow(t, "tool_calls", `{"type":"tool/call","seq":3,"time":103,"data":{"turn":1,"step":0,"callId":"call-3","name":"read_file","arguments":"{}"}}`)
	if !ok || !reflect.DeepEqual(values, []DerivedValue{103.0, "read_file", 1.0, 0.0}) {
		t.Fatalf("tool call %v %v", values, ok)
	}
	if _, ok := deriveRow(t, "tool_calls", `{"type":"tool/call","seq":3,"time":0,"data":{"turn":1,"step":0}}`); ok {
		t.Fatal("nameless call produced a row")
	}
}

// TestDeriveBuiltinToolResults ports DSH "reads a tool result with its call
// sequence, error flag and error code" and "leaves the call of a result that
// replaces an earlier result unnamed".
func TestDeriveBuiltinToolResults(t *testing.T) {
	plain := `{"type":"tool/result","surfaceOp":"append","sourceEventSeqs":[3],"seq":5,"time":105,"data":{"turn":1,"step":0,
		"message":{"role":"tool","id":"r5","content":[{"type":"text","text":"done"}],"source":{"kind":"tool","callId":"call-3"},"toolCallId":"call-3","isError":false}}}`
	values, ok := deriveRow(t, "tool_results", plain)
	if !ok || !reflect.DeepEqual(values, []DerivedValue{105.0, 3.0, 0.0, nil}) {
		t.Fatalf("tool result %v %v", values, ok)
	}
	failed := `{"type":"tool/result","surfaceOp":"append","sourceEventSeqs":[3],"seq":5,"time":105,"data":{"turn":1,"step":0,
		"message":{"role":"tool","id":"r5","content":[{"type":"text","text":"done"}],"source":{"kind":"tool","callId":"call-3"},"toolCallId":"call-3","isError":true},"error":{"name":"ToolError","code":"ENOENT"}}}`
	values, ok = deriveRow(t, "tool_results", failed)
	if !ok || !reflect.DeepEqual(values, []DerivedValue{105.0, 3.0, 1.0, "ENOENT"}) {
		t.Fatalf("failed tool result %v %v", values, ok)
	}
	// A result that replaces an earlier result cites that result, not a call.
	replacing := `{"type":"tool/result","surfaceOp":{"op":"replace","startSeq":5,"endSeq":5},"sourceEventSeqs":[5],"seq":6,"time":106,"data":{"turn":1,"step":0,
		"message":{"role":"tool","id":"r5","content":[{"type":"text","text":"done"}],"source":{"kind":"tool","callId":"call-3"},"toolCallId":"call-3","isError":false}}}`
	values, ok = deriveRow(t, "tool_results", replacing)
	if !ok || !reflect.DeepEqual(values, []DerivedValue{106.0, nil, 0.0, nil}) {
		t.Fatalf("replacing tool result %v %v", values, ok)
	}
}

// TestDeriveBuiltinCompactions ports DSH "reads a prune and a summary as
// compactions and yields none without a shadowed range".
func TestDeriveBuiltinCompactions(t *testing.T) {
	values, ok := deriveRow(t, "compactions", `{"type":"compaction/prune","seq":8,"time":80,"data":{"shadowedTokenCount":12,"shadowedRange":{"start":1,"end":4},"shadowedSeqs":[1,4]}}`)
	if !ok || !reflect.DeepEqual(values, []DerivedValue{80.0, "prune", 12.0, 1.0, 4.0}) {
		t.Fatalf("prune %v %v", values, ok)
	}
	values, ok = deriveRow(t, "compactions", `{"type":"compaction/summary","seq":9,"time":90,"data":{"shadowedTokenCount":7,"shadowedRange":{"start":2,"end":3}}}`)
	if !ok || !reflect.DeepEqual(values, []DerivedValue{90.0, "summary", 7.0, 2.0, 3.0}) {
		t.Fatalf("summary %v %v", values, ok)
	}
	if _, ok := deriveRow(t, "compactions", `{"type":"compaction/prune","seq":10,"time":100,"data":{"shadowedTokenCount":7}}`); ok {
		t.Fatal("rangeless compaction produced a row")
	}
}

// TestDeriveRefusesNonSnakeCaseIdentifiers ports the `it.each` tables of DSH
// "rejects ..." over derivation names, columns, indexes and view names: the
// identifier gate panics like DSH's TypeError.
func TestDeriveRefusesNonSnakeCaseIdentifiers(t *testing.T) {
	sql := SqlFiles{}
	for _, c := range []struct {
		name   string
		derive []*Derivation
	}{
		{"an uppercase table name", []*Derivation{{Name: "Titles", Version: 1, Types: []string{"session/title"}}}},
		{"a hyphenated table name", []*Derivation{{Name: "ti-tles", Version: 1, Types: []string{"session/title"}}}},
		{"a leading-digit table name", []*Derivation{{Name: "1titles", Version: 1, Types: []string{"session/title"}}}},
		{"an uppercase column", []*Derivation{{Name: "titles", Version: 1, Types: []string{"session/title"}, Columns: []Column{{"Text", "TEXT"}}}}},
		{"an uppercase index column", []*Derivation{{Name: "titles", Version: 1, Types: []string{"session/title"},
			Columns: []Column{{"text", "TEXT"}}, Indexes: [][]string{{"Text"}}}}},
		{"an uppercase view name", []*Derivation{{Name: "titles", Version: 1, Types: []string{"session/title"},
			Columns: []Column{{"text", "TEXT"}}, Views: []View{{Name: "SessionTitles", Select: func() string { return "SELECT 1" }}}}}},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatalf("%s: expected a panic", c.name)
				}
			}()
			NewDerivedTables(c.derive, func(DerivationFailure) {}, sql)
		}()
	}
}

// TestDeriveExtraTableObjects ports DSH "creates the table, indexes and views
// of an extra derivation" and "drops a table of another version and refills it
// from stored events": the derived shape follows the derivation and a version
// bump rebuilds it.
func TestDeriveExtraTableObjects(t *testing.T) {
	root := t.TempDir()
	titles := func(version int, column string) []*Derivation {
		return []*Derivation{{
			Name: "titles", Version: version, Types: []string{"session/title"},
			Columns: []Column{{column, "TEXT NOT NULL"}},
			Indexes: [][]string{{"segment_id", column}},
			Views:   []View{{Name: "session_titles_by_length", Select: func() string { return "SELECT * FROM titles" }}},
			Derive: func(event *sf.Object) ([]DerivedValue, bool, error) {
				title := field(event.At("data"), "title")
				text, ok := title.(string)
				return []DerivedValue{text}, ok, nil
			},
		}}
	}
	store := newRawStore(t, root, func(options *SqliteStoreOptions) { options.Derivations = titles(1, "title") })
	must(t, store.Start())
	names := objectNames(t, store)
	for _, want := range []string{"titles", "session_titles", "titles_by_segment_id_title", "session_titles_by_length"} {
		if !containsString(names, want) {
			t.Fatalf("missing derived object %q (have %v)", want, names)
		}
	}
	writer, err := store.Create(bg, persistencetest.Meta("derived", ""), nil)
	must(t, err)
	events := persistencetest.Events(t, `{"type":"session/title","seq":0,"time":0,"data":{"title":"first","messageSeqs":[],"source":{"kind":"user"}}}`)
	must(t, writer.Append(bg, events))
	must(t, writer.Close())
	must(t, store.Close())

	// A version bump drops the old table and refills it from stored events.
	second := newRawStore(t, root, func(options *SqliteStoreOptions) { options.Derivations = titles(2, "title") })
	must(t, second.Start())
	waitForDerivedCursor(t, second)
	rows := derivedTitles(t, second)
	if !reflect.DeepEqual(rows, []string{"first"}) {
		t.Fatalf("refilled rows %v", rows)
	}
	must(t, second.Close())
}

// objectNames lists the SQLite objects of one started store.
func objectNames(t *testing.T, store *SqliteStore) []string {
	t.Helper()
	db, err := store.database()
	must(t, err)
	var names []string
	must(t, store.withDB(db, func() error {
		rows, err := db.all(store.sql("store/object-names"))
		if err != nil {
			return err
		}
		for _, row := range rows {
			name, _ := row.str("name")
			names = append(names, name)
		}
		return nil
	}))
	return names
}

// derivedTitles reads the extra derivation's rows once it has caught up.
func derivedTitles(t *testing.T, store *SqliteStore) []string {
	t.Helper()
	db, err := store.database()
	must(t, err)
	out := []string{}
	must(t, store.withDB(db, func() error {
		rows, err := db.all("SELECT title FROM titles ORDER BY seq")
		if err != nil {
			return err
		}
		for _, row := range rows {
			title, _ := row.str("title")
			out = append(out, title)
		}
		return nil
	}))
	return out
}

// waitForDerivedCursor waits until every derived table caught up.
func waitForDerivedCursor(t *testing.T, store *SqliteStore) {
	t.Helper()
	db, err := store.database()
	must(t, err)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var behind int
		must(t, store.withDB(db, func() error {
			row, err := db.get("SELECT count(*) AS behind FROM derivations WHERE cursor IS NOT NULL")
			if err != nil {
				return err
			}
			if row != nil {
				count, _ := row.int("behind")
				behind = int(count)
			}
			return nil
		}))
		if behind == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("derived tables did not catch up")
}
