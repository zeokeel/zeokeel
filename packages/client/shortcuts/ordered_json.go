// Go-only: JSON values with JavaScript object key order, standing in for the
// insertion-ordered objects DSH reads with JSON.parse and writes with
// JSON.stringify (the preference file is a disk format; PORTING §6).

package shortcuts

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
)

// jsField is one own property of a parsed JSON object.
type jsField struct {
	key   string
	value any
}

// jsObject is a parsed JSON object in JSON.parse key order (a duplicate key
// keeps its first position and its last value).
type jsObject []jsField

func (o jsObject) get(key string) (any, bool) {
	for _, field := range o {
		if field.key == key {
			return field.value, true
		}
	}
	return nil, false
}

// record views a JSON-shaped object value (parsed jsObject, or a decoded
// map[string]any whose keys are taken in sorted order) as ordered fields.
func record(value any) (jsObject, bool) {
	switch x := value.(type) {
	case jsObject:
		return x, true
	case map[string]any:
		keys := make([]string, 0, len(x))
		for key := range x {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out := make(jsObject, len(keys))
		for i, key := range keys {
			out[i] = jsField{key, x[key]}
		}
		return out, true
	}
	return nil, false
}

// parseOrderedJSON is JSON.parse with ordered objects; numbers are float64.
func parseOrderedJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	value, err := readOrdered(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected data after JSON value")
	}
	return value, nil
}

func readOrdered(dec *json.Decoder) (any, error) {
	token, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := token.(type) {
	case json.Delim:
		switch t {
		case '{':
			out := jsObject{}
			for dec.More() {
				keyToken, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, _ := keyToken.(string)
				value, err := readOrdered(dec)
				if err != nil {
					return nil, err
				}
				replaced := false
				for i := range out {
					if out[i].key == key {
						out[i].value, replaced = value, true
						break
					}
				}
				if !replaced {
					out = append(out, jsField{key, value})
				}
			}
			_, err := dec.Token()
			return out, err
		case '[':
			out := []any{}
			for dec.More() {
				value, err := readOrdered(dec)
				if err != nil {
					return nil, err
				}
				out = append(out, value)
			}
			_, err := dec.Token()
			return out, err
		}
		return nil, fmt.Errorf("unexpected delimiter %v", t)
	default:
		return t, nil
	}
}

// stringifyIndented is `JSON.stringify(value, null, 2)` for the encoding/json
// shapes used here (struct field order and ordered MarshalJSON objects).
func stringifyIndented(value any) (string, error) {
	var compact bytes.Buffer
	enc := json.NewEncoder(&compact)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return "", err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, bytes.TrimRight(compact.Bytes(), "\n"), "", "  "); err != nil {
		return "", err
	}
	return out.String(), nil
}
