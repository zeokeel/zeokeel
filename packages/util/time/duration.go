// Port of DSH packages/util/time/src/duration.ts.
//
// One span of time, held as a count of milliseconds and split into the whole
// parts a reading is written in.

package time

import "math"

const (
	secondsPerDay    = 86_400
	secondsPerHour   = 3_600
	secondsPerMinute = 60
)

// DurationParts is the whole parts of one non-negative span, in the units a
// reading is written in.
type DurationParts struct {
	// Days is the whole days.
	Days float64 `json:"days"`
	// Hours is the whole hours left after the days, from 0 through 23.
	Hours float64 `json:"hours"`
	// Minutes is the whole minutes left after the hours, from 0 through 59.
	Minutes float64 `json:"minutes"`
	// Seconds is the whole seconds left after the minutes, from 0 through 59.
	Seconds float64 `json:"seconds"`
	// Milliseconds is the fractional milliseconds left after the seconds, from
	// 0 up to (but excluding) 1000.
	Milliseconds float64 `json:"milliseconds"`
}

// maxSpanMS is the largest millisecond count a span holds: every integer up to
// it is exactly representable, which keeps the whole-part split exact.
const maxSpanMS = maxSafeInteger

// Duration is one span of time in milliseconds. The value is immutable. A span
// is signed: a negative count builds, but Decompose refuses it because a
// negative interval has no single whole-part split. It carries no calendar
// meaning: a month is not a fixed count of milliseconds.
type Duration struct {
	span float64
}

// DurationFromMilliseconds builds one span from a millisecond count
// (DSH Duration.fromMilliseconds). A negative count is accepted; fractions are
// kept. It answers a *TypeError when the count is not finite or exceeds the
// exactly representable millisecond range.
func DurationFromMilliseconds(milliseconds float64) (Duration, error) {
	if math.IsNaN(milliseconds) || math.IsInf(milliseconds, 0) {
		return Duration{}, &TypeError{Message: "duration milliseconds must be finite, got " + jsNumber(milliseconds)}
	}
	if math.Abs(milliseconds) > maxSpanMS {
		return Duration{}, &TypeError{Message: "duration milliseconds must not exceed " + jsNumber(maxSpanMS) +
			" so its parts stay exact, got " + jsNumber(milliseconds)}
	}
	return Duration{span: milliseconds}, nil
}

// Decompose splits the span into whole days, hours, minutes, seconds, and the
// remaining fraction of a second. It answers a *RangeError when the span is
// negative, because a negative interval has no single whole-part
// decomposition: the caller owns that policy.
func (d Duration) Decompose() (DurationParts, error) {
	if d.span < 0 {
		return DurationParts{}, &RangeError{Message: "a negative duration has no whole-part decomposition"}
	}
	seconds := math.Floor(d.span / msPerSecond)
	days := math.Floor(seconds / secondsPerDay)
	seconds = math.Mod(seconds, secondsPerDay)
	hours := math.Floor(seconds / secondsPerHour)
	seconds = math.Mod(seconds, secondsPerHour)
	minutes := math.Floor(seconds / secondsPerMinute)
	seconds = math.Mod(seconds, secondsPerMinute)
	return DurationParts{
		Days:         days,
		Hours:        hours,
		Minutes:      minutes,
		Seconds:      seconds,
		Milliseconds: d.span - math.Floor(d.span/msPerSecond)*msPerSecond,
	}, nil
}
