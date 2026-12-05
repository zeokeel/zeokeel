// Port of DSH packages/subagent/subagent/src/error.ts.
//
// Typed failures shared by subagent seam and provider operations.

package subagent

import (
	"fmt"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// SubagentErrorCodes are the machine-routable subagent failure classes
// (DSH `SubagentErrorCode`). Each code names one condition; reuse one only
// when the consumer action is the same.
const (
	// CodeUnsupportedCapability: a provider registration or a request needs
	// a capability the selected backend lacks.
	CodeUnsupportedCapability = "UNSUPPORTED_CAPABILITY"
	// CodeDuplicateProvider: a provider with the same name is registered.
	CodeDuplicateProvider = "DUPLICATE_PROVIDER"
	// CodeNoProvider: no provider is registered under the requested name.
	CodeNoProvider = "NO_PROVIDER"
	// CodeProviderChanged: the provider was removed or replaced while a
	// delegation was starting.
	CodeProviderChanged = "PROVIDER_CHANGED"
	// CodePresetUnavailable: a child preset was selected but the
	// agent-presets service is absent.
	CodePresetUnavailable = "PRESET_UNAVAILABLE"
	// CodePresetSelectionDisabled: the tool instance exposes no preset
	// choice.
	CodePresetSelectionDisabled = "PRESET_SELECTION_DISABLED"
	// CodePresetNotAllowed: the selected preset is outside the allowlist.
	CodePresetNotAllowed = "PRESET_NOT_ALLOWED"
	// CodeModelSelectionDisabled: the tool instance does not accept child
	// model selection.
	CodeModelSelectionDisabled = "MODEL_SELECTION_DISABLED"
	// CodeInvalidModelSelectionSettings: the enabled Host model-selection
	// setting has invalid routes.
	CodeInvalidModelSelectionSettings = "INVALID_MODEL_SELECTION_SETTINGS"
	// CodeModelRouteNotAllowed: the Host setting does not authorize the
	// requested child provider or route.
	CodeModelRouteNotAllowed = "MODEL_ROUTE_NOT_ALLOWED"
	// CodeModelUnavailable: the child model choice is incomplete, or no LLM
	// service can validate it.
	CodeModelUnavailable = "MODEL_UNAVAILABLE"
	// CodeLlmProviderNotFound: the requested LLM provider is not registered.
	CodeLlmProviderNotFound = "LLM_PROVIDER_NOT_FOUND"
	// CodeModelDoesNotSupportImages: the child's target model cannot accept
	// image input.
	CodeModelDoesNotSupportImages = "MODEL_DOES_NOT_SUPPORT_IMAGES"
	// CodeDepthExceeded: starting the child would exceed the requested
	// delegation depth.
	CodeDepthExceeded = "DEPTH_EXCEEDED"
	// CodeInvalidDepth: a runtime delegation depth is not a non-negative
	// safe integer.
	CodeInvalidDepth = "INVALID_DEPTH"
	// CodeInvalidCwd: an out-of-process child's working directory is
	// relative or not enterable.
	CodeInvalidCwd = "INVALID_CWD"
	// CodeWorkingDirectoryUnavailable: a local child cannot start because the
	// working-directory service is absent.
	CodeWorkingDirectoryUnavailable = "WORKING_DIRECTORY_UNAVAILABLE"
	// CodeUnauthorized: the caller is not the exact live agent, or does not
	// own the target in its subagent tree.
	CodeUnauthorized = "UNAUTHORIZED"
	// CodeActivationLimitReached: the tree's activation capacity is
	// exhausted.
	CodeActivationLimitReached = "ACTIVATION_LIMIT_REACHED"
	// CodeActivationClosing: the target activation is closing.
	CodeActivationClosing = "ACTIVATION_CLOSING"
	// CodeActivationTeardownFailed: releasing an activation's resources
	// failed.
	CodeActivationTeardownFailed = "ACTIVATION_TEARDOWN_FAILED"
	// CodeDuplicateChild: a child with the same Session id already exists.
	CodeDuplicateChild = "DUPLICATE_CHILD"
	// CodeDraining: the subagent tree is draining and admits no new work.
	CodeDraining = "DRAINING"
	// CodeInputClosed: the child accepts no more input after its structured
	// result.
	CodeInputClosed = "INPUT_CLOSED"
	// CodeStructuredOutputPendingInput: `structured_output` was called while
	// accepted input is still pending.
	CodeStructuredOutputPendingInput = "STRUCTURED_OUTPUT_PENDING_INPUT"
	// CodeCancelled: the operation was cancelled by its caller.
	CodeCancelled = "CANCELLED"
	// CodeNotResumable: a cold child cannot be restored from its persisted
	// state.
	CodeNotResumable = "NOT_RESUMABLE"
	// CodeNotContinuable: the child was not started as continuable and
	// accepts no follow-up.
	CodeNotContinuable = "NOT_CONTINUABLE"
	// CodeContinuationUnavailable: continuation needs the agent runtime or a
	// live tree root that is absent.
	CodeContinuationUnavailable = "CONTINUATION_UNAVAILABLE"
	// CodePersistenceUnavailable: continuation needs Session persistence that
	// is absent or failed.
	CodePersistenceUnavailable = "PERSISTENCE_UNAVAILABLE"
	// CodePersistenceUnconfirmed: the selection may have changed; reload the
	// child before retrying.
	CodePersistenceUnconfirmed = "PERSISTENCE_UNCONFIRMED"
	// CodeInvalidAgentName: a requested agent name does not satisfy the
	// naming rule.
	CodeInvalidAgentName = "INVALID_AGENT_NAME"
	// CodeDuplicateAgentName: a requested agent name is already used by a
	// sibling.
	CodeDuplicateAgentName = "DUPLICATE_AGENT_NAME"
	// CodeAgentNameNotFound: an agent path names no member of the tree.
	CodeAgentNameNotFound = "AGENT_NAME_NOT_FOUND"
	// CodeControlQueryUnavailable: listing children needs session-query.
	CodeControlQueryUnavailable = "SUBAGENT_CONTROL_QUERY_UNAVAILABLE"
	// CodeControlProjectionsUnavailable: listing children needs
	// session-projection.
	CodeControlProjectionsUnavailable = "SUBAGENT_CONTROL_PROJECTIONS_UNAVAILABLE"
	// CodeControlSessionStoreUnavailable: listing children needs the Session
	// store.
	CodeControlSessionStoreUnavailable = "SUBAGENT_CONTROL_SESSION_STORE_UNAVAILABLE"
)

// SubagentError is the typed failure for the subagent seam; Code is one of
// the constants above.
type SubagentError struct{ *dsherror.HarnessError }

// NewSubagentError builds a SubagentError (DSH `new SubagentError(message, code, { cause })`).
func NewSubagentError(message, code string, cause error) *SubagentError {
	return &SubagentError{dsherror.Named("SubagentError", message, code, cause)}
}

// SubagentErrorOf structurally identifies a SubagentError anywhere in err's
// chain.
func SubagentErrorOf(err error) (*SubagentError, bool) {
	for current := err; current != nil; {
		if typed, ok := current.(*SubagentError); ok {
			return typed, true
		}
		unwrapper, ok := current.(interface{ Unwrap() error })
		if !ok {
			return nil, false
		}
		current = unwrapper.Unwrap()
	}
	return nil, false
}

// errorCodeOf returns the stable code of the nearest coded error in err's
// chain ("" when none).
func errorCodeOf(err error) string {
	if err == nil {
		return ""
	}
	if coded, ok := err.(dsherror.Coded); ok {
		return coded.ErrorCode()
	}
	if unwrapper, ok := err.(interface{ Unwrap() error }); ok {
		return errorCodeOf(unwrapper.Unwrap())
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, inner := range joined.Unwrap() {
			if code := errorCodeOf(inner); code != "" {
				return code
			}
		}
	}
	return ""
}

// renderError is the DSH `String(error)` used inside messages.
func renderError(err error) string {
	if err == nil {
		return ""
	}
	if named, ok := err.(interface{ ErrorName() string }); ok {
		return named.ErrorName() + ": " + err.Error()
	}
	return err.Error()
}

// sprintfError builds a SubagentError from a format string.
func sprintfError(code, format string, args ...any) *SubagentError {
	return NewSubagentError(fmt.Sprintf(format, args...), code, nil)
}
