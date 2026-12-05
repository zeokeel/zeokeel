// Port of DSH packages/storage/storage-domain/src/error.ts.
//
// Error vocabulary of the domain data form. Backend failures
// (`backend-not-found`, `version-mismatch`, …) pass through as
// *storage.StorageError — the domain layer does not rewrap them.

package storagedomain

import "errors"

// DomainErrorCode is the discriminant carried by every DomainError.
type DomainErrorCode string

// Domain error codes.
const (
	CodeAlreadyOpen      DomainErrorCode = "already-open"
	CodeFacetUnsupported DomainErrorCode = "facet-unsupported"
	CodeInvalidRecord    DomainErrorCode = "invalid-record"
	CodeMissingKey       DomainErrorCode = "missing-key"
	CodeClosed           DomainErrorCode = "closed"
)

// InvalidRecordDetail is the location of the record that failed schema
// validation at the durable boundary.
type InvalidRecordDetail struct {
	// Table holding the rejected record; "" for the global singleton.
	Table string `json:"table"`
	// Key of the rejected record; "" for the global singleton.
	Key string `json:"key"`
}

// DomainError is thrown by the domain layer.
type DomainError struct {
	Code    DomainErrorCode
	Message string
	// Detail is present exactly when Code is `invalid-record`.
	Detail *InvalidRecordDetail
	Cause  error
}

// Name is the DSH error name.
func (*DomainError) Name() string { return "DomainError" }

func (e *DomainError) Error() string { return e.Message }

// Unwrap returns the cause.
func (e *DomainError) Unwrap() error { return e.Cause }

// IsCode reports whether err is (or wraps) a DomainError with code.
func IsCode(err error, code DomainErrorCode) bool {
	var domainErr *DomainError
	return errors.As(err, &domainErr) && domainErr.Code == code
}
