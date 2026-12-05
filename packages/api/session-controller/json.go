// Go-only helpers for the JS value formatting this package's wire types need.
// DSH writes JSON with `JSON.stringify`, which never escapes `<`, `>` or `&`;
// encoding/json escapes them by default, so every hand-built object member
// goes through a non-escaping encoder (the same choice
// packages/client/connection makes for Remote results).

package sessioncontroller

import (
	"bytes"
	"encoding/json"
	"sort"

	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// marshalJSValue encodes v the way `JSON.stringify` would, without HTML
// escaping.
func marshalJSValue(v any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte{'\n'}), nil
}

// marshalJSText encodes one JSON object key.
func marshalJSText(key string) ([]byte, error) { return marshalJSValue(key) }

// sortProjectionKeys orders keys by name; only used for values no
// registration order names.
func sortProjectionKeys(keys []sp.ProjectionKey) {
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
}

// orderedObjectWriter builds one JSON object with members in call order (the
// `JSON.stringify` order DSH's object literals produce).
type orderedObjectWriter struct {
	buffer bytes.Buffer
	count  int
}

// newObjectWriter starts an empty object.
func newObjectWriter() *orderedObjectWriter {
	w := &orderedObjectWriter{}
	w.buffer.WriteByte('{')
	return w
}

// field appends one member encoded as a JS value.
func (w *orderedObjectWriter) field(key string, value any) {
	encoded, err := marshalJSValue(value)
	if err != nil {
		encoded = []byte("null")
	}
	w.raw(key, encoded)
}

// raw appends one member from already-encoded JSON.
func (w *orderedObjectWriter) raw(key string, value []byte) {
	if w.count > 0 {
		w.buffer.WriteByte(',')
	}
	w.count++
	encodedKey, err := marshalJSText(key)
	if err != nil {
		encodedKey = []byte(`""`)
	}
	w.buffer.Write(encodedKey)
	w.buffer.WriteByte(':')
	w.buffer.Write(value)
}

// bytes closes the object and returns its encoding.
func (w *orderedObjectWriter) bytes() ([]byte, error) {
	w.buffer.WriteByte('}')
	return w.buffer.Bytes(), nil
}
