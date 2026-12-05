// Go-only test helpers shared by the ported specs.

package sessionformatv2tov3

import (
	"regexp"
	"strings"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// j parses a JSON literal (the TypeScript object literals of the specs).
func j(s string) sf.Value {
	v, err := sf.ParseJSON([]byte(s))
	if err != nil {
		panic(err.Error() + ": " + s)
	}
	return v
}

func o(s string) *sf.Object { return j(s).(*sf.Object) }

// expectError mirrors `toThrow(/regex/)`.
func expectError(t *testing.T, err error, pattern string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error matching %q, got nil", pattern)
	}
	if !regexp.MustCompile(pattern).MatchString(err.Error()) {
		t.Fatalf("expected error matching %q, got %q", pattern, err.Error())
	}
}

// expectErrorContains mirrors `toThrow('substring')`.
func expectErrorContains(t *testing.T, err error, substring string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error containing %q, got nil", substring)
	}
	if !strings.Contains(err.Error(), substring) {
		t.Fatalf("expected error containing %q, got %q", substring, err.Error())
	}
}

// expectAnyError mirrors a bare `toThrow()`.
func expectAnyError(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
}

func expectUnsupported(t *testing.T, err error) {
	t.Helper()
	if !sf.IsUnsupportedMigration(err) {
		t.Fatalf("expected SessionFormatUnsupportedMigrationError, got %v", err)
	}
}

func expectSessionFormatError(t *testing.T, err error) {
	t.Helper()
	if !sf.IsSessionFormatError(err) {
		t.Fatalf("expected SessionFormatError, got %v", err)
	}
}

func expectNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// mustT fails the test on an unexpected error.
func mustT[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return v
	}
}

// matchObject mirrors vitest toMatchObject.
func matchObject(actual, expected sf.Value) bool {
	switch e := expected.(type) {
	case *sf.Object:
		a, ok := sf.AsObject(actual)
		if !ok {
			return false
		}
		for _, k := range e.Keys() {
			if !a.Has(k) || !matchObject(a.At(k), e.At(k)) {
				return false
			}
		}
		return true
	case []sf.Value:
		a, ok := sf.AsArray(actual)
		if !ok || len(a) != len(e) {
			return false
		}
		for i := range e {
			if !matchObject(a[i], e[i]) {
				return false
			}
		}
		return true
	}
	return sf.DeepEqual(actual, expected)
}

func expectMatch(t *testing.T, actual, expected sf.Value) {
	t.Helper()
	if !matchObject(actual, expected) {
		t.Fatalf("value does not match\n got: %s\nwant: %s", sf.Stringify(actual), sf.Stringify(expected))
	}
}

// expectEqual mirrors toEqual (undefined-valued members are ignored by stripping them).
func expectEqual(t *testing.T, actual, expected sf.Value) {
	t.Helper()
	if !sf.DeepEqual(stripUndefined(actual), stripUndefined(expected)) {
		t.Fatalf("value differs\n got: %s\nwant: %s", sf.Stringify(actual), sf.Stringify(expected))
	}
}

func stripUndefined(v sf.Value) sf.Value {
	switch x := v.(type) {
	case *sf.Object:
		out := sf.NewObject()
		for _, k := range x.Keys() {
			if child := x.At(k); !sf.IsUndefined(child) {
				out.Set(k, stripUndefined(child))
			}
		}
		return out
	case []sf.Value:
		out := make([]sf.Value, len(x))
		for i, child := range x {
			out[i] = stripUndefined(child)
		}
		return out
	case []sf.Event:
		return stripUndefined(eventsValue(x))
	case *sf.Artifact:
		return stripUndefined(artifactValue(x))
	}
	return v
}

func expectArtifactEqual(t *testing.T, actual, expected *sf.Artifact) {
	t.Helper()
	expectEqual(t, artifactValue(actual), artifactValue(expected))
}

// expectSame mirrors `toBe` for a restored artifact.
func expectSame(t *testing.T, actual *sf.Artifact, err error, expected *sf.Artifact) {
	t.Helper()
	expectNoError(t, err)
	if actual != expected {
		t.Fatal("expected the same artifact")
	}
}

func eventsValue(events []sf.Event) []sf.Value {
	out := make([]sf.Value, len(events))
	for i, e := range events {
		if e == nil {
			out[i] = nil
		} else {
			out[i] = e
		}
	}
	return out
}

func artifactValue(a *sf.Artifact) *sf.Object {
	return sf.NewObject("header", a.Header, "inheritedEventCount", a.InheritedEventCount, "events", eventsValue(a.Events))
}

// spread mirrors `{ ...base, k: v, ... }` on a fresh object.
func spread(base *sf.Object, kv ...any) *sf.Object {
	return base.With(kv...)
}

func data(event sf.Event) *sf.Object { d, _ := sf.AsObject(event.At("data")); return d }

func filterEvents(events []sf.Event, keep func(sf.Event) bool) []sf.Event {
	out := []sf.Event{}
	for _, e := range events {
		if keep(e) {
			out = append(out, e)
		}
	}
	return out
}

func ofType(types ...string) func(sf.Event) bool {
	s := set(types...)
	return func(e sf.Event) bool { return s[eventType(e)] }
}

