// Go-only glue: JSON value semantics shared by the forge-github port.
//
// DSH validates every GitHub answer with zod and prints request bodies with
// `JSON.stringify`. This file gives the port the same primitives: strict
// object/array/scalar narrowing that rejects what zod rejects, and a
// stringifier that follows JavaScript's escaping.

package forgegithub

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// maxSafeInteger is JavaScript's Number.MAX_SAFE_INTEGER.
const maxSafeInteger = 9_007_199_254_740_991

// parseJSON mirrors `JSON.parse` wrapped in a try/catch: ok is false when the
// text is not JSON, and the value is nil for the JSON literal `null`.
func parseJSON(text string) (any, bool) {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}
	// Trailing garbage makes JSON.parse fail too.
	if decoder.More() {
		return nil, false
	}
	return stringsToFloat(value), true
}

// stringsToFloat converts json.Number values into float64, as JSON.parse
// produces JavaScript numbers.
func stringsToFloat(value any) any {
	switch typed := value.(type) {
	case json.Number:
		if number, err := typed.Float64(); err == nil {
			return number
		}
		return nil
	case map[string]any:
		for key, item := range typed {
			typed[key] = stringsToFloat(item)
		}
		return typed
	case []any:
		for index, item := range typed {
			typed[index] = stringsToFloat(item)
		}
		return typed
	}
	return value
}

// asObject narrows a plain JSON object.
func asObject(value any) (map[string]any, bool) {
	object, ok := value.(map[string]any)
	return object, ok
}

// asArray narrows a JSON array.
func asArray(value any) ([]any, bool) {
	array, ok := value.([]any)
	return array, ok
}

// asString narrows a JSON string.
func asString(value any) (string, bool) {
	text, ok := value.(string)
	return text, ok
}

// asBool narrows a JSON boolean.
func asBool(value any) (bool, bool) {
	flag, ok := value.(bool)
	return flag, ok
}

// asNumber narrows a finite JSON number.
func asNumber(value any) (float64, bool) {
	number, ok := value.(float64)
	if !ok || number != number || number > 1e308 || number < -1e308 {
		return 0, false
	}
	return number, true
}

// asInt narrows an integer JSON number that is a safe integer.
func asInt(value any) (int, bool) {
	number, ok := asNumber(value)
	if !ok || number != float64(int64(number)) {
		return 0, false
	}
	if number > maxSafeInteger || number < -maxSafeInteger {
		return 0, false
	}
	return int(number), true
}

// asNonNegativeInt narrows a non-negative integer.
func asNonNegativeInt(value any) (int, bool) {
	number, ok := asInt(value)
	if !ok || number < 0 {
		return 0, false
	}
	return number, true
}

// asPositiveInt narrows a positive integer.
func asPositiveInt(value any) (int, bool) {
	number, ok := asInt(value)
	if !ok || number <= 0 {
		return 0, false
	}
	return number, true
}

// jsonQuote is `JSON.stringify` of a string.
func jsonQuote(value string) string { return marshalJSON(value) }

// marshalJSON is `JSON.stringify` for the values this port prints: struct
// fields keep their declaration order, optional members carry omitempty, and
// `&`, `<`, and `>` stay unescaped as JavaScript leaves them.
func marshalJSON(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "null"
	}
	text := strings.TrimSuffix(buffer.String(), "\n")
	text = strings.ReplaceAll(text, `\u2028`, "\u2028")
	text = strings.ReplaceAll(text, `\u2029`, "\u2029")
	return text
}

// compactJSON is `JSON.stringify(JSON.parse(text))` for a parsed value: the
// compact document whose UTF-8 length bounds the review and check reads.
func compactJSON(value any) string { return marshalJSON(value) }

// itoa renders an integer the way a JavaScript number prints.
func itoa(value int) string { return strconv.Itoa(value) }

// itoa64 renders an int64 the way a JavaScript number prints.
func itoa64(value int64) string { return strconv.FormatInt(value, 10) }

// orderedObject is a JavaScript object under construction: keys keep insertion
// order, as `JSON.stringify` prints them. Values are ordinary JSON values or
// another orderedObject.
type orderedObject struct {
	keys   []string
	values map[string]any
}

// newOrderedObject starts an empty object.
func newOrderedObject() *orderedObject {
	return &orderedObject{values: map[string]any{}}
}

// Set inserts or replaces one member without moving an existing key.
func (o *orderedObject) Set(key string, value any) *orderedObject {
	if _, exists := o.values[key]; !exists {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
	return o
}

// MarshalJSON implements json.Marshaler with insertion order.
func (o *orderedObject) MarshalJSON() ([]byte, error) {
	var buffer bytes.Buffer
	buffer.WriteByte('{')
	for index, key := range o.keys {
		if index > 0 {
			buffer.WriteByte(',')
		}
		buffer.WriteString(marshalJSON(key))
		buffer.WriteByte(':')
		buffer.WriteString(marshalJSON(o.values[key]))
	}
	buffer.WriteByte('}')
	return buffer.Bytes(), nil
}

// parseISODateTime parses an ISO 8601 timestamp into Unix milliseconds, as
// `Date.parse` does for the values GitHub reports.
func parseISODateTime(text string) (int64, error) {
	moment, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return 0, err
	}
	return moment.UnixMilli(), nil
}

// isISODateTime reports whether text is an ISO 8601 timestamp (zod
// `z.iso.datetime()`).
func isISODateTime(text string) bool {
	_, err := parseISODateTime(text)
	return err == nil
}
