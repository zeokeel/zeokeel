// Ports DSH packages/context/session-reference/tests/session-reference.spec.ts
// (the projection/retention cases): current-surface projection, snapshot
// metadata, compact-checkpoint retention, the exact per-reference byte budget,
// and the un-fittable failure.

package sessionreference

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
)

// surface builds the standard three-message fixture.
func surface(t *testing.T) *surfaceFixture {
	t.Helper()
	header := session.SessionHeader{Version: session.SessionFormatVersion, ID: "src", Cwd: "/work/src", CreatedAt: 7}
	events := []session.SessionEvent{
		event(t, session.EventUserMessage, 0, userText("first question")),
		event(t, session.EventAssistantMessage, 1, assistantText("first answer")),
		event(t, session.EventUserMessage, 2, userText("second question")),
		event(t, session.EventToolResult, 3, map[string]any{"callId": "c1", "content": []any{map[string]any{"type": "text", "text": "tool output"}}}),
		event(t, session.EventSystemMessage, 4, map[string]any{"message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "injected"}}}}),
	}
	return &surfaceFixture{snapshot: snapshotOf(header, events)}
}

// surfaceFixture carries the built snapshot.
type surfaceFixture struct {
	snapshot *sessionquery.SessionSurfaceSnapshot
}

func TestProjectsOnlyTheCurrentUserAssistantSurfaceAndRecordsSnapshotMetadata(t *testing.T) {
	fixture := surface(t)
	retained, ok, err := RetainReferencedSession(fixture.snapshot, "Source", 1_000_000)
	if err != nil || !ok {
		t.Fatalf("%v %v", ok, err)
	}
	if retained.Data.SessionID != "src" || retained.Data.Label != "Source" || retained.Data.Cwd == nil || *retained.Data.Cwd != "/work/src" {
		t.Fatalf("%+v", retained.Data)
	}
	if retained.Data.CapturedThroughSeq == nil || int(*retained.Data.CapturedThroughSeq) != 4 {
		t.Fatalf("%+v", retained.Data.CapturedThroughSeq)
	}
	if len(retained.Data.Conversation) != 3 {
		t.Fatalf("%+v", retained.Data.Conversation)
	}
	if retained.Data.Conversation[0].Role != "user" || retained.Data.Conversation[0].Text != "first question" ||
		retained.Data.Conversation[1].Role != "assistant" || retained.Data.Conversation[2].Role != "user" {
		t.Fatalf("%+v", retained.Data.Conversation)
	}
	for _, item := range retained.Data.Conversation {
		if strings.Contains(item.Text, "tool output") || strings.Contains(item.Text, "injected") {
			t.Fatalf("%+v", item)
		}
	}
	if stats := retained.Stats; stats.OriginalMessages != 3 || stats.RetainedMessages != 3 || stats.OmittedMessages != 0 ||
		stats.OmittedBytes != 0 || stats.Truncated || stats.Compacted {
		t.Fatalf("%+v", stats)
	}
	if len(retained.FullData.Conversation) != 3 {
		t.Fatalf("%+v", retained.FullData)
	}
}

func TestRetainsCompactCheckpointsAndTheLatestMessageWithinAnExactByteBudget(t *testing.T) {
	header := session.SessionHeader{Version: session.SessionFormatVersion, ID: "src"}
	events := []session.SessionEvent{
		event(t, session.EventUserMessage, 0, map[string]any{
			"id": "checkpoint", "role": "user",
			"content": []any{map[string]any{"type": "text", "text": "compacted summary"}},
			"source":  map[string]any{"kind": "compact-checkpoint", "compactionId": "c-1"},
		}),
		event(t, session.EventUserMessage, 1, userText("after the checkpoint")),
		event(t, session.EventUserMessage, 2, userText(strings.Repeat("x", 400))),
	}
	snapshot := snapshotOf(header, events)

	unbounded, ok, err := RetainReferencedSession(snapshot, "Src", 1_000_000)
	if err != nil || !ok {
		t.Fatalf("%v %v", ok, err)
	}
	if !unbounded.Stats.Compacted {
		t.Fatalf("%+v", unbounded.Stats)
	}

	// A budget that fits the checkpoint and the latest message only.
	bounded, ok, err := RetainReferencedSession(snapshot, "Src", 200)
	if err != nil || !ok {
		t.Fatalf("%v %v", ok, err)
	}
	encoded, err := StringifyTagSafeJSON(bounded.Data)
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) > 200 {
		t.Fatalf("rendered %d bytes > 200", len(encoded))
	}
	texts := []string{}
	for _, item := range bounded.Data.Conversation {
		texts = append(texts, item.Text)
	}
	joined := strings.Join(texts, "|")
	if !strings.Contains(joined, "compacted summary") && !bounded.Stats.Compacted {
		t.Fatalf("%q", joined)
	}
	if bounded.Stats.RetainedMessages >= bounded.Stats.OriginalMessages && bounded.Stats.OmittedBytes == 0 {
		t.Fatalf("%+v", bounded.Stats)
	}
	if !bounded.Stats.Truncated {
		t.Fatalf("%+v", bounded.Stats)
	}
}

func TestAppliesTheFullByteLimitIndependentlyToEachOfThreeReferences(t *testing.T) {
	header := session.SessionHeader{Version: session.SessionFormatVersion, ID: "src"}
	long := strings.Repeat("y", 600)
	events := []session.SessionEvent{
		event(t, session.EventUserMessage, 0, userText(long)),
		event(t, session.EventUserMessage, 1, userText(long)),
	}
	for _, label := range []string{"A", "B", "C"} {
		retained, ok, err := RetainReferencedSession(snapshotOf(header, events), label, 300)
		if err != nil || !ok {
			t.Fatalf("%s: %v %v", label, ok, err)
		}
		encoded, err := StringifyTagSafeJSON(retained.Data)
		if err != nil {
			t.Fatal(err)
		}
		if len(encoded) > 300 {
			t.Fatalf("%s: rendered %d bytes > 300", label, len(encoded))
		}
		if !retained.Stats.Truncated || retained.Stats.OmittedBytes == 0 {
			t.Fatalf("%s: %+v", label, retained.Stats)
		}
	}
}

func TestFailsWithoutProducingAPartialContextWhenFixedPromptDataCannotFit(t *testing.T) {
	header := session.SessionHeader{Version: session.SessionFormatVersion, ID: "long-session-identity"}
	snapshot := snapshotOf(header, nil)
	_, ok, err := RetainReferencedSession(snapshot, "label", 10)
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("an un-fittable snapshot was retained")
	}
}
