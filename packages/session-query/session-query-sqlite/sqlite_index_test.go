// Backfilled cases of DSH
// packages/session-query/session-query-sqlite/tests/sqlite.spec.ts: index
// contents, surface metadata ranking, and request/filter ownership.

package sessionquerysqlite

import (
	"context"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

func ev(t testing.TB, lines ...string) []session.SessionEvent {
	t.Helper()
	return persistencetest.Events(t, lines...)
}

// createWithMeta creates a live session with explicit metadata.
func (e *env) createWithMeta(t *testing.T, id string, seed []session.SessionEvent, meta session.SessionHeaderMeta) *session.Session {
	t.Helper()
	s, err := e.store.Create(e.root, session.SessionID(id), &session.CreateSessionOptions{Seed: seed, Meta: &meta})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestExcludesAssistantReasoningButIndexesVisibleAnswer(t *testing.T) {
	e := mustEnv(t, memory())
	seed := ev(t, `{"type":"assistant/message","seq":0,"time":10,"data":{"turn":1,"step":1,"stream":[],"message":{"id":"a1","role":"assistant","content":[{"type":"reasoning","text":"private-chain-marker"},{"type":"text","text":"visible-answer-marker"}],"source":{"kind":"model","provider":"mock","model":"mock"}}},"surfaceOp":"append"}`)
	e.createWithMeta(t, "reasoning", seed, session.SessionHeaderMeta{Cwd: "/work"})
	eq(t, searchIDs(t, e, "private-chain-marker"), []string{})
	page, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "visible-answer-marker"})
	if err != nil || len(page.Items) != 1 {
		t.Fatal(page, err)
	}
	if page.Items[0].Header.ID != "reasoning" || page.Items[0].BestMatch.Snippet != "visible-answer-marker" {
		t.Fatalf("%+v", page.Items[0])
	}
}

func TestSearchesAllSurfacesAndAppliesMetadataBeforeRanking(t *testing.T) {
	e := mustEnv(t, memory("defaultLimit", 10, "maxLimit", 20))
	parent := session.SessionID("parent")
	events := ev(t,
		`{"type":"user/message","seq":0,"time":10,"data":{"id":"u0","role":"user","content":[{"type":"text","text":"needle original"}],"source":{"kind":"user"}},"surfaceOp":"append"}`,
		`{"type":"assistant/attempt","seq":1,"time":11,"data":{"turn":1,"step":1,"stream":[{"type":"text-chunks","time0":11,"index":0,"dt":[],"texts":["needle raw"]}]}}`,
		`{"type":"user/message","seq":2,"time":12,"data":{"id":"u2","role":"user","content":[{"type":"text","text":"needle summary"}],"source":{"kind":"test"}},"surfaceOp":{"op":"replace","startSeq":0,"endSeq":0},"sourceEventSeqs":[0]}`,
		`{"type":"turn/end","seq":3,"time":13,"data":{"turn":1,"reason":{"kind":"error","error":{"message":"needle failure","code":"UNKNOWN"}}}}`,
	)
	e.createWithMeta(t, "a", events, session.SessionHeaderMeta{Cwd: "/a", ParentSession: parent, CreatedAt: ptr(int64(20))})
	e.createWithMeta(t, "b", messageEvents(t, "needle peer"), session.SessionHeaderMeta{CreatedAt: ptr(int64(20))})

	all, err := e.engine().SearchEvents(context.Background(), sq.SessionEventSearchRequest{SessionID: "a", Query: "needle"})
	if err != nil {
		t.Fatal(err)
	}
	surfaces := map[string]bool{}
	for _, item := range all.Items {
		surfaces[item.Surface] = true
	}
	if len(surfaces) != 3 || !surfaces["current"] || !surfaces["shadowed"] || !surfaces["log-only"] {
		t.Fatal(surfaces)
	}
	filtered, err := e.engine().SearchEvents(context.Background(), sq.SessionEventSearchRequest{
		SessionID: "a", Query: "needle",
		Filters: []sq.SessionEventMetadataFilter{
			{Kind: "seq", From: ptr(float64(2)), To: ptr(float64(2))},
			{Kind: "time", From: ptr(float64(12)), To: ptr(float64(12))},
			{Kind: "type", Values: []string{"user/message"}},
			{Kind: "surface", Values: []string{"current"}},
		},
	})
	if err != nil || len(filtered.Items) != 1 || filtered.Items[0].Seq != 2 || filtered.Items[0].Surface != "current" {
		t.Fatal(filtered, err)
	}

	grouped, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{
		Query: "needle",
		SessionFilters: []sq.SessionResultFilter{
			{Kind: "id", Values: strs("a")},
			{Kind: "cwd", Values: strs("/a")},
			{Kind: "created-at", From: ptr(float64(20)), To: ptr(float64(20))},
			{Kind: "parent", Values: []*string{strp("parent")}},
			{Kind: "availability", Values: []*string{strp("live")}},
		},
		EventFilters: []sq.SessionEventMetadataFilter{{Kind: "surface", Values: []string{"shadowed"}}},
	})
	if err != nil || len(grouped.Items) != 1 {
		t.Fatal(grouped, err)
	}
	hit := grouped.Items[0]
	if hit.Header.ID != "a" || hit.Header.Cwd != "/a" || hit.Header.ParentSession != parent || !hit.Live || hit.Persisted ||
		hit.BestMatch.Seq != 0 || hit.BestMatch.Surface != "shadowed" {
		t.Fatalf("%+v", hit)
	}
}

