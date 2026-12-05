// Port of DSH packages/document/office-kit/tests/queue.spec.ts (selected cases).

package officekit

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var queueOutput = OfficeOperationOutput{Kind: OutputPDF, PDF: []byte("%PDF"), MissingFonts: []string{"Font"}}

type testSource struct {
	mu      sync.Mutex
	reads   int
	limits  []int64
	next    []SourceRead
	request QueueRequest
}

func newSource(key string, b byte, priority OfficeKitPriority) *testSource {
	s := &testSource{}
	one := int64(1)
	s.request = QueueRequest{Extension: "docx", Priority: priority, Operation: OfficeOperation{Kind: OperationPDF},
		Source: OfficeKitSource{Key: OfficeSourceKey(key), Version: "v1", Bytes: &one, Read: func(_ context.Context, maxBytes int64) (SourceRead, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.reads++
			s.limits = append(s.limits, maxBytes)
			if len(s.next) > 0 {
				r := s.next[0]
				s.next = s.next[1:]
				return r, nil
			}
			return SourceRead{Bytes: []byte{b}, Version: "v1"}, nil
		}}}
	return s
}

func (s *testSource) count() int { s.mu.Lock(); defer s.mu.Unlock(); return s.reads }

type queueHarness struct {
	queue   *ConversionQueue
	calls   atomic.Int32
	convert func(data []byte) (OfficeOperationOutput, error)
}

func newQueueHarness(t *testing.T, overrides map[string]any) *queueHarness {
	h := &queueHarness{}
	h.queue = NewConversionQueue(resolvedConfig(t, overrides), "test", func(data []byte, _ QueueRequest, _ context.Context) (OfficeOperationOutput, error) {
		h.calls.Add(1)
		if h.convert != nil {
			return h.convert(data)
		}
		return queueOutput, nil
	})
	t.Cleanup(h.queue.Dispose)
	return h
}

func TestSharesMetadataBeforeReadingAndContentAcrossSourcePaths(t *testing.T) {
	h := newQueueHarness(t, nil)
	entered, complete := make(chan struct{}), make(chan struct{})
	var once sync.Once
	h.convert = func([]byte) (OfficeOperationOutput, error) {
		once.Do(func() { close(entered) })
		<-complete
		return queueOutput, nil
	}
	a, b := newSource("a", 1, PriorityForeground), newSource("b", 1, PriorityForeground)
	results := make([]QueueResult, 3)
	var wg sync.WaitGroup
	read := func(i int, s *testSource) {
		defer wg.Done()
		r, err := h.queue.Read(s.request, nil)
		if err != nil {
			t.Error(err)
		}
		results[i] = r
	}
	wg.Add(1)
	go read(0, a)
	<-entered
	wg.Add(2)
	go read(1, a)
	go read(2, b)
	deadline := time.Now().Add(5 * time.Second)
	for b.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if a.count() != 1 || h.calls.Load() != 1 {
		t.Fatalf("reads %d converts %d", a.count(), h.calls.Load())
	}
	close(complete)
	wg.Wait()
	if results[0].CacheKey != results[1].CacheKey || results[1].CacheKey != results[2].CacheKey {
		t.Fatal("cache keys differ")
	}
	results[0].PDF[0] = 0
	if !bytes.Equal(results[1].PDF, queueOutput.PDF) {
		t.Fatal("outputs are shared")
	}
	again, err := h.queue.Read(b.request, nil)
	if err != nil || again.MissingFonts[0] != "Font" || b.count() != 1 {
		t.Fatal(again, err, b.count())
	}
}

func TestRejectsSourceVersionChangesAndOversizedReads(t *testing.T) {
	h := newQueueHarness(t, map[string]any{"maxInputBytes": 2, "maxSourceBytes": 2})
	a := newSource("a", 1, PriorityForeground)
	a.next = []SourceRead{{Bytes: []byte{1}, Version: "v2"}, {Bytes: []byte{1, 2}, Version: "v1"}}
	if _, err := h.queue.Read(a.request, nil); codeOf(err) != CodeSourceChanged {
		t.Fatal(err)
	}
	if _, err := h.queue.Read(a.request, nil); codeOf(err) != CodeInputTooLarge {
		t.Fatal(err)
	}
	if h.calls.Load() != 0 {
		t.Fatal("converted")
	}
	if _, err := h.queue.Read(a.request, nil); err != nil {
		t.Fatal(err)
	}
	if a.count() != 3 || a.limits[0] != 1 {
		t.Fatal(a.count(), a.limits)
	}
}

