// Go-only: error helpers shared by the store (DSH HarnessError codes,
// AggregateError, SQLite result-code classification).

package sessionpersistencesqlite

import (
	"errors"

	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// SQLite primary result codes; extended result codes retain the low byte.
const (
	sqliteBusy    = 5
	sqliteCorrupt = 11
	sqliteNotADB  = 26
)

func isBusy(err error) bool { return sqliteCode(err) == sqliteBusy }

func isUnreadable(err error) bool {
	code := sqliteCode(err)
	return code == sqliteCorrupt || code == sqliteNotADB
}

// harness builds DSH `new HarnessError(message, code, { cause })`.
func harness(message, code string, cause error) error { return dsherror.New(message, code, cause) }

// HarnessCode returns the HarnessError code in err's chain, or "".
func HarnessCode(err error) string {
	var h *dsherror.HarnessError
	if errors.As(err, &h) {
		return h.Code
	}
	return ""
}

func isHarness(err error) bool {
	var h *dsherror.HarnessError
	return errors.As(err, &h)
}

// AggregateError mirrors JS AggregateError.
type AggregateError struct {
	Message string
	Errors  []error
}

func (e *AggregateError) Error() string { return e.Message }

// Name is the JS error name.
func (*AggregateError) Name() string { return "AggregateError" }

// Unwrap exposes every aggregated error.
func (e *AggregateError) Unwrap() []error { return e.Errors }

func aggregate(message string, errs ...error) error {
	return &AggregateError{Message: message, Errors: errs}
}

func corruption(context string, cause error) error {
	return &sessionpersistence.SessionPersistenceCorruptionError{Message: context, Cause: cause}
}

// unknownOutcome is the provider-wide refusal after a transaction whose
// commit state cannot be known.
func unknownOutcome(cause error) error {
	return harness("SQLite transaction outcome is unknown; Segment storage is unusable until the session persistence plugin restarts", "SESSION_STORAGE_UNKNOWN", cause)
}

func isCorruptionOrUnsupported(err error) bool {
	var c *sessionpersistence.SessionPersistenceCorruptionError
	var u *sessionpersistence.SessionFormatUnsupportedError
	return errors.As(err, &c) || errors.As(err, &u)
}

func isOwned(err error) bool {
	var o *sessionpersistence.SessionAlreadyOwnedError
	return errors.As(err, &o)
}
