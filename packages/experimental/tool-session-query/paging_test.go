// Port of DSH tests/tool-session-query.spec.ts: `search paging,
// prior-history bounds, titles, and cancellation`.

package toolsessionquery

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

func cursorOf(request sq.SessionSearchRequest) string { return string(request.Cursor) }

func TestDrainsHiddenInternalPagesToTheAuthorizedNonSelfCapAndMasksAnUnauthorizedParentID(t *testing.T) {
	m := mount(t, mountOptions{config: map[string]any{"maxSearchResults": 2}})
	outside := m.createSession("outside-parent-secret", "/outside", 1, "")
	m.createSession("a", "/work", 1, "")
	m.createSession("b", "/work", 1, "")
	m.state.titles["a"] = "Alpha"
	m.state.titles["b"] = "Beta"
	m.state.setSessionSearch(func(request sq.SessionSearchRequest, _ context.Context) (sq.SessionSearchPage[sq.SessionSearchHit], error) {
		switch request.Cursor {
		case "":
			page := hitPage(sessionHit("caller", "/work", "", ""), sessionHit("unauthorized", "/outside", "", ""))
			page.NextCursor = "c1"
			return page, nil
		case "c1":
			page := hitPage(sessionHit("a", "/work", "first", outside.ID()))
			page.NextCursor = "c2"
			return page, nil
		}
		return hitPage(sessionHit("b", "/work", "second", ""), sessionHit("additional-authorized", "/work", "third", "")), nil
	})
	output := text(m.call("session_search", `{"query":"needle"}`))
	requests := m.state.sessionReqs()
	cursors := []string{}
	for _, request := range requests {
		if request.Limit != nil {
			t.Fatal("a request carried a limit")
		}
		cursors = append(cursors, cursorOf(request))
	}
	if asJSON(cursors) != `["","c1","c2"]` {
		t.Fatalf("cursors = %v", cursors)
	}
	for _, want := range []string{"Session a — Alpha", "Session b — Beta", "Parent: [outside workspace]", "Result cap reached"} {
		if !strings.Contains(output, want) {
			t.Fatalf("missing %q in %s", want, output)
		}
	}
	if strings.Contains(output, "outside-parent-secret") {
		t.Fatal("leaked the outside parent")
	}
}

func TestDoesNotReportACapWhenOnlyRejectedHitsRemainAfterTheAuthorizedLimit(t *testing.T) {
	m := mount(t, mountOptions{config: map[string]any{"maxSearchResults": 1}})
	m.state.setSessionSearch(func(request sq.SessionSearchRequest, _ context.Context) (sq.SessionSearchPage[sq.SessionSearchHit], error) {
		if request.Cursor == "" {
			page := hitPage(sessionHit("authorized", "/work", "", ""))
			page.NextCursor = "rejected-tail"
			return page, nil
		}
		return hitPage(sessionHit(string(m.caller.ID()), "/work", "", ""), sessionHit("outside", "/outside", "", "")), nil
	})
	output := text(m.call("session_search", `{"query":"needle"}`))
	requests := m.state.sessionReqs()
	if len(requests) != 2 || requests[1].Cursor != "rejected-tail" || !strings.Contains(output, "Session authorized") ||
		strings.Contains(output, "Result cap reached") {
		t.Fatalf("output = %s", output)
	}
}

// causeError is a plain Error with an `{ cause }` option; Unwrap is the cause.
type causeError struct {
	message string
	cause   error
}

func (e *causeError) Error() string { return e.message }
func (e *causeError) Unwrap() error { return e.cause }

