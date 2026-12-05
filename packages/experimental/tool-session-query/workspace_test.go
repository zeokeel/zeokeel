// Port of DSH tests/tool-session-query.spec.ts: `workspace authority and
// lineage redaction`.

package toolsessionquery

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

// holdUntilCleanup is DSH's `started / abortObserved / cleanup` choreography:
// it parks until the signal aborts, then until the test releases cleanup, and
// finally throws the abort reason (`signal.throwIfAborted()`).
type holdUntilCleanup struct {
	started, abortObserved, cleanup chan struct{}
	active                          atomic.Bool
	observed                        atomic.Value
}

func newHold() *holdUntilCleanup {
	return &holdUntilCleanup{started: make(chan struct{}), abortObserved: make(chan struct{}), cleanup: make(chan struct{})}
}

func (h *holdUntilCleanup) run(signal context.Context) error {
	if signal == nil {
		return errors.New("expected an execution signal")
	}
	h.observed.Store(signal)
	h.active.Store(true)
	close(h.started)
	<-signal.Done()
	close(h.abortObserved)
	<-h.cleanup
	h.active.Store(false)
	return context.Cause(signal)
}

func cancellable() (context.Context, context.CancelCauseFunc) {
	return context.WithCancelCause(context.Background())
}

func expectAbortedAfterCleanup(t *testing.T, m *mounted, h *holdUntilCleanup, pending <-chan tools.ToolExecutionResult, message string) {
	t.Helper()
	<-h.abortObserved
	if len(pending) != 0 || !h.active.Load() {
		t.Fatal("the call settled before service cleanup")
	}
	close(h.cleanup)
	result := <-pending
	if h.active.Load() {
		t.Fatal("cleanup did not finish")
	}
	if errorCodeOf(result) != sq.CodeAborted || text(result) != "Error: "+message {
		t.Fatalf("result = %s %s", errorCodeOf(result), text(result))
	}
	if warnings := m.warnings(); len(warnings) != 0 {
		t.Fatalf("cancellation was logged: %v", warnings)
	}
}

func TestFailsClosedWithoutAnAgentAndForDirectCrossWorkspaceTargets(t *testing.T) {
	m := mount(t, mountOptions{})
	m.createSession("outside", "/outside", 1, "")
	missing, err := tooltestkit.ExecuteToolFixture(m.ctx, tools.ToolExecutionInput{
		Name: "session_trace", Arguments: json.RawMessage(`{}`), CallID: llm.ToolCallID("missing-agent"), Signal: context.Background(),
	})
	if err != nil || errorCodeOf(missing) != "SESSION_QUERY_TOOL_MISSING_AGENT" {
		t.Fatalf("missing = %s %v", errorCodeOf(missing), err)
	}
	denied := m.call("session_event_read", `{"session_id":"outside","seq":0}`)
	if errorCodeOf(denied) != "SESSION_QUERY_TOOL_UNAUTHORIZED" || strings.Contains(text(denied), `session "outside"`) {
		t.Fatalf("denied = %s", text(denied))
	}
}

func TestAllowsOnlySelfForANullCwdCallerAndDeniesCrossSessionSearch(t *testing.T) {
	m := mount(t, mountOptions{noCallerCwd: true})
	own := m.call("session_trace", `{}`)
	if own.IsError || !strings.Contains(text(own), "Session caller") {
		t.Fatalf("own = %s", text(own))
	}
	if code := errorCodeOf(m.call("session_search", `{"query":"q"}`)); code != "SESSION_QUERY_TOOL_UNAUTHORIZED" {
		t.Fatalf("search = %s", code)
	}
	m.createSession("other", "", 1, "")
	if code := errorCodeOf(m.call("session_trace", `{"session_id":"other"}`)); code != "SESSION_QUERY_TOOL_UNAUTHORIZED" {
		t.Fatalf("trace = %s", code)
	}
}

