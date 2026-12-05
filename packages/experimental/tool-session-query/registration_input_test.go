// Port of DSH tests/tool-session-query.spec.ts: `registration and schemas`
// and `input validation and translation`.

package toolsessionquery

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

func TestRegistersTheFiveCursorFreeToolsPromptTimeoutsAndPureGenericPresentersThenDisposesThem(t *testing.T) {
	m := mount(t, mountOptions{config: map[string]any{"maxSearchResults": 7, "searchTimeoutMs": 1234}})
	registry, _ := cordis.Get(m.ctx, tools.Key)
	all, err := registry.GetAll(nil)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, definition := range all {
		names = append(names, definition.Name)
	}
	if strings.Join(names, ",") != "session_search,session_event_search,session_trace,session_event_trace,session_event_read" {
		t.Fatalf("names = %v", names)
	}
	get := func(name string) *tools.ToolDefinition {
		definition, _ := registry.Get(name, nil)
		return definition
	}
	parameters := asJSON(get("session_search").Parameters)
	for _, absent := range []string{`"cursor"`, `"limit"`, `"cwd"`} {
		if strings.Contains(parameters, absent) {
			t.Fatalf("session_search parameters expose %s: %s", absent, parameters)
		}
	}
	if get("session_search").TimeoutMs != 1234 || get("session_trace").TimeoutMs != 0 {
		t.Fatal("timeouts")
	}
	for name, args := range map[string]string{"session_trace": `{}`, "session_event_trace": `{"seq":0}`, "session_event_read": `{"seq":0}`} {
		if definition := get(name); definition.IsConcurrencySafe == nil || !definition.IsConcurrencySafe(json.RawMessage(args)) {
			t.Fatalf("%s is not concurrency safe", name)
		}
	}
	rendered, err := get("session_search").Output.Render(json.RawMessage(`{"query":"q"}`), json.RawMessage(`"rendered"`))
	if err != nil || asJSON(rendered) != asJSON([]llm.ContentBlock{llm.TextBlock("rendered")}) {
		t.Fatalf("render = %s %v", asJSON(rendered), err)
	}
	for _, c := range []struct{ name, args, want string }{
		{"session_search", `{"query":"needle"}`, `{"card":"generic","title":"Search prior sessions","kind":"search","rawInput":"needle"}`},
		{"session_event_search", `{"query":"needle"}`, `{"card":"generic","title":"Search session events","kind":"search","rawInput":"needle"}`},
		{"session_trace", `{}`, `{"card":"generic","title":"Trace current session","kind":"read"}`},
		{"session_trace", `{"session_id":"other"}`, `{"card":"generic","title":"Trace session other","kind":"read","rawInput":"other"}`},
		{"session_event_trace", `{"session_id":"other","seq":3}`, `{"card":"generic","title":"Trace event 3","kind":"read","rawInput":{"session_id":"other","seq":3}}`},
		{"session_event_read", `{"seq":4}`, `{"card":"generic","title":"Read event 4","kind":"read","rawInput":{"seq":4}}`},
	} {
		if got := asJSON(get(c.name).PresentCall(json.RawMessage(c.args))); got != c.want {
			t.Fatalf("%s presentCall = %s", c.name, got)
		}
	}
	prompt, _ := cordis.Get(m.ctx, systemprompt.Key)
	if section := liveSection(t, prompt); section == nil || !strings.Contains(section.Text, "prior sessions") {
		t.Fatalf("section = %+v", section)
	}
	if err := m.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if remaining, _ := registry.GetAll(nil); len(remaining) != 0 {
		t.Fatalf("tools survived: %d", len(remaining))
	}
	if liveSection(t, prompt) != nil {
		t.Fatal("the section survived disposal")
	}
}

