// Port of DSH packages/schedule/schedule/tests/cleanup-failure.spec.ts and
// tests/recurrence.spec.ts.
//
// Cleanup preserves the primary failure and separately identifies a second
// failure; latest-only `every` occurrence calculation stays on the creation
// anchor.

package schedule

import (
	"errors"
	"testing"
)

func TestCleanupPreservesTheOriginalFailureAfterSuccessfulCleanup(t *testing.T) {
	original := &SourceError{Code: SourceClosed, Message: "Primary failure"}
	calls := 0
	failure := RethrowAfterCleanup(original, func() error { calls++; return nil })
	if failure != original {
		t.Fatalf("unexpected failure %v", failure)
	}
	if calls != 1 {
		t.Fatalf("cleanup ran %d times", calls)
	}
}

func TestCleanupPreservesBothFailuresWhenCleanupFails(t *testing.T) {
	original := &SourceError{Code: SourceClosed, Message: "Domain close failed"}
	secondary := errors.New("Remaining cleanup failed")
	failure := RethrowAfterCleanup(original, func() error { return secondary })
	source, ok := failure.(*SourceError)
	if !ok {
		t.Fatalf("unexpected failure %v", failure)
	}
	if source.Code != SourceDisposalFailed {
		t.Fatalf("unexpected code %q", source.Code)
	}
	aggregate, ok := source.Cause.(*sourceAggregate)
	if !ok || len(aggregate.Errors) != 2 {
		t.Fatalf("cleanup did not retain both failures: %+v", source.Cause)
	}
	if aggregate.Errors[0] != error(original) || aggregate.Errors[1] != secondary {
		t.Fatalf("unexpected aggregate order: %+v", aggregate.Errors)
	}
}

// lcg yields a deterministic pseudo-random sequence in the ranges of the
// property under test (Go has no fast-check; the generator is a plain LCG).
type lcg struct{ state uint64 }

// next advances the generator.
func (g *lcg) next() uint64 {
	g.state = g.state*6364136223846793005 + 1442695040888963407
	return g.state >> 33
}

// int64In returns a value in [min, max].
func (g *lcg) int64In(minimum, maximum int64) int64 {
	span := uint64(maximum-minimum) + 1
	return minimum + int64(g.next()%span)
}

func TestRecurrenceKeepsLatestOnlyOccurrenceCalculationOnTheCreationAnchor(t *testing.T) {
	base := mustMillis(t, "2000-01-01T00:00:00.000Z")
	generator := &lcg{state: 0x5eed}
	for iteration := 0; iteration < 300; iteration++ {
		everySeconds := float64(generator.int64In(300, 86_400))
		skipped := generator.int64In(0, 10_000)
		rawOffset := generator.int64In(0, 86_399_999)
		record, err := CreateEveryScheduleRecord("schedule-property", "property reminder", everySeconds, base, "property reminder")
		if err != nil {
			t.Fatal(err)
		}
		interval := int64(everySeconds) * 1000
		target := mustMillis(t, record.ScheduledAt)
		accepted := target + skipped*interval + rawOffset%interval
		calculated, err := ResolveEveryOccurrence(record, accepted)
		if err != nil {
			t.Fatal(err)
		}
		expectedOccurrence := canonicalInstant(target + skipped*interval)
		expectedNext := canonicalInstant(target + (skipped+1)*interval)
		if calculated.OccurrenceAt != expectedOccurrence || calculated.NextScheduledAt != expectedNext {
			t.Fatalf("iteration %d: %+v != {%s %s}", iteration, calculated, expectedOccurrence, expectedNext)
		}
	}
}
