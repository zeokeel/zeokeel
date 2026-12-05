// Port of DSH packages/attachment/attachment-local/tests/encoding.spec.ts.
//
// The spec pins two contracts: the lazy quality ladder (candidates run in
// order, later ones only after an earlier output exceeds the cap) and the
// compression limiter's slot accounting. Both are pure Go logic, so the cases
// translate one for one; the only substitutions are DSH's `vi.fn` candidate
// stubs (anonymous closures here) and its `quality` tag on a candidate result,
// which Go carries inside the closure rather than in EncodedImage, so the
// cases identify the chosen candidate by its payload.

package attachmentlocal

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
)

// specCandidate builds one ladder candidate with a fixed payload size.
func specCandidate(size int, calls *int) func() (EncodedImage, error) {
	return func() (EncodedImage, error) {
		*calls++
		return EncodedImage{Data: make([]byte, size), MediaType: attachment.MediaJPEG, Width: 1, Height: 1}, nil
	}
}

// TestSpecLadderStopsAtFirstFittingCandidate is encoding.spec.ts "does not
// execute fallback qualities after the first fitting candidate".
func TestSpecLadderStopsAtFirstFittingCandidate(t *testing.T) {
	firstCalls, fallbackCalls := 0, 0
	result, exhausted, err := EncodeFirstWithinLimit([]func() (EncodedImage, error){
		specCandidate(8, &firstCalls),
		specCandidate(4, &fallbackCalls),
	}, 8)
	if err != nil || exhausted {
		t.Fatalf("err %v exhausted %v", err, exhausted)
	}
	if len(result.Data) != 8 {
		t.Fatalf("chose %d bytes", len(result.Data))
	}
	if firstCalls != 1 || fallbackCalls != 0 {
		t.Fatalf("calls first=%d fallback=%d", firstCalls, fallbackCalls)
	}
}

// TestSpecLadderRunsLaterCandidatesOnlyAfterOversize is encoding.spec.ts
// "executes later candidates only after earlier candidates exceed the cap".
func TestSpecLadderRunsLaterCandidatesOnlyAfterOversize(t *testing.T) {
	firstCalls, secondCalls, thirdCalls := 0, 0, 0
	result, exhausted, err := EncodeFirstWithinLimit([]func() (EncodedImage, error){
		specCandidate(12, &firstCalls),
		specCandidate(7, &secondCalls),
		specCandidate(5, &thirdCalls),
	}, 8)
	if err != nil || exhausted {
		t.Fatalf("err %v exhausted %v", err, exhausted)
	}
	if len(result.Data) != 7 || firstCalls != 1 || secondCalls != 1 || thirdCalls != 0 {
		t.Fatalf("chose %d bytes, calls %d/%d/%d", len(result.Data), firstCalls, secondCalls, thirdCalls)
	}
}

// TestSpecLadderEmptyAndExhausted is encoding.spec.ts "rejects an empty
// candidate list and reports the smallest exhausted candidate".
func TestSpecLadderEmptyAndExhausted(t *testing.T) {
	if _, _, err := EncodeFirstWithinLimit(nil, 8); err == nil ||
		!strings.Contains(err.Error(), "requires at least one candidate") {
		t.Fatalf("empty list: %v", err)
	}
	first, second, third := 0, 0, 0
	result, exhausted, err := EncodeFirstWithinLimit([]func() (EncodedImage, error){
		specCandidate(12, &first),
		specCandidate(9, &second),
		specCandidate(10, &third),
	}, 8)
	if err != nil {
		t.Fatal(err)
	}
	if !exhausted {
		t.Fatal("not exhausted")
	}
	// The smallest candidate (9 bytes) is reported even though the third was
	// larger again.
	if len(result.Data) != 9 {
		t.Fatalf("smallest %d bytes", len(result.Data))
	}
	// A fitting single candidate is not exhausted.
	single := 0
	fitting, exhausted, err := EncodeFirstWithinLimit([]func() (EncodedImage, error){specCandidate(1, &single)}, 8)
	if err != nil || exhausted || len(fitting.Data) != 1 {
		t.Fatalf("fitting candidate %v %v %d bytes", err, exhausted, len(fitting.Data))
	}
}

