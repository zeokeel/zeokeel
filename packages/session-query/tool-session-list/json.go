// Go-only helper: JSON.stringify for the rendered rows.

package toolsessionlist

import (
	"bytes"
	"encoding/json"
)

// stringify is `JSON.stringify(value)` (no HTML escaping, no trailing newline).
func stringify(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "null"
	}
	return string(bytes.TrimSuffix(buffer.Bytes(), []byte("\n")))
}
