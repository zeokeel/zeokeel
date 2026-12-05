// Go-only: the lossless-JSON boundary of DSH's `snapshotJsonValue` over raw
// JSON bytes.
//
// DSH holds tool arguments, canonical values, and presentation metadata as
// JavaScript values whose object keys keep insertion order. Go maps do not,
// so this package carries them as raw JSON (json.RawMessage) and reads them
// through an order-preserving decoder: objects become *jsonObject (keys in
// source order), numbers stay json.Number so non-finite and negative-zero
// literals remain detectable.

package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// jsonObject is an insertion-ordered JSON object.
type jsonObject struct {
	keys   []string
	values map[string]any
}

func (o *jsonObject) get(key string) (any, bool) {
	value, ok := o.values[key]
	return value, ok
}

func (o *jsonObject) has(key string) bool {
	_, ok := o.values[key]
	return ok
}

// decodeOrdered parses one JSON document into the ordered tree. A duplicate
// key keeps its first position and its last value, as JSON.parse does.
func decodeOrdered(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	value, err := decodeOrderedValue(decoder)
	if err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after the JSON value")
	}
	return value, nil
}

func decodeOrderedValue(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch typed := token.(type) {
	case json.Delim:
		switch typed {
		case '{':
			object := &jsonObject{values: map[string]any{}}
			for decoder.More() {
				keyToken, err := decoder.Token()
				if err != nil {
					return nil, err
				}
				key, ok := keyToken.(string)
				if !ok {
					return nil, errors.New("object key is not a string")
				}
				value, err := decodeOrderedValue(decoder)
				if err != nil {
					return nil, err
				}
				if _, seen := object.values[key]; !seen {
					object.keys = append(object.keys, key)
				}
				object.values[key] = value
			}
			if _, err := decoder.Token(); err != nil {
				return nil, err
			}
			return object, nil
		case '[':
			array := []any{}
			for decoder.More() {
				value, err := decodeOrderedValue(decoder)
				if err != nil {
					return nil, err
				}
				array = append(array, value)
			}
			if _, err := decoder.Token(); err != nil {
				return nil, err
			}
			return array, nil
		}
		return nil, fmt.Errorf("unexpected delimiter %v", typed)
	default:
		return typed, nil
	}
}

// jsonNumberValue reads a decoded number as float64; ok is false for a
// literal JavaScript would parse to a non-finite value.
func jsonNumberValue(number json.Number) (float64, bool) {
	value, err := strconv.ParseFloat(string(number), 64)
	if err != nil || math.IsInf(value, 0) || math.IsNaN(value) {
		return 0, false
	}
	return value, true
}

// isLosslessNumber is DSH `isJsonNumber` for a decoded or Go number: finite
// and not negative zero.
func isLosslessNumber(value any) (float64, bool) {
	switch number := value.(type) {
	case json.Number:
		parsed, ok := jsonNumberValue(number)
		if !ok {
			return 0, false
		}
		if parsed == 0 && strings.HasPrefix(strings.TrimSpace(string(number)), "-") {
			return 0, false
		}
		return parsed, true
	case float64:
		if math.IsInf(number, 0) || math.IsNaN(number) || (number == 0 && math.Signbit(number)) {
			return 0, false
		}
		return number, true
	case float32:
		return isLosslessNumber(float64(number))
	case int:
		return float64(number), true
	case int8:
		return float64(number), true
	case int16:
		return float64(number), true
	case int32:
		return float64(number), true
	case int64:
		return float64(number), true
	case uint:
		return float64(number), true
	case uint8:
		return float64(number), true
	case uint16:
		return float64(number), true
	case uint32:
		return float64(number), true
	case uint64:
		return float64(number), true
	}
	return 0, false
}

// isNumberValue reports whether a value is any JSON/Go number (finite or not).
func isNumberValue(value any) bool {
	switch value.(type) {
	case json.Number, float64, float32, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return true
	}
	return false
}

// isLosslessTree is DSH `isJsonValue` over an ordered tree or plain Go JSON
// shapes (nil, bool, string, numbers, []any, map[string]any, *jsonObject).
func isLosslessTree(value any) bool {
	switch typed := value.(type) {
	case nil, bool, string:
		return true
	case []any:
		for _, item := range typed {
			if !isLosslessTree(item) {
				return false
			}
		}
		return true
	case map[string]any:
		for _, item := range typed {
			if !isLosslessTree(item) {
				return false
			}
		}
		return true
	case *jsonObject:
		if typed == nil {
			return false
		}
		for _, key := range typed.keys {
			if !isLosslessTree(typed.values[key]) {
				return false
			}
		}
		return true
	}
	if isNumberValue(value) {
		_, ok := isLosslessNumber(value)
		return ok
	}
	return false
}

