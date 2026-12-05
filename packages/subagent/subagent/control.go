// Port of DSH packages/subagent/subagent/src/control.ts.
//
// Browser-facing subagent request validation and stable control failures.

package subagent

import (
	"context"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// validateControlRequest applies the subagent payload checks that are stricter
// than generated branded-string codecs. method is the method name carried in
// the failure message; payload is the decoded control fields to validate.
//
// It fails with `gateway/bad-request` and the violation list as details.
func validateControlRequest(method string, violations []string) error {
	if len(violations) == 0 {
		return nil
	}
	issues := make([]any, len(violations))
	for i, violation := range violations {
		issues[i] = map[string]any{"message": violation}
	}
	return gateway.NewRemoteError("gateway/bad-request", "invalid payload for "+method, map[string]any{"issues": issues})
}

// promptViolations validates the `subagent.prompt` payload (non-empty child
// session id and a known delivery).
func promptViolations(request PromptRequest) []string {
	var violations []string
	if request.ChildSessionID == "" {
		violations = append(violations, "childSessionId: too_small: string must contain at least 1 character(s)")
	}
	if request.Delivery != string(DeliveryQueue) && request.Delivery != string(DeliverySteer) {
		violations = append(violations, `delivery: invalid_union: invalid input`)
	}
	return violations
}

// interruptViolations validates the `subagent.interrupt` payload.
func interruptViolations(childSessionID session.SessionID) []string {
	if childSessionID == "" {
		return []string{"childSessionId: too_small: string must contain at least 1 character(s)"}
	}
	return nil
}

// selectModelViolations validates the `subagent.selectModel` payload.
func selectModelViolations(request SelectModelRequest) []string {
	var violations []string
	if request.ChildSessionID == "" {
		violations = append(violations, "childSessionId: too_small: string must contain at least 1 character(s)")
	}
	if request.Provider == "" {
		violations = append(violations, "provider: too_small: string must contain at least 1 character(s)")
	}
	if request.Model == "" {
		violations = append(violations, "model: too_small: string must contain at least 1 character(s)")
	}
	return violations
}

// rejectPrompt refuses one continuation prompt without exposing provider
// detail: admission failures the caller can act on keep their own code,
// everything else is internal. It always returns an error.
func rejectPrompt(err error, childSessionID session.SessionID, signal context.Context) error {
	if isCancellation(err, signal) {
		return gateway.NewRemoteError("gateway/cancelled", "subagent prompt was cancelled", map[string]any{})
	}
	if attachmentErr, ok := err.(*attachment.AttachmentError); ok {
		return gateway.NewRemoteError(RemoteErrAttachmentInvalid, attachmentErr.Error(), map[string]any{"reason": attachmentErr.Code})
	}
	if subagentErr, ok := SubagentErrorOf(err); ok {
		switch subagentErr.Code {
		case CodeModelDoesNotSupportImages:
			return gateway.NewRemoteError(RemoteErrAttachmentInvalid, subagentErr.Error(), map[string]any{"reason": subagentErr.Code})
		case CodeNotResumable:
			return gateway.NewRemoteError(RemoteErrNotResumable, "subagent cannot be resumed",
				map[string]any{"childSessionId": childSessionID})
		case CodeUnauthorized:
			return gateway.NewRemoteError(RemoteErrUnauthorized,
				"subagent membership in the active tree could not be verified",
				map[string]any{"childSessionId": childSessionID})
		case CodeDraining, CodeActivationClosing, CodeActivationLimitReached,
			CodeContinuationUnavailable, CodePersistenceUnavailable:
			return gateway.NewRemoteError(RemoteErrDeliveryUnavailable,
				"subagent follow-up is temporarily unavailable",
				map[string]any{"childSessionId": childSessionID})
		}
	}
	// A code outside the admission vocabulary is not the caller's move to
	// make.
	return gateway.NewRemoteError("gateway/internal", "subagent prompt failed", map[string]any{})
}

// isCancellation reports whether the failure is the caller's cancellation.
func isCancellation(err error, signal context.Context) bool {
	if signal != nil && signal.Err() != nil {
		return true
	}
	if subagentErr, ok := SubagentErrorOf(err); ok {
		return subagentErr.Code == CodeCancelled
	}
	return false
}

// rejectModelSelection reports selection failures while preserving an
// uncertain persistence outcome. It always returns an error; persistence
// uncertainty takes precedence over cancellation.
func rejectModelSelection(err error, childSessionID session.SessionID, signal context.Context) error {
	if subagentErr, ok := SubagentErrorOf(err); ok && subagentErr.Code == CodePersistenceUnconfirmed {
		return gateway.NewRemoteError(RemoteErrModelSelectionUnconfirmed,
			"the child model choice may have changed, but persistence is unconfirmed; reload its state before retrying",
			map[string]any{"childSessionId": childSessionID})
	}
	if isCancellation(err, signal) {
		return gateway.NewRemoteError("gateway/cancelled", "subagent model selection was cancelled", map[string]any{})
	}
	// LLM validation names the rejected provider, model, or effort.
	if llmErr, ok := err.(*llm.LlmError); ok {
		return gateway.NewRemoteError(RemoteErrModelUnavailable, llmErr.Error(), map[string]any{"childSessionId": childSessionID})
	}
	if subagentErr, ok := SubagentErrorOf(err); ok {
		switch subagentErr.Code {
		case CodeModelUnavailable:
			return gateway.NewRemoteError(RemoteErrModelUnavailable,
				"the selected subagent model is unavailable; choose another model or retry",
				map[string]any{"childSessionId": childSessionID})
		case CodeUnauthorized:
			return gateway.NewRemoteError(RemoteErrUnauthorized, "subagent model selection is not authorized",
				map[string]any{"childSessionId": childSessionID})
		case CodeNotResumable, CodeUnsupportedCapability, CodeNotContinuable:
			return gateway.NewRemoteError(RemoteErrNotResumable, "subagent does not support model selection",
				map[string]any{"childSessionId": childSessionID})
		case CodeDraining, CodeActivationClosing, CodeContinuationUnavailable, CodePersistenceUnavailable:
			return gateway.NewRemoteError(RemoteErrModelSelectionUnavailable,
				"subagent model selection is temporarily unavailable",
				map[string]any{"childSessionId": childSessionID})
		}
	}
	// Other backend failures do not expose provider details through Remote.
	return gateway.NewRemoteError("gateway/internal", "subagent model selection failed", map[string]any{})
}
