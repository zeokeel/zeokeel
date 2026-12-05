// Port of DSH packages/context/session-reference/src/config.ts.
//
// Configuration and stable diagnostics for session references.

package sessionreference

import (
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// MAX_REFERENCES is the hard maximum references accepted by one message.
const MAX_REFERENCES = 3

// DEFAULT_CANDIDATE_LIMIT is the default number of discovery candidates
// returned to a host.
const DEFAULT_CANDIDATE_LIMIT = 50

// DEFAULT_MAX_REFERENCE_BYTES is the minimum automatic UTF-8 budget for one
// rendered reference JSON object.
const DEFAULT_MAX_REFERENCE_BYTES = 65_536

// DEFAULT_REFERENCE_CONTEXT_FRACTION is the default share of the model
// context window one source may occupy.
const DEFAULT_REFERENCE_CONTEXT_FRACTION = 0.2

// Config is the session-reference service configuration; nil optionals take
// the DSH defaults at construction.
type Config struct {
	// MaxReferences is the maximum distinct source sessions per message.
	MaxReferences *float64 `json:"maxReferences,omitempty"`
	// CandidateLimit is the default host candidate-list limit.
	CandidateLimit *float64 `json:"candidateLimit,omitempty"`
	// MaxReferenceBytes is the explicit per-source cap; absent uses the
	// model-relative budget with the 64 KiB floor.
	MaxReferenceBytes *float64 `json:"maxReferenceBytes,omitempty"`
	// ReferenceContextFraction is the model context share per source, in
	// (0, 1).
	ReferenceContextFraction *float64 `json:"referenceContextFraction,omitempty"`
}

// ConfigSchema is DSH `SessionReferenceResolver.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("maxReferences", schemastery.Number().Step(1).Min(1).Max(MAX_REFERENCES).Default(MAX_REFERENCES)),
	schemastery.Field("candidateLimit", schemastery.Number().Step(1).Min(1).Default(DEFAULT_CANDIDATE_LIMIT)),
	schemastery.Field("maxReferenceBytes", schemastery.Number().Step(1).Min(1)),
	schemastery.Field("referenceContextFraction", schemastery.Number().Min(0).Max(1).Default(DEFAULT_REFERENCE_CONTEXT_FRACTION)),
)

// SessionReferenceErrorCode is a stable failure code exposed to host
// adapters.
type SessionReferenceErrorCode = string

// The SessionReferenceError codes.
const (
	// CodeInvalidConfig is a rejected service configuration.
	CodeInvalidConfig SessionReferenceErrorCode = "SESSION_REFERENCE_INVALID_CONFIG"
	// CodeInvalidReference is a malformed reference or candidate limit.
	CodeInvalidReference SessionReferenceErrorCode = "SESSION_REFERENCE_INVALID_REFERENCE"
	// CodeSelfReference is a reference to the requesting Session.
	CodeSelfReference SessionReferenceErrorCode = "SESSION_REFERENCE_SELF_REFERENCE"
	// CodeTooMany is more distinct references than the configured cap.
	CodeTooMany SessionReferenceErrorCode = "SESSION_REFERENCE_TOO_MANY"
	// CodeReadFailed is a source read that failed.
	CodeReadFailed SessionReferenceErrorCode = "SESSION_REFERENCE_READ_FAILED"
	// CodeBudgetExceeded is a snapshot that cannot fit its byte budget.
	CodeBudgetExceeded SessionReferenceErrorCode = "SESSION_REFERENCE_BUDGET_EXCEEDED"
	// CodeCancelled is preparation cancelled by the caller.
	CodeCancelled SessionReferenceErrorCode = "SESSION_REFERENCE_CANCELLED"
)

// SessionReferenceError is a typed session-reference failure suitable for
// host protocol error mapping.
type SessionReferenceError struct {
	*dsherror.HarnessError
}

// Unwrap exposes the HarnessError so errors.As finds both layers.
func (e *SessionReferenceError) Unwrap() error { return e.HarnessError }

// NewSessionReferenceError builds a SessionReferenceError.
func NewSessionReferenceError(message string, code SessionReferenceErrorCode, cause error) *SessionReferenceError {
	return &SessionReferenceError{dsherror.Named("SessionReferenceError", message, code, cause)}
}

// isSafePositiveInteger reports whether value is a positive JS safe integer.
func isSafePositiveInteger(value float64) bool {
	return value == float64(int64(value)) && value > 0 && value <= 9_007_199_254_740_991
}