// marshalJSON encodes a Go value without HTML escaping (JSON.stringify bytes).
func marshalJSON(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buffer.Bytes(), "\n"), nil
}

// errNotLossless marks a value that is not lossless JSON (DSH
// `snapshotJsonValue` returning undefined).
var errNotLossless = errors.New("not lossless JSON")

// snapshotJSON is DSH `snapshotJsonValue` for this package's carriers: it
// returns detached, compact JSON bytes, errNotLossless for a value that is
// not lossless JSON, or another error when encoding itself fails (DSH: the
// snapshot threw). json.RawMessage and []byte are taken as JSON text.
func snapshotJSON(value any) (json.RawMessage, error) {
	var raw []byte
	switch typed := value.(type) {
	case json.RawMessage:
		if typed == nil {
			return nil, errNotLossless
		}
		raw = typed
	case []byte:
		if typed == nil {
			return nil, errNotLossless
		}
		raw = typed
	default:
		if isFunctionLike(value) {
			return nil, errNotLossless
		}
		encoded, err := marshalJSON(value)
		if err != nil {
			var unsupported *json.UnsupportedValueError
			var unsupportedType *json.UnsupportedTypeError
			if errors.As(err, &unsupported) || errors.As(err, &unsupportedType) {
				return nil, errNotLossless
			}
			return nil, err
		}
		raw = encoded
	}
	tree, err := decodeOrdered(raw)
	if err != nil || !isLosslessTree(tree) {
		return nil, errNotLossless
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return nil, errNotLossless
	}
	return json.RawMessage(bytes.Clone(compact.Bytes())), nil
}

// isFunctionLike reports values JSON drops silently in JavaScript
// (functions, channels).
func isFunctionLike(value any) bool {
	if value == nil {
		return false
	}
	switch reflect.TypeOf(value).Kind() {
	case reflect.Func, reflect.Chan, reflect.UnsafePointer:
		return true
	}
	return false
}

// toOrderedTree reads any supported carrier as an ordered tree: raw JSON is
// decoded; plain Go JSON shapes are walked as-is (map keys sorted); other Go
// values are encoded first. ok is false when the value cannot be read as
// JSON at all.
func toOrderedTree(value any) (any, bool) {
	switch typed := value.(type) {
	case json.RawMessage:
		tree, err := decodeOrdered(typed)
		return tree, err == nil
	case []byte:
		tree, err := decodeOrdered(typed)
		return tree, err == nil
	case nil, bool, string, *jsonObject:
		return typed, true
	case []any:
		out := make([]any, len(typed))
		for index, item := range typed {
			converted, ok := toOrderedTree(item)
			if !ok {
				return nil, false
			}
			out[index] = converted
		}
		return out, true
	case map[string]any:
		object := &jsonObject{values: make(map[string]any, len(typed))}
		for key := range typed {
			object.keys = append(object.keys, key)
		}
		sort.Strings(object.keys)
		for _, key := range object.keys {
			converted, ok := toOrderedTree(typed[key])
			if !ok {
				return nil, false
			}
			object.values[key] = converted
		}
		return object, true
	}
	if isNumberValue(value) {
		return value, true
	}
	if isFunctionLike(value) {
		return nil, false
	}
	encoded, err := marshalJSON(value)
	if err != nil {
		return nil, false
	}
	tree, err := decodeOrdered(encoded)
	return tree, err == nil
}

// treeToJSON re-encodes an ordered tree as compact JSON in its key order.
func treeToJSON(value any) []byte {
	var buffer bytes.Buffer
	writeTree(&buffer, value)
	return buffer.Bytes()
}

func writeTree(buffer *bytes.Buffer, value any) {
	switch typed := value.(type) {
	case *jsonObject:
		buffer.WriteByte('{')
		for index, key := range typed.keys {
			if index > 0 {
				buffer.WriteByte(',')
			}
			encoded, _ := marshalJSON(key)
			buffer.Write(encoded)
			buffer.WriteByte(':')
			writeTree(buffer, typed.values[key])
		}
		buffer.WriteByte('}')
	case []any:
		buffer.WriteByte('[')
		for index, item := range typed {
			if index > 0 {
				buffer.WriteByte(',')
			}
			writeTree(buffer, item)
		}
		buffer.WriteByte(']')
	case json.Number:
		buffer.WriteString(string(typed))
	default:
		encoded, err := marshalJSON(typed)
		if err != nil {
			buffer.WriteString("null")
			return
		}
		buffer.Write(encoded)
	}
}

// jsonText is `JSON.stringify` of a scalar or tree, for diagnostics.
func jsonText(value any) string {
	return string(treeToJSON(value))
}
