// Port of DSH packages/experimental/timeline/src/error.ts.

package timeline

import (
	"strings"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// Timeline failure codes.
const (
	CodeInvalidArgument = "TIMELINE_INVALID_ARGUMENT"
	CodePersistence     = "TIMELINE_PERSISTENCE"
	CodePluginConflict  = "TIMELINE_PLUGIN_CONFLICT"
	// CodeToolUnavailable is the code of the todo_write guard denial (delegation.ts).
	CodeToolUnavailable = "TIMELINE_TOOL_UNAVAILABLE"
)

// TimelineError is a Timeline failure with a stable tool-result code.
type TimelineError struct{ *dsherror.HarnessError }

// NewTimelineError builds a TimelineError; code "" is TIMELINE_INVALID_ARGUMENT.
func NewTimelineError(message, code string, cause error) *TimelineError {
	if code == "" {
		code = CodeInvalidArgument
	}
	return &TimelineError{dsherror.Named("TimelineError", message, code, cause)}
}

// parseArgument reads one tool argument and names the field when validation fails.
func parseArgument(schema zType, value any, field string) (any, error) {
	parsed, err := zParse(schema, value)
	if err == nil {
		return parsed, nil
	}
	detail := ""
	if issue, ok := err.(*zIssue); ok {
		parts := []string{field}
		for _, part := range issue.Path {
			parts = append(parts, zPath([]any{part}))
		}
		detail = " " + strings.Join(parts, ".") + ": " + issue.Message
	}
	return nil, NewTimelineError("Invalid Timeline argument."+detail, CodeInvalidArgument, err)
}
