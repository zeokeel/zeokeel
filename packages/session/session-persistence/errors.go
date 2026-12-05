// Port of DSH packages/session/session-persistence/src/errors.ts.
//
// Stable failures exposed by the session-persistence service and its handles,
// including the format refusals shared by every backend: a stored log this
// build cannot faithfully interpret is refused, never misread, and the refusal
// points at the raw artifact when the backend keeps one per session.

package sessionpersistence

import (
	"errors"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

// SessionPersistenceNotFoundError: the requested Session identity has no
// durable log visible to this caller.
type SessionPersistenceNotFoundError struct{ SessionID session.SessionID }

func (e *SessionPersistenceNotFoundError) Error() string {
	return fmt.Sprintf(`session "%s" not found`, string(e.SessionID))
}

// Name is the DSH error class name.
func (e *SessionPersistenceNotFoundError) Name() string { return "SessionPersistenceNotFoundError" }

// SessionAlreadyExistsError: create targeted a Session identity that already
// exists in this backend.
type SessionAlreadyExistsError struct{ SessionID session.SessionID }

func (e *SessionAlreadyExistsError) Error() string {
	return fmt.Sprintf(`session "%s" already exists`, string(e.SessionID))
}

// Name is the DSH error class name.
func (e *SessionAlreadyExistsError) Name() string { return "SessionAlreadyExistsError" }

// SessionAlreadyOwnedError: a write open found the session already bound to an
// active write handle.
type SessionAlreadyOwnedError struct{ SessionID session.SessionID }

func (e *SessionAlreadyOwnedError) Error() string {
	return fmt.Sprintf(`session "%s" is already owned by an active write handle`, string(e.SessionID))
}

// Name is the DSH error class name.
func (e *SessionAlreadyOwnedError) Name() string { return "SessionAlreadyOwnedError" }

// SessionReadOnlyError: a mutation (append/flush) was called on a read handle.
type SessionReadOnlyError struct {
	SessionID session.SessionID
	Operation string
}

func (e *SessionReadOnlyError) Error() string {
	return fmt.Sprintf(`session "%s": %s is not available on a read handle`, string(e.SessionID), e.Operation)
}

// Name is the DSH error class name.
func (e *SessionReadOnlyError) Name() string { return "SessionReadOnlyError" }

// SessionOwnershipLostError: a write handle's ownership is permanently gone.
// The handle never re-acquires ownership — close it and reopen for write.
type SessionOwnershipLostError struct{ SessionID session.SessionID }

func (e *SessionOwnershipLostError) Error() string {
	return fmt.Sprintf(`session "%s": write ownership was lost; close this handle and reopen`, string(e.SessionID))
}

// Name is the DSH error class name.
func (e *SessionOwnershipLostError) Name() string { return "SessionOwnershipLostError" }

// SessionHandleClosedError: an operation was called on a handle after close.
type SessionHandleClosedError struct {
	SessionID session.SessionID
	Operation string
}

func (e *SessionHandleClosedError) Error() string {
	return fmt.Sprintf(`session "%s": %s on a closed handle`, string(e.SessionID), e.Operation)
}

// Name is the DSH error class name.
func (e *SessionHandleClosedError) Name() string { return "SessionHandleClosedError" }

// SessionLocation is a backend-resolved, per-Session local artifact path used
// by observational snapshots and refusal diagnostics. It does not authorize
// reads.
type SessionLocation struct {
	// Kind is the backend-specific artifact kind, for example `jsonl`.
	Kind string `json:"kind"`
	// Path is the absolute path to this session's backend-owned artifact.
	Path string `json:"path"`
}

// SessionPersistenceCorruptionError: durable session contents failed
// validation after a successful backend read.
type SessionPersistenceCorruptionError struct {
	Message string
	Cause   error
}

func (e *SessionPersistenceCorruptionError) Error() string { return e.Message }

// Unwrap returns the original validation failure.
func (e *SessionPersistenceCorruptionError) Unwrap() error { return e.Cause }

// Name is the DSH error class name.
func (e *SessionPersistenceCorruptionError) Name() string { return "SessionPersistenceCorruptionError" }

// SessionFormatUnsupportedError: the stored log is intact but this runtime
// cannot faithfully interpret it (unsupported format version, or an event type
// unknown to this build). Location is nil without a per-session artifact.
type SessionFormatUnsupportedError struct {
	Message  string
	Location *SessionLocation
}

func (e *SessionFormatUnsupportedError) Error() string { return e.Message }

// Name is the DSH error class name.
func (e *SessionFormatUnsupportedError) Name() string { return "SessionFormatUnsupportedError" }

// SessionFormatVersionRefusal returns the direction-aware refusal text for a
// stored session whose format version this build does not read, without a
// raw-log path suffix.
func SessionFormatVersionRefusal(id string, version int) string {
	if version > session.SessionFormatVersion {
		return fmt.Sprintf(`session "%s" uses log format v%d, but this harness reads only v%d: the log was written by a newer harness — upgrade the harness to open it`, id, version, session.SessionFormatVersion)
	}
	return fmt.Sprintf(`session "%s" uses log format v%d, older than the supported v%d, and this build ships no upgrade path for it`, id, version, session.SessionFormatVersion)
}

// IsSessionFormatUnsupported reports whether err (or a wrapped cause) is a
// SessionFormatUnsupportedError.
func IsSessionFormatUnsupported(err error) bool {
	var target *SessionFormatUnsupportedError
	return errors.As(err, &target)
}
