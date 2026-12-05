// Port of DSH packages/context/session-reference/src/serialization.ts.
//
// Tag-safe JSON serialization for the model-visible reference envelope.

package sessionreference

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

// StringifyTagSafeJSON serializes JSON while preventing source data from
// spelling an XML-like opening tag: the serialized text has every literal `<`
// rewritten to `\u003c`, so its parse result is unchanged.
func StringifyTagSafeJSON(value any) (string, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	// DSH's JSON.stringify leaves `>` and `&` alone; only `<` is rewritten.
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "", errors.New("session-reference data is not JSON-serializable")
	}
	return strings.ReplaceAll(strings.TrimSuffix(buffer.String(), "\n"), "<", `\u003c`), nil
}
