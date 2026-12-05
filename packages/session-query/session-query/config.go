// Port of DSH packages/session-query/session-query/src/config.ts: public
// configuration and typed failures for the combined session-query service.

package sessionquery

import (
	"errors"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// SessionQueryReadWindowMax is the default maximum `before`/`after` raw-event window.
const SessionQueryReadWindowMax = 50

// SessionQueryDefaultPersistedInspectConcurrency is the default maximum
// number of concurrent persisted-log reads in one batch read.
const SessionQueryDefaultPersistedInspectConcurrency = 4

// SessionQueryDefaultPreparedSessionCacheSize is the default maximum number
// of cold prepared-Session observations retained for reuse.
const SessionQueryDefaultPreparedSessionCacheSize = 5

// Config is the backend-independent configuration inherited by every
// session-query implementation (nil = default).
type Config struct {
	// ReadWindowMax is the maximum accepted raw read context on either side. Defaults to 50.
	ReadWindowMax *int `json:"readWindowMax,omitempty"`
	// PersistedReadConcurrency is the maximum concurrent persisted-log reads in one batch read. Defaults to 4.
	PersistedReadConcurrency *int `json:"persistedReadConcurrency,omitempty"`
	// PreparedSessionCacheSize is the maximum cold prepared-Session
	// observations retained for reuse, keyed by durable revision. Entries
	// pinned by active observation leases do not count against this bound
	// until released. Defaults to 5.
	PreparedSessionCacheSize *int `json:"preparedSessionCacheSize,omitempty"`
}

// SessionQueryErrorCode is the stable machine-routable failure taxonomy for
// session reads, traces, and search.
type SessionQueryErrorCode = string

// Session query error codes.
const (
	CodeAborted           SessionQueryErrorCode = "SESSION_QUERY_ABORTED"
	CodeCorruptSession    SessionQueryErrorCode = "SESSION_QUERY_CORRUPT_SESSION"
	CodeEventNotFound     SessionQueryErrorCode = "SESSION_QUERY_EVENT_NOT_FOUND"
	CodeIndexFailed       SessionQueryErrorCode = "SESSION_QUERY_INDEX_FAILED"
	CodeInvalidConfig     SessionQueryErrorCode = "SESSION_QUERY_INVALID_CONFIG"
	CodeInvalidCursor     SessionQueryErrorCode = "SESSION_QUERY_INVALID_CURSOR"
	CodeInvalidFilter     SessionQueryErrorCode = "SESSION_QUERY_INVALID_FILTER"
	CodeInvalidLimit      SessionQueryErrorCode = "SESSION_QUERY_INVALID_LIMIT"
	CodeInvalidQuery      SessionQueryErrorCode = "SESSION_QUERY_INVALID_QUERY"
	CodeInvalidLineage    SessionQueryErrorCode = "SESSION_QUERY_INVALID_LINEAGE"
	CodeInvalidSurface    SessionQueryErrorCode = "SESSION_QUERY_INVALID_SURFACE"
	CodeInvalidWindow     SessionQueryErrorCode = "SESSION_QUERY_INVALID_WINDOW"
	CodePersistenceFailed SessionQueryErrorCode = "SESSION_QUERY_PERSISTENCE_FAILED"
	CodeSearchDisabled    SessionQueryErrorCode = "SESSION_QUERY_SEARCH_DISABLED"
	CodeSessionNotFound   SessionQueryErrorCode = "SESSION_QUERY_SESSION_NOT_FOUND"
	CodeStaleCursor       SessionQueryErrorCode = "SESSION_QUERY_STALE_CURSOR"
	CodeSourceConflict    SessionQueryErrorCode = "SESSION_QUERY_SOURCE_CONFLICT"
)

// SessionQueryError is a typed session-query failure whose Code is one
// closed taxonomy member.
type SessionQueryError struct{ *dsherror.HarnessError }

// NewSessionQueryError builds a SessionQueryError (cause may be nil).
func NewSessionQueryError(message string, code SessionQueryErrorCode, cause error) *SessionQueryError {
	return &SessionQueryError{dsherror.Named("SessionQueryError", message, code, cause)}
}

// QueryErrorCode returns the code of the first SessionQueryError in err's
// chain, or "".
func QueryErrorCode(err error) SessionQueryErrorCode {
	var queryError *SessionQueryError
	if errors.As(err, &queryError) {
		return queryError.Code
	}
	return ""
}