func TestMakesHiddenAndNonexistentParentGuessesIndistinguishableWithoutCallingSearch(t *testing.T) {
	m := mount(t, mountOptions{})
	hiddenParent := m.createSession("guessed-hidden-parent-secret", "/outside", 1, "")
	visibleChild := m.createSession("visible-child-of-hidden-parent", "/work", 20, hiddenParent.ID())
	m.state.setSessionSearch(func(sq.SessionSearchRequest, context.Context) (sq.SessionSearchPage[sq.SessionSearchHit], error) {
		return hitPage(sessionHit(string(visibleChild.ID()), "/work", "must not be discoverable", hiddenParent.ID())), nil
	})
	hidden := m.call("session_search", `{"query":"needle","parent_session_ids":["guessed-hidden-parent-secret"]}`)
	missing := m.call("session_search", `{"query":"needle","parent_session_ids":["guessed-missing-parent"]}`)
	if asJSON(hidden) != asJSON(missing) || text(hidden) != "No prior session matches found." ||
		strings.Contains(asJSON(hidden), string(visibleChild.ID())) || len(m.state.sessionReqs()) != 0 {
		t.Fatalf("hidden = %s\nmissing = %s", asJSON(hidden), asJSON(missing))
	}
}

func TestDeduplicatesParentGuessesAndSendsOnlyAuthorizedParentsPlusTheRootMarker(t *testing.T) {
	m := mount(t, mountOptions{})
	m.createSession("visible-parent", "/work", 1, "")
	m.createSession("hidden-parent-filter-secret", "/outside", 1, "")
	m.call("session_search", `{"query":"needle","parent_session_ids":["visible-parent","hidden-parent-filter-secret","visible-parent","missing-parent"],"include_root_sessions":true}`)
	m.call("session_search", `{"query":"needle","parent_session_ids":["hidden-parent-filter-secret"],"include_root_sessions":true}`)
	m.call("session_search", `{"query":"needle","parent_session_ids":["missing-parent"],"include_root_sessions":true}`)
	parents := []sq.SessionResultFilter{}
	for _, request := range m.state.sessionReqs() {
		for _, filter := range request.SessionFilters {
			if filter.Kind == "parent" {
				parents = append(parents, filter)
			}
		}
	}
	want := []sq.SessionResultFilter{
		{Kind: "parent", Values: []*string{str("visible-parent"), nil}},
		{Kind: "parent", Values: []*string{nil}},
		{Kind: "parent", Values: []*string{nil}},
	}
	if asJSON(parents) != asJSON(want) {
		t.Fatalf("parents = %s", asJSON(parents))
	}
}

func TestRejectsUnrequestedOrUnauthorizedRecordsReturnedDuringParentPreauthorization(t *testing.T) {
	m := mount(t, mountOptions{})
	m.state.filterSessions.onceDo(func(context.Context, []sq.SessionResultFilter) ([]sq.SessionRecord, error) {
		return []sq.SessionRecord{
			{Header: header("unrequested-parent", "/work", 1, ""), Live: true},
			{Header: header("requested-parent", "/outside", 1, ""), Live: true},
		}, nil
	})
	result := m.call("session_search", `{"query":"needle","parent_session_ids":["requested-parent"]}`)
	if text(result) != "No prior session matches found." || len(m.state.sessionReqs()) != 0 {
		t.Fatalf("result = %s", text(result))
	}
}

func TestValidatesEveryOtherSearchFilterBeforeParentPreauthorization(t *testing.T) {
	m := mount(t, mountOptions{})
	result := m.call("session_search", `{"query":"needle","parent_session_ids":["guessed-parent"],"event_seq_from":-1}`)
	if errorCodeOf(result) != "SESSION_QUERY_INVALID_FILTER" || m.state.filterSessions.count() != 0 || len(m.state.sessionReqs()) != 0 {
		t.Fatalf("result = %s", text(result))
	}
}

func TestSanitizesParentPreauthorizationFailuresWithoutCallingSearch(t *testing.T) {
	m := mount(t, mountOptions{})
	secret := "conflict at hidden-parent-preauthorization-secret"
	m.state.filterSessions.onceDo(func(context.Context, []sq.SessionResultFilter) ([]sq.SessionRecord, error) {
		return nil, sq.NewSessionQueryError(secret, sq.CodeSourceConflict, nil)
	})
	result := m.call("session_search", `{"query":"needle","parent_session_ids":["guessed-parent"]}`)
	if errorCodeOf(result) != "SESSION_QUERY_TOOL_FAILED" || text(result) != "Error: session query operation failed" ||
		strings.Contains(asJSON(result), secret) || !m.warned(secret) || len(m.state.sessionReqs()) != 0 {
		t.Fatalf("result = %s", asJSON(result))
	}
}

