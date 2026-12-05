// Port of DSH packages/experimental/hook-protocol/tests/events.spec.ts.

package hookprotocol_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	hookprotocol "github.com/zeokeel/zeokeel/packages/experimental/hook-protocol"
)

// newSessionForEvents builds the detached Session DSH's `Session.create` gives
// the spec.
func newSessionForEvents(t *testing.T, id string) *session.Session {
	t.Helper()
	target, err := session.NewSession(session.SessionID(id), nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	return target
}

// findEvent returns the first event of eventType.
func findEvent(target *session.Session, eventType string) (session.SessionEvent, bool) {
	for _, event := range target.Events() {
		if event.Type == eventType {
			return event, true
		}
	}
	return session.SessionEvent{}, false
}

// dataJSON renders an event's data through DSH's field order.
func dataJSON(t *testing.T, event session.SessionEvent) string {
	t.Helper()
	encoded, err := json.Marshal(event.Data)
	if err != nil {
		t.Fatalf("marshal event data: %v", err)
	}
	return string(encoded)
}

func TestAppendHookInvokedRecordsALogOnlyEvent(t *testing.T) {
	target := newSessionForEvents(t, "s")
	if err := hookprotocol.AppendHookInvoked(target, hookprotocol.HookInvocation{
		Turn: 1, Point: "PreToolUse", Dialect: hookprotocol.HookDialectClaudeCode, HandlerID: "h1", Matcher: pattern("Bash"),
	}); err != nil {
		t.Fatalf("append: %v", err)
	}

	event, ok := findEvent(target, hookprotocol.SessionEventTypeHookInvoked)
	if !ok {
		t.Fatal("no hook/invoked event")
	}
	want := `{"turn":1,"point":"PreToolUse","dialect":"claude-code","handlerId":"h1","matcher":"Bash"}`
	if got := dataJSON(t, event); got != want {
		t.Fatalf("data = %s, want %s", got, want)
	}
	// Log-only: no surfaceOp on the event.
	if event.SurfaceOp != nil {
		t.Fatalf("surfaceOp = %v", *event.SurfaceOp)
	}
}

func TestAppendHookInvokedOmitsAbsentMatcher(t *testing.T) {
	for name, invocation := range map[string]hookprotocol.HookInvocation{
		"absent":    {Turn: 2, Point: "Stop", Dialect: hookprotocol.HookDialectCodex, HandlerID: "h2"},
		"nil-field": {Turn: 2, Point: "Stop", Dialect: hookprotocol.HookDialectCodex, HandlerID: "h2", Matcher: nil},
	} {
		t.Run(name, func(t *testing.T) {
			target := newSessionForEvents(t, "s")
			if err := hookprotocol.AppendHookInvoked(target, invocation); err != nil {
				t.Fatalf("append: %v", err)
			}
			event, ok := findEvent(target, hookprotocol.SessionEventTypeHookInvoked)
			if !ok {
				t.Fatal("no hook/invoked event")
			}
			want := `{"turn":2,"point":"Stop","dialect":"codex","handlerId":"h2"}`
			if got := dataJSON(t, event); got != want {
				t.Fatalf("data = %s, want %s", got, want)
			}
		})
	}
}

func TestAppendHookResultDerivesFields(t *testing.T) {
	target := newSessionForEvents(t, "s")
	exit := 2
	if err := hookprotocol.AppendHookResult(target, hookprotocol.HookResultRecord{
		Turn: 1, Point: "PreToolUse", HandlerID: "h1",
		StderrSummaryMaxChars: 500, DurationMs: 5,
		Output: hookprotocol.HookOutput{ExitCode: &exit, Stderr: "blocked", Decision: hookprotocol.DecisionDeny},
	}); err != nil {
		t.Fatalf("append: %v", err)
	}
	event, ok := findEvent(target, hookprotocol.SessionEventTypeHookResult)
	if !ok {
		t.Fatal("no hook/result event")
	}
	want := `{"turn":1,"point":"PreToolUse","handlerId":"h1","decision":"deny","exitCode":2,"stderrSummary":"blocked","durationMs":5}`
	if got := dataJSON(t, event); got != want {
		t.Fatalf("data = %s, want %s", got, want)
	}

	// A result with no exit code / no stderr (e.g. a hook that could not run)
	// omits both keys.
	sparse := newSessionForEvents(t, "s2")
	if err := hookprotocol.AppendHookResult(sparse, hookprotocol.HookResultRecord{
		Turn: 1, Point: "Stop", HandlerID: "h3",
		StderrSummaryMaxChars: 500, DurationMs: 5,
		Output: hookprotocol.HookOutput{Decision: hookprotocol.DecisionAllow},
	}); err != nil {
		t.Fatalf("append: %v", err)
	}
	sparseEvent, ok := findEvent(sparse, hookprotocol.SessionEventTypeHookResult)
	if !ok {
		t.Fatal("no hook/result event")
	}
	wantSparse := `{"turn":1,"point":"Stop","handlerId":"h3","decision":"allow","durationMs":5}`
	if got := dataJSON(t, sparseEvent); got != wantSparse {
		t.Fatalf("data = %s, want %s", got, wantSparse)
	}
}

func TestAppendHookResultDecisionFallsBackToStopThenPass(t *testing.T) {
	target := newSessionForEvents(t, "s")
	halt := false
	records := []struct {
		handlerID string
		output    hookprotocol.HookOutput
		want      string
	}{
		{"halt", hookprotocol.HookOutput{Continue: &halt}, "stop"},
		{"noop", hookprotocol.HookOutput{}, "pass"},
		// An explicit decision wins over the continue:false fallback.
		{"both", hookprotocol.HookOutput{Continue: &halt, Decision: hookprotocol.DecisionBlock}, "block"},
	}
	var want []string
	for _, record := range records {
		if err := hookprotocol.AppendHookResult(target, hookprotocol.HookResultRecord{
			Turn: 1, Point: "Stop", HandlerID: record.handlerID,
			StderrSummaryMaxChars: 500, DurationMs: 5, Output: record.output,
		}); err != nil {
			t.Fatalf("append: %v", err)
		}
		want = append(want, `["`+record.handlerID+`","`+record.want+`"]`)
	}

	var got []string
	for _, event := range target.Events() {
		if event.Type != hookprotocol.SessionEventTypeHookResult {
			continue
		}
		var data map[string]any
		if err := json.Unmarshal([]byte(dataJSON(t, event)), &data); err != nil {
			t.Fatalf("decode data: %v", err)
		}
		got = append(got, `["`+data["handlerId"].(string)+`","`+data["decision"].(string)+`"]`)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("decisions = %v, want %v", got, want)
	}
}

func TestAppendHookResultStderrSummaryIsTrimmedAndTruncated(t *testing.T) {
	target := newSessionForEvents(t, "s")
	exit := 2
	if err := hookprotocol.AppendHookResult(target, hookprotocol.HookResultRecord{
		Turn: 1, Point: "PreToolUse", HandlerID: "long",
		StderrSummaryMaxChars: 500, DurationMs: 5,
		Output: hookprotocol.HookOutput{ExitCode: &exit, Stderr: "  " + strings.Repeat("x", 600) + "  "},
	}); err != nil {
		t.Fatalf("append: %v", err)
	}
	event, ok := findEvent(target, hookprotocol.SessionEventTypeHookResult)
	if !ok {
		t.Fatal("no hook/result event")
	}
	var data map[string]any
	if err := json.Unmarshal([]byte(dataJSON(t, event)), &data); err != nil {
		t.Fatalf("decode data: %v", err)
	}
	if got := data["stderrSummary"].(string); got != strings.Repeat("x", 500)+"…" {
		t.Fatalf("stderrSummary = %q", got)
	}
}

func TestAppendHookResultKeepsACappedStderrVerbatim(t *testing.T) {
	target := newSessionForEvents(t, "s")
	exit := 2
	if err := hookprotocol.AppendHookResult(target, hookprotocol.HookResultRecord{
		Turn: 1, Point: "PreToolUse", HandlerID: "edge",
		StderrSummaryMaxChars: 500, DurationMs: 5,
		Output: hookprotocol.HookOutput{ExitCode: &exit, Stderr: strings.Repeat("y", 500)},
	}); err != nil {
		t.Fatalf("append: %v", err)
	}
	event, ok := findEvent(target, hookprotocol.SessionEventTypeHookResult)
	if !ok {
		t.Fatal("no hook/result event")
	}
	var data map[string]any
	if err := json.Unmarshal([]byte(dataJSON(t, event)), &data); err != nil {
		t.Fatalf("decode data: %v", err)
	}
	if got := data["stderrSummary"].(string); got != strings.Repeat("y", 500) {
		t.Fatalf("stderrSummary = %q", got)
	}
}

func TestAppendHookEventsCorrelateByHandlerID(t *testing.T) {
	target := newSessionForEvents(t, "s")
	if err := hookprotocol.AppendHookInvoked(target, hookprotocol.HookInvocation{
		Turn: 1, Point: "PreToolUse", Dialect: hookprotocol.HookDialectClaudeCode, HandlerID: "pair-1",
	}); err != nil {
		t.Fatalf("append invoked: %v", err)
	}
	if err := hookprotocol.AppendHookResult(target, hookprotocol.HookResultRecord{
		Turn: 1, Point: "PreToolUse", HandlerID: "pair-1",
		StderrSummaryMaxChars: 500, DurationMs: 5,
		Output: hookprotocol.HookOutput{Decision: hookprotocol.DecisionAllow},
	}); err != nil {
		t.Fatalf("append result: %v", err)
	}

	invoked, ok := findEvent(target, hookprotocol.SessionEventTypeHookInvoked)
	if !ok {
		t.Fatal("no hook/invoked event")
	}
	result, ok := findEvent(target, hookprotocol.SessionEventTypeHookResult)
	if !ok {
		t.Fatal("no hook/result event")
	}
	if !strings.Contains(dataJSON(t, invoked), `"handlerId":"pair-1"`) {
		t.Fatalf("invoked handlerId: %s", dataJSON(t, invoked))
	}
	if !strings.Contains(dataJSON(t, result), `"handlerId":"pair-1"`) {
		t.Fatalf("result handlerId: %s", dataJSON(t, result))
	}
}

func TestSummarizeStderr(t *testing.T) {
	t.Run("returns nil for empty/whitespace stderr", func(t *testing.T) {
		if got := hookprotocol.SummarizeStderr("", 500); got != nil {
			t.Fatalf("got %q", *got)
		}
		if got := hookprotocol.SummarizeStderr("  \n\t ", 500); got != nil {
			t.Fatalf("got %q", *got)
		}
	})

	t.Run("passes through a summary at or under the cap, trimmed", func(t *testing.T) {
		if got := hookprotocol.SummarizeStderr("  blocked: bad tool  ", 500); got == nil || *got != "blocked: bad tool" {
			t.Fatalf("got %v", got)
		}
		if got := hookprotocol.SummarizeStderr("abc", 3); got == nil || *got != "abc" {
			t.Fatalf("got %v", got)
		}
	})

	t.Run("truncates past the cap with an ellipsis", func(t *testing.T) {
		if got := hookprotocol.SummarizeStderr("abcdef", 4); got == nil || *got != "abcd…" {
			t.Fatalf("got %v", got)
		}
		if got := hookprotocol.SummarizeStderr(strings.Repeat("x", 600), 500); got == nil || *got != strings.Repeat("x", 500)+"…" {
			t.Fatalf("got %v", got)
		}
	})
}