func TestSanitizesProviderDiagnostics(t *testing.T) {
	for _, c := range []struct {
		toolName string
		secrets  []string
		failure  func() error
	}{
		{"session_search", []string{"session source conflict at hidden-search-session-secret", "hidden-search-cause-secret"}, func() error {
			return sq.NewSessionQueryError("session source conflict at hidden-search-session-secret", sq.CodeSourceConflict,
				errors.New("hidden-search-cause-secret"))
		}},
		{"session_event_search", []string{"plain event provider failure at hidden-event-session-secret", "hidden-event-cause-secret"}, func() error {
			return &causeError{"plain event provider failure at hidden-event-session-secret", errors.New("hidden-event-cause-secret")}
		}},
	} {
		t.Run(c.toolName, func(t *testing.T) {
			m := mount(t, mountOptions{})
			if c.toolName == "session_search" {
				m.state.setSessionSearch(func(sq.SessionSearchRequest, context.Context) (sq.SessionSearchPage[sq.SessionSearchHit], error) {
					return sq.SessionSearchPage[sq.SessionSearchHit]{}, c.failure()
				})
			} else {
				m.state.setEventSearch(func(sq.SessionEventSearchRequest, context.Context) (sq.SessionEventSearchPage, error) {
					return sq.SessionEventSearchPage{}, c.failure()
				})
			}
			result := m.call(c.toolName, `{"query":"needle"}`)
			if errorCodeOf(result) != "SESSION_QUERY_TOOL_FAILED" || text(result) != "Error: session query operation failed" {
				t.Fatalf("result = %s", asJSON(result))
			}
			for _, secret := range c.secrets {
				if strings.Contains(asJSON(result), secret) || !m.warned(secret) {
					t.Fatalf("secret %q: result %s warnings %v", secret, asJSON(result), m.warnings())
				}
			}
		})
	}
}

// Go analogs of DSH's hostile rejection values: each inspection hook the
// boundary uses (message, class name, cause, code) panics instead of
// throwing from a getter or trap.
type panicMessageError struct{}

func (panicMessageError) Error() string { panic(errors.New("string coercion secondary secret")) }

type panicNameError struct{ message string }

func (e panicNameError) Error() string     { return e.message }
func (e panicNameError) ErrorName() string { panic(errors.New("stack getter secondary secret")) }

type panicCauseError struct{ message string }

func (e panicCauseError) Error() string { return e.message }
func (e panicCauseError) Unwrap() error { panic(errors.New("cause getter secondary secret")) }

type panicCodeError struct{ message string }

func (e panicCodeError) Error() string     { return e.message }
func (e panicCodeError) ErrorCode() string { panic(errors.New("code getter secondary secret")) }

func TestFailsGenericWhenInspectingAnUnsafeFailure(t *testing.T) {
	for _, c := range []struct {
		name       string
		secrets    []string
		diagnostic string
		failure    func() error
	}{
		{"a throwing stack getter", []string{"stack primary secret", "stack getter secondary secret"}, unprintableServiceError,
			func() error { return panicNameError{"stack primary secret"} }},
		{"a throwing cause getter", []string{"cause primary secret", "cause getter secondary secret"}, unprintableServiceError,
			func() error { return panicCauseError{"cause primary secret"} }},
		{"throwing string coercion", []string{"string payload secret", "string coercion secondary secret"}, unprintableServiceError,
			func() error { return panicMessageError{} }},
		{"a throwing code getter", []string{"code primary secret", "code getter secondary secret"}, "code primary secret",
			func() error { return panicCodeError{"code primary secret"} }},
		{"an unknown string code", []string{"unknown code primary secret", "__proto__"}, "unknown code primary secret",
			func() error { return sq.NewSessionQueryError("unknown code primary secret", "__proto__", nil) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := mount(t, mountOptions{})
			m.state.setSessionSearch(func(sq.SessionSearchRequest, context.Context) (sq.SessionSearchPage[sq.SessionSearchHit], error) {
				return sq.SessionSearchPage[sq.SessionSearchHit]{}, c.failure()
			})
			result := m.call("session_search", `{"query":"needle"}`)
			if errorCodeOf(result) != "SESSION_QUERY_TOOL_FAILED" || text(result) != "Error: session query operation failed" {
				t.Fatalf("result = %s", asJSON(result))
			}
			for _, secret := range c.secrets {
				if strings.Contains(asJSON(result), secret) {
					t.Fatalf("leaked %q", secret)
				}
			}
			if !m.warned(c.diagnostic) {
				t.Fatalf("warnings = %v", m.warnings())
			}
		})
	}
}