func TestSanitizesDirectTargetAuthorizationFailuresBeforeEventSearch(t *testing.T) {
	m := mount(t, mountOptions{})
	m.createSession("authorization-failure-target", "/work", 1, "")
	secret := "conflict with hidden-authorization-session-secret"
	m.state.filterSessions.onceDo(func(context.Context, []sq.SessionResultFilter) ([]sq.SessionRecord, error) {
		return nil, sq.NewSessionQueryError(secret, sq.CodeSourceConflict, nil)
	})
	result := m.call("session_event_search", `{"session_id":"authorization-failure-target","query":"needle"}`)
	if errorCodeOf(result) != "SESSION_QUERY_TOOL_FAILED" || text(result) != "Error: session query operation failed" ||
		strings.Contains(asJSON(result), secret) || !m.warned(secret) || len(m.state.eventReqs()) != 0 {
		t.Fatalf("result = %s", asJSON(result))
	}
}

func TestPreservesParentPreauthorizationCancellationAndWaitsForCleanupWithoutLoggingIt(t *testing.T) {
	m := mount(t, mountOptions{})
	signal, abort := cancellable()
	defer abort(nil)
	cancellation := sq.NewSessionQueryError("parent preauthorization cancelled", sq.CodeAborted, nil)
	h := newHold()
	m.state.filterSessions.always(func(signal context.Context, _ []sq.SessionResultFilter) ([]sq.SessionRecord, error) {
		return nil, h.run(signal)
	})
	pending := m.start("session_search", `{"query":"needle","parent_session_ids":["guessed-parent"]}`, signal)
	<-h.started
	abort(cancellation)
	<-h.abortObserved
	if len(m.state.sessionReqs()) != 0 {
		t.Fatal("search ran")
	}
	expectAbortedAfterCleanup(t, m, h, pending, "parent preauthorization cancelled")
}

func TestRedactsAnUnauthorizedAncestorAndPrunesUnauthorizedDescendantSubtreesWithoutHiddenIDs(t *testing.T) {
	m := mount(t, mountOptions{})
	hiddenParent := m.createSession("hidden-parent-secret", "/outside", 1, "")
	target := m.createSession("target", "/work", 20, hiddenParent.ID())
	visible := m.createSession("visible-child", "/work", 30, target.ID())
	hidden := m.createSession("hidden-child-secret", "/outside", 40, target.ID())
	m.createSession("hidden-grandchild-secret", "/work", 50, hidden.ID())
	m.state.titles[target.ID()] = "Target title"
	m.state.titles[visible.ID()] = "Visible title"
	output := text(m.call("session_trace", `{"session_id":"target"}`))
	for _, want := range []string{"Target title", "visible-child", "[outside workspace boundary]", "[outside workspace subtree]"} {
		if !strings.Contains(output, want) {
			t.Fatalf("missing %q in %s", want, output)
		}
	}
	for _, secret := range []string{"hidden-parent-secret", "hidden-child-secret", "hidden-grandchild-secret"} {
		if strings.Contains(output, secret) {
			t.Fatalf("leaked %q in %s", secret, output)
		}
	}
}

func TestSanitizesARealOutsideWorkspaceAncestorCycleBeforeTheLineageErrorReachesTheModel(t *testing.T) {
	m := mount(t, mountOptions{})
	m.createSession("hidden-cycle-a-secret", "/outside", 2, "hidden-cycle-b-secret")
	m.createSession("hidden-cycle-b-secret", "/outside", 3, "hidden-cycle-a-secret")
	m.createSession("visible-cycle-target", "/work", 4, "hidden-cycle-a-secret")
	result := m.call("session_trace", `{"session_id":"visible-cycle-target"}`)
	presentation := asJSON(result)
	if errorCodeOf(result) != "SESSION_QUERY_INVALID_LINEAGE" || text(result) != "Error: session lineage is invalid" ||
		strings.Contains(presentation, "hidden-cycle-a-secret") || strings.Contains(presentation, "hidden-cycle-b-secret") {
		t.Fatalf("result = %s", presentation)
	}
}