// TestSpecLimiterBoundsConcurrencyAndKeepsQueue is encoding.spec.ts "starts at
// most the configured number of tasks and preserves queued progress".
func TestSpecLimiterBoundsConcurrencyAndKeepsQueue(t *testing.T) {
	limiter := NewCompressionLimiter(2)
	gates := []chan struct{}{make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})}
	finished := []chan struct{}{make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})}
	started := make(chan int, 4)

	var mu sync.Mutex
	active, maximum, startedTotal := 0, 0, 0
	results := make([]int, 4)

	start := func(index int) {
		go func() {
			value, err := Run(limiter, func() (int, error) {
				mu.Lock()
				active++
				startedTotal++
				if active > maximum {
					maximum = active
				}
				mu.Unlock()
				started <- index
				<-gates[index]
				mu.Lock()
				active--
				mu.Unlock()
				return index, nil
			})
			if err != nil {
				t.Errorf("task %d: %v", index, err)
			}
			results[index] = value
			close(finished[index])
		}()
	}

	waitStarted := func() int {
		t.Helper()
		select {
		case index := <-started:
			return index
		case <-time.After(5 * time.Second):
			t.Fatal("task did not start")
			return -1
		}
	}
	waitFinished := func(index int) {
		t.Helper()
		select {
		case <-finished[index]:
		case <-time.After(5 * time.Second):
			t.Fatalf("task %d did not finish", index)
		}
	}

	start(0)
	start(1)
	if a, b := waitStarted(), waitStarted(); a+b != 1 {
		t.Fatalf("first two tasks %d,%d", a, b)
	}
	start(2)
	start(3)
	// Both slots are held, so neither queued task can have entered.
	select {
	case index := <-started:
		t.Fatalf("task %d started beyond the slot count", index)
	case <-time.After(100 * time.Millisecond):
	}
	close(gates[0])
	waitFinished(0)
	// The queued tasks run in whatever order the scheduler picks; only the
	// slot count is contractual.
	third := waitStarted()
	mu.Lock()
	if startedTotal != 3 {
		mu.Unlock()
		t.Fatalf("started %d after one slot freed", startedTotal)
	}
	mu.Unlock()
	fourth := 5 - third // 2 + 3 - third
	close(gates[1])
	close(gates[third])
	waitFinished(1)
	waitFinished(third)
	if last := waitStarted(); last != fourth {
		t.Fatalf("last task %d, want %d", last, fourth)
	}
	close(gates[fourth])
	waitFinished(fourth)
	mu.Lock()
	defer mu.Unlock()
	if maximum != 2 || startedTotal != 4 {
		t.Fatalf("maximum %d started %d", maximum, startedTotal)
	}
	for index, value := range results {
		if value != index {
			t.Fatalf("result %d = %d", index, value)
		}
	}
}

// TestSpecLimiterReleasesSlotOnFailure is encoding.spec.ts "releases a slot
// when a task throws before returning a promise". A Go task cannot throw: it
// returns an error, and the slot must be released all the same.
func TestSpecLimiterReleasesSlotOnFailure(t *testing.T) {
	limiter := NewCompressionLimiter(1)
	if _, err := Run(limiter, func() (int, error) {
		return 0, errors.New("synchronous setup failure")
	}); err == nil || err.Error() != "synchronous setup failure" {
		t.Fatalf("failure %v", err)
	}
	done := make(chan int, 1)
	go func() {
		value, err := Run(limiter, func() (int, error) { return 7, nil })
		if err != nil {
			t.Errorf("next: %v", err)
		}
		done <- value
	}()
	select {
	case value := <-done:
		if value != 7 {
			t.Fatalf("next = %d", value)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("slot was not released")
	}
}

// TestSpecLimiterPassesNonAttachmentFailureThrough is encoding.spec.ts
// "normalizes a non-Error rejection and releases its slot". JavaScript can
// reject with a non-Error value, which DSH wraps as
// "Image compression task rejected with a non-Error value."; Go tasks return an
// error interface, so the value always has a message and the wrapper has no
// analogue. The Go case pins the observable part: the task's error reaches the
// caller unchanged and its slot is released.
func TestSpecLimiterPassesNonAttachmentFailureThrough(t *testing.T) {
	limiter := NewCompressionLimiter(1)
	native := errors.New("native failure")
	if _, err := Run(limiter, func() (int, error) { return 0, native }); !errors.Is(err, native) {
		t.Fatalf("failure %v", err)
	}
	if err := func() error {
		_, err := Run(limiter, func() (int, error) { return 1, nil })
		return err
	}(); err != nil {
		t.Fatalf("next: %v", err)
	}
}
