// Port of DSH tests/tool-session-query.spec.ts: `trace and exact read
// rendering`.

package toolsessionquery

import (
	"context"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
)

func TestRendersADeeplyNestedLineageWithoutRecursiveConsumerTraversal(t *testing.T) {
	m := mount(t, mountOptions{})
	target := m.createSession("deep-target", "/work", 1, "")
	targetRecord := m.record(target.ID())
	const depth = 3000
	descendants := []*sq.SessionLineageNode{}
	for index := depth; index >= 1; index-- {
		descendants = []*sq.SessionLineageNode{{
			Session:     withHeader(targetRecord, header("deep-"+itoa(index), "/work", int64(index), "")),
			Descendants: descendants,
		}}
	}
	m.state.traceSession.always(func(context.Context, session.SessionID) (*sq.SessionLineageTrace, error) {
		root := targetRecord
		return &sq.SessionLineageTrace{Target: targetRecord, Ancestors: []sq.SessionRecord{}, Descendants: descendants, Complete: true, Root: &root}, nil
	})
	m.state.readTitleSnapshots.always(func(_ context.Context, ids []session.SessionID) ([]sq.SessionTitleObservationResult, error) {
		seen := map[session.SessionID]bool{}
		out := []sq.SessionTitleObservationResult{}
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				out = append(out, sq.SessionTitleObservationResult{SessionID: id, Status: sq.StatusFulfilled,
					Value: &sq.SessionTitleObservation{Session: header(string(id), "/work", 1, "")}})
			}
		}
		return out, nil
	})
	output := text(m.call("session_trace", `{"session_id":"deep-target"}`))
	if !strings.Contains(output, "Descendants:\n- deep-1 —") || !strings.Contains(output, strings.Repeat("  ", depth-1)+"- deep-3000 —") {
		t.Fatalf("output head = %.200s", output)
	}
}

func TestRendersEveryEventRelationshipSequenceAndAUTCTargetTimestamp(t *testing.T) {
	m := mount(t, mountOptions{})
	s := m.createSession("relationships", "/work", 1, "")
	appendUser(t, s, "source")
	if _, err := s.Append("user/message", llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("replacement")}, llm.MessageSource{Kind: "test"}),
		&session.SurfaceIntent{SurfaceOp: session.ReplaceOp(0, 0), SourceEventSeqs: []session.SessionSeq{0}}); err != nil {
		t.Fatal(err)
	}
	output := text(m.call("session_event_trace", `{"session_id":"relationships","seq":0}`))
	for _, want := range []string{"Replacement chain: 1", "Events cited directly as sources: none", "Direct derived events: 1",
		formatTime(s.SnapshotEvents(0, 1)[0].Time)} {
		if !strings.Contains(output, want) {
			t.Fatalf("missing %q in %s", want, output)
		}
	}
}

func TestRendersUnabridgedFencedTargetJSONAndReadableSemanticOrLogOnlyNeighborSummaries(t *testing.T) {
	m := mount(t, mountOptions{})
	s := m.createSession("read", "/work", 1, "")
	appendUser(t, s, "before semantic text")
	if _, err := s.Append("assistant/message", map[string]any{
		"stream": []any{}, "turn": 1, "step": 1,
		"message": map[string]any{"id": "assistant-1", "role": "assistant", "content": []any{map[string]any{"type": "text", "text": "target full text"}},
			"source": map[string]any{"kind": "model", "provider": "test", "model": "test"}},
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	appendRaw(t, s, "context/message", map[string]any{
		"content": []any{map[string]any{"type": "text", "text": "after semantic text"}}, "source": map[string]any{"kind": "test"},
	})
	output := text(m.call("session_event_read", `{"session_id":"read","seq":1,"before":1,"after":1}`))
	for _, want := range []string{"```json", `"text": "target full text"`, "before semantic text", "seq 2 | context/message", "(no semantic text)"} {
		if !strings.Contains(output, want) {
			t.Fatalf("missing %q in %s", want, output)
		}
	}
	if strings.Contains(output, "after semantic text") || strings.Contains(output, "truncated") {
		t.Fatalf("output = %s", output)
	}
}

func TestRendersEmptyEventRelationshipsAndNeighborsWithoutSemanticText(t *testing.T) {
	m := mount(t, mountOptions{})
	s := m.createSession("empty-relations", "/work", 1, "")
	appendRaw(t, s, "step/start", map[string]any{"turn": 1, "step": 1})
	appendRaw(t, s, "step/end", map[string]any{"turn": 1, "step": 1})
	trace := text(m.call("session_event_trace", `{"session_id":"empty-relations","seq":0}`))
	if !strings.Contains(trace, "Replaced by: none") || !strings.Contains(trace, "Replacement chain: none") {
		t.Fatalf("trace = %s", trace)
	}
	onlyAfter := text(m.call("session_event_read", `{"session_id":"empty-relations","seq":0,"after":1}`))
	if strings.Contains(onlyAfter, "Before:") || !strings.Contains(onlyAfter, "(no semantic text)") {
		t.Fatalf("only after = %s", onlyAfter)
	}
	onlyBefore := text(m.call("session_event_read", `{"session_id":"empty-relations","seq":1,"before":1}`))
	if !strings.Contains(onlyBefore, "Before:") || strings.Contains(onlyBefore, "After:") {
		t.Fatalf("only before = %s", onlyBefore)
	}
}

func TestRejectsInvalidExactReadIntegers(t *testing.T) {
	for _, c := range []struct{ name, args, expected string }{
		{"session_event_trace", `{"seq":-1}`, "SESSION_QUERY_INVALID_FILTER"},
		{"session_event_read", `{"seq":9007199254740992}`, "SESSION_QUERY_INVALID_FILTER"},
		{"session_event_read", `{"seq":0,"before":-1}`, "SESSION_QUERY_INVALID_FILTER"},
		{"session_event_read", `{"seq":0,"after":1.5}`, "INVALID_ARGS"},
	} {
		m := mount(t, mountOptions{})
		if code := errorCodeOf(m.call(c.name, c.args)); code != c.expected {
			t.Fatalf("%s %s = %s", c.name, c.args, code)
		}
	}
}
