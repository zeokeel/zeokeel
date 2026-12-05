// Port of DSH packages/session-query/session-query-sqlite/tests/query.spec.ts
// (all cases; the TS-only "non-text" request inputs are unrepresentable in Go).

package sessionquerysqlite

import (
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
)

var testLimits = QueryLimits{DefaultLimit: 2, MaxLimit: 3}

func mustCode(t *testing.T, err error, code string) {
	t.Helper()
	if sq.QueryErrorCode(err) != code {
		t.Fatalf("want %s, got %v", code, err)
	}
}

func ptr[T any](v T) *T { return &v }

func strs(values ...string) []*string {
	out := make([]*string, len(values))
	for i, v := range values {
		out[i] = ptr(v)
	}
	return out
}

func TestNormalizesBothScopes(t *testing.T) {
	got, err := NormalizeSessionRequest(sq.SessionSearchRequest{Query: "  alpha\n beta  "}, testLimits)
	if err != nil {
		t.Fatal(err)
	}
	if got.Query != "alpha beta" || got.Limit != 2 || len(got.SessionFilters) != 0 || len(got.EventFilters) != 0 || got.Cursor != "" {
		t.Fatalf("%+v", got)
	}
	got, err = NormalizeSessionRequest(sq.SessionSearchRequest{
		Query:          "needle",
		SessionFilters: []sq.SessionResultFilter{{Kind: "availability", Values: strs("live")}},
		EventFilters:   []sq.SessionEventMetadataFilter{{Kind: "surface", Values: []string{"current"}}},
		Limit:          ptr(3), Cursor: "next",
	}, testLimits)
	if err != nil || got.Limit != 3 || got.Cursor != "next" || *got.SessionFilters[0].Values[0] != "live" || got.EventFilters[0].Values[0] != "current" {
		t.Fatalf("%+v %v", got, err)
	}
	event, err := NormalizeEventRequest(sq.SessionEventSearchRequest{SessionID: "s", Query: "needle", Filters: []sq.SessionEventMetadataFilter{{Kind: "seq", SessionResultRange: sq.SessionResultRange{From: ptr(1.0)}}}, Cursor: "next"}, testLimits)
	if err != nil || event.SessionID != "s" || event.Limit != 2 || event.Cursor != "next" || len(event.Filters) != 1 {
		t.Fatalf("%+v %v", event, err)
	}
}

func TestRejectsInvalidRequests(t *testing.T) {
	_, err := NormalizeSessionRequest(sq.SessionSearchRequest{Query: " \n "}, testLimits)
	mustCode(t, err, sq.CodeInvalidQuery)
	_, err = NormalizeSessionRequest(sq.SessionSearchRequest{Query: "bad\x00query"}, testLimits)
	mustCode(t, err, sq.CodeInvalidQuery)
	_, err = NormalizeSessionRequest(sq.SessionSearchRequest{Query: "x", EventFilters: []sq.SessionEventMetadataFilter{{Kind: "text", Text: ptr("x")}}}, testLimits)
	mustCode(t, err, sq.CodeInvalidFilter)
	_, err = NormalizeSessionRequest(sq.SessionSearchRequest{Query: "x", EventFilters: []sq.SessionEventMetadataFilter{{}}}, testLimits)
	mustCode(t, err, sq.CodeInvalidFilter)
	for _, limit := range []int{0, 4} {
		_, err = NormalizeEventRequest(sq.SessionEventSearchRequest{SessionID: "s", Query: "x", Limit: ptr(limit)}, testLimits)
		mustCode(t, err, sq.CodeInvalidLimit)
	}
	_, err = NormalizeEventRequest(sq.SessionEventSearchRequest{SessionID: "s", Query: "x", Limit: ptr(SqliteMaxPageLimit + 1)}, QueryLimits{1, SqliteMaxPageLimit + 1})
	mustCode(t, err, sq.CodeInvalidLimit)
}

func TestMaterializesOwnedFilterValues(t *testing.T) {
	values := strs("live")
	request := sq.SessionSearchRequest{Query: "needle", SessionFilters: []sq.SessionResultFilter{{Kind: "availability", Values: values}}}
	normalized, err := NormalizeSessionRequest(request, testLimits)
	if err != nil {
		t.Fatal(err)
	}
	*values[0] = "persisted"
	values[0] = ptr("persisted")
	if *normalized.SessionFilters[0].Values[0] != "live" {
		t.Fatal("filter values were not materialized")
	}
}

