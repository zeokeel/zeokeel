// Port of DSH packages/typert/protocol/src/remote-error.ts and the universal
// codes of RemoteErrorDetailsMap (src/types.ts).

package protocol

import "errors"

// Universal Remote failure codes declared by this package; the Gateway and
// owners merge their own codes.
const (
	// CodeBadRequest: owner-side business validation refused the request;
	// details may carry `issues`.
	CodeBadRequest = "gateway/bad-request"
	// CodeCancelled: the call was cancelled by the carrier signal or the
	// backend.
	CodeCancelled = "gateway/cancelled"
	// CodeInternal: carrier, dispatch, or unclassified Host failure.
	CodeInternal = "gateway/internal"
)

// RemoteError is one Remote call failure carrying its stable code and
// structured details. Owners return it at the failure point; the Gateway
// encodes it onto the wire unchanged. Discrimination is always by Code.
type RemoteError struct {
	Code    string
	Message string
	// Details is the JSON object carried on the wire (nil encodes as `{}`).
	Details map[string]any
	// Cause survives in-process only.
	Cause error
}

// NewRemoteError builds a RemoteError.
func NewRemoteError(code, message string, details map[string]any) *RemoteError {
	return &RemoteError{Code: code, Message: message, Details: details}
}

func (e *RemoteError) Error() string { return e.Message }

// Unwrap exposes the in-process cause.
func (e *RemoteError) Unwrap() error { return e.Cause }

// Name is the error name recorded on tool results (`RemoteError`).
func (e *RemoteError) Name() string { return "RemoteError" }

// ErrorName is the identity a HarnessError-shaped failure records on a tool
// result (DSH `HarnessError.name`): a RemoteError that escapes into a tool body
// carries `RemoteError` there, exactly like its own `Name`.
func (e *RemoteError) ErrorName() string { return e.Name() }

// ErrorCode is the stable code a tool result records: the wire code the owner
// returned (`agent-preset/not-found`, `gateway/bad-request`, ...).
func (e *RemoteError) ErrorCode() string { return e.Code }

// RemoteErrorOf structurally identifies a RemoteError anywhere in err's chain.
func RemoteErrorOf(err error) *RemoteError {
	var remote *RemoteError
	if errors.As(err, &remote) {
		return remote
	}
	return nil
}
