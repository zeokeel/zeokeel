// Go-only: JSON helpers for the JavaScript value semantics the DSH source
// relies on (insertion-ordered objects, JSON.stringify without HTML
// escaping).

package cuamcp

import (
	"bytes"
	"encoding/json"
	"errors"
)

// marshalNoEscape is json.Marshal without HTML escaping (JSON.stringify).
func marshalNoEscape(value any) ([]byte, error) {
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(encoded.Bytes(), []byte("\n")), nil
}

// orderedObject is a JSON object with its keys in insertion order and its
// values verbatim.
type orderedObject struct {
	keys   []string
	values map[string]json.RawMessage
}

func newOrderedObject() *orderedObject {
	return &orderedObject{values: map[string]json.RawMessage{}}
}

// parseOrderedObject decodes raw as an object; ok is false for any other
// JSON value.
func parseOrderedObject(raw json.RawMessage) (*orderedObject, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	token, err := decoder.Token()
	if err != nil {
		return nil, false
	}
	if delim, isDelim := token.(json.Delim); !isDelim || delim != '{' {
		return nil, false
	}
	object := newOrderedObject()
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return nil, false
		}
		key, _ := keyToken.(string)
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, false
		}
		object.set(key, value)
	}
	return object, true
}

func (o *orderedObject) set(key string, value json.RawMessage) {
	if _, exists := o.values[key]; !exists {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
}

func (o *orderedObject) has(key string) bool {
	_, ok := o.values[key]
	return ok
}

func (o *orderedObject) get(key string) (json.RawMessage, bool) {
	value, ok := o.values[key]
	return value, ok
}

// MarshalJSON writes the keys in insertion order.
func (o *orderedObject) MarshalJSON() ([]byte, error) {
	if o == nil {
		return nil, errors.New("nil object")
	}
	var out bytes.Buffer
	out.WriteByte('{')
	for i, key := range o.keys {
		if i > 0 {
			out.WriteByte(',')
		}
		encodedKey, err := marshalNoEscape(key)
		if err != nil {
			return nil, err
		}
		out.Write(encodedKey)
		out.WriteByte(':')
		var compact bytes.Buffer
		if err := json.Compact(&compact, o.values[key]); err != nil {
			return nil, err
		}
		out.Write(compact.Bytes())
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// jsonTypeName names a JSON value's type the way zod's issue messages do.
func jsonTypeName(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "undefined"
	}
	switch trimmed[0] {
	case '{':
		return "object"
	case '[':
		return "array"
	case '"':
		return "string"
	case 't', 'f':
		return "boolean"
	case 'n':
		return "null"
	default:
		return "number"
	}
}