func notType(typ string) func(sf.Event) bool {
	return func(e sf.Event) bool { return eventType(e) != typ }
}

func findEvent(events []sf.Event, keep func(sf.Event) bool) sf.Event {
	for _, e := range events {
		if keep(e) {
			return e
		}
	}
	return nil
}

func last(events []sf.Event) sf.Event {
	if len(events) == 0 {
		return nil
	}
	return events[len(events)-1]
}

func concat(parts ...[]sf.Event) []sf.Event {
	out := []sf.Event{}
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func denseEvents(events []sf.Event) []sf.Event {
	out := make([]sf.Event, len(events))
	for i, e := range events {
		out[i] = e.With("seq", i)
	}
	return out
}

func jsonOf(v any) string {
	switch x := v.(type) {
	case []sf.Event:
		return sf.Stringify(eventsValue(x))
	case *sf.Artifact:
		return sf.Stringify(artifactValue(x))
	case sf.Value:
		return sf.Stringify(x)
	}
	panic("jsonOf")
}

// runStage drives one V2→V3 stage over events (each event's seq as given).
func runStage(sourceHeader *sf.Object, cut sf.OptionalCount, kind string, events []sf.Event) (*sf.Artifact, error) {
	target, err := SessionFormatV2ToV3.MigrateHeader(sourceHeader)
	if err != nil {
		return nil, err
	}
	stage, err := SessionFormatV2ToV3.CreateStage(sf.MigrationStageInput{
		SourceHeader: sourceHeader, TargetHeader: target, SourceInheritedEventCount: cut, SourceKind: kind,
	})
	if err != nil {
		return nil, err
	}
	collector := &sf.EventCollector{}
	for _, e := range events {
		if err := stage.TransformEvent(e, collector); err != nil {
			return nil, err
		}
	}
	inherited, err := stage.Finish(collector)
	if err != nil {
		return nil, err
	}
	values := collector.Values
	if values == nil {
		values = []sf.Event{}
	}
	return &sf.Artifact{Header: target, InheritedEventCount: inherited, Events: values}, nil
}

func noKnown() map[string]bool { return map[string]bool{} }

// knownSessionEventTypes is a private copy of KNOWN_SESSION_EVENT_TYPES
// (DSH packages/core/session/src/known-event-types.ts).
var knownSessionEventTypes = set(
	"action-cards/decision", "agent-preset/selected", "agent/inbox/spliced", "approval/asked", "approval/decided",
	"approval/policy", "assistant/attempt", "assistant/message", "command/done", "command/run", "compaction/end",
	"compaction/prune", "compaction/start", "compaction/summary", "deliverables/presented", "developer/message",
	"feedback/message-delete", "feedback/message-put", "feedback/record", "goal/change", "hook/invoked", "hook/result",
	"image/offload", "job/registered", "job/settled", "llm/retry", "llm/retry-started", "model/selection",
	"permission/preset", "plan/mode", "request/context", "request/header", "sandbox/mode", "schedule/change",
	"session-log-deepseek/delivery-accepted", "session/end-seed", "session/title", "session/title-llm-request",
	"step/end", "step/start", "subagent/catalog", "subagent/descriptor", "subagent/model-selection-policy",
	"system/message", "team/member", "team/message/delivered", "team/message/queued", "team/mode", "team/task",
	"todo/write", "tool-workflow/agent-end", "tool-workflow/agent-start", "tool-workflow/run-end",
	"tool-workflow/run-start", "tool/call", "tool/ptc-dispatch", "tool/ptc-dispatch-start", "tool/result",
	"turn/end", "turn/start", "user/message", "web/deepseek-search-llm-request", "working-directory/change",
	"workspace-root/change", "workspace/changes",
)

var strictCurrent = sf.RestoreOptions{Recovery: sf.RecoveryStrict, Validation: sf.ValidationCurrent}

// restoreRows decodes rows through a catalog restore and finishes it.
func restoreRows(catalog sf.Catalog, header sf.Value, options sf.RestoreOptions, rows ...sf.Event) (*sf.Artifact, error) {
	restore, err := catalog.CreateRestore(header, options)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		var value sf.Value = row
		if row == nil {
			value = nil
		}
		if err := restore.DecodeRow(value); err != nil {
			return nil, err
		}
	}
	return restore.Finish()
}

// reopenV3 encodes an artifact with the V3 codec and restores it through catalog.
func reopenV3(catalog sf.Catalog, artifact *sf.Artifact, options sf.RestoreOptions) (*sf.Artifact, error) {
	header, err := ReleasedV3SessionFormatCodec.EncodeHeader(artifact.Header, artifact.InheritedEventCount)
	if err != nil {
		return nil, err
	}
	rows := make([]sf.Event, len(artifact.Events))
	for i, e := range artifact.Events {
		if rows[i], err = ReleasedV3SessionFormatCodec.EncodeEvent(e); err != nil {
			return nil, err
		}
	}
	return restoreRows(catalog, header, options, rows...)
}

func physical(header *sf.Object) *sf.Object {
	return sf.NewObject("type", "session").With(objectPairs(header)...)
}

func objectPairs(obj *sf.Object) []any {
	out := []any{}
	for _, k := range obj.Keys() {
		out = append(out, k, obj.At(k))
	}
	return out
}