func TestRetainsAFixedSafeTypedFailureWhenOnlyItsNestedDiagnosticIsUnprintable(t *testing.T) {
	m := mount(t, mountOptions{})
	primary := "typed outer diagnostic secret"
	m.state.setSessionSearch(func(sq.SessionSearchRequest, context.Context) (sq.SessionSearchPage[sq.SessionSearchHit], error) {
		return sq.SessionSearchPage[sq.SessionSearchHit]{}, sq.NewSessionQueryError(primary, sq.CodePersistenceFailed, panicMessageError{})
	})
	result := m.call("session_search", `{"query":"needle"}`)
	if errorCodeOf(result) != "SESSION_QUERY_PERSISTENCE_FAILED" || text(result) != "Error: session history storage is unavailable" ||
		strings.Contains(asJSON(result), primary) || strings.Contains(asJSON(result), "secondary secret") || !m.warned(unprintableServiceError) {
		t.Fatalf("result = %s warnings %v", asJSON(result), m.warnings())
	}
}

func TestLogsAnInspectableCyclicCauseChainWithoutExposingIt(t *testing.T) {
	m := mount(t, mountOptions{})
	outer := &causeError{message: "cyclic outer secret"}
	inner := &causeError{message: "cyclic inner secret", cause: outer}
	outer.cause = inner
	m.state.setSessionSearch(func(sq.SessionSearchRequest, context.Context) (sq.SessionSearchPage[sq.SessionSearchHit], error) {
		return sq.SessionSearchPage[sq.SessionSearchHit]{}, outer
	})
	result := m.call("session_search", `{"query":"needle"}`)
	if errorCodeOf(result) != "SESSION_QUERY_TOOL_FAILED" || text(result) != "Error: session query operation failed" ||
		strings.Contains(asJSON(result), "cyclic outer secret") || strings.Contains(asJSON(result), "cyclic inner secret") {
		t.Fatalf("result = %s", asJSON(result))
	}
	for _, fragment := range []string{"cyclic outer secret", "cyclic inner secret", "[circular error cause]"} {
		if !m.warned(fragment) {
			t.Fatalf("warnings = %v", m.warnings())
		}
	}
}

func TestPreservesStaleCursorDiagnosticsWithoutTransparentlyRestarting(t *testing.T) {
	m := mount(t, mountOptions{config: map[string]any{"maxSearchResults": 2}})
	m.state.setSessionSearch(func(request sq.SessionSearchRequest, _ context.Context) (sq.SessionSearchPage[sq.SessionSearchHit], error) {
		if request.Cursor == "" {
			return sq.SessionSearchPage[sq.SessionSearchHit]{Items: []sq.SessionSearchHit{}, NextCursor: "stale-next"}, nil
		}
		return sq.SessionSearchPage[sq.SessionSearchHit]{}, sq.NewSessionQueryError("stale provider generation", sq.CodeStaleCursor, nil)
	})
	result := m.call("session_search", `{"query":"needle"}`)
	if errorCodeOf(result) != "SESSION_QUERY_STALE_CURSOR" || !strings.Contains(text(result), "retry the complete search call") ||
		len(m.state.sessionReqs()) != 2 {
		t.Fatalf("result = %s", asJSON(result))
	}
}

func TestRejectsARepeatedInternalCursorInsteadOfLooping(t *testing.T) {
	m := mount(t, mountOptions{})
	m.state.setSessionSearch(func(sq.SessionSearchRequest, context.Context) (sq.SessionSearchPage[sq.SessionSearchHit], error) {
		return sq.SessionSearchPage[sq.SessionSearchHit]{Items: []sq.SessionSearchHit{}, NextCursor: "repeat"}, nil
	})
	result := m.call("session_search", `{"query":"needle"}`)
	if errorCodeOf(result) != "SESSION_QUERY_INVALID_CURSOR" || text(result) != "Error: session-search provider repeated a continuation cursor" ||
		len(m.state.sessionReqs()) != 2 {
		t.Fatalf("result = %s", asJSON(result))
	}
}