func TestSanitizesAnUnrelatedFailureFromLineageTracing(t *testing.T) {
	for _, c := range []struct {
		name, code, message, secret string
		makeError                   func() error
	}{
		{"sensitive source conflict", "SESSION_QUERY_TOOL_FAILED", "session query operation failed", "hidden-lineage-session-secret",
			func() error {
				return sq.NewSessionQueryError("conflict with hidden-lineage-session-secret", sq.CodeSourceConflict, nil)
			}},
		{"typed query error", "SESSION_QUERY_PERSISTENCE_FAILED", "session history storage is unavailable", "unrelated persistence failure",
			func() error {
				return sq.NewSessionQueryError("unrelated persistence failure", sq.CodePersistenceFailed, nil)
			}},
		{"plain error", "SESSION_QUERY_TOOL_FAILED", "session query operation failed", "unrelated plain trace failure",
			func() error { return errors.New("unrelated plain trace failure") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := mount(t, mountOptions{})
			m.createSession("trace-failure-target", "/work", 1, "")
			m.state.traceSession.onceDo(func(context.Context, session.SessionID) (*sq.SessionLineageTrace, error) {
				return nil, c.makeError()
			})
			result := m.call("session_trace", `{"session_id":"trace-failure-target"}`)
			if errorCodeOf(result) != c.code || text(result) != "Error: "+c.message ||
				strings.Contains(asJSON(result), c.secret) || !m.warned(c.secret) {
				t.Fatalf("result = %s", asJSON(result))
			}
		})
	}
}

func appendText(t *testing.T, s *session.Session, value string) session.SessionEvent {
	t.Helper()
	return appendUser(t, s, value)
}

func TestSanitizesTypedServiceDiagnostics(t *testing.T) {
	for _, toolName := range []string{"session_event_trace", "session_event_read"} {
		t.Run(toolName, func(t *testing.T) {
			m := mount(t, mountOptions{})
			target := m.createSession(toolName+"-failure-target", "/work", 1, "")
			appendText(t, target, "event")
			secret := "event missing beside hidden-" + toolName + "-secret"
			failure := sq.NewSessionQueryError(secret, sq.CodeEventNotFound, nil)
			if toolName == "session_event_trace" {
				m.state.traceEvent.onceDo(func(context.Context, sq.SessionEventTraceRequest) (*sq.SessionEventTraceObservation, error) {
					return nil, failure
				})
			} else {
				m.state.readEvent.onceDo(func(context.Context, sq.SessionEventReadRequest) (*sq.SessionEventWindow, error) {
					return nil, failure
				})
			}
			result := m.call(toolName, `{"session_id":"`+string(target.ID())+`","seq":0}`)
			if errorCodeOf(result) != "SESSION_QUERY_EVENT_NOT_FOUND" || text(result) != "Error: session event was not found" ||
				strings.Contains(asJSON(result), secret) || !m.warned(secret) {
				t.Fatalf("result = %s", asJSON(result))
			}
		})
	}
}

func TestForwardsTheExactSignalAndWaitsForServiceCleanup(t *testing.T) {
	for _, toolName := range []string{"session_trace", "session_event_trace", "session_event_read"} {
		t.Run(toolName, func(t *testing.T) {
			m := mount(t, mountOptions{})
			target := m.createSession("cancelled-"+toolName, "/work", 1, "")
			appendText(t, target, "pending exact read")
			signal, abort := cancellable()
			defer abort(nil)
			cancellation := sq.NewSessionQueryError(toolName+" cancelled", sq.CodeAborted, nil)
			h := newHold()
			switch toolName {
			case "session_trace":
				m.state.traceSession.always(func(signal context.Context, _ session.SessionID) (*sq.SessionLineageTrace, error) {
					return nil, h.run(signal)
				})
			case "session_event_trace":
				m.state.traceEvent.always(func(signal context.Context, _ sq.SessionEventTraceRequest) (*sq.SessionEventTraceObservation, error) {
					return nil, h.run(signal)
				})
			default:
				m.state.readEvent.always(func(signal context.Context, _ sq.SessionEventReadRequest) (*sq.SessionEventWindow, error) {
					return nil, h.run(signal)
				})
			}
			args := `{"session_id":"` + string(target.ID()) + `"}`
			if toolName != "session_trace" {
				args = `{"session_id":"` + string(target.ID()) + `","seq":0}`
			}
			pending := m.start(toolName, args, signal)
			<-h.started
			abort(cancellation)
			<-h.abortObserved
			// DSH checks identity with the caller's AbortSignal; Go derives
			// contexts, so the observable contract is the forwarded cause.
			if observed := h.observed.Load().(context.Context); context.Cause(observed) != error(cancellation) {
				t.Fatalf("observed cause = %v", context.Cause(observed))
			}
			expectAbortedAfterCleanup(t, m, h, pending, toolName+" cancelled")
		})
	}
}

