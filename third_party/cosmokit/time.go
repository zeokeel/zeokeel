// Port of DSH vendor/cosmokit/src/time.ts (namespace Time). Durations are
// milliseconds as float64, the JavaScript number model.

package cosmokit

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Time constants in milliseconds.
const (
	Millisecond = 1.0
	Second      = 1000 * Millisecond
	Minute      = Second * 60
	Hour        = Minute * 60
	Day         = Hour * 24
	Week        = Day * 7
)

var timezoneOffset atomic.Int64

func init() {
	_, offset := time.Now().Zone()
	// JS getTimezoneOffset is minutes *behind* UTC.
	timezoneOffset.Store(int64(-offset / 60))
}

// SetTimezoneOffset overrides the offset (minutes behind UTC) used by the
// date-number helpers.
func SetTimezoneOffset(offset int) { timezoneOffset.Store(int64(offset)) }

// GetTimezoneOffset returns the offset in minutes behind UTC.
func GetTimezoneOffset() int { return int(timezoneOffset.Load()) }

// GetDateNumber returns the day number of date in the configured (or given)
// timezone offset. offset nil uses the configured offset.
func GetDateNumber(date time.Time, offset *int) int {
	o := GetTimezoneOffset()
	if offset != nil {
		o = *offset
	}
	return int(math.Floor((float64(date.UnixMilli())/Minute - float64(o)) / 1440))
}

// FromDateNumber is the inverse of GetDateNumber.
func FromDateNumber(value int, offset *int) time.Time {
	o := GetTimezoneOffset()
	if offset != nil {
		o = *offset
	}
	return time.UnixMilli(int64(float64(value)*Day + float64(o)*Minute))
}

var timeRegExp = func() *regexp.Regexp {
	numeric := `\d+(?:\.\d+)?`
	units := []string{
		`w(?:eek(?:s)?)?`,
		`d(?:ay(?:s)?)?`,
		`h(?:our(?:s)?)?`,
		`m(?:in(?:ute)?(?:s)?)?`,
		`s(?:ec(?:ond)?(?:s)?)?`,
	}
	parts := make([]string, len(units))
	for i, unit := range units {
		parts[i] = "(" + numeric + unit + ")?"
	}
	return regexp.MustCompile("^" + strings.Join(parts, "") + "$")
}()

// parseFloatPrefix is JavaScript parseFloat on a capture such as "1.5days".
func parseFloatPrefix(source string) float64 {
	end := 0
	for end < len(source) && (source[end] >= '0' && source[end] <= '9' || source[end] == '.') {
		end++
	}
	value, err := strconv.ParseFloat(source[:end], 64)
	if err != nil {
		return math.NaN()
	}
	return value
}

// ParseTime parses a duration such as `1w2d3h4m5s` or `1.5hours` into
// milliseconds; an unparseable source is 0.
func ParseTime(source string) float64 {
	capture := timeRegExp.FindStringSubmatch(source)
	if capture == nil {
		return 0
	}
	scales := []float64{Week, Day, Hour, Minute, Second}
	total := 0.0
	for i, scale := range scales {
		if capture[i+1] == "" {
			continue
		}
		if value := parseFloatPrefix(capture[i+1]) * scale; !math.IsNaN(value) {
			total += value
		}
	}
	return total
}

var (
	clockPattern     = regexp.MustCompile(`^\d{1,2}(:\d{1,2}){1,2}$`)
	monthDayPattern  = regexp.MustCompile(`^\d{1,2}-\d{1,2}-\d{1,2}(:\d{1,2}){1,2}$`)
	dateTimeLayouts  = []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02T15:04", "2006-01-02", "2006-1-2-15:4:5", "2006-1-2-15:4"}
	errorUnparseable = time.Time{}
)

// ParseDate parses a relative duration (`ParseTime`), a clock time today
// (`hh:mm[:ss]`), a `MM-dd-hh:mm[:ss]` date this year, or an ISO-like date.
// An empty source is now. The second result is false when the source is not
// a date (DSH returns an Invalid Date).
func ParseDate(source string) (time.Time, bool) {
	now := time.Now()
	if source == "" {
		return now, true
	}
	if parsed := ParseTime(source); parsed != 0 {
		return now.Add(time.Duration(parsed * float64(time.Millisecond))), true
	}
	if clockPattern.MatchString(source) {
		source = now.Format("2006-1-2") + "-" + source
	} else if monthDayPattern.MatchString(source) {
		source = strconv.Itoa(now.Year()) + "-" + source
	}
	for _, layout := range dateTimeLayouts {
		if parsed, err := time.ParseInLocation(layout, source, time.Local); err == nil {
			return parsed, true
		}
	}
	return errorUnparseable, false
}

// jsRound is JavaScript Math.round (half rounds toward +Infinity).
func jsRound(value float64) float64 { return math.Floor(value + 0.5) }

// FormatTime formats a millisecond duration with one unit: `3d`, `2h`, `5m`,
// `7s` or `250ms` (DSH Time.format).
func FormatTime(ms float64) string {
	abs := math.Abs(ms)
	switch {
	case abs >= Day-Hour/2:
		return NumberToString(jsRound(ms/Day)) + "d"
	case abs >= Hour-Minute/2:
		return NumberToString(jsRound(ms/Hour)) + "h"
	case abs >= Minute-Second/2:
		return NumberToString(jsRound(ms/Minute)) + "m"
	case abs >= Second:
		return NumberToString(jsRound(ms/Second)) + "s"
	}
	return NumberToString(ms) + "ms"
}

// ToDigits left-pads a number with zeros to length digits.
func ToDigits(source int, length int) string {
	text := strconv.Itoa(source)
	for len(text) < length {
		text = "0" + text
	}
	return text
}

// Template fills the first occurrence of each of `yyyy`, `yy`, `MM`, `dd`,
// `hh`, `mm`, `ss`, `SSS` in template from t (local time).
func Template(template string, t time.Time) string {
	year := strconv.Itoa(t.Year())
	template = strings.Replace(template, "yyyy", year, 1)
	template = strings.Replace(template, "yy", year[min(2, len(year)):], 1)
	template = strings.Replace(template, "MM", ToDigits(int(t.Month()), 2), 1)
	template = strings.Replace(template, "dd", ToDigits(t.Day(), 2), 1)
	template = strings.Replace(template, "hh", ToDigits(t.Hour(), 2), 1)
	template = strings.Replace(template, "mm", ToDigits(t.Minute(), 2), 1)
	template = strings.Replace(template, "ss", ToDigits(t.Second(), 2), 1)
	template = strings.Replace(template, "SSS", ToDigits(t.Nanosecond()/1e6, 3), 1)
	return template
}

// NumberToString is JavaScript `Number.prototype.toString()` / `${n}`.
func NumberToString(value float64) string {
	switch {
	case math.IsNaN(value):
		return "NaN"
	case math.IsInf(value, 1):
		return "Infinity"
	case math.IsInf(value, -1):
		return "-Infinity"
	case value == 0:
		return "0"
	}
	abs := math.Abs(value)
	if abs >= 1e-6 && abs < 1e21 {
		return strconv.FormatFloat(value, 'f', -1, 64)
	}
	text := strconv.FormatFloat(value, 'e', -1, 64)
	mantissa, exponent, _ := strings.Cut(text, "e")
	sign := exponent[:1]
	digits := strings.TrimLeft(exponent[1:], "0")
	if digits == "" {
		digits = "0"
	}
	return mantissa + "e" + sign + digits
}

func itoa(value int) string { return strconv.Itoa(value) }