func TestRendersAuthorizedParentIDsAndAllAvailabilityStates(t *testing.T) {
	m := mount(t, mountOptions{config: map[string]any{"maxSearchResults": 3}})
	m.createSession("parent", "/work", 1, "")
	m.createSession("child", "/work", 2, "parent")
	m.createSession("caller-child", "/work", 3, m.caller.ID())
	m.state.setSessionSearch(func(sq.SessionSearchRequest, context.Context) (sq.SessionSearchPage[sq.SessionSearchHit], error) {
		both := sessionHit("child", "/work", "both", "parent")
		both.Live, both.Persisted = true, true
		persisted := sessionHit("caller-child", "/work", "persisted", m.caller.ID())
		persisted.Live, persisted.Persisted = false, true
		neither := sessionHit("unavailable", "/work", "neither", "")
		neither.Live = false
		return hitPage(both, persisted, neither), nil
	})
	output := text(m.call("session_search", `{"query":"needle"}`))
	for _, want := range []string{"Parent: parent", "Parent: " + string(m.caller.ID()), "Availability: live, persisted",
		"Availability: persisted", "Availability: unavailable"} {
		if !strings.Contains(output, want) {
			t.Fatalf("missing %q in %s", want, output)
		}
	}
}

func seqFilter(from, to float64) sq.SessionEventMetadataFilter {
	return sq.SessionEventMetadataFilter{Kind: "seq", SessionResultRange: sq.SessionResultRange{From: num(from), To: num(to)}}
}

func TestIntersectsCurrentSessionSearchWithTheEventBeforeTheLatestStepAndLeavesOtherTargetsUnchanged(t *testing.T) {
	m := mount(t, mountOptions{})
	m.state.setEventSearch(func(request sq.SessionEventSearchRequest, _ context.Context) (sq.SessionEventSearchPage, error) {
		return sq.SessionEventSearchPage{Session: header(string(request.SessionID), "/work", 1, ""),
			SessionSearchPage: sq.SessionSearchPage[sq.SessionEventSearchHit]{Items: []sq.SessionEventSearchHit{eventHit(request.SessionID, 1, "")}}}, nil
	})
	m.call("session_event_search", `{"query":"prior","seq_from":0,"seq_to":99}`)
	if !containsJSON(m.state.eventReqs()[0].Filters, seqFilter(0, 1)) {
		t.Fatalf("filters = %s", asJSON(m.state.eventReqs()[0].Filters))
	}
	m.createSession("other", "/work", 1, "")
	m.call("session_event_search", `{"session_id":"other","query":"prior","seq_from":0,"seq_to":99}`)
	if !containsJSON(m.state.eventReqs()[1].Filters, seqFilter(0, 99)) {
		t.Fatalf("filters = %s", asJSON(m.state.eventReqs()[1].Filters))
	}
}

func TestReturnsNoCurrentSessionHitsWithoutCallingFTSWhenTheUserRangeStartsInTheActiveStep(t *testing.T) {
	m := mount(t, mountOptions{})
	result := m.call("session_event_search", `{"query":"prior","seq_from":2}`)
	if result.IsError || !strings.Contains(text(result), "No prior event matches found.") || len(m.state.eventReqs()) != 0 {
		t.Fatalf("result = %s", asJSON(result))
	}
}

func TestRequiresACurrentStepBoundaryAndDrainsEventPagesToACappedResult(t *testing.T) {
	m := mount(t, mountOptions{config: map[string]any{"maxSearchResults": 2}})
	noStep := m.createSession("no-step", "/work", 1, "")
	if code := errorCodeOf(m.callWith("session_event_search", `{"query":"q"}`, &fakeAgent{session: noStep}, nil)); code != "SESSION_QUERY_INVALID_FILTER" {
		t.Fatalf("missing = %s", code)
	}
	m.createSession("paged-events", "/work", 1, "")
	m.state.setEventSearch(func(request sq.SessionEventSearchRequest, _ context.Context) (sq.SessionEventSearchPage, error) {
		page := sq.SessionEventSearchPage{Session: header("paged-events", "/work", 1, "")}
		if request.Cursor == "" {
			page.Items = []sq.SessionEventSearchHit{eventHit("paged-events", 1, "")}
			page.NextCursor = "events-next"
		} else {
			page.Items = []sq.SessionEventSearchHit{eventHit("paged-events", 2, ""), eventHit("paged-events", 3, "")}
		}
		return page, nil
	})
	result := m.call("session_event_search", `{"session_id":"paged-events","query":"q"}`)
	requests := m.state.eventReqs()
	if len(requests) != 2 || requests[0].Cursor != "" || requests[1].Cursor != "events-next" || !strings.Contains(text(result), "Result cap reached") {
		t.Fatalf("result = %s", asJSON(result))
	}
}