func TestPreservesCallerCancellationWhileALineageTraceIsPending(t *testing.T) {
	m := mount(t, mountOptions{})
	m.createSession("cancelled-trace-target", "/work", 1, "")
	trace, err := m.engine().TraceSession(nil, "cancelled-trace-target")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	finish := make(chan struct{})
	m.state.traceSession.always(func(context.Context, session.SessionID) (*sq.SessionLineageTrace, error) {
		close(started)
		<-finish
		return trace, nil
	})
	signal, abort := cancellable()
	defer abort(nil)
	pending := m.start("session_trace", `{"session_id":"cancelled-trace-target"}`, signal)
	<-started
	abort(sq.NewSessionQueryError("lineage trace cancelled", sq.CodeAborted, nil))
	close(finish)
	result := <-pending
	if errorCodeOf(result) != sq.CodeAborted || text(result) != "Error: lineage trace cancelled" {
		t.Fatalf("result = %s", asJSON(result))
	}
}

func TestGivesCallerCancellationPrecedenceWhenAPendingTraceRejectsWithInvalidLineage(t *testing.T) {
	m := mount(t, mountOptions{})
	m.createSession("cancelled-invalid-lineage-target", "/work", 1, "")
	started := make(chan struct{})
	fail := make(chan struct{})
	m.state.traceSession.always(func(context.Context, session.SessionID) (*sq.SessionLineageTrace, error) {
		close(started)
		<-fail
		return nil, sq.NewSessionQueryError(`session lineage contains a cycle at "hidden-race-secret"`, sq.CodeInvalidLineage, nil)
	})
	signal, abort := cancellable()
	defer abort(nil)
	pending := m.start("session_trace", `{"session_id":"cancelled-invalid-lineage-target"}`, signal)
	<-started
	abort(sq.NewSessionQueryError("lineage trace cancelled first", sq.CodeAborted, nil))
	close(fail)
	result := <-pending
	if errorCodeOf(result) != sq.CodeAborted || text(result) != "Error: lineage trace cancelled first" ||
		strings.Contains(asJSON(result), "hidden-race-secret") {
		t.Fatalf("result = %s", asJSON(result))
	}
}

func withHeader(record sq.SessionRecord, value session.SessionHeader) sq.SessionRecord {
	record.Header = value
	return record
}

