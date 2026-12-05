// Go-only support for the DSH packages/util/time port (no DSH counterpart):
// proleptic-Gregorian civil arithmetic standing in for JS Date/Temporal
// calendar math, zone loading, local wall-time resolution, and the few JS
// spellings (Date#toISOString, String(number), String#trim) whose exact output
// the DSH sources depend on.

package time

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"sync"
	stdtime "time"
	_ "time/tzdata" // zone data when the host has no zoneinfo (DSH reads ICU's built-in data)
)

// TypeError mirrors the JS TypeError the DSH sources throw for a caller bug.
type TypeError struct{ Message string }

func (e *TypeError) Error() string { return e.Message }

// RangeError mirrors the JS RangeError the DSH sources throw when a caller
// violates a precondition.
type RangeError struct{ Message string }

func (e *RangeError) Error() string { return e.Message }

// Result kinds shared by every discriminated result in this package.
const (
	KindAccepted = "accepted"
	KindRejected = "rejected"
)

const (
	msPerSecond = 1_000
	msPerMinute = 60_000
	msPerHour   = 3_600_000
	msPerDay    = 86_400_000
)

// floorDiv is Math.floor(a / b) for b > 0.
func floorDiv(a, b int64) int64 {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

// floorMod is Python's a % b (rrule's pymod) for b > 0.
func floorMod(a, b int64) int64 {
	m := a % b
	if m != 0 && ((m < 0) != (b < 0)) {
		m += b
	}
	return m
}

// daysFromCivil answers the epoch day (1970-01-01 is 0) of a proleptic
// Gregorian date; month and day may be any value inside their ranges.
func daysFromCivil(y, m, d int64) int64 {
	if m <= 2 {
		y--
	}
	era := floorDiv(y, 400)
	yoe := y - era*400
	mp := (m + 9) % 12
	doy := (153*mp+2)/5 + d - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*146097 + doe - 719468
}

// civilFromDays answers the proleptic Gregorian date of an epoch day.
func civilFromDays(z int64) (y, m, d int64) {
	z += 719468
	era := floorDiv(z, 146097)
	doe := z - era*146097
	yoe := (doe - doe/1460 + doe/36524 - doe/146096) / 365
	y = yoe + era*400
	doy := doe - (365*yoe + yoe/4 - yoe/100)
	mp := (5*doy + 2) / 153
	d = doy - (153*mp+2)/5 + 1
	if mp < 10 {
		m = mp + 3
	} else {
		m = mp - 9
	}
	if m <= 2 {
		y++
	}
	return y, m, d
}

// isLeapYear reports a proleptic Gregorian leap year.
func isLeapYear(y int64) bool {
	return (y%4 == 0 && y%100 != 0) || y%400 == 0
}

// daysInMonth answers the length of one month.
func daysInMonth(y, m int64) int64 {
	switch m {
	case 2:
		if isLeapYear(y) {
			return 29
		}
		return 28
	case 4, 6, 9, 11:
		return 30
	}
	return 31
}

// validDate reports whether the fields name a date the calendar has
// (Temporal's `overflow: 'reject'`).
func validDate(y, m, d int64) bool {
	return m >= 1 && m <= 12 && d >= 1 && d <= daysInMonth(y, m)
}

// isoWeekday answers Temporal's dayOfWeek of an epoch day: Monday 1 … Sunday 7.
func isoWeekday(day int64) int64 {
	return floorMod(day+3, 7) + 1
}

// mondayWeekday answers rrule's weekday of an epoch day: Monday 0 … Sunday 6.
func mondayWeekday(day int64) int {
	return int(floorMod(day+3, 7))
}

// utcEpoch is Date.UTC for in-range fields.
func utcEpoch(y, mo, d, h, mi, s, ms int64) int64 {
	return daysFromCivil(y, mo, d)*msPerDay + h*msPerHour + mi*msPerMinute + s*msPerSecond + ms
}

// isoString is Date#toISOString for one epoch millisecond count.
func isoString(epoch int64) string {
	day := floorDiv(epoch, msPerDay)
	rem := epoch - day*msPerDay
	y, m, d := civilFromDays(day)
	var b strings.Builder
	switch {
	case y >= 0 && y <= 9999:
		b.WriteString(pad(y, 4))
	case y < 0:
		b.WriteString("-" + pad(-y, 6))
	default:
		b.WriteString("+" + pad(y, 6))
	}
	b.WriteString("-" + pad(m, 2) + "-" + pad(d, 2))
	b.WriteString("T" + pad(rem/msPerHour, 2) + ":" + pad(rem%msPerHour/msPerMinute, 2) + ":" +
		pad(rem%msPerMinute/msPerSecond, 2) + "." + pad(rem%msPerSecond, 3) + "Z")
	return b.String()
}

func pad(v int64, width int) string {
	s := strconv.FormatInt(v, 10)
	for len(s) < width {
		s = "0" + s
	}
	return s
}

// jsNumber is String(number) for the values these diagnostics print.
func jsNumber(v float64) string {
	switch {
	case math.IsNaN(v):
		return "NaN"
	case math.IsInf(v, 1):
		return "Infinity"
	case math.IsInf(v, -1):
		return "-Infinity"
	}
	if a := math.Abs(v); a != 0 && (a >= 1e21 || a < 1e-6) {
		s := strconv.FormatFloat(v, 'e', -1, 64)
		mantissa, exponent, _ := strings.Cut(s, "e")
		if exponent[0] == '+' || exponent[0] == '-' {
			sign := exponent[:1]
			exponent = strings.TrimLeft(exponent[1:], "0")
			return mantissa + "e" + sign + exponent
		}
		return s
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// jsNumberOf is Number(text) for decimal digit strings with an optional sign.
func jsNumberOf(text string) float64 {
	v, err := strconv.ParseFloat(text, 64)
	if err != nil {
		// ParseFloat reports overflow with ±Inf, which is what Number answers.
		if ne, ok := err.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
			return v
		}
		return math.NaN()
	}
	return v
}

// maxSafeInteger is Number.MAX_SAFE_INTEGER.
const maxSafeInteger = 1<<53 - 1

// isSafeInteger is Number.isSafeInteger.
func isSafeInteger(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v == math.Trunc(v) && math.Abs(v) <= maxSafeInteger
}

// jsIsSpace reports the code points String#trim and /\s/ treat as white space
// (WhiteSpace plus LineTerminator).
func jsIsSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0x00a0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// jsTrim is String#trim.
func jsTrim(s string) string {
	return strings.TrimFunc(s, jsIsSpace)
}

// jsonString is JSON.stringify for one string.
func jsonString(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(buf.String(), "\n")
}

var locationCache sync.Map

// loadLocation loads one already-canonical zone.
func loadLocation(name string) (*stdtime.Location, error) {
	if name == "UTC" {
		return stdtime.UTC, nil
	}
	if cached, ok := locationCache.Load(name); ok {
		return cached.(*stdtime.Location), nil
	}
	loc, err := stdtime.LoadLocation(name)
	if err != nil {
		return nil, &RangeError{Message: "Invalid time zone specified: " + name}
	}
	locationCache.Store(name, loc)
	return loc, nil
}

// offsetMillis answers the zone's UTC offset at one instant.
func offsetMillis(loc *stdtime.Location, epoch int64) int64 {
	_, offset := stdtime.UnixMilli(epoch).In(loc).Zone()
	return int64(offset) * msPerSecond
}

// localDay answers the epoch day of the local date that holds an instant.
func localDay(loc *stdtime.Location, epoch int64) int64 {
	return floorDiv(epoch+offsetMillis(loc, epoch), msPerDay)
}

// resolveWall resolves one UTC-shaped local wall time in a zone to the
// earlier instant that shows it (Temporal `disambiguation: 'earlier'`
// followed by DSH's round-trip check). The boolean is false when the wall
// time falls inside a forward transition's gap.
func resolveWall(loc *stdtime.Location, wall int64) (int64, bool) {
	if loc == stdtime.UTC {
		return wall, true
	}
	// Every offset is shorter than one day, so the instants that can show this
	// wall time lie within a day of it; collect each offset in force there.
	sec := floorDiv(wall, msPerSecond)
	limit := sec + 86_400
	offsets := make([]int64, 0, 2)
	t := stdtime.Unix(sec-86_400, 0).In(loc)
	for {
		_, offset := t.Zone()
		seen := false
		for _, o := range offsets {
			if o == int64(offset) {
				seen = true
				break
			}
		}
		if !seen {
			offsets = append(offsets, int64(offset))
		}
		_, end := t.ZoneBounds()
		if end.IsZero() || end.Unix() > limit || !end.After(t) {
			break
		}
		t = end.In(loc)
	}
	best, found := int64(0), false
	for _, o := range offsets {
		instant := wall - o*msPerSecond
		if offsetMillis(loc, instant) != o*msPerSecond {
			continue
		}
		if !found || instant < best {
			best, found = instant, true
		}
	}
	return best, found
}
