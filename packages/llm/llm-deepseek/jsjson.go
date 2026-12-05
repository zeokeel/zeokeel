// Go-only: `JSON.stringify`-compatible encoding. DSH sends and persists bytes
// produced by JSON.stringify, which neither HTML-escapes nor escapes U+2028 /
// U+2029; encoding/json does both.

package llmdeepseek

import (
	"bytes"
	"encoding/json"
)

// jsJSON encodes value like JSON.stringify (compact).
func jsJSON(value any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return unescapeLineSeparators(bytes.TrimSuffix(buf.Bytes(), []byte("\n"))), nil
}

// jsJSONIndent encodes value like JSON.stringify(value, undefined, indent).
func jsJSONIndent(value any, indent string) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", indent)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return unescapeLineSeparators(bytes.TrimSuffix(buf.Bytes(), []byte("\n"))), nil
}

func mustJSJSON(value any) []byte {
	encoded, err := jsJSON(value)
	if err != nil {
		panic(err)
	}
	return encoded
}

// unescapeLineSeparators turns encoding/json's ` ` / ` ` escapes
// back into the literal characters, leaving escaped backslashes alone.
func unescapeLineSeparators(data []byte) []byte {
	if !bytes.Contains(data, []byte(`\u202`)) {
		return data
	}
	out := make([]byte, 0, len(data))
	for i := 0; i < len(data); i++ {
		if data[i] == '\\' && i+1 < len(data) {
			if data[i+1] == 'u' && i+5 < len(data) && string(data[i+2:i+5]) == "202" && (data[i+5] == '8' || data[i+5] == '9') {
				if data[i+5] == '8' {
					out = append(out, " "...)
				} else {
					out = append(out, " "...)
				}
				i += 5
				continue
			}
			out = append(out, data[i], data[i+1])
			i++
			continue
		}
		out = append(out, data[i])
	}
	return out
}