func TestRendersBranchingDescendantsInSourcePreorderWithOneIndentedMarkerPerPrunedSubtree(t *testing.T) {
	m := mount(t, mountOptions{})
	target := m.createSession("branch-target", "/work", 20, "")
	targetRecord := m.record(target.ID())
	descendants := []*sq.SessionLineageNode{
		{
			Session: withHeader(targetRecord, header("branch-first", "/work", 30, "")),
			Descendants: []*sq.SessionLineageNode{
				{Session: withHeader(targetRecord, header("branch-nested", "/work", 40, "")), Descendants: []*sq.SessionLineageNode{}},
				{
					Session: withHeader(targetRecord, header("branch-hidden-secret", "/outside", 50, "")),
					Descendants: []*sq.SessionLineageNode{
						{Session: withHeader(targetRecord, header("branch-hidden-descendant-secret", "/work", 60, "")), Descendants: []*sq.SessionLineageNode{}},
					},
				},
			},
		},
		{Session: withHeader(targetRecord, header("branch-last", "/work", 70, "")), Descendants: []*sq.SessionLineageNode{}},
	}
	root := targetRecord
	m.state.traceSession.always(func(context.Context, session.SessionID) (*sq.SessionLineageTrace, error) {
		return &sq.SessionLineageTrace{Target: targetRecord, Ancestors: []sq.SessionRecord{}, Descendants: descendants, Complete: true, Root: &root}, nil
	})
	titleReads := []session.SessionID{}
	m.state.readTitleSnapshots.always(func(_ context.Context, ids []session.SessionID) ([]sq.SessionTitleObservationResult, error) {
		titleReads = append(titleReads, ids...)
		seen := map[session.SessionID]bool{}
		out := []sq.SessionTitleObservationResult{}
		for _, id := range ids {
			if seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, sq.SessionTitleObservationResult{SessionID: id, Status: sq.StatusFulfilled,
				Value: &sq.SessionTitleObservation{Session: header(string(id), "/work", 1, "")}})
		}
		return out, nil
	})
	output := text(m.call("session_trace", `{"session_id":"branch-target"}`))
	want := strings.Join([]string{
		"Descendants:",
		"- branch-first — untitled | 1970-01-01T00:00:00.030Z | live",
		"  - branch-nested — untitled | 1970-01-01T00:00:00.040Z | live",
		"  - [outside workspace subtree]",
		"- branch-last — untitled | 1970-01-01T00:00:00.070Z | live",
	}, "\n")
	if got := output[strings.Index(output, "Descendants:"):]; got != want {
		t.Fatalf("descendants =\n%s", got)
	}
	if asJSON(titleReads) != `["branch-target","branch-first","branch-nested","branch-last"]` {
		t.Fatalf("title reads = %s", asJSON(titleReads))
	}
}

func TestRendersAuthorizedAncestorsAndAnUnresolvedLineageBoundaryWithoutLeakingIt(t *testing.T) {
	m := mount(t, mountOptions{})
	m.createSession("visible-root", "/work", 5, "")
	m.createSession("visible-target", "/work", 6, "visible-root")
	if complete := text(m.call("session_trace", `{"session_id":"visible-target"}`)); !strings.Contains(complete, "visible-root") {
		t.Fatalf("complete = %s", complete)
	}
	m.createSession("incomplete-target", "/work", 7, "missing-parent-secret")
	redacted := text(m.call("session_trace", `{"session_id":"incomplete-target"}`))
	if !strings.Contains(redacted, "[outside workspace boundary]") || strings.Contains(redacted, "missing-parent-secret") {
		t.Fatalf("redacted = %s", redacted)
	}
}

func TestRendersUnavailableTraceRecordsAndKeepsASelfIDDescendantAuthorized(t *testing.T) {
	m := mount(t, mountOptions{})
	target := m.createSession("trace-unavailable", "/work", 1, "")
	unavailable := m.record(target.ID())
	unavailable.Live, unavailable.Persisted = false, false
	persisted := m.record(m.caller.ID())
	persisted.Live, persisted.Persisted = false, true
	m.state.traceSession.always(func(context.Context, session.SessionID) (*sq.SessionLineageTrace, error) {
		root := unavailable
		return &sq.SessionLineageTrace{Target: unavailable, Ancestors: []sq.SessionRecord{},
			Descendants: []*sq.SessionLineageNode{{Session: persisted, Descendants: []*sq.SessionLineageNode{}}}, Complete: true, Root: &root}, nil
	})
	output := text(m.call("session_trace", `{"session_id":"trace-unavailable"}`))
	if !strings.Contains(output, "Availability: unavailable") || !strings.Contains(output, string(m.caller.ID())) || !strings.Contains(output, "persisted") {
		t.Fatalf("output = %s", output)
	}
}

