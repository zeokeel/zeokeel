// Port of DSH packages/storage/storage/src/error.ts.
//
// Error vocabulary for the storage hub and its backends.

package storage

import "errors"

// StorageErrorCode is the discriminant carried by every StorageError.
type StorageErrorCode string

// Storage error codes.
const (
	CodeBackendNotFound  StorageErrorCode = "backend-not-found"
	CodeFormNotMounted   StorageErrorCode = "form-not-mounted"
	CodeDuplicateBackend StorageErrorCode = "duplicate-backend"
	CodeDuplicateMount   StorageErrorCode = "duplicate-mount"
	CodeVersionMismatch  StorageErrorCode = "version-mismatch"
	CodeMalformedMedium  StorageErrorCode = "malformed-medium"
	CodeUnknownState     StorageErrorCode = "unknown-state"
	CodeClosed           StorageErrorCode = "closed"
)

// StorageError is thrown by the hub and by backend implementations. Code is
// the stable contract consumers may switch on; Message is diagnostic prose.
type StorageError struct {
	Code    StorageErrorCode
	Message string
	Cause   error
}

// NewStorageError builds a StorageError; cause may be nil.
func NewStorageError(code StorageErrorCode, message string, cause error) *StorageError {
	return &StorageError{Code: code, Message: message, Cause: cause}
}

// Name is the DSH error name.
func (*StorageError) Name() string { return "StorageError" }

func (e *StorageError) Error() string { return e.Message }

// Unwrap returns the cause.
func (e *StorageError) Unwrap() error { return e.Cause }

// IsCode reports whether err is (or wraps) a StorageError with code.
func IsCode(err error, code StorageErrorCode) bool {
	var storageErr *StorageError
	return errors.As(err, &storageErr) && storageErr.Code == code
}
