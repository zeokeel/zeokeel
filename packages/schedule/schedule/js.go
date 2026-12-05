// JavaScript-semantics helpers shared by the Schedule port.
//
// DSH is TypeScript running on Node: string trimming is String.prototype.trim,
// numbers are IEEE doubles, dates are epoch milliseconds, and JSON encoding is
// JSON.stringify. These helpers reproduce exactly the parts of that behaviour
// the port depends on.

package schedule

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	stdtime "time"

	timeutil "github.com/zeokeel/zeokeel/packages/util/time"
)

// jsTrim is JavaScript String.prototype.trim (Unicode White_Space plus line
// terminators and BOM).
func jsTrim(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		switch r {
		case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
			return true
		}
		return r >= 0x2000 && r <= 0x200a
	})
}

// isSafeInteger is Number.isSafeInteger.
func isSafeInteger(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && math.Trunc(value) == value && math.Abs(value) <= maxSafeInteger
}

// jsNaN is the JavaScript NaN an absent numeric selector reads as.
func jsNaN() float64 { return math.NaN() }

// numberValue reads a decoded JSON value as a JavaScript number.
func numberValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	default:
		return math.NaN(), false
	}
}

// jsNumber renders a number as JavaScript would in a message
// (`String(value)`).
func jsNumber(value float64) string {
	if math.Trunc(value) == value && math.Abs(value) < 1e21 {
		return strconv.FormatInt(int64(value), 10)
	}
	return strconv.FormatFloat(value, 'g', -1, 64)
}

// numberList projects a decoded number array onto []any for
// NormalizeWeekdays.
func numberList(values []float64) []any {
	if values == nil {
		return nil
	}
	out := make([]any, len(values))
	for index, value := range values {
		out[index] = value
	}
	return out
}

// decodeFields decodes named raw members into their destinations; a member
// that is absent leaves its destination nil.
func decodeFields(fields map[string]json.RawMessage, targets map[string]*any) error {
	for name, target := range targets {
		raw, ok := fields[name]
		if !ok {
			*target = nil
			continue
		}
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			return &ScheduleLogError{Message: "schedule record field '" + name + "' is not valid JSON"}
		}
		*target = value
	}
	return nil
}

// parseInstantMillis is Date.parse over a canonical instant; false stands for
// the NaN a failed parse produces.
func parseInstantMillis(value string) (int64, bool) {
	parsed := timeutil.FourDigitYearEpoch(value)
	if parsed.Kind == timeutil.KindAccepted {
		return parsed.Epoch, true
	}
	// Reading a stored instant may meet a non-canonical but valid RFC 3339
	// spelling; Date.parse accepts it.
	fallback, err := stdtime.Parse(stdtime.RFC3339Nano, value)
	if err != nil {
		return 0, false
	}
	return fallback.UnixMilli(), true
}

// canonicalInstant is `new Date(ms).toISOString()`.
func canonicalInstant(epoch int64) string {
	if formatted, ok := timeutil.FormatFourDigitYearInstant(epoch); ok {
		return formatted
	}
	return stdtime.UnixMilli(epoch).UTC().Format("2006-01-02T15:04:05.000Z")
}

// loadZone resolves a zone name through the shared zone loader.
func loadZone(name string) (*stdtime.Location, error) {
	if name == "" || name == "UTC" {
		return stdtime.UTC, nil
	}
	return stdtime.LoadLocation(name)
}

// encodeJSON is JSON.stringify for a plain string.
func encodeJSON(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return `""`
	}
	return string(encoded)
}

// timePtr takes the address of a calendar date.
func timePtr(value stdtime.Time) *stdtime.Time { return &value }

// marshalValue encodes any value as JSON (JSON.stringify).
func marshalValue(value any) (json.RawMessage, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(encoded), nil
}
