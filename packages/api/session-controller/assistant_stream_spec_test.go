// Port of tests/assistant-stream.host.spec.ts (one case): the reconnect
// accumulator replaces stale lifecycles, rejects frame gaps, drops chunks for
// another attempt and caches each materialized baseline.

package sessioncontroller

import (
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

func TestAssistantStreamAccumulatorReplacesStaleAndCachesBaselines(t *testing.T) {
	// assistant-stream.host.spec.ts "replaces stale lifecycles, rejects frame
	// gaps, and caches each baseline".
	accumulator := newSessionAssistantStreamAccumulator()
	if got := accumulator.snapshot(); !reflect.DeepEqual(got, SessionAssistantStreamBaseline{}) {
		t.Fatalf("empty baseline = %+v", got)
	}

	// A stale lifecycle (its first accepted frame is revision 2) only records
	// the revision.
	accumulator.accept(agent.AssistantStreamFrame{
		Type: agent.FrameStart, AttemptID: "stale", Revision: 2, Turn: 1, Step: 1,
	}, -1)
	if got := accumulator.snapshot(); !reflect.DeepEqual(got, SessionAssistantStreamBaseline{Revision: 2}) {
		t.Fatalf("stale baseline = %+v", got)
	}

	// A fresh lifecycle restarts at revision 1 and starts the attempt at the
	// observed durable cut.
	accumulator.accept(agent.AssistantStreamFrame{
		Type: agent.FrameStart, AttemptID: "current", Revision: 1, Turn: 2, Step: 3,
	}, 5)
	got := accumulator.snapshot()
	if got.Revision != 1 || got.ActiveAttempt == nil {
		t.Fatalf("baseline = %+v", got)
	}
	active := *got.ActiveAttempt
	if active.AttemptID != "current" || active.StartedAfterSeq != 5 || active.Turn != 2 || active.Step != 3 ||
		active.NextIndex != 0 || len(active.Stream) != 0 {
		t.Fatalf("active attempt = %+v", active)
	}

	// A chunk for another attempt clears the active attempt.
	other := llm.TextDeltaChunk(0, "lost")
	accumulator.accept(agent.AssistantStreamFrame{
		Type: agent.FrameChunk, AttemptID: "other", Revision: 2, Index: 0, Time: 4, Chunk: &other,
	}, 5)
	if got := accumulator.snapshot(); !reflect.DeepEqual(got, SessionAssistantStreamBaseline{Revision: 2}) {
		t.Fatalf("after foreign chunk = %+v", got)
	}

	// A settled lifecycle accumulates its chunk densely.
	accumulator.accept(agent.AssistantStreamFrame{
		Type: agent.FrameStart, AttemptID: "settled", Revision: 3, Turn: 2, Step: 4,
	}, 8)
	ok := llm.TextDeltaChunk(0, "ok")
	accumulator.accept(agent.AssistantStreamFrame{
		Type: agent.FrameChunk, AttemptID: "settled", Revision: 4, Index: 0, Time: 5, Chunk: &ok,
	}, 8)
	activeValue := accumulator.snapshot()
	if activeValue.Revision != 4 || activeValue.ActiveAttempt == nil {
		t.Fatalf("settled baseline = %+v", activeValue)
	}
	if activeValue.ActiveAttempt.AttemptID != "settled" || activeValue.ActiveAttempt.StartedAfterSeq != 8 ||
		activeValue.ActiveAttempt.NextIndex != 1 || len(activeValue.ActiveAttempt.Stream) != 1 {
		t.Fatalf("settled attempt = %+v", *activeValue.ActiveAttempt)
	}
	record := activeValue.ActiveAttempt.Stream[0]
	if record.Type != llm.RecordTextChunks || record.Time0 != 5 || record.Index != 0 ||
		!reflect.DeepEqual(record.Texts, []string{"ok"}) {
		t.Fatalf("stream record = %+v", record)
	}
	if again := accumulator.snapshot(); !reflect.DeepEqual(again, activeValue) {
		t.Fatalf("cached baseline changed: %+v != %+v", again, activeValue)
	}

	// The terminal frame ends the attempt and clears the active state.
	accumulator.accept(agent.AssistantStreamFrame{
		Type: agent.FrameEnd, AttemptID: "settled", Revision: 5, Index: 1,
		Outcome: &agent.AssistantOutcome{Kind: "abandoned"},
	}, 9)
	if got := accumulator.snapshot(); !reflect.DeepEqual(got, SessionAssistantStreamBaseline{Revision: 5}) {
		t.Fatalf("final baseline = %+v", got)
	}
}
