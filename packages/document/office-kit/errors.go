// Port of DSH packages/document/office-kit/src/errors.ts.

package officekit

// OfficeKitError is a classified conversion failure; engine details stay in
// the cause. The same lowercase Code is the `document-render/failed` reason
// the Office preview localizes, so its spelling is a wire value and a client
// localization key.
type OfficeKitError struct {
	Code    OfficeKitErrorCode
	Message string
	Cause   error
}

// NewOfficeKitError builds an OfficeKitError (DSH `new OfficeKitError(code, message, { cause })`).
func NewOfficeKitError(code OfficeKitErrorCode, message string, cause error) *OfficeKitError {
	return &OfficeKitError{Code: code, Message: message, Cause: cause}
}

func (e *OfficeKitError) Error() string { return e.Message }

// Unwrap exposes the underlying engine or filesystem failure.
func (e *OfficeKitError) Unwrap() error { return e.Cause }

// Name is the JS error name (`OfficeKitError`).
func (*OfficeKitError) Name() string { return "OfficeKitError" }

// ErrorCode is the classified code (dsherror.CodeOf compatible).
func (e *OfficeKitError) ErrorCode() string { return string(e.Code) }