func where(t *testing.T, got SqlWhere, err error, sql string, params []any, count int) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if params == nil {
		params = []any{}
	}
	if got.Params == nil {
		got.Params = []any{}
	}
	if got.SQL != sql || !reflect.DeepEqual(got.Params, params) || got.PredicateCount != count {
		t.Fatalf("got %#v want %q %#v %d", got, sql, params, count)
	}
}

func TestCompilesSessionClauses(t *testing.T) {
	w, err := BuildSessionWhere(nil)
	where(t, w, err, "", nil, 0)
	w, err = BuildSessionWhere([]sq.SessionResultFilter{{Kind: "id", Values: []*string{}}})
	where(t, w, err, "0", nil, 1)
	w, err = BuildSessionWhere([]sq.SessionResultFilter{{Kind: "id", Values: strs("a", "b")}})
	where(t, w, err, "session_id IN (?, ?)", []any{"a", "b"}, 1)
	w, err = BuildSessionWhere([]sq.SessionResultFilter{{Kind: "cwd", Values: []*string{}}})
	where(t, w, err, "0", nil, 1)
	w, err = BuildSessionWhere([]sq.SessionResultFilter{{Kind: "cwd", Values: []*string{nil}}})
	where(t, w, err, "(cwd IS NULL)", nil, 1)
	w, err = BuildSessionWhere([]sq.SessionResultFilter{{Kind: "cwd", Values: strs("/a")}})
	where(t, w, err, "(cwd IN (?))", []any{"/a"}, 1)
	w, err = BuildSessionWhere([]sq.SessionResultFilter{{Kind: "parent", Values: []*string{ptr("p"), nil}}})
	where(t, w, err, "(parent_session IN (?) OR parent_session IS NULL)", []any{"p"}, 1)
	w, err = BuildSessionWhere([]sq.SessionResultFilter{
		{Kind: "created-at", SessionResultRange: sq.SessionResultRange{From: ptr(1.0), To: ptr(2.0)}},
		{Kind: "availability", Values: []*string{}},
		{Kind: "availability", Values: strs("live", "live")},
		{Kind: "availability", Values: strs("live", "persisted")},
	})
	where(t, w, err, "CAST(created_at AS INTEGER) >= ? AND CAST(created_at AS INTEGER) <= ? AND 0 AND live = 1", []any{1.0, 2.0}, 4)
	w, err = BuildSessionWhere([]sq.SessionResultFilter{{Kind: "created-at"}})
	where(t, w, err, "", nil, 0)
}

func TestCompilesEventClauses(t *testing.T) {
	w, err := BuildEventWhere([]sq.SessionEventMetadataFilter{
		{Kind: "seq", SessionResultRange: sq.SessionResultRange{From: ptr(1.0)}},
		{Kind: "time", SessionResultRange: sq.SessionResultRange{To: ptr(9.0)}},
		{Kind: "type", Values: []string{"user/message"}},
		{Kind: "surface", Values: []string{"current", "log-only"}},
	})
	where(t, w, err, "CAST(seq AS INTEGER) >= ? AND CAST(time AS INTEGER) <= ? AND type IN (?) AND surface IN (?, ?)", []any{1.0, 9.0, "user/message", "current", "log-only"}, 4)
	w, err = BuildEventWhere([]sq.SessionEventMetadataFilter{{Kind: "type", Values: []string{}}, {Kind: "surface", Values: []string{}}})
	where(t, w, err, "0 AND 0", nil, 2)
}

