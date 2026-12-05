// Port of DSH packages/session/session-telemetry-otel/tests/batch.spec.ts.

package sessiontelemetryotel

import (
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/packages/telemetry/otel"
)

const (
	sessionA session.SessionID = "session-a"
	sessionB session.SessionID = "session-b"
)

type batchHarness struct {
	batcher  *SessionLogBatcher
	mu       sync.Mutex
	batches  []otel.SessionLogBatch
	warnings []string
}

func newBatchHarness(options SessionLogBatchOptions) *batchHarness {
	if options.MaxBatchEvents == 0 {
		options.MaxBatchEvents = 100_000
	}
	if options.MaxBatchBytes == 0 {
		options.MaxBatchBytes = 10_000_000
	}
	if options.BatchDelayMillis == 0 {
		options.BatchDelayMillis = 60_000
	}
	h := &batchHarness{}
	h.batcher = NewSessionLogBatcher(options, func(batch otel.SessionLogBatch) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.batches = append(h.batches, batch)
	}, func(message string) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.warnings = append(h.warnings, message)
	})
	return h
}

func (h *batchHarness) snapshot() []otel.SessionLogBatch {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.batches)
}

func batchEvent(seq int, data sf.Value) *sf.Object {
	if data == nil {
		data = sf.NewObject("turn", seq)
	}
	return sf.NewObject("type", "turn/start", "seq", seq, "time", 1_800_000_000_000+seq, "data", data)
}

func batchItem(id session.SessionID, seq int) SessionLogBatchItem {
	return SessionLogBatchItem{SessionID: id, FormatVersion: 4, Event: batchEvent(seq, nil), SeverityNumber: otel.SeverityInfo}
}

func batchSeqs(batch otel.SessionLogBatch) []int {
	out := []int{}
	for _, event := range batch.Events {
		seq, _ := sf.AsNumber(event.(*sf.Object).At("seq"))
		out = append(out, int(seq))
	}
	return out
}

func batchBodyBytes(t *testing.T, batch otel.SessionLogBatch) int {
	t.Helper()
	events := make([]sf.Value, len(batch.Events))
	for i, event := range batch.Events {
		events[i] = event
	}
	encoded, err := sf.MarshalJS(sf.NewObject("events", events))
	if err != nil {
		t.Fatal(err)
	}
	return len(encoded)
}

func TestBatchDefaults(t *testing.T) {
	if DefaultMaxBatchEvents != 128 || DefaultMaxBatchBytes != 1_048_576 || DefaultBatchDelayMillis != 1_000 {
		t.Fatal("defaults")
	}
}

