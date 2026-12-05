// Go-side structural assertion helper for recorded Session fixtures.
//
// DSH's equivalent work is spread across src/normalize.ts (a 694-line ACP and
// session-log normalizer) and the suite's expected-output comparison. The Go
// port keeps the part other packages' specs actually need — "does this run
// produce the same session structure as the recording?" — and expresses it as
// a diff instead of a vitest snapshot write.

package sessionsnapshot

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	llmreplay "github.com/zeokeel/zeokeel/packages/test-support/llm-replay"
)

// CompareOptions are the volatile values tokenized before comparison.
type CompareOptions struct {
	// SessionID is replaced by `{{sessionId}}` everywhere it appears.
	SessionID string
	// Cwd is replaced by `{{cwd}}` everywhere it appears.
	Cwd string
}

// SessionDifference is one structural difference between two logs.
type SessionDifference struct {
	// Where names the compared unit: "header" or "events[N]".
	Where string
	// Detail explains the difference.
	Detail string
	// Expected and Actual are the compared JSON values (empty when absent).
	Expected string
	Actual   string
}

// CompareSessionLogs compares two Session fixtures structurally after both are
// migrated to the current format: the header's id/cwd/createdAt and every
// event's time are tokenized, event order and payloads are compared exactly.
// A nil, empty result means the logs are structurally identical.
func CompareSessionLogs(expected, actual string, options CompareOptions) ([]SessionDifference, error) {
	expectedHeader, expectedEvents, err := currentSessionRecords(expected)
	if err != nil {
		return nil, fmt.Errorf("expected fixture: %w", err)
	}
	actualHeader, actualEvents, err := currentSessionRecords(actual)
	if err != nil {
		return nil, fmt.Errorf("actual fixture: %w", err)
	}
	differences := make([]SessionDifference, 0)
	normalizeHeader(expectedHeader, options)
	normalizeHeader(actualHeader, options)
	if !reflect.DeepEqual(expectedHeader, actualHeader) {
		differences = append(differences, SessionDifference{
			Where:    "header",
			Detail:   "headers differ after tokenizing id, cwd, and createdAt",
			Expected: mustJSON(expectedHeader),
			Actual:   mustJSON(actualHeader),
		})
	}
	for index := 0; index < len(expectedEvents) || index < len(actualEvents); index++ {
		where := fmt.Sprintf("events[%d]", index)
		if index >= len(expectedEvents) {
			differences = append(differences, SessionDifference{
				Where: where, Detail: "the actual log has an extra event", Actual: mustJSON(actualEvents[index]),
			})
			continue
		}
		if index >= len(actualEvents) {
			differences = append(differences, SessionDifference{
				Where: where, Detail: "the actual log is missing this event", Expected: mustJSON(expectedEvents[index]),
			})
			continue
		}
		normalizeEvent(expectedEvents[index], options)
		normalizeEvent(actualEvents[index], options)
		if reflect.DeepEqual(expectedEvents[index], actualEvents[index]) {
			continue
		}
		if eventType(expectedEvents[index]) != eventType(actualEvents[index]) {
			differences = append(differences, SessionDifference{
				Where:    where,
				Detail:   fmt.Sprintf("event type %q != %q", eventType(expectedEvents[index]), eventType(actualEvents[index])),
				Expected: mustJSON(expectedEvents[index]),
				Actual:   mustJSON(actualEvents[index]),
			})
			continue
		}
		differences = append(differences, SessionDifference{
			Where:    where,
			Detail:   fmt.Sprintf("payload of %q differs", eventType(expectedEvents[index])),
			Expected: mustJSON(expectedEvents[index]),
			Actual:   mustJSON(actualEvents[index]),
		})
	}
	if len(differences) == 0 {
		return nil, nil
	}
	return differences, nil
}

// currentSessionRecords migrates one fixture to current records.
func currentSessionRecords(text string) (map[string]any, []map[string]any, error) {
	prepared, err := llmreplay.PrepareSessionSnapshotFixtureForComparison(text)
	if err != nil {
		return nil, nil, err
	}
	lines := make([]string, 0)
	for _, line := range splitLines(prepared) {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return nil, nil, fmt.Errorf("the fixture is empty")
	}
	var header map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &header); err != nil {
		return nil, nil, err
	}
	events := make([]map[string]any, 0, len(lines)-1)
	for _, line := range lines[1:] {
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			return nil, nil, err
		}
		events = append(events, event)
	}
	return header, events, nil
}

// normalizeHeader tokenizes the volatile header members.
func normalizeHeader(header map[string]any, options CompareOptions) {
	if header == nil {
		return
	}
	if _, ok := header["id"]; ok {
		header["id"] = "{{sessionId}}"
	}
	if options.Cwd != "" {
		tokenizeValue(header, options)
	}
	if _, ok := header["cwd"]; ok {
		header["cwd"] = "{{cwd}}"
	}
	if _, ok := header["createdAt"]; ok {
		header["createdAt"] = "{{createdAt}}"
	}
}

// normalizeEvent tokenizes the volatile event members.
func normalizeEvent(event map[string]any, options CompareOptions) {
	if event == nil {
		return
	}
	if _, ok := event["time"]; ok {
		event["time"] = "{{eventTime}}"
	}
	if options.Cwd != "" {
		tokenizeValue(event, options)
	}
	if options.SessionID != "" {
		tokenizeValue(event, options)
	}
}

// tokenizeValue replaces the session id and cwd inside every string leaf.
func tokenizeValue(value any, options CompareOptions) {
	switch typed := value.(type) {
	case string:
		_ = typed
	case map[string]any:
		for key, item := range typed {
			if text, ok := item.(string); ok {
				if options.SessionID != "" {
					text = strings.ReplaceAll(text, options.SessionID, "{{sessionId}}")
				}
				if options.Cwd != "" {
					text = strings.ReplaceAll(text, options.Cwd, "{{cwd}}")
				}
				typed[key] = text
				continue
			}
			tokenizeValue(item, options)
		}
	case []any:
		for index, item := range typed {
			if text, ok := item.(string); ok {
				if options.SessionID != "" {
					text = strings.ReplaceAll(text, options.SessionID, "{{sessionId}}")
				}
				if options.Cwd != "" {
					text = strings.ReplaceAll(text, options.Cwd, "{{cwd}}")
				}
				typed[index] = text
				continue
			}
			tokenizeValue(item, options)
		}
	}
}

// eventType reads one record's type.
func eventType(record map[string]any) string {
	text, _ := record["type"].(string)
	return text
}

// mustJSON renders a value deterministically for diagnostics.
func mustJSON(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%v", value)
	}
	return string(encoded)
}