func TestRejectsEveryPayloadObservationWhoseTargetMovedAfterPreAuthorization(t *testing.T) {
	m := mount(t, mountOptions{})
	target := m.createSession("moving-target", "/work", 1, "")
	appendText(t, target, "authorized payload")
	moved := header("moving-target", "/outside", 1, "")

	m.state.setEventSearch(func(sq.SessionEventSearchRequest, context.Context) (sq.SessionEventSearchPage, error) {
		return sq.SessionEventSearchPage{Session: moved, SessionSearchPage: sq.SessionSearchPage[sq.SessionEventSearchHit]{
			Items: []sq.SessionEventSearchHit{eventHit("moving-target", 0, "secret event hit")}}}, nil
	})
	search := m.call("session_event_search", `{"session_id":"moving-target","query":"secret"}`)
	if errorCodeOf(search) != "SESSION_QUERY_TOOL_UNAUTHORIZED" || strings.Contains(text(search), "secret event hit") {
		t.Fatalf("search = %s", asJSON(search))
	}

	lineage, err := m.engine().TraceSession(nil, "moving-target")
	if err != nil {
		t.Fatal(err)
	}
	m.state.traceSession.onceDo(func(context.Context, session.SessionID) (*sq.SessionLineageTrace, error) {
		copied := *lineage
		copied.Target.Header = moved
		return &copied, nil
	})
	if code := errorCodeOf(m.call("session_trace", `{"session_id":"moving-target"}`)); code != "SESSION_QUERY_TOOL_UNAUTHORIZED" {
		t.Fatalf("trace = %s", code)
	}

	eventTrace, err := m.engine().TraceEvent(nil, sq.SessionEventTraceRequest{SessionID: "moving-target", Seq: 0})
	if err != nil {
		t.Fatal(err)
	}
	m.state.traceEvent.onceDo(func(context.Context, sq.SessionEventTraceRequest) (*sq.SessionEventTraceObservation, error) {
		copied := *eventTrace
		copied.Session = moved
		return &copied, nil
	})
	if code := errorCodeOf(m.call("session_event_trace", `{"session_id":"moving-target","seq":0}`)); code != "SESSION_QUERY_TOOL_UNAUTHORIZED" {
		t.Fatalf("event trace = %s", code)
	}

	window, err := m.engine().ReadEvent(nil, sq.SessionEventReadRequest{SessionID: "moving-target", Seq: 0})
	if err != nil {
		t.Fatal(err)
	}
	m.state.readEvent.onceDo(func(context.Context, sq.SessionEventReadRequest) (*sq.SessionEventWindow, error) {
		copied := *window
		copied.Session = moved
		return &copied, nil
	})
	if code := errorCodeOf(m.call("session_event_read", `{"session_id":"moving-target","seq":0}`)); code != "SESSION_QUERY_TOOL_UNAUTHORIZED" {
		t.Fatalf("event read = %s", code)
	}

	m.state.setSessionSearch(func(sq.SessionSearchRequest, context.Context) (sq.SessionSearchPage[sq.SessionSearchHit], error) {
		return hitPage(sessionHit("moving-target", "/work", "safe hit", "")), nil
	})
	m.state.readTitleSnapshots.onceDo(func(context.Context, []session.SessionID) ([]sq.SessionTitleObservationResult, error) {
		return []sq.SessionTitleObservationResult{{SessionID: "moving-target", Status: sq.StatusFulfilled,
			Value: &sq.SessionTitleObservation{Session: moved, Title: titleSnapshot("secret moved title")}}}, nil
	})
	titled := m.call("session_search", `{"query":"safe"}`)
	if errorCodeOf(titled) != "SESSION_QUERY_TOOL_UNAUTHORIZED" || strings.Contains(text(titled), "secret moved title") {
		t.Fatalf("titled = %s", asJSON(titled))
	}
}

func TestRejectsADefaultSelfReadWhenItsSameIDObservationMovedAfterCallerCapture(t *testing.T) {
	m := mount(t, mountOptions{})
	secret := appendRaw(t, m.caller, "context/message", map[string]any{
		"content": []any{map[string]any{"type": "text", "text": "same-id moved secret"}},
		"source":  map[string]any{"kind": "test"},
	})
	window, err := m.engine().ReadEvent(nil, sq.SessionEventReadRequest{SessionID: m.caller.ID(), Seq: secret.Seq})
	if err != nil {
		t.Fatal(err)
	}
	m.state.readEvent.onceDo(func(context.Context, sq.SessionEventReadRequest) (*sq.SessionEventWindow, error) {
		copied := *window
		copied.Session = header(string(m.caller.ID()), "/outside", 10, "")
		return &copied, nil
	})
	denied := m.call("session_event_read", `{"seq":`+itoa(int(secret.Seq))+`}`)
	if errorCodeOf(denied) != "SESSION_QUERY_TOOL_UNAUTHORIZED" || strings.Contains(text(denied), "same-id moved secret") {
		t.Fatalf("denied = %s", asJSON(denied))
	}
}
