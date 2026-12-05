// Go-only: an ordered JSON object writer. DSH builds wire objects with
// literal key order; the server sees these bytes.

package llmdeepseek

import "bytes"

type objectWriter struct {
	buf   bytes.Buffer
	first bool
	err   error
}

func newObjectWriter() *objectWriter {
	w := &objectWriter{first: true}
	w.buf.WriteByte('{')
	return w
}

// field writes one key with its JSON.stringify-encoded value.
func (w *objectWriter) field(key string, value any) {
	if w.err != nil {
		return
	}
	encoded, err := jsJSON(value)
	if err != nil {
		w.err = err
		return
	}
	w.raw(key, encoded)
}

// raw writes one key with already-encoded JSON.
func (w *objectWriter) raw(key string, encoded []byte) {
	if w.err != nil {
		return
	}
	if !w.first {
		w.buf.WriteByte(',')
	}
	w.first = false
	w.buf.Write(mustJSJSON(key))
	w.buf.WriteByte(':')
	w.buf.Write(encoded)
}

func (w *objectWriter) bytes() ([]byte, error) {
	if w.err != nil {
		return nil, w.err
	}
	w.buf.WriteByte('}')
	return w.buf.Bytes(), nil
}

// toFloat reads a JSON-shaped number.
func toFloat(value any) (float64, bool) {
	switch number := value.(type) {
	case float64:
		return number, true
	case float32:
		return float64(number), true
	case int:
		return float64(number), true
	case int64:
		return float64(number), true
	case int32:
		return float64(number), true
	case uint64:
		return float64(number), true
	}
	return 0, false
}