func TestReservesTheInputCapForAnUnknownSize(t *testing.T) {
	h := newQueueHarness(t, map[string]any{"maxInputBytes": 2, "maxSourceBytes": 2})
	a := newSource("a", 1, PriorityForeground)
	three := int64(3)
	big := a.request
	big.Source.Bytes = &three
	if _, err := h.queue.Read(big, nil); codeOf(err) != CodeInputTooLarge || a.count() != 0 {
		t.Fatal(err)
	}
	unknown := a.request
	unknown.Source.Bytes = nil
	if _, err := h.queue.Read(unknown, nil); err != nil {
		t.Fatal(err)
	}
	if a.limits[0] != 2 {
		t.Fatal(a.limits)
	}
}

func TestEvictsLeastRecentlyUsedContentAndBoundsAliases(t *testing.T) {
	h := newQueueHarness(t, map[string]any{"maxCachedEntries": 2, "maxCachedBytes": 8, "maxSourceEntries": 1})
	a, alias, b, c := newSource("a", 1, PriorityForeground), newSource("alias", 1, PriorityForeground), newSource("b", 2, PriorityForeground), newSource("c", 3, PriorityForeground)
	for _, s := range []*testSource{a, alias, a} {
		if _, err := h.queue.Read(s.request, nil); err != nil {
			t.Fatal(err)
		}
	}
	if a.count() != 2 || h.calls.Load() != 1 {
		t.Fatal(a.count(), h.calls.Load())
	}
	for _, s := range []*testSource{b, a, c, b} {
		if _, err := h.queue.Read(s.request, nil); err != nil {
			t.Fatal(err)
		}
	}
	if h.calls.Load() != 4 {
		t.Fatal(h.calls.Load())
	}
}

func TestDoesNotRetainFailuresOrOutputsAboveTheBudget(t *testing.T) {
	h := newQueueHarness(t, map[string]any{"maxCachedBytes": 1})
	a := newSource("a", 1, PriorityForeground)
	failed := false
	h.convert = func([]byte) (OfficeOperationOutput, error) {
		if !failed {
			failed = true
			return OfficeOperationOutput{}, errors.New("engine failure")
		}
		return queueOutput, nil
	}
	if _, err := h.queue.Read(a.request, nil); err == nil || err.Error() != "engine failure" {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := h.queue.Read(a.request, nil); err != nil {
			t.Fatal(err)
		}
	}
	if h.calls.Load() != 3 {
		t.Fatal(h.calls.Load())
	}
}

func TestRefusesDisabledPrewarmingAndClassifiesDisposal(t *testing.T) {
	h := newQueueHarness(t, map[string]any{"maxBackgroundConversions": 0})
	background := newSource("a", 1, PriorityBackground)
	if _, err := h.queue.Read(background.request, nil); codeOf(err) != CodeBusy || background.count() != 0 {
		t.Fatal(err)
	}
	if _, err := h.queue.Read(newSource("b", 1, PriorityForeground).request, nil); err != nil {
		t.Fatal(err)
	}
	h.queue.Dispose()
	if _, err := h.queue.Read(newSource("c", 1, PriorityForeground).request, nil); codeOf(err) != CodeUnavailable {
		t.Fatal(err)
	}
}

func TestCancelledReaderRejectsWithItsReason(t *testing.T) {
	h := newQueueHarness(t, nil)
	release := make(chan struct{})
	h.convert = func([]byte) (OfficeOperationOutput, error) { <-release; return queueOutput, nil }
	defer close(release)
	signal, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("stop")
	go func() { time.Sleep(20 * time.Millisecond); cancel(reason) }()
	if _, err := h.queue.Read(newSource("a", 1, PriorityForeground).request, signal); !errors.Is(err, reason) {
		t.Fatal(err)
	}
}
