// Port of DSH packages/ptc-runtime/ptc-runtime-node/src/output-json.ts.
//
// JSON string-prefix accounting for the outer-output ledger. DSH measures
// UTF-16 strings by code point; Go strings are UTF-8, so a code point is a
// rune. Lone surrogates cannot occur in a Go string (invalid UTF-8 bytes are
// charged as the U+FFFD a JavaScript decoder would have produced).

package ptcruntimenode

import (
	"math"
	"strconv"
	"unicode/utf8"

	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
)

// serializedRuneBytes is the bytes one complete code point contributes inside JSON quotes.
func serializedRuneBytes(r rune, width int) int {
	switch {
	case r == utf8.RuneError && width == 1:
		return 3
	case r == '"' || r == '\\':
		return 2
	case r < 0x20:
		if r == 0x08 || r == 0x09 || r == 0x0a || r == 0x0c || r == 0x0d {
			return 2
		}
		return 6
	default:
		return utf8.RuneLen(r)
	}
}

// JsonStringBytesUpTo measures one JSON string without materializing its
// escaped form; ok is false as soon as maxBytes is crossed.
func JsonStringBytesUpTo(text string, maxBytes float64) (int, bool) {
	if maxBytes < 2 {
		return 0, false
	}
	bytes := 2
	for index := 0; index < len(text); {
		r, width := utf8.DecodeRuneInString(text[index:])
		bytes += serializedRuneBytes(r, width)
		if float64(bytes) > maxBytes {
			return 0, false
		}
		index += width
	}
	return bytes, true
}

// formatJSNumber renders a number the way JavaScript's String(number) does.
func formatJSNumber(number float64) string {
	if number == math.Trunc(number) && math.Abs(number) < 1e21 {
		return strconv.FormatFloat(number, 'f', -1, 64)
	}
	abs := math.Abs(number)
	if abs >= 1e-6 && abs < 1e21 {
		return strconv.FormatFloat(number, 'f', -1, 64)
	}
	text := strconv.FormatFloat(number, 'e', -1, 64)
	// Go writes e+21 / e-07; JavaScript writes e+21 / e-7.
	mantissa, exponent, _ := cutLast(text, 'e')
	sign := exponent[0]
	digits := exponent[1:]
	for len(digits) > 1 && digits[0] == '0' {
		digits = digits[1:]
	}
	return mantissa + "e" + string(sign) + digits
}

func cutLast(text string, sep byte) (string, string, bool) {
	for index := len(text) - 1; index >= 0; index-- {
		if text[index] == sep {
			return text[:index], text[index+1:], true
		}
	}
	return text, "", false
}

// JsonValueBytesUpTo measures one lossless JSON value without allocating its
// serialized form; ok is false as soon as maxBytes is crossed or the value is
// not JSON.
func JsonValueBytesUpTo(value ptcruntime.PtcJsonValue, maxBytes float64) (int, bool) {
	bytes := 0
	add := func(cost int) bool {
		bytes += cost
		return float64(bytes) <= maxBytes
	}
	type task struct {
		value  any
		array  []any
		object map[string]any
		keys   []string
		index  int
		frame  bool
	}
	tasks := []task{{value: value}}
	for len(tasks) > 0 {
		current := tasks[len(tasks)-1]
		tasks = tasks[:len(tasks)-1]
		if !current.frame {
			switch v := current.value.(type) {
			case nil:
				if !add(4) {
					return 0, false
				}
			case string:
				size, ok := JsonStringBytesUpTo(v, maxBytes-float64(bytes))
				if !ok {
					return 0, false
				}
				bytes += size
			case float64:
				if !add(len(formatJSNumber(v))) {
					return 0, false
				}
			case bool:
				cost := 5
				if v {
					cost = 4
				}
				if !add(cost) {
					return 0, false
				}
			case []any:
				if !add(2) {
					return 0, false
				}
				if len(v) > 0 {
					tasks = append(tasks, task{frame: true, array: v})
				}
			case map[string]any:
				if !add(2) {
					return 0, false
				}
				if len(v) > 0 {
					tasks = append(tasks, task{frame: true, object: v, keys: sortedKeys(v)})
				}
			default:
				return 0, false
			}
			continue
		}
		if current.index > 0 && !add(1) {
			return 0, false
		}
		if current.keys == nil {
			item := current.array[current.index]
			if current.index+1 < len(current.array) {
				next := current
				next.index++
				tasks = append(tasks, next)
			}
			tasks = append(tasks, task{value: item})
			continue
		}
		key := current.keys[current.index]
		keyBytes, ok := JsonStringBytesUpTo(key, maxBytes-float64(bytes))
		if !ok || !add(keyBytes+1) {
			return 0, false
		}
		if current.index+1 < len(current.keys) {
			next := current
			next.index++
			tasks = append(tasks, next)
		}
		tasks = append(tasks, task{value: current.object[key]})
	}
	return bytes, true
}

// TruncateJsonStringBytes returns the longest code-point-aligned prefix whose
// JSON string encoding, including its surrounding quotes, fits maxBytes.
func TruncateJsonStringBytes(text string, maxBytes float64) string {
	if maxBytes < 2 {
		return ""
	}
	bytes := 2
	end := 0
	for index := 0; index < len(text); {
		r, width := utf8.DecodeRuneInString(text[index:])
		cost := serializedRuneBytes(r, width)
		if float64(bytes+cost) > maxBytes {
			break
		}
		bytes += cost
		index += width
		end = index
	}
	return text[:end]
}
