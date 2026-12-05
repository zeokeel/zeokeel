// DSH tests/bridge-buffer suites (shared/bridge/buffer.ts): sequencing, queue
// bounds, drop accounting, and the retained-state byte budget.

package inspector

import (
	"strings"
	"testing"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func testBuffer(topics []string) *SourceBuffer {
	return NewSourceBuffer(SourceBufferOptions{
		Topics:             topics,
		MaxQueuedRecords:   4,
		MaxQueuedBytes:     1 << 20,
		MaxRecordsPerFrame: 2,
		MaxFrameBytes:      64 * 1024,
	})
}

func TestSourceBufferSequencesBatchesAndReportsDrops(t *testing.T) {
	buffer := testBuffer([]string{"a"})
	for index := 0; index < 5; index++ {
		if err := buffer.Publish("a", sessionformat.NewObject("n", float64(index)), float64(index)); err != nil {
			t.Fatal(err)
		}
	}
	// Five published, queue bound four: the oldest was dropped, so the first
	// batch starts at sequence 2 and reports one preceding drop.
	first, ok := buffer.TakeBatch("source", "generation")
	if !ok {
		t.Fatal("expected a batch")
	}
	if first.FirstSequence != 2 || first.DroppedBefore != 1 || len(first.Records) != 2 {
		t.Fatalf("first batch = %+v", first)
	}
	if first.Records[0].Topic != "a" || first.Records[1].MonotonicMs != 2 {
		t.Fatalf("records = %+v", first.Records)
	}
	second, ok := buffer.TakeBatch("source", "generation")
	if !ok || second.FirstSequence != 4 || second.DroppedBefore != 0 || len(second.Records) != 2 {
		t.Fatalf("second batch = %+v", second)
	}
	if _, ok := buffer.TakeBatch("source", "generation"); ok {
		t.Fatal("queue should be empty")
	}
}

func TestSourceBufferRejectsUndeclaredTopicsAndBadPayloads(t *testing.T) {
	buffer := testBuffer([]string{"declared"})
	if err := buffer.Publish("other", nil, 0); err == nil ||
		!strings.Contains(err.Error(), `inspector: source does not declare topic "other"`) {
		t.Fatalf("undeclared topic error = %v", err)
	}
	if err := buffer.Publish("declared", nil, 0); err != nil {
		t.Fatalf("nil payload is lossless JSON: %v", err)
	}
	if err := buffer.Publish("declared", func() {}, 0); err == nil ||
		!strings.Contains(err.Error(), "source payload must be lossless JSON data") {
		t.Fatalf("payload error = %v", err)
	}
	if err := buffer.Publish(strings.Repeat("t", 129), 1, 0); err == nil ||
		!strings.Contains(err.Error(), "topic must contain 1 to 128 characters") {
		t.Fatalf("topic length error = %v", err)
	}
	wildcard := testBuffer([]string{"*"})
	if err := wildcard.Publish("anything", true, 1); err != nil {
		t.Fatalf("wildcard topic: %v", err)
	}
}

func TestSourceBufferRetainsStateAndBoundsIt(t *testing.T) {
	buffer := testBuffer([]string{"state", "other"})
	if err := buffer.SetState("state", sessionformat.NewObject("v", float64(1)), 5); err != nil {
		t.Fatal(err)
	}
	if err := buffer.SetState("state", sessionformat.NewObject("v", float64(2)), 6); err != nil {
		t.Fatal(err)
	}
	replacement := buffer.Replacement("source", "generation")
	if replacement.NextSequence != 1 || len(replacement.Records) != 1 {
		t.Fatalf("replacement = %+v", replacement)
	}
	payload, _ := plainObject(replacement.Records[0].Payload)
	if value, _ := payload.Get("v"); value != float64(2) {
		t.Fatalf("retained state = %v", value)
	}

	small := NewSourceBuffer(SourceBufferOptions{
		Topics: []string{"state"}, MaxQueuedRecords: 4, MaxQueuedBytes: 1 << 20,
		MaxRecordsPerFrame: 2, MaxFrameBytes: 6 * 1024,
	})
	oversized := sessionformat.NewObject("blob", strings.Repeat("x", 200_000))
	err := small.SetState("state", oversized, 1)
	if err == nil || !strings.Contains(err.Error(), "source state exceeds the source-frame byte limit") {
		t.Fatalf("state budget error = %v", err)
	}
}

func TestMaxStatePayloadBytesMatchesDSHConstants(t *testing.T) {
	if MaxStatePayloadBytes(128*1024) != 128*1024-4_096-1_024 {
		t.Fatalf("budget = %d", MaxStatePayloadBytes(128*1024))
	}
	if MaxStatePayloadBytes(5_000) > 0 {
		t.Fatalf("a 5000-byte frame must not fit a snapshot")
	}
}