func TestRejectsOneOversizedFilterListAndAggregateBindings(t *testing.T) {
	e := mustEnv(t, memory())
	s := e.live(t, "binding-limit", 1, messageEvents(t, "needle"))
	bg := context.Background()
	halfPortable := 16_383
	ids := make([]*string, halfPortable)
	types := make([]string, halfPortable)
	surfaces := make([]string, halfPortable)
	for i := range halfPortable {
		ids[i] = ptr("binding-" + itoa(i))
		types[i] = "user/message"
		surfaces[i] = "current"
	}
	// Each clause is below the ceiling; together with the fixed query
	// bindings the statement is not portable.
	_, err := e.engine().SearchSessions(bg, sq.SessionSearchRequest{
		Query:          "needle",
		SessionFilters: []sq.SessionResultFilter{{Kind: "id", Values: ids}},
		EventFilters:   []sq.SessionEventMetadataFilter{{Kind: "type", Values: types}},
	})
	mustCode(t, err, sq.CodeInvalidFilter)
	_, err = e.engine().SearchEvents(bg, sq.SessionEventSearchRequest{
		SessionID: s.ID(), Query: "needle",
		Filters: []sq.SessionEventMetadataFilter{{Kind: "type", Values: types}, {Kind: "surface", Values: surfaces}},
	})
	mustCode(t, err, sq.CodeInvalidFilter)

	oversized := make([]*string, 125_000)
	for i := range oversized {
		oversized[i] = ptr("oversized-binding-" + itoa(i))
	}
	_, err = e.engine().SearchSessions(bg, sq.SessionSearchRequest{
		Query: "needle", SessionFilters: []sq.SessionResultFilter{{Kind: "id", Values: oversized}},
	})
	mustCode(t, err, sq.CodeInvalidFilter)
}

func TestOwnsRequestAndFilterValuesBeforeTheSerializer(t *testing.T) {
	// Normalization materializes owned copies before the serializer wait, so
	// mutating the caller's request and filter slices from inside the
	// persistence listing cannot change the running query.
	p := newTestPersistence()
	p.set(header("owned", 1), messageEvents(t, "durable needle"))
	e := mustEnv(t, memory())
	e.mount(t, p)
	availability := []*string{strp("persisted")}
	request := sq.SessionSearchRequest{Query: "needle", SessionFilters: []sq.SessionResultFilter{{Kind: "availability", Values: availability}}}
	var once sync.Once
	p.listHook = func(context.Context) error {
		once.Do(func() {
			availability[0] = strp("live")
			request.Query = "absent"
		})
		return nil
	}
	page, err := e.engine().SearchSessions(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, ids(page), []string{"owned"})
}

type sessionIDsResult struct {
	ids []string
	err error
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := []byte{}
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}
func strp(value string) *string { return &value }