func TestRejectsPredicateBudgetAndUnknownKinds(t *testing.T) {
	filters := make([]sq.SessionResultFilter, SqliteFts5OuterPredicateLimit)
	for i := range filters {
		filters[i] = sq.SessionResultFilter{Kind: "id", Values: strs("safe")}
	}
	w, err := BuildSessionWhere(filters)
	if err != nil || w.PredicateCount != SqliteFts5OuterPredicateLimit {
		t.Fatal(w, err)
	}
	_, err = BuildSessionWhere(append(filters, sq.SessionResultFilter{Kind: "id", Values: strs("over")}))
	mustCode(t, err, sq.CodeInvalidFilter)
	_, err = BuildSessionWhere([]sq.SessionResultFilter{{Kind: "future"}})
	mustCode(t, err, sq.CodeInvalidFilter)
	_, err = BuildEventWhere([]sq.SessionEventMetadataFilter{{Kind: "future"}})
	mustCode(t, err, sq.CodeInvalidFilter)
	_, err = BuildSessionWhere([]sq.SessionResultFilter{{Kind: "availability", Values: strs("future")}})
	mustCode(t, err, sq.CodeInvalidFilter)
	_, err = BuildSessionWhere([]sq.SessionResultFilter{{}})
	mustCode(t, err, sq.CodeInvalidFilter)
}

func TestQuotesMatchSyntax(t *testing.T) {
	if got := QuoteFtsData(`say "needle" OR *`); got != `"say ""needle"" OR *"` {
		t.Fatal(got)
	}
}

func TestCanonicalizesFingerprints(t *testing.T) {
	timeFilter := []sq.SessionEventMetadataFilter{{Kind: "time", SessionResultRange: sq.SessionResultRange{To: ptr(9.0)}}}
	a := NormalizedSessionRequest{Query: "needle", Limit: 2, EventFilters: timeFilter, SessionFilters: []sq.SessionResultFilter{
		{Kind: "cwd", Values: strs("/b", "/a")},
		{Kind: "parent", Values: []*string{nil, ptr("p")}},
		{Kind: "id", Values: strs("same", "same")},
		{Kind: "created-at", SessionResultRange: sq.SessionResultRange{From: ptr(1.0)}},
	}}
	b := NormalizedSessionRequest{Query: "needle", Limit: 2, EventFilters: timeFilter, SessionFilters: []sq.SessionResultFilter{
		{Kind: "created-at", SessionResultRange: sq.SessionResultRange{From: ptr(1.0)}},
		{Kind: "id", Values: strs("same", "same")},
		{Kind: "parent", Values: []*string{ptr("p"), nil}},
		{Kind: "cwd", Values: strs("/a", "/b")},
	}}
	if RequestFingerprintSessions(a) != RequestFingerprintSessions(b) {
		t.Fatal("session fingerprints differ")
	}
	eventA := NormalizedEventRequest{SessionID: "s", Query: "needle", Limit: 2, Filters: []sq.SessionEventMetadataFilter{{Kind: "seq"}, {Kind: "surface", Values: []string{"shadowed", "current"}}}}
	eventB := NormalizedEventRequest{SessionID: "s", Query: "needle", Limit: 2, Filters: []sq.SessionEventMetadataFilter{{Kind: "surface", Values: []string{"current", "shadowed"}}, {Kind: "seq"}}}
	if RequestFingerprintEvents(eventA) != RequestFingerprintEvents(eventB) {
		t.Fatal("event fingerprints differ")
	}
	eventB.SessionID = session.SessionID("other")
	if RequestFingerprintEvents(eventA) == RequestFingerprintEvents(eventB) {
		t.Fatal("session id ignored")
	}
}

func TestSnippets(t *testing.T) {
	s, e := FtsHighlightStart, FtsHighlightEnd
	for _, c := range []struct {
		in   string
		max  int
		want string
	}{
		{"  short\ntext  ", 20, "short text"},
		{"abcde" + s + "f" + e, 1, "…"},
		{"abcdefghij", 5, "abcd…"},
		{"ab" + s + "c" + e + "defghij", 5, "…bcd…"},
		{"ab" + s + "c" + e + "defghij", 3, "…c…"},
		{"abcde" + s + "f" + e, 2, "…f"},
		{"abcde" + s + "f" + e, 5, "…cdef"},
		{"  x—" + s + "café" + e + "\n y  ", 20, "x—café y"},
	} {
		if got := MakeSnippet(c.in, c.max); got != c.want {
			t.Errorf("MakeSnippet(%q,%d)=%q want %q", c.in, c.max, got, c.want)
		}
	}
}