func TestBatchFlushesAtEventCountCeiling(t *testing.T) {
	h := newBatchHarness(SessionLogBatchOptions{MaxBatchEvents: 3})
	for seq := range 3 {
		h.batcher.Push(batchItem(sessionA, seq))
	}
	batches := h.snapshot()
	if len(batches) != 1 {
		t.Fatal(len(batches))
	}
	batch := batches[0]
	if batch.SessionID != string(sessionA) || batch.FormatVersion != 4 || batch.AfterSeq != -1 || batch.ThroughSeq != 2 || batch.Purpose != "conversation" ||
		!reflect.DeepEqual(batchSeqs(batch), []int{0, 1, 2}) {
		t.Fatalf("%+v", batch)
	}
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`).MatchString(batch.BatchID) {
		t.Fatal(batch.BatchID)
	}
}

func TestBatchSplitsAtByteCeiling(t *testing.T) {
	const limit = 700
	h := newBatchHarness(SessionLogBatchOptions{MaxBatchBytes: limit})
	for seq := range 20 {
		item := batchItem(sessionA, seq)
		item.Event = batchEvent(seq, sf.NewObject("text", strings.Repeat("x", 40)))
		h.batcher.Push(item)
	}
	h.batcher.FlushSession(sessionA)
	batches := h.snapshot()
	all := []int{}
	for _, batch := range batches {
		all = append(all, batchSeqs(batch)...)
		if batchBodyBytes(t, batch) > limit {
			t.Fatal(batchBodyBytes(t, batch))
		}
	}
	if len(batches) < 2 || len(all) != 20 {
		t.Fatal(len(batches), all)
	}
}

func TestBatchSendsOversizedEventAlone(t *testing.T) {
	h := newBatchHarness(SessionLogBatchOptions{MaxBatchBytes: 100})
	h.batcher.Push(batchItem(sessionA, 0))
	big := batchItem(sessionA, 1)
	big.Event = batchEvent(1, sf.NewObject("text", strings.Repeat("y", 200)))
	h.batcher.Push(big)
	h.batcher.Push(batchItem(sessionA, 2))
	h.batcher.FlushSession(sessionA)
	got := [][]int{}
	for _, batch := range h.snapshot() {
		got = append(got, batchSeqs(batch))
	}
	if !reflect.DeepEqual(got, [][]int{{0}, {1}, {2}}) || batchBodyBytes(t, h.snapshot()[1]) <= 100 {
		t.Fatal(got)
	}
}

func TestBatchFlushesAfterDelay(t *testing.T) {
	h := newBatchHarness(SessionLogBatchOptions{BatchDelayMillis: 50})
	h.batcher.Push(batchItem(sessionA, 0))
	h.batcher.Push(batchItem(sessionA, 1))
	if len(h.snapshot()) != 0 {
		t.Fatal("flushed early")
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(h.snapshot()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if batches := h.snapshot(); len(batches) != 1 || !reflect.DeepEqual(batchSeqs(batches[0]), []int{0, 1}) {
		t.Fatal(batches)
	}
}

func TestBatchFlushesIdleSessionAndKeepsWatermark(t *testing.T) {
	h := newBatchHarness(SessionLogBatchOptions{})
	h.batcher.Push(batchItem(sessionA, 0))
	h.batcher.Push(batchItem(sessionA, 1))
	h.batcher.FlushSession(sessionA)
	h.batcher.Push(batchItem(sessionA, 2))
	h.batcher.FlushSession(sessionA)
	ranges := [][2]int{}
	for _, batch := range h.snapshot() {
		ranges = append(ranges, [2]int{batch.AfterSeq, batch.ThroughSeq})
	}
	if !reflect.DeepEqual(ranges, [][2]int{{-1, 1}, {1, 2}}) {
		t.Fatal(ranges)
	}
	h.batcher.Push(batchItem(sessionA, 2))
	h.batcher.Push(batchItem(sessionA, 2))
	if len(h.snapshot()) != 2 || len(h.warnings) != 1 || !strings.Contains(h.warnings[0], "already covered") {
		t.Fatal(h.warnings)
	}
}

func TestBatchClosedSessionForgetsWatermark(t *testing.T) {
	h := newBatchHarness(SessionLogBatchOptions{})
	h.batcher.Push(batchItem(sessionA, 0))
	h.batcher.CloseSession(sessionA)
	h.batcher.Push(batchItem(sessionA, 0))
	h.batcher.CloseSession(sessionA)
	batches := h.snapshot()
	if len(batches) != 2 || batches[0].BatchID == batches[1].BatchID {
		t.Fatal(batches)
	}
}

func TestBatchUnknownSessionFlushIsNoop(t *testing.T) {
	h := newBatchHarness(SessionLogBatchOptions{})
	h.batcher.FlushSession("missing")
	h.batcher.CloseSession("missing")
	if len(h.snapshot()) != 0 || len(h.warnings) != 0 {
		t.Fatal("not a no-op")
	}
}

func TestBatchNeverMixesSessions(t *testing.T) {
	h := newBatchHarness(SessionLogBatchOptions{})
	h.batcher.Push(batchItem(sessionA, 0))
	h.batcher.Push(batchItem(sessionB, 0))
	h.batcher.Push(batchItem(sessionA, 1))
	h.batcher.Push(batchItem(sessionB, 1))
	h.batcher.CloseSession(sessionA)
	h.batcher.CloseSession(sessionB)
	batches := h.snapshot()
	if len(batches) != 2 || batches[0].SessionID != string(sessionA) || batches[1].SessionID != string(sessionB) ||
		!reflect.DeepEqual(batchSeqs(batches[0]), []int{0, 1}) || !reflect.DeepEqual(batchSeqs(batches[1]), []int{0, 1}) {
		t.Fatal(batches)
	}
}

func TestBatchClosesPrefixAtGap(t *testing.T) {
	h := newBatchHarness(SessionLogBatchOptions{})
	h.batcher.Push(batchItem(sessionA, 0))
	h.batcher.Push(batchItem(sessionA, 1))
	h.batcher.Push(batchItem(sessionA, 3))
	h.batcher.FlushSession(sessionA)
	batches := h.snapshot()
	if len(batches) != 2 || batches[0].ThroughSeq != 1 || batches[1].AfterSeq != 2 || batches[1].ThroughSeq != 3 {
		t.Fatal(batches)
	}
}

func TestBatchNewCursorOnFormatGeneration(t *testing.T) {
	h := newBatchHarness(SessionLogBatchOptions{})
	h.batcher.Push(batchItem(sessionA, 0))
	next := batchItem(sessionA, 0)
	next.FormatVersion = 5
	h.batcher.Push(next)
	h.batcher.FlushSession(sessionA)
	batches := h.snapshot()
	if len(batches) != 2 || batches[0].FormatVersion != 4 || batches[1].FormatVersion != 5 {
		t.Fatal(batches)
	}
}

func TestBatchReportsHighestSeverity(t *testing.T) {
	h := newBatchHarness(SessionLogBatchOptions{})
	h.batcher.Push(batchItem(sessionA, 0))
	item := batchItem(sessionA, 1)
	item.SeverityNumber = otel.SeverityError
	h.batcher.Push(item)
	item = batchItem(sessionA, 2)
	item.SeverityNumber = otel.SeverityWarn
	h.batcher.Push(item)
	h.batcher.FlushSession(sessionA)
	if h.snapshot()[0].SeverityNumber != otel.SeverityError {
		t.Fatal(h.snapshot()[0].SeverityNumber)
	}
}

func TestBatchShutdownFlushesAndRejectsLaterEvents(t *testing.T) {
	h := newBatchHarness(SessionLogBatchOptions{})
	h.batcher.Push(batchItem(sessionA, 0))
	h.batcher.Push(batchItem(sessionB, 0))
	h.batcher.Shutdown()
	h.batcher.Push(batchItem(sessionA, 1))
	if len(h.snapshot()) != 2 {
		t.Fatal(h.snapshot())
	}
}

func TestBatchContainsReportingFailure(t *testing.T) {
	warnings := []string{}
	batcher := NewSessionLogBatcher(SessionLogBatchOptions{MaxBatchEvents: 1, MaxBatchBytes: 10_000, BatchDelayMillis: 60_000},
		func(otel.SessionLogBatch) { panic(errors.New("transport exploded")) },
		func(message string) { warnings = append(warnings, message) })
	batcher.Push(batchItem(sessionA, 0))
	if !reflect.DeepEqual(warnings, []string{"session telemetry batch report failed: Error: transport exploded"}) {
		t.Fatal(warnings)
	}
}