func liveSection(t *testing.T, prompt *systemprompt.SystemPrompt) *systemprompt.AssembledSection {
	t.Helper()
	assembly, err := prompt.Assemble(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for index := range assembly.Sections {
		if assembly.Sections[index].Name == "tool:session-query" && !assembly.Sections[index].Retire {
			return &assembly.Sections[index]
		}
	}
	return nil
}

func TestKeepsGenerationBoundSearchesExclusiveWhileExactObservationsRemainParallel(t *testing.T) {
	m := mount(t, mountOptions{})
	registry, _ := cordis.Get(m.ctx, tools.Key)
	pipeline, err := tools.NewToolExecutionPipeline(m.ctx, tools.ToolExecutionSource{
		Get: func(name string, viewing any, _ *tools.ToolStep) (*tools.ToolDefinition, error) {
			return registry.Get(name, viewing)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	caller := &fakeAgent{session: m.caller}
	for _, c := range []struct{ name, args, kind string }{
		{"session_search", `{"query":"q"}`, tools.ModeExclusive},
		{"session_event_search", `{"query":"q"}`, tools.ModeExclusive},
		{"session_trace", `{}`, tools.ModeParallel},
		{"session_event_trace", `{"seq":0}`, tools.ModeParallel},
		{"session_event_read", `{"seq":0}`, tools.ModeParallel},
	} {
		mode := pipeline.ExecutionMode(tools.ToolExecutionInput{
			Name: c.name, Arguments: json.RawMessage(c.args), CallID: llm.ToolCallID("mode-" + c.name),
			Signal: context.Background(), Agent: caller,
		})
		if mode.Kind != c.kind {
			t.Fatalf("%s = %s", c.name, mode.Kind)
		}
	}
}

func TestFailsInvalidDirectConfigBeforeRegisteringAnything(t *testing.T) {
	m := mount(t, mountOptions{})
	for _, value := range []float64{0, 1.5, math.NaN()} {
		value := value
		if err := Apply(m.ctx, Config{MaxSearchResults: &value}); err == nil || !strings.Contains(err.Error(), "maxSearchResults") {
			t.Fatalf("maxSearchResults %v = %v", value, err)
		}
	}
	for _, value := range []float64{0, 1.5, math.Inf(1), timeout.MaxTimerDelayMs + 1} {
		value := value
		if err := Apply(m.ctx, Config{SearchTimeoutMs: &value}); err == nil ||
			!strings.Contains(err.Error(), "no greater than "+itoa(timeout.MaxTimerDelayMs)) {
			t.Fatalf("searchTimeoutMs %v = %v", value, err)
		}
	}
	root := cordis.Root()
	defer func() { _ = root.DisposeAll() }()
	if err := Apply(root, Config{}); err == nil {
		t.Fatal("apply without services succeeded")
	}
}

func TestExpressesTheCompleteNodeTimerRangeInTheLoaderConfigSchema(t *testing.T) {
	parsed, err := ConfigSchema.Parse(map[string]any{"searchTimeoutMs": float64(timeout.MaxTimerDelayMs)})
	if err != nil || asJSON(parsed) != `{"maxSearchResults":100,"searchTimeoutMs":2147483647}` {
		t.Fatalf("parse = %v %v", asJSON(parsed), err)
	}
	if _, err := ConfigSchema.Parse(map[string]any{"searchTimeoutMs": 1.5}); err == nil {
		t.Fatal("a fractional timeout parsed")
	}
	if _, err := ConfigSchema.Parse(map[string]any{"searchTimeoutMs": float64(timeout.MaxTimerDelayMs + 1)}); err == nil {
		t.Fatal("an oversized timeout parsed")
	}
}

func TestRejectsInvalidSearchArguments(t *testing.T) {
	for index, c := range []struct{ args, code string }{
		{`{"query":"   "}`, "SESSION_QUERY_INVALID_QUERY"},
		{`{"query":"bad\u0000query"}`, "SESSION_QUERY_INVALID_QUERY"},
		{`{"query":"q","session_ids":[]}`, "SESSION_QUERY_INVALID_FILTER"},
		{`{"query":"q","parent_session_ids":[]}`, "SESSION_QUERY_INVALID_FILTER"},
		{`{"query":"q","availability":[]}`, "SESSION_QUERY_INVALID_FILTER"},
		{`{"query":"q","availability":["archived"]}`, "INVALID_ARGS"},
		{`{"query":"q","event_types":[]}`, "SESSION_QUERY_INVALID_FILTER"},
		{`{"query":"q","event_surfaces":[]}`, "SESSION_QUERY_INVALID_FILTER"},
		{`{"query":"q","event_surfaces":["hidden"]}`, "INVALID_ARGS"},
		{`{"query":"q","event_seq_from":-1}`, "SESSION_QUERY_INVALID_FILTER"},
		{`{"query":"q","event_seq_to":9007199254740992}`, "SESSION_QUERY_INVALID_FILTER"},
		{`{"query":"q","event_seq_from":2,"event_seq_to":1}`, "SESSION_QUERY_INVALID_FILTER"},
		{`{"query":"q","created_at_from":"2026-07-24T10:00:00"}`, "SESSION_QUERY_INVALID_FILTER"},
		{`{"query":"q","created_at_from":"2026-02-30T10:00:00Z"}`, "SESSION_QUERY_INVALID_FILTER"},
		{`{"query":"q","created_at_from":"2100-02-29T10:00:00Z"}`, "SESSION_QUERY_INVALID_FILTER"},
		{`{"query":"q","created_at_from":"2026-04-31T10:00:00Z"}`, "SESSION_QUERY_INVALID_FILTER"},
		{`{"query":"q","created_at_from":"2026-01-01T24:00:00Z"}`, "SESSION_QUERY_INVALID_FILTER"},
		{`{"query":"q","created_at_from":"2026-01-01T00:60:00Z"}`, "SESSION_QUERY_INVALID_FILTER"},
		{`{"query":"q","created_at_from":"2026-01-01T00:00:60Z"}`, "SESSION_QUERY_INVALID_FILTER"},
		{`{"query":"q","created_at_from":"2026-01-01T00:00:00+24:00"}`, "SESSION_QUERY_INVALID_FILTER"},
		{`{"query":"q","created_at_from":"2026-01-01T00:00:00+00:60"}`, "SESSION_QUERY_INVALID_FILTER"},
		{`{"query":"q","created_at_from":"2026-07-25T00:00:00Z","created_at_to":"2026-07-24T00:00:00Z"}`, "SESSION_QUERY_INVALID_FILTER"},
	} {
		m := mount(t, mountOptions{})
		if got := errorCodeOf(m.call("session_search", c.args)); got != c.code {
			t.Fatalf("case %d %s = %q", index, c.args, got)
		}
	}
}

// parseMillis is JS `Date.parse` for an RFC 3339 instant.
func parseMillis(t *testing.T, value string) float64 {
	t.Helper()
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04Z07:00"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return float64(parsed.UnixMilli())
		}
	}
	t.Fatalf("unparseable %s", value)
	return 0
}

func rangeFilter(kind string, from, to *float64) sq.SessionResultFilter {
	return sq.SessionResultFilter{Kind: kind, SessionResultRange: sq.SessionResultRange{From: from, To: to}}
}

func num(value float64) *float64 { return &value }

func containsJSON[T any](values []T, want T) bool {
	encoded := asJSON(want)
	for _, value := range values {
		if asJSON(value) == encoded {
			return true
		}
	}
	return false
}

func TestNormalizesTheQueryAndCompilesInclusiveSessionEventFiltersWithOneParentORClause(t *testing.T) {
	m := mount(t, mountOptions{})
	m.createSession("parent", "/work", 1, "")
	m.call("session_search", `{"query":"  alpha   beta ","session_ids":["a","b"],"created_at_from":"2026-07-24T00:00:00+08:00",`+
		`"created_at_to":"2026-07-24T01:00:00+08:00","parent_session_ids":["parent"],"include_root_sessions":true,`+
		`"availability":["live"],"event_seq_from":2,"event_seq_to":9,"event_time_from":"2026-07-24T00:00:00Z",`+
		`"event_time_to":"2026-07-24T01:00:00Z","event_types":["plugin/open-event"],"event_surfaces":["shadowed"]}`)
	requests := m.state.sessionReqs()
	if len(requests) != 1 {
		t.Fatalf("requests = %d", len(requests))
	}
	want := sq.SessionSearchRequest{
		Query: "alpha beta",
		SessionFilters: []sq.SessionResultFilter{
			{Kind: "id", Values: []*string{str("a"), str("b")}},
			rangeFilter("created-at", num(parseMillis(t, "2026-07-24T00:00:00+08:00")), num(parseMillis(t, "2026-07-24T01:00:00+08:00"))),
			{Kind: "availability", Values: []*string{str("live")}},
			{Kind: "parent", Values: []*string{str("parent"), nil}},
			{Kind: "cwd", Values: []*string{str("/work")}},
		},
		EventFilters: []sq.SessionEventMetadataFilter{
			{Kind: "seq", SessionResultRange: sq.SessionResultRange{From: num(2), To: num(9)}},
			{Kind: "time", SessionResultRange: sq.SessionResultRange{From: num(parseMillis(t, "2026-07-24T00:00:00Z")), To: num(parseMillis(t, "2026-07-24T01:00:00Z"))}},
			{Kind: "type", Values: []string{"plugin/open-event"}},
			{Kind: "surface", Values: []string{"shadowed"}},
		},
	}
	if asJSON(requests[0]) != asJSON(want) {
		t.Fatalf("request = %s\nwant      %s", asJSON(requests[0]), asJSON(want))
	}
}

func TestNormalizesFractionalDigitsIntoAnExactIntegerEpochMillisecondFilter(t *testing.T) {
	for _, c := range []struct {
		value  string
		offset float64
	}{{"2026-07-24T00:00:00.1Z", 100}, {"2026-07-24T00:00:00.12Z", 120}, {"2026-07-24T00:00:00.123Z", 123}} {
		m := mount(t, mountOptions{})
		m.call("session_search", `{"query":"q","created_at_from":"`+c.value+`"}`)
		expected := parseMillis(t, "2026-07-24T00:00:00.000Z") + c.offset
		if !containsJSON(m.state.sessionReqs()[0].SessionFilters, rangeFilter("created-at", num(expected), nil)) {
			t.Fatalf("%s: %s", c.value, asJSON(m.state.sessionReqs()[0].SessionFilters))
		}
	}
}

func createdRange(t *testing.T, filters []sq.SessionResultFilter) sq.SessionResultRange {
	t.Helper()
	for _, filter := range filters {
		if filter.Kind == "created-at" {
			if filter.From == nil || filter.To == nil {
				t.Fatal("expected complete created-at range")
			}
			return filter.SessionResultRange
		}
	}
	t.Fatal("no created-at range")
	return sq.SessionResultRange{}
}

func TestMapsExactSameMillisecondDecimalBoundsToAdjacentNumericValuesWithoutCollapsingTheInterval(t *testing.T) {
	m := mount(t, mountOptions{})
	base := parseMillis(t, "2026-07-24T00:00:00.000Z")
	result := m.call("session_search", `{"query":"q","created_at_from":"2026-07-24T00:00:00.12300001Z","created_at_to":"2026-07-24T08:00:00.1239999+08:00"}`)
	if result.IsError || !strings.Contains(text(result), "No prior session matches found.") {
		t.Fatalf("result = %s", text(result))
	}
	r := createdRange(t, m.state.sessionReqs()[0].SessionFilters)
	from, to := *r.From, *r.To
	if !(from > base+123 && from < base+124 && to > base+123 && to < base+124 && from < to) {
		t.Fatalf("range = %v %v", from, to)
	}
}

func TestRejectsExactBoundsReversedOnlyBelowOneMillisecondBeforeCallingTheProvider(t *testing.T) {
	m := mount(t, mountOptions{})
	result := m.call("session_search", `{"query":"q","created_at_from":"2026-07-24T00:00:00.12300002Z","created_at_to":"2026-07-24T00:00:00.12300001Z"}`)
	if errorCodeOf(result) != "SESSION_QUERY_INVALID_FILTER" || len(m.state.sessionReqs()) != 0 {
		t.Fatalf("result = %s", text(result))
	}
}

func TestComparesUnequalLengthExactRemaindersWithImplicitTrailingDecimalZeroes(t *testing.T) {
	m := mount(t, mountOptions{})
	if ordered := m.call("session_search", `{"query":"q","created_at_from":"2026-07-24T00:00:00.1231Z","created_at_to":"2026-07-24T00:00:00.12311Z"}`); ordered.IsError {
		t.Fatalf("ordered = %s", text(ordered))
	}
	reversed := m.call("session_search", `{"query":"q","created_at_from":"2026-07-24T00:00:00.12311Z","created_at_to":"2026-07-24T00:00:00.1231Z"}`)
	if errorCodeOf(reversed) != "SESSION_QUERY_INVALID_FILTER" {
		t.Fatalf("reversed = %s", text(reversed))
	}
}

func TestTreatsTrailingZeroFractionalSpellingsAsTheSameExactInstant(t *testing.T) {
	m := mount(t, mountOptions{})
	result := m.call("session_search", `{"query":"q","created_at_from":"2026-07-24T00:00:00.1230000100Z","created_at_to":"2026-07-24T00:00:00.12300001Z"}`)
	if result.IsError || len(m.state.sessionReqs()) != 1 {
		t.Fatalf("result = %s", text(result))
	}
}

func TestMapsFractionalBoundsCorrectlyAcrossZeroAndForNegativePreEpochMilliseconds(t *testing.T) {
	m := mount(t, mountOptions{})
	m.call("session_search", `{"query":"q","created_at_from":"1970-01-01T00:00:00.0000001Z","event_time_to":"1969-12-31T23:59:59.9999999Z"}`)
	request := m.state.sessionReqs()[0]
	minValue := math.SmallestNonzeroFloat64
	if !containsJSON(request.SessionFilters, rangeFilter("created-at", num(minValue), nil)) {
		t.Fatalf("session filters = %s", asJSON(request.SessionFilters))
	}
	if !containsJSON(request.EventFilters, sq.SessionEventMetadataFilter{Kind: "time", SessionResultRange: sq.SessionResultRange{To: num(-minValue)}}) {
		t.Fatalf("event filters = %s", asJSON(request.EventFilters))
	}
	m.call("session_event_search", `{"query":"q","time_from":"1969-12-31T23:59:59.87600001Z","time_to":"1969-12-31T19:59:59.8769999-04:00"}`)
	var timeRange *sq.SessionResultRange
	for _, filter := range m.state.eventReqs()[0].Filters {
		if filter.Kind == "time" {
			timeRange = &filter.SessionResultRange
		}
	}
	if timeRange == nil || timeRange.From == nil || timeRange.To == nil {
		t.Fatal("expected complete event time range")
	}
	from, to := *timeRange.From, *timeRange.To
	if !(from > -124 && from < -123 && to > -124 && to < -123 && from < to) {
		t.Fatalf("range = %v %v", from, to)
	}
}

func TestCompilesOneSidedTimestampsAndIndependentRootParentClauses(t *testing.T) {
	m := mount(t, mountOptions{})
	m.createSession("parent", "/work", 1, "")
	m.call("session_search", `{"query":"q","created_at_from":"2024-02-29T00:00Z","include_root_sessions":true,"event_time_to":"2000-02-29T00:00Z"}`)
	first := m.state.sessionReqs()[0]
	if !containsJSON(first.SessionFilters, rangeFilter("created-at", num(parseMillis(t, "2024-02-29T00:00Z")), nil)) ||
		!containsJSON(first.SessionFilters, sq.SessionResultFilter{Kind: "parent", Values: []*string{nil}}) ||
		!containsJSON(first.EventFilters, sq.SessionEventMetadataFilter{Kind: "time", SessionResultRange: sq.SessionResultRange{To: num(parseMillis(t, "2000-02-29T00:00Z"))}}) {
		t.Fatalf("first = %s", asJSON(first))
	}
	m.call("session_search", `{"query":"q","parent_session_ids":["parent"]}`)
	if second := m.state.sessionReqs()[1]; !containsJSON(second.SessionFilters, sq.SessionResultFilter{Kind: "parent", Values: []*string{str("parent")}}) {
		t.Fatalf("second = %s", asJSON(second))
	}
}
