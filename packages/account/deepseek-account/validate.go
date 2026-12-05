// Go-only helpers standing in for the zod schemas of protocol.ts, details.ts
// and notifications.ts: strict reads of untrusted JSON values and the issue
// projection (`{path, code}`) the diagnostics report.

package deepseekaccount

import (
	"bytes"
	"encoding/json"
	"math"
	"regexp"
	"time"
)

// issue is one zod issue as the diagnostics project it.
type issue struct {
	Path []any  `json:"path"`
	Code string `json:"code"`
}

func present(raw json.RawMessage) bool { return len(bytes.TrimSpace(raw)) > 0 }

func isNull(raw json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }

// absentOrUndefined is a key zod `.optional()` admits: missing.
func absent(raw json.RawMessage) bool { return !present(raw) }

func object(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return nil, false
	}
	return fields, true
}

func array(raw json.RawMessage) ([]json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, false
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, false
	}
	return items, true
}

func str(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", false
	}
	return value, true
}

func boolean(raw json.RawMessage) (bool, bool) {
	switch string(bytes.TrimSpace(raw)) {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	return false, false
}

func number(raw json.RawMessage) (float64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || !(trimmed[0] == '-' || (trimmed[0] >= '0' && trimmed[0] <= '9')) {
		return 0, false
	}
	var value float64
	if err := json.Unmarshal(trimmed, &value); err != nil || math.IsInf(value, 0) {
		return 0, false
	}
	return value, true
}

// integer is `z.number().int()`: a safe integer.
func integer(raw json.RawMessage) (int64, bool) {
	value, ok := number(raw)
	if !ok || value != math.Trunc(value) || math.Abs(value) > 9007199254740991 {
		return 0, false
	}
	return int64(value), true
}

// nullableString is `z.string().nullable()` (required key): (value, isNull, ok).
func nullableString(raw json.RawMessage) (*string, bool) {
	if isNull(raw) {
		return nil, true
	}
	value, ok := str(raw)
	if !ok {
		return nil, false
	}
	return &value, true
}

// nullishString is `z.string().nullish()`: absent, null, or a string.
func nullishString(raw json.RawMessage) (*string, bool) {
	if absent(raw) || isNull(raw) {
		return nil, true
	}
	value, ok := str(raw)
	if !ok {
		return nil, false
	}
	return &value, true
}

// optionalString is `z.string().optional()`: absent or a string.
func optionalString(raw json.RawMessage) (string, bool) {
	if absent(raw) {
		return "", true
	}
	return str(raw)
}

func typeIssue(path ...any) issue { return issue{Path: append([]any{}, path...), Code: "invalid_type"} }

// uuidPattern is zod v4 `z.uuid()`.
var uuidPattern = regexp.MustCompile(`^([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}|00000000-0000-0000-0000-000000000000|ffffffff-ffff-ffff-ffff-ffffffffffff)$`)

// isURL is zod v4 `z.url()`: a value `new URL()` accepts.
func isURL(value string) bool {
	_, err := parseURL(value)
	return err == nil
}

// isoDatetimeOffset is zod v4 `z.iso.datetime({ offset: true })`.
var isoDatetimeOffset = regexp.MustCompile(`^(?:(?:\d\d[2468][048]|\d\d[13579][26]|\d\d0[48]|[02468][048]00|[13579][26]00)-02-29|\d{4}-(?:(?:0[13578]|1[02])-(?:0[1-9]|[12]\d|3[01])|(?:0[469]|11)-(?:0[1-9]|[12]\d|30)|(?:02)-(?:0[1-9]|1\d|2[0-8])))T(?:(?:[01]\d|2[0-3]):[0-5]\d(?::[0-5]\d(?:\.\d+)?)?(?:Z|([+-](?:[01]\d|2[0-3]):[0-5]\d)))$`)

// msDuration converts a millisecond count to a duration.
func msDuration(ms float64) time.Duration { return time.Duration(ms * float64(time.Millisecond)) }
