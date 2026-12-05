// Port of DSH packages/experimental/tool-session-query/src/service-boundary.ts.
//
// Session-query service error containment and model-safe translation.

package toolsessionquery

import (
	"context"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// Tool-owned failure codes.
const (
	codeToolFailed       = "SESSION_QUERY_TOOL_FAILED"
	codeToolUnauthorized = "SESSION_QUERY_TOOL_UNAUTHORIZED"
	codeToolMissingAgent = "SESSION_QUERY_TOOL_MISSING_AGENT"
)

// modelSafeServiceFailure is one fixed model-facing replacement.
type modelSafeServiceFailure struct {
	code    string
	message string
}

const unprintableServiceError = "[unprintable session query failure]"

// safeSessionQueryFailures maps every SessionQueryErrorCode to its fixed
// model-safe replacement (DSH `SAFE_SESSION_QUERY_FAILURES`).
var safeSessionQueryFailures = map[sq.SessionQueryErrorCode]modelSafeServiceFailure{
	sq.CodeAborted:           {"SESSION_QUERY_ABORTED", "session query was cancelled"},
	sq.CodeCorruptSession:    {"SESSION_QUERY_CORRUPT_SESSION", "session event history is corrupt"},
	sq.CodeEventNotFound:     {"SESSION_QUERY_EVENT_NOT_FOUND", "session event was not found"},
	sq.CodeIndexFailed:       {"SESSION_QUERY_INDEX_FAILED", "session search index is unavailable"},
	sq.CodeInvalidConfig:     {codeToolFailed, "session query operation failed"},
	sq.CodeInvalidCursor:     {"SESSION_QUERY_INVALID_CURSOR", "session search continuation is invalid"},
	sq.CodeInvalidFilter:     {"SESSION_QUERY_INVALID_FILTER", "session query filters were rejected"},
	sq.CodeInvalidLimit:      {"SESSION_QUERY_INVALID_LIMIT", "session query result limit was rejected"},
	sq.CodeInvalidQuery:      {"SESSION_QUERY_INVALID_QUERY", "session query was rejected"},
	sq.CodeInvalidLineage:    {"SESSION_QUERY_INVALID_LINEAGE", "session lineage is invalid"},
	sq.CodeInvalidSurface:    {"SESSION_QUERY_INVALID_SURFACE", "session event history is invalid"},
	sq.CodeInvalidWindow:     {"SESSION_QUERY_INVALID_WINDOW", "session event window is invalid"},
	sq.CodePersistenceFailed: {"SESSION_QUERY_PERSISTENCE_FAILED", "session history storage is unavailable"},
	sq.CodeSearchDisabled:    {"SESSION_QUERY_SEARCH_DISABLED", "session search is disabled in this deployment"},
	sq.CodeSessionNotFound:   {"SESSION_QUERY_SESSION_NOT_FOUND", "session was not found"},
	sq.CodeStaleCursor:       {"SESSION_QUERY_STALE_CURSOR", "session history changed while paging; retry the complete search call"},
	sq.CodeSourceConflict:    {codeToolFailed, "session query operation failed"},
}

// unauthorizedTarget is the fixed workspace-boundary refusal.
func unauthorizedTarget() error {
	return dsherror.New("session target is outside the caller workspace", codeToolUnauthorized, nil)
}

// throwIfAborted is `signal.throwIfAborted()`: the signal's reason once it is
// aborted.
func throwIfAborted(signal context.Context) error {
	if signal != nil && signal.Err() != nil {
		return context.Cause(signal)
	}
	return nil
}

// call invokes one service operation behind the model-safe boundary: caller
// cancellation wins over any outcome, and every other failure is sanitized.
func call[V any](ctx cordis.Context, signal context.Context, operation string, invoke func() (V, error)) (V, error) {
	var zero V
	if err := throwIfAborted(signal); err != nil {
		return zero, err
	}
	value, err := invoke()
	if aborted := throwIfAborted(signal); aborted != nil {
		return zero, aborted
	}
	if err != nil {
		return zero, sanitizeError(ctx, operation, err)
	}
	return value, nil
}

// sanitizeError logs the full diagnostic and returns its fixed model-safe
// replacement; any failure while inspecting the error yields the generic one.
func sanitizeError(ctx cordis.Context, operation string, failure error) (result error) {
	generic := genericFailure()
	diagnostic := fullError(failure)
	defer func() {
		if recover() != nil {
			result = generic
		}
	}()
	ctx.Logger().Warn("tool-session-query: "+operation+" failed: "+diagnostic, nil)
	if typed, ok := failure.(*sq.SessionQueryError); ok && typed != nil {
		if safe, known := safeSessionQueryFailures[typed.ErrorCode()]; known && safe.code != codeToolFailed {
			return sq.NewSessionQueryError(safe.message, safe.code, nil)
		}
	}
	if coded, ok := failure.(dsherror.Coded); ok && coded.ErrorCode() == codeToolUnauthorized {
		return unauthorizedTarget()
	}
	return generic
}

// genericFailure is the fixed fallback failure.
func genericFailure() error {
	return dsherror.New("session query operation failed", codeToolFailed, nil)
}

// fullError renders the complete diagnostic, or the unprintable marker when
// rendering itself fails.
func fullError(failure error) (text string) {
	defer func() {
		if recover() != nil {
			text = unprintableServiceError
		}
	}()
	return renderFullError(failure)
}

// renderOne is one error's `stack ?? String(error)` line: its class name and
// message.
func renderOne(failure error) string {
	name := "Error"
	if named, ok := failure.(interface{ ErrorName() string }); ok && named.ErrorName() != "" {
		name = named.ErrorName()
	}
	return name + ": " + failure.Error()
}

// renderFullError renders an error and its cause chain.
func renderFullError(failure error) string {
	if failure == nil {
		return "undefined"
	}
	diagnostics := []string{}
	seen := []error{}
	current := failure
	for current != nil && !containsError(seen, current) {
		seen = append(seen, current)
		diagnostics = append(diagnostics, renderOne(current))
		current = unwrapOne(current)
	}
	if current != nil {
		diagnostics = append(diagnostics, "[circular error cause]")
	}
	return strings.Join(diagnostics, "\nCaused by: ")
}

// unwrapOne is the direct cause (DSH `error.cause`). A HarnessError-based
// package error unwraps to its embedded HarnessError first, which is the same
// error object in DSH, so that hop is skipped.
func unwrapOne(failure error) error {
	next := unwrapDirect(failure)
	if harness, ok := next.(*dsherror.HarnessError); ok && harness != nil && harness.Message == failure.Error() {
		if _, embeds := failure.(*dsherror.HarnessError); !embeds {
			return harness.Cause
		}
	}
	return next
}

func unwrapDirect(failure error) error {
	if wrapper, ok := failure.(interface{ Unwrap() error }); ok {
		return wrapper.Unwrap()
	}
	return nil
}

// containsError reports identity membership (uncomparable errors are never
// equal).
func containsError(seen []error, target error) bool {
	for _, candidate := range seen {
		if sameError(candidate, target) {
			return true
		}
	}
	return false
}

func sameError(a, b error) (same bool) {
	defer func() {
		if recover() != nil {
			same = false
		}
	}()
	return a == b
}

// errorCode reads a returned failure's code ("" when it has none).
func errorCode(failure error) string {
	if coded, ok := failure.(dsherror.Coded); ok {
		return coded.ErrorCode()
	}
	return ""
}
