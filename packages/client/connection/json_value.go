// Go-only glue: JSON.stringify-compatible encoding of Go values.

package connection

import (
	"bytes"
	"encoding/json"
)

// MarshalJSValue encodes v the way JSON.stringify writes the same data: no
// HTML escaping and no trailing newline. (encoding/json still escapes U+2028
// and U+2029, which JSON.stringify leaves raw; both parse identically.)
func MarshalJSValue(v any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte{'\n'}), nil
}
