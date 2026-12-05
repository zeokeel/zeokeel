// Port of DSH packages/session-query/session-query/tests/search-helpers.spec.ts
// and tests/list-metadata.spec.ts (selected cases; see PARITY.md).

package sessionquery

import (
	"math"
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

func str(value string) *string   { return &value }
func num(value float64) *float64 { return &value }

const visibleContent = `[{"type":"text","text":" visible "},{"type":"reasoning","text":"thought"},{"type":"tool-call","id":"call","name":"read","arguments":"{\"path\":\"a\"}"},{"type":"text","text":"nested"},{"type":"future-content","payload":"hidden"}]`

func TestExtractsFirstPartyMessageToolTodoAndFailureDetail(t *testing.T) {
	events := ev(t,
		`{"type":"user/message","seq":0,"time":1,"data":{"id":"u","role":"user","content":`+visibleContent+`,"source":{"kind":"user"}},"surfaceOp":"append"}`,
		`{"type":"assistant/message","seq":1,"time":2,"data":{"turn":1,"step":1,"stream":[],"message":{"id":"a","role":"assistant","content":`+visibleContent+`,"source":{"kind":"model","provider":"mock","model":"mock"}}},"surfaceOp":"append"}`,
		`{"type":"tool/call","seq":2,"time":5,"data":{"turn":1,"step":1,"callId":"call","name":"bash","arguments":"{\"cmd\":\"pwd\"}"}}`,
		`{"type":"tool/result","seq":3,"time":6,"data":{"turn":1,"step":1,"message":{"id":"r","role":"tool","callId":"call","content":[{"type":"text","text":"failed"}],"isError":true},"error":{"name":"Oops","code":"E_OOPS"}},"surfaceOp":"append"}`,
		`{"type":"tool/result","seq":4,"time":7,"data":{"turn":1,"step":1,"message":{"id":"r2","role":"tool","callId":"call","content":[],"isError":false}},"surfaceOp":"append"}`,
		`{"type":"todo/write","seq":5,"time":8,"data":{"todos":[{"status":"in_progress","content":"ship search"}]}}`,
		`{"type":"assistant/message","seq":6,"time":10,"data":{"turn":1,"step":1,"stream":[],"message":{"id":"a2","role":"assistant","content":[{"type":"reasoning","text":"private thought"}],"source":{"kind":"model","provider":"mock","model":"mock"}}},"surfaceOp":"append"}`,
	)
	want := []string{"visible\nread\n{\"path\":\"a\"}\nnested", "visible\nread\n{\"path\":\"a\"}\nnested", "bash\n{\"cmd\":\"pwd\"}", "failed\nOops\nE_OOPS", "", "in_progress\nship search", ""}
	for i, event := range events {
		if got := ExtractSessionEventText(event); got != want[i] {
			t.Fatalf("%d: %q", i, got)
		}
	}
}

func TestExtractsTurnOutcomesAndSkipsStructuralEvents(t *testing.T) {
	reasons := map[string]string{
		`{"kind":"error","error":{"message":"boom","code":"UNKNOWN"}}`: "error\nboom",
		`{"kind":"aborted","reason":{"kind":"user"}}`:                  "aborted",
		`{"kind":"max-tokens"}`:                                        "max-tokens",
		`{"kind":"interrupted"}`:                                       "interrupted",
		`{"kind":"completed"}`:                                         "",
		`{"kind":"future-status"}`:                                     "",
	}
	for reason, text := range reasons {
		event := ev(t, `{"type":"turn/end","seq":0,"time":1,"data":{"turn":1,"reason":`+reason+`}}`)[0]
		if got := ExtractSessionEventText(event); got != text {
			t.Fatalf("%s: %q", reason, got)
		}
	}
	structural := ev(t,
		`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`,
		`{"type":"step/start","seq":1,"time":1,"data":{"turn":1,"step":1}}`,
		`{"type":"assistant/attempt","seq":2,"time":1,"data":{"turn":1,"step":1,"stream":[{"type":"text-chunks","time0":1,"index":0,"dt":[],"texts":["raw"]}]}}`,
		`{"type":"request/header","seq":3,"time":1,"data":{"header":{"config":{"provider":"test","model":"test"}},"reason":"initial"}}`,
	)
	for _, event := range structural {
		if got := ExtractSessionEventText(event); got != "" {
			t.Fatalf("%s: %q", event.Type, got)
		}
	}
}

func helperEvents(t *testing.T) []session.SessionEvent {
	return ev(t,
		`{"type":"user/message","seq":0,"time":10,"data":{"id":"u0","role":"user","content":[{"type":"text","text":"Hello\n(AI)+"}],"source":{"kind":"user"}},"surfaceOp":"append"}`,
		`{"type":"assistant/attempt","seq":1,"time":11,"data":{"turn":1,"step":1,"stream":[{"type":"text-chunks","time0":11,"index":0,"dt":[],"texts":["raw"]}]}}`,
		`{"type":"user/message","seq":2,"time":12,"data":{"id":"u2","role":"user","content":[{"type":"text","text":"replacement"}],"source":{"kind":"user"}},"surfaceOp":{"op":"replace","startSeq":0,"endSeq":0},"sourceEventSeqs":[0]}`,
		`{"type":"turn/end","seq":3,"time":13,"data":{"turn":1,"reason":{"kind":"interrupted"}}}`,
	)
}

func TestClassifiesEveryEventAndOmitsNonSemanticDocuments(t *testing.T) {
	events := helperEvents(t)
	records, err := BuildSessionEventRecords("session", events)
	if err != nil {
		t.Fatal(err)
	}
	surfaces := []string{}
	for _, record := range records {
		surfaces = append(surfaces, record.Surface)
	}
	if !reflect.DeepEqual(surfaces, []string{"shadowed", "log-only", "current", "log-only"}) {
		t.Fatal(surfaces)
	}
	documents, err := BuildSessionEventSearchDocuments("session", events)
	if err != nil {
		t.Fatal(err)
	}
	got := [][3]any{}
	for _, document := range documents {
		got = append(got, [3]any{int(document.Seq), document.Text, document.Surface})
	}
	if !reflect.DeepEqual(got, [][3]any{{0, "Hello\n(AI)+", "shadowed"}, {2, "replacement", "current"}, {3, "interrupted", "log-only"}}) {
		t.Fatal(got)
	}
}

func TestAppliesEverySessionClause(t *testing.T) {
	a := session.SessionHeader{Version: 4, ID: "a", CreatedAt: 10, Cwd: "/a", ParentSession: "parent"}
	b := session.SessionHeader{Version: 4, ID: "b", CreatedAt: 20}
	records := []SessionRecord{{Header: a, Live: true}, {Header: b, Persisted: true}}
	got, err := FilterSessionResults(records, []SessionResultFilter{
		{Kind: "id", Values: []*string{str("a"), str("x")}},
		{Kind: "cwd", Values: []*string{str("/a"), nil}},
		{Kind: "created-at", SessionResultRange: SessionResultRange{From: num(5), To: num(15)}},
		{Kind: "parent", Values: []*string{str("parent"), nil}},
		{Kind: "availability", Values: []*string{str("live")}},
	})
	if err != nil || len(got) != 1 || got[0].Header.ID != "a" {
		t.Fatal(got, err)
	}
	for _, filter := range []SessionResultFilter{
		{Kind: "cwd", Values: []*string{nil}}, {Kind: "parent", Values: []*string{nil}}, {Kind: "availability", Values: []*string{str("persisted")}},
	} {
		got, err := FilterSessionResults(records, []SessionResultFilter{filter})
		if err != nil || len(got) != 1 || got[0].Header.ID != "b" {
			t.Fatal(filter.Kind, got, err)
		}
	}
	_, err = FilterSessionResults(records, []SessionResultFilter{{Kind: "availability", Values: []*string{str("remote")}}})
	mustCode(t, err, CodeInvalidFilter)
}

func TestAppliesEventMetadataAndSafeLiteralText(t *testing.T) {
	documents, err := BuildSessionEventSearchDocuments("session", helperEvents(t))
	if err != nil {
		t.Fatal(err)
	}
	got, err := FilterSessionEventDocuments(documents, []SessionEventResultFilter{
		{Kind: "seq", SessionResultRange: SessionResultRange{From: num(0), To: num(1)}},
		{Kind: "time", SessionResultRange: SessionResultRange{From: num(9), To: num(11)}},
		{Kind: "type", Values: []string{"user/message", "tool/result"}},
		{Kind: "surface", Values: []string{"shadowed"}},
		{Kind: "text", Text: str("hello   (ai)+")},
	})
	if err != nil || len(got) != 1 || got[0].Seq != 0 {
		t.Fatal(got, err)
	}
	pattern, err := CompileSessionTextFilter("CAFÉ")
	if err != nil || !pattern.MatchString("café") {
		t.Fatal(err)
	}
	if all, _ := FilterSessionEventDocuments(documents, nil); len(all) != len(documents) {
		t.Fatal(all)
	}
	if none, _ := FilterSessionEventDocuments(documents, []SessionEventResultFilter{{Kind: "surface", Values: []string{}}}); len(none) != 0 {
		t.Fatal(none)
	}
	_, err = FilterSessionEventDocuments(documents, []SessionEventResultFilter{{Kind: "surface", Values: []string{"future"}}})
	mustCode(t, err, CodeInvalidFilter)
	_, err = CompileSessionTextFilter(" \n ")
	mustCode(t, err, CodeInvalidFilter)
}

func TestRejectsMalformedRangesAndSurfaces(t *testing.T) {
	documents, _ := BuildSessionEventSearchDocuments("session", helperEvents(t))
	for _, filter := range []SessionEventResultFilter{
		{Kind: "seq", SessionResultRange: SessionResultRange{From: num(math.NaN())}},
		{Kind: "seq", SessionResultRange: SessionResultRange{To: num(math.Inf(1))}},
		{Kind: "time", SessionResultRange: SessionResultRange{From: num(2), To: num(1)}},
	} {
		_, err := FilterSessionEventDocuments(documents, []SessionEventResultFilter{filter})
		mustCode(t, err, CodeInvalidFilter)
	}
	_, err := FilterSessionResults(nil, []SessionResultFilter{{Kind: "created-at", SessionResultRange: SessionResultRange{From: num(math.NaN())}}})
	mustCode(t, err, CodeInvalidFilter)
	malformed := ev(t, `{"type":"user/message","seq":0,"time":1,"data":{"id":"u","role":"user","content":[{"type":"text","text":"bad"}],"source":{"kind":"user"}},"surfaceOp":{"op":"replace","startSeq":9,"endSeq":9}}`)
	_, err = BuildSessionEventRecords("session", malformed)
	mustCode(t, err, CodeInvalidSurface)
}

func TestOwnsFiltersAndRejectsMalformedShapes(t *testing.T) {
	got, err := MaterializeSessionResultFilters([]SessionResultFilter{{Kind: "created-at", SessionResultRange: SessionResultRange{To: num(2)}}})
	if err != nil || len(got) != 1 || *got[0].To != 2 || got[0].From != nil {
		t.Fatal(got, err)
	}
	for _, filter := range []SessionResultFilter{{Kind: "id"}, {Kind: "id", Values: []*string{nil}}, {Kind: "cwd"}, {}} {
		_, err := MaterializeSessionResultFilters([]SessionResultFilter{filter})
		mustCode(t, err, CodeInvalidFilter)
	}
	for _, filter := range []SessionEventResultFilter{{Kind: "text"}, {Kind: "future"}} {
		_, err := MaterializeSessionEventResultFilters([]SessionEventResultFilter{filter})
		mustCode(t, err, CodeInvalidFilter)
	}
	_, err = FilterSessionResults(nil, []SessionResultFilter{{Kind: "future"}})
	mustCode(t, err, CodeInvalidFilter)
	_, err = FilterSessionEventDocuments(nil, []SessionEventResultFilter{{Kind: "future"}})
	mustCode(t, err, CodeInvalidFilter)
	values := []*string{str("a")}
	owned, _ := MaterializeSessionResultFilters([]SessionResultFilter{{Kind: "id", Values: values}})
	*values[0] = "changed"
	if *owned[0].Values[0] != "a" {
		t.Fatal("filter values not owned")
	}
}

func TestScanPathAndAbstractSearchUnderOneKey(t *testing.T) {
	h := newHarness(t, false, Config{})
	h.live(t, "session", 1, ev(t,
		`{"type":"user/message","seq":0,"time":1,"data":{"id":"u0","role":"user","content":[{"type":"text","text":"Alpha\n beta"}],"source":{"kind":"user"}},"surfaceOp":"append"}`,
		`{"type":"user/message","seq":1,"time":2,"data":{"id":"u1","role":"user","content":[{"type":"text","text":"other"}],"source":{"kind":"user"}},"surfaceOp":"append"}`,
	))
	engine, ok := h.root.Get(Key)
	if !ok || engine != h.engine {
		t.Fatal("sessionQuery not provided")
	}
	documents, err := engine.FilterEvents("session", []SessionEventResultFilter{{Kind: "text", Text: str("alpha beta")}})
	if err != nil || len(documents) != 1 || documents[0].Seq != 0 || documents[0].Text != "Alpha\n beta" {
		t.Fatal(documents, err)
	}
}

func TestListMetadataTracksPromptsAndTurns(t *testing.T) {
	h := newHarness(t, false, Config{})
	s := h.live(t, "s", 1, nil)
	initial := h.engine.GetListMetadata(s)
	if !initial.Blank || initial.LastPromptAt != nil {
		t.Fatal(initial)
	}
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	afterTurn := h.engine.GetListMetadata(s)
	if afterTurn.Blank {
		t.Fatal(afterTurn)
	}
	if _, err := s.Append("step/start", map[string]any{"turn": 1, "step": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if h.engine.GetListMetadata(s) != afterTurn {
		t.Fatal("unchanged state must keep its reference")
	}
}

func TestListMetadataFoldsExistingHistory(t *testing.T) {
	h := newHarness(t, false, Config{})
	s := h.live(t, "s", 1, ev(t, `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`, userMessage(1, 42, "hi")))
	state := h.engine.GetListMetadata(s)
	if state.Blank || state.LastPromptAt == nil || *state.LastPromptAt != 42 {
		t.Fatal(state)
	}
}
