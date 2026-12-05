// Go-only glue (no DSH counterpart): JSON values with JavaScript object key
// order. DSH validates `JSON.parse` output, whose objects iterate in own-key
// order (array-index keys ascending, then insertion order); encoding/json's
// map[string]any loses that order, which reaches the validated records and
// the first-error JSON path.

package pluginmarketindex

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
)

// JSONObject is a parsed JSON object in JavaScript own-key order. Values are
// nil (null), bool, float64, string, []any, or *JSONObject.
type JSONObject struct {
	keys   []string
	values map[string]any
}

// NewJSONObject builds an object from key/value pairs; a repeated key keeps
// its first position and its last value.
func NewJSONObject(pairs ...any) *JSONObject {
	object := &JSONObject{values: map[string]any{}}
	for i := 0; i+1 < len(pairs); i += 2 {
		object.Set(pairs[i].(string), pairs[i+1])
	}
	return object
}

// Set defines one member.
func (o *JSONObject) Set(key string, value any) {
	if o.values == nil {
		o.values = map[string]any{}
	}
	if _, ok := o.values[key]; !ok {
		o.keys = insertKey(o.keys, key)
	}
	o.values[key] = value
}

// Get returns one member (Object.hasOwn + index).
func (o *JSONObject) Get(key string) (any, bool) {
	value, ok := o.values[key]
	return value, ok
}

// Keys returns the own keys in order.
func (o *JSONObject) Keys() []string { return append([]string(nil), o.keys...) }

// arrayIndex reports whether key is a canonical array index (0 ≤ n < 2³²−1).
func arrayIndex(key string) (uint64, bool) {
	if key == "" || (len(key) > 1 && key[0] == '0') {
		return 0, false
	}
	n, err := strconv.ParseUint(key, 10, 64)
	if err != nil || n >= 1<<32-1 {
		return 0, false
	}
	return n, true
}

// insertKey appends a new key in JavaScript own-key order.
func insertKey(keys []string, key string) []string {
	index, ok := arrayIndex(key)
	if !ok {
		return append(keys, key)
	}
	at := 0
	for at < len(keys) {
		other, isIndex := arrayIndex(keys[at])
		if !isIndex || other > index {
			break
		}
		at++
	}
	return slices.Insert(keys, at, key)
}

// DecodeJSON is JSON.parse: objects decode to *JSONObject in JavaScript key
// order, numbers to float64.
func DecodeJSON(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	value, err := decodeValue(decoder)
	if err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after the JSON value")
	}
	return value, nil
}

func decodeValue(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch t := token.(type) {
	case json.Delim:
		switch t {
		case '{':
			object := &JSONObject{values: map[string]any{}}
			for decoder.More() {
				keyToken, err := decoder.Token()
				if err != nil {
					return nil, err
				}
				value, err := decodeValue(decoder)
				if err != nil {
					return nil, err
				}
				object.Set(keyToken.(string), value)
			}
			if _, err := decoder.Token(); err != nil {
				return nil, err
			}
			return object, nil
		case '[':
			list := []any{}
			for decoder.More() {
				value, err := decodeValue(decoder)
				if err != nil {
					return nil, err
				}
				list = append(list, value)
			}
			if _, err := decoder.Token(); err != nil {
				return nil, err
			}
			return list, nil
		}
		return nil, errors.New("unexpected delimiter")
	case json.Number:
		return strconv.ParseFloat(t.String(), 64)
	default:
		return t, nil
	}
}

// entriesOf is Object.entries of a JSON object value: *JSONObject in its own
// order, or a map[string]any (from encoding/json) with array-index keys first
// and the rest sorted, since a Go map has no insertion order.
func entriesOf(value any) ([]string, map[string]any, bool) {
	switch object := value.(type) {
	case *JSONObject:
		if object == nil {
			return nil, nil, false
		}
		return object.keys, object.values, true
	case map[string]any:
		if object == nil {
			return nil, nil, false
		}
		sorted := make([]string, 0, len(object))
		for key := range object {
			sorted = append(sorted, key)
		}
		slices.Sort(sorted)
		var keys []string
		for _, key := range sorted {
			keys = insertKey(keys, key)
		}
		return keys, object, true
	}
	return nil, nil, false
}
