// Port of DSH packages/util/time/tests/duration.spec.ts.

package time

import (
	"errors"
	"math"
	"testing"
)

func partSum(p DurationParts) float64 {
	return p.Days*86_400_000 + p.Hours*3_600_000 + p.Minutes*60_000 + p.Seconds*1_000 + p.Milliseconds
}

func decompose(t *testing.T, milliseconds float64) DurationParts {
	t.Helper()
	d, err := DurationFromMilliseconds(milliseconds)
	if err != nil {
		t.Fatal(err)
	}
	parts, err := d.Decompose()
	if err != nil {
		t.Fatal(err)
	}
	return parts
}

func TestDurationConstruction(t *testing.T) {
	eq(t, "fraction", decompose(t, 1_500.25), DurationParts{Seconds: 1, Milliseconds: 500.25})
	parts := decompose(t, maxSafeInteger)
	eq(t, "max", parts, DurationParts{Days: 104_249_991, Hours: 8, Minutes: 59, Seconds: 0, Milliseconds: 991})
	eq(t, "max sum", partSum(parts), maxSafeInteger)
	var typeError *TypeError
	for _, value := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), maxSafeInteger + 1, -maxSafeInteger - 2} {
		if _, err := DurationFromMilliseconds(value); !errors.As(err, &typeError) {
			t.Fatalf("%v: %v", value, err)
		}
	}
	_, err := DurationFromMilliseconds(math.NaN())
	eq(t, "message", err.Error(), "duration milliseconds must be finite, got NaN")
}

func TestDurationDecompose(t *testing.T) {
	for span, want := range map[float64]DurationParts{
		0:             {},
		999:           {Milliseconds: 999},
		1_000:         {Seconds: 1},
		3_661_999:     {Hours: 1, Minutes: 1, Seconds: 1, Milliseconds: 999},
		90_061_500:    {Days: 1, Hours: 1, Minutes: 1, Seconds: 1, Milliseconds: 500},
		90_061_500.75: {Days: 1, Hours: 1, Minutes: 1, Seconds: 1, Milliseconds: 500.75},
		86_400_000:    {Days: 1},
	} {
		eq(t, jsNumber(span), decompose(t, span), want)
	}
	for span := 0.0; span <= 120_000; span++ {
		if partSum(decompose(t, span)) != span {
			t.Fatalf("identity at %v", span)
		}
	}
	state := 20_260_924.0
	for i := 0; i < 2_000; i++ {
		state = math.Mod(state*1_103_515_245+12_345, 2_147_483_648)
		span := (state / 2_147_483_648) * maxSafeInteger
		parts := decompose(t, span)
		if partSum(parts) != span || parts.Milliseconds < 0 || parts.Milliseconds >= 1_000 || parts.Hours >= 24 ||
			parts.Minutes >= 60 || parts.Seconds >= 60 {
			t.Fatalf("span %v: %+v", span, parts)
		}
	}
	var rangeError *RangeError
	for _, value := range []float64{-1, -0.5} {
		d, _ := DurationFromMilliseconds(value)
		if _, err := d.Decompose(); !errors.As(err, &rangeError) {
			t.Fatalf("%v: %v", value, err)
		}
	}
}