func TestRejectsCurrentSessionSearchBeforeAnyStepHasStarted(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	mustMount(t, ctx, session.Plugin{}, nil)
	mustMount(t, ctx, sessionprojection.Plugin{}, nil)
	mustMount(t, ctx, &systemprompt.Plugin{}, map[string]any{})
	mustMount(t, ctx, &tools.Plugin{}, nil)
	mustMount(t, ctx, toolregistrynative.Plugin{}, nil)
	mustMount(t, ctx, provideFakeQuery{newFakeState()}, nil)
	mustMount(t, ctx, &agent.Plugin{}, nil)
	mustMount(t, ctx, &Plugin{}, nil)
	store, _ := cordis.Get(ctx, session.Key)
	createdAt := int64(1)
	s, err := store.Create(ctx, "no-boundary-caller", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{CreatedAt: &createdAt, Cwd: "/work"}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := tooltestkit.ExecuteToolFixture(ctx, tools.ToolExecutionInput{
		Name: "session_event_search", Arguments: json.RawMessage(`{"query":"q"}`), CallID: llm.ToolCallID("call-no-boundary"),
		Signal: context.Background(), Agent: &fakeAgent{session: s},
	})
	if err != nil {
		t.Fatal(err)
	}
	if agents, _ := cordis.Get(ctx, agent.Key); agents == nil || agents.TurnBoundaryOf(s) == nil {
		t.Fatal("the turn-boundary projection is not registered")
	}
	if code := errorCodeOf(result); code != "SESSION_QUERY_INVALID_FILTER" {
		t.Fatalf("code = %s", code)
	}
}

func singleHit(m *mounted, id string) {
	m.state.setSessionSearch(func(sq.SessionSearchRequest, context.Context) (sq.SessionSearchPage[sq.SessionSearchHit], error) {
		return hitPage(sessionHit(id, "/work", "", "")), nil
	})
}

func TestPreservesBaseResultsWhenATitleReadFailsAnnotatesTheCodeAndLogsTheFullError(t *testing.T) {
	m := mount(t, mountOptions{})
	m.createSession("hit", "/work", 1, "")
	m.state.titles["hit"] = dsherror.New("title backend failed", "TITLE_BACKEND", nil)
	singleHit(m, "hit")
	result := m.call("session_search", `{"query":"needle"}`)
	if result.IsError || !strings.Contains(text(result), "untitled (title unavailable: SESSION_QUERY_TOOL_FAILED)") ||
		strings.Contains(asJSON(result), "title backend failed") || !m.warned("title backend failed") || !m.warned("HarnessError") {
		t.Fatalf("result = %s warnings %v", asJSON(result), m.warnings())
	}
}

func TestReportsUnknownTitleFailuresAndPreservesAnErrorWithoutAStack(t *testing.T) {
	m := mount(t, mountOptions{})
	m.createSession("unknown-title", "/work", 1, "")
	m.createSession("second-title-failure", "/work", 1, "")
	var titleIDs [][]session.SessionID
	m.state.readTitleSnapshots.onceDo(func(_ context.Context, ids []session.SessionID) ([]sq.SessionTitleObservationResult, error) {
		titleIDs = append(titleIDs, ids)
		return []sq.SessionTitleObservationResult{
			{SessionID: "unknown-title", Status: sq.StatusRejected, Reason: errors.New("string failure")},
			{SessionID: "second-title-failure", Status: sq.StatusRejected, Reason: errors.New("stackless")},
		}, nil
	})
	m.state.setSessionSearch(func(sq.SessionSearchRequest, context.Context) (sq.SessionSearchPage[sq.SessionSearchHit], error) {
		return hitPage(sessionHit("unknown-title", "/work", "", ""), sessionHit("second-title-failure", "/work", "", "")), nil
	})
	result := m.call("session_search", `{"query":"needle"}`)
	if !strings.Contains(text(result), "title unavailable: SESSION_QUERY_TOOL_FAILED") || strings.Contains(asJSON(result), "string failure") ||
		strings.Contains(asJSON(result), "stackless") || m.state.readTitleSnapshots.count() != 1 ||
		asJSON(titleIDs) != `[["unknown-title","second-title-failure"]]` || !m.warned("string failure") || !m.warned("Error: stackless") {
		t.Fatalf("result = %s warnings %v", asJSON(result), m.warnings())
	}
}

func TestIsolatesAnUnprintablePerTitleFailureBehindTheGenericUnavailableMarker(t *testing.T) {
	m := mount(t, mountOptions{})
	m.createSession("hostile-title-failure", "/work", 1, "")
	singleHit(m, "hostile-title-failure")
	m.state.readTitleSnapshots.onceDo(func(context.Context, []session.SessionID) ([]sq.SessionTitleObservationResult, error) {
		return []sq.SessionTitleObservationResult{{SessionID: "hostile-title-failure", Status: sq.StatusRejected, Reason: panicMessageError{}}}, nil
	})
	result := m.call("session_search", `{"query":"needle"}`)
	if result.IsError || !strings.Contains(text(result), "untitled (title unavailable: SESSION_QUERY_TOOL_FAILED)") ||
		strings.Contains(asJSON(result), "secondary secret") || !m.warned(unprintableServiceError) {
		t.Fatalf("result = %s warnings %v", asJSON(result), m.warnings())
	}
}

func TestSanitizesAThrownBatchTitleServiceFailureInsteadOfRenderingItsDiagnostic(t *testing.T) {
	m := mount(t, mountOptions{})
	m.createSession("thrown-title-failure", "/work", 1, "")
	secret := "title batch failed beside hidden-title-session-secret"
	singleHit(m, "thrown-title-failure")
	m.state.readTitleSnapshots.onceDo(func(context.Context, []session.SessionID) ([]sq.SessionTitleObservationResult, error) {
		return nil, errors.New(secret)
	})
	result := m.call("session_search", `{"query":"needle"}`)
	if errorCodeOf(result) != "SESSION_QUERY_TOOL_FAILED" || text(result) != "Error: session query operation failed" ||
		strings.Contains(asJSON(result), secret) || !m.warned(secret) {
		t.Fatalf("result = %s", asJSON(result))
	}
}

func TestDoesNotDowngradeCancellationDuringTitleEnrichment(t *testing.T) {
	m := mount(t, mountOptions{})
	m.createSession("abort-title", "/work", 1, "")
	cancellation := errors.New("cancelled title batch")
	singleHit(m, "abort-title")
	started := make(chan struct{})
	var observed context.Context
	m.state.readTitleSnapshots.always(func(signal context.Context, _ []session.SessionID) ([]sq.SessionTitleObservationResult, error) {
		observed = signal
		close(started)
		<-signal.Done()
		return nil, cancellation
	})
	signal, abort := cancellable()
	defer abort(nil)
	pending := m.start("session_search", `{"query":"needle"}`, signal)
	<-started
	abort(cancellation)
	result := <-pending
	if !result.IsError || strings.Contains(text(result), "title unavailable") || context.Cause(observed) != cancellation {
		t.Fatalf("result = %s", asJSON(result))
	}
}

func TestDoesNotDowngradeAnAuthorizationFailureReturnedByTitleObservation(t *testing.T) {
	m := mount(t, mountOptions{})
	m.createSession("unauthorized-title-error", "/work", 1, "")
	singleHit(m, "unauthorized-title-error")
	m.state.readTitleSnapshots.onceDo(func(context.Context, []session.SessionID) ([]sq.SessionTitleObservationResult, error) {
		return []sq.SessionTitleObservationResult{{SessionID: "unauthorized-title-error", Status: sq.StatusRejected,
			Reason: dsherror.New("title observation became unauthorized", "SESSION_QUERY_TOOL_UNAUTHORIZED", nil)}}, nil
	})
	result := m.call("session_search", `{"query":"needle"}`)
	if errorCodeOf(result) != "SESSION_QUERY_TOOL_UNAUTHORIZED" || text(result) != "Error: session target is outside the caller workspace" ||
		strings.Contains(asJSON(result), "title observation became unauthorized") {
		t.Fatalf("result = %s", asJSON(result))
	}
}

func TestForwardsCallerCancellationIntoDirectTargetAuthorizationAndWaitsForCleanup(t *testing.T) {
	m := mount(t, mountOptions{})
	m.createSession("stalled-direct-authorization", "/work", 1, "")
	signal, abort := cancellable()
	defer abort(nil)
	cancellation := sq.NewSessionQueryError("direct-target authorization cancelled", sq.CodeAborted, nil)
	h := newHold()
	m.state.filterSessions.always(func(signal context.Context, _ []sq.SessionResultFilter) ([]sq.SessionRecord, error) {
		return nil, h.run(signal)
	})
	pending := m.start("session_event_search", `{"session_id":"stalled-direct-authorization","query":"needle"}`, signal)
	<-h.started
	abort(cancellation)
	<-h.abortObserved
	if context.Cause(h.observed.Load().(context.Context)) != error(cancellation) || len(m.state.eventReqs()) != 0 {
		t.Fatal("the authorization did not observe the caller cancellation")
	}
	expectAbortedAfterCleanup(t, m, h, pending, "direct-target authorization cancelled")
	if len(m.state.eventReqs()) != 0 {
		t.Fatal("event search ran")
	}
}

// DSH drives this with fake timers at 1234ms; Go uses a short real deadline.
func TestForwardsTheSearchDeadlineIntoParentAuthorizationAndTimesOutOnlyAfterCleanup(t *testing.T) {
	const timeoutMs = 50
	m := mount(t, mountOptions{config: map[string]any{"searchTimeoutMs": timeoutMs}, enforceTimeout: true})
	m.createSession("stalled-parent-authorization", "/work", 1, "")
	m.state.setSessionSearch(func(sq.SessionSearchRequest, context.Context) (sq.SessionSearchPage[sq.SessionSearchHit], error) {
		return hitPage(sessionHit("authorized-child", "/work", "needle", "stalled-parent-authorization")), nil
	})
	upstream, cancel := cancellable()
	defer cancel(nil)
	h := newHold()
	m.state.filterSessions.always(func(signal context.Context, _ []sq.SessionResultFilter) ([]sq.SessionRecord, error) {
		return nil, h.run(signal)
	})
	pending := m.start("session_search", `{"query":"needle"}`, upstream)
	<-h.started
	<-h.abortObserved
	if len(pending) != 0 || !h.active.Load() {
		t.Fatal("settled before cleanup")
	}
	deadline := h.observed.Load().(context.Context)
	if deadline == upstream || upstream.Err() != nil {
		t.Fatal("the authorization did not receive the derived deadline signal")
	}
	m.state.mu.Lock()
	signals := append([]context.Context{}, m.state.searchSignals...)
	m.state.mu.Unlock()
	if len(signals) != 1 || signals[0] != deadline {
		t.Fatalf("search signals = %v", signals)
	}
	var reason *timeout.TimeoutReason
	if !errors.As(context.Cause(deadline), &reason) || reason.Code != "TOOL_TIMEOUT" || reason.TimeoutMs != timeoutMs {
		t.Fatalf("deadline reason = %v", context.Cause(deadline))
	}
	close(h.cleanup)
	result := <-pending
	if h.active.Load() || errorCodeOf(result) != "TOOL_TIMEOUT" || text(result) != "Error: tool call timed out after 50ms" {
		t.Fatalf("result = %s", asJSON(result))
	}
}

func TestPassesTheExactExecutionSignalToEveryFTSPageAndStopsOnCancellation(t *testing.T) {
	m := mount(t, mountOptions{})
	started := make(chan struct{})
	m.state.setSessionSearch(func(_ sq.SessionSearchRequest, signal context.Context) (sq.SessionSearchPage[sq.SessionSearchHit], error) {
		close(started)
		<-signal.Done()
		return sq.SessionSearchPage[sq.SessionSearchHit]{}, sq.NewSessionQueryError("aborted", sq.CodeAborted, nil)
	})
	signal, abort := cancellable()
	defer abort(nil)
	cancellation := sq.NewSessionQueryError("aborted", sq.CodeAborted, nil)
	pending := m.start("session_search", `{"query":"needle"}`, signal)
	<-started
	abort(cancellation)
	result := <-pending
	m.state.mu.Lock()
	signals := append([]context.Context{}, m.state.searchSignals...)
	m.state.mu.Unlock()
	if !result.IsError || errorCodeOf(result) != "SESSION_QUERY_ABORTED" || len(signals) != 1 ||
		context.Cause(signals[0]) != error(cancellation) || len(m.warnings()) != 0 {
		t.Fatalf("result = %s warnings %v", asJSON(result), m.warnings())
	}
}
