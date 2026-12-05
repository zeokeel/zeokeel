// Port of DSH packages/sandbox/sandbox/src/escalation.ts.
//
// The escalation vocabulary and choreography shared by every
// sandbox-enforcing tool family (dsh-tool-bash, dsh-tool-fs): the widening
// ladder, the argument-pairing validation, the model-facing denial/hint
// markers, and ApproveEscalation — the ordered fail-closed sequence that
// resolves a `sandbox_permissions` request through a user-approval channel
// BEFORE anything executes.

package sandbox

import (
	"context"
	"fmt"
	"slices"
	"strings"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// SandboxEscalationErrorCode is one code from SANDBOX_ESCALATION_ERROR_CODES.
type SandboxEscalationErrorCode = string

// Every SandboxEscalationError code:
//   - SANDBOX_ESCALATION_INVALID_ARGUMENT — the escalation fields are unpaired,
//     the justification is blank, or the target or the call's effective mode is
//     not a sandbox mode; the model corrects the request.
//   - SANDBOX_ESCALATION_UNAVAILABLE — the composition cannot ask for approval.
//   - SANDBOX_ESCALATION_REJECTED — the user declined the escalation.
//   - SANDBOX_ESCALATION_CANCELLED — the approval request ended without a
//     decision while the call itself was not cancelled.
var SANDBOX_ESCALATION_ERROR_CODES = []SandboxEscalationErrorCode{
	"SANDBOX_ESCALATION_INVALID_ARGUMENT",
	"SANDBOX_ESCALATION_UNAVAILABLE",
	"SANDBOX_ESCALATION_REJECTED",
	"SANDBOX_ESCALATION_CANCELLED",
}

// SandboxEscalationError is a `sandbox_permissions` request that did not
// produce a grant; nothing executed.
type SandboxEscalationError struct {
	*dsherror.HarnessError
}

// Unwrap exposes the HarnessError so errors.As finds both layers.
func (e *SandboxEscalationError) Unwrap() error { return e.HarnessError }

// NewSandboxEscalationError builds a SandboxEscalationError.
func NewSandboxEscalationError(message string, code SandboxEscalationErrorCode) *SandboxEscalationError {
	return &SandboxEscalationError{dsherror.Named("SandboxEscalationError", message, code, nil)}
}

// WIDER_MODES is the strictly-wider table: what a call whose effective mode
// is the key may escalate TO.
var WIDER_MODES = map[string][]SandboxMode{
	ModeReadOnly:       {ModeWorkspaceWrite, ModeDangerFullAccess},
	ModeWorkspaceWrite: {ModeDangerFullAccess},
}

// ESCALATION_TARGETS is the closed escalation-target vocabulary.
var ESCALATION_TARGETS = []SandboxMode{ModeWorkspaceWrite, ModeDangerFullAccess}

// ValidateEscalationArgs validates the escalation argument pairing a tool
// schema cannot express; nil pointers mean the argument is absent.
func ValidateEscalationArgs(sandboxPermissions, justification *string) error {
	if sandboxPermissions != nil && justification == nil {
		return NewSandboxEscalationError("invalid escalation: sandbox_permissions requires a justification", "SANDBOX_ESCALATION_INVALID_ARGUMENT")
	}
	if justification != nil && sandboxPermissions == nil {
		return NewSandboxEscalationError("invalid escalation: justification is only valid together with sandbox_permissions", "SANDBOX_ESCALATION_INVALID_ARGUMENT")
	}
	if justification != nil && strings.TrimSpace(*justification) == "" {
		return NewSandboxEscalationError("invalid justification: expected a non-empty sentence", "SANDBOX_ESCALATION_INVALID_ARGUMENT")
	}
	return nil
}

// SandboxDenialMarker is the model-facing denial marker.
func SandboxDenialMarker(mode SandboxMode) string {
	return "[sandbox: file access denied under " + mode + " mode]"
}

// EscalationHintMarker is the same-turn escalation hint that rides a denial.
func EscalationHintMarker(subject string) string {
	return "[sandbox: escalation available — retry this exact " + subject + " once with sandbox_permissions (the narrowest wider mode that suffices) + justification; the approval prompt asks the user]"
}

// SandboxPermissionsDescription is the model-facing `sandbox_permissions`
// parameter description.
func SandboxPermissionsDescription(subject string) string {
	return "The narrowest wider sandbox mode for a one-shot retry of the exact " + subject + " the sandbox just denied; the retry asks the user for approval."
}

// EscalationOutcome is the closed outcome vocabulary of one escalation ask.
type EscalationOutcome = string

// EscalationRequestArgs is the approval request ApproveEscalation sends.
type EscalationRequestArgs struct {
	Agent         any
	ToolName      string
	CallID        string
	Reason        string
	DisplayReason map[string]string
	// Signal is the tool-execution cancellation the request rides (nil when absent).
	Signal context.Context
}

// EscalationApprover is the minimal approval-request shape (structurally
// the approval seam's ApprovalService).
type EscalationApprover interface {
	Request(req EscalationRequestArgs) (EscalationOutcome, error)
}

// EscalationApproval holds the approval ingredients an escalating tool hands
// ApproveEscalation.
type EscalationApproval struct {
	// Approver is ctx.approval, or nil when none is composed.
	Approver EscalationApprover
	// Agent is the calling agent, or nil for an agent-less execution.
	Agent any
	// CallID is the tool-call id the approval prompt attaches to.
	CallID string
	// ToolName is the tool name recorded on the approval request.
	ToolName string
	// Signal is the tool-execution cancellation, when present.
	Signal context.Context
}

// EscalationRequest is one escalation request, as ApproveEscalation judges it.
type EscalationRequest struct {
	RequestedMode string
	Justification string
	EffectiveMode SandboxMode
	Subject       string
}

// ApproveEscalation resolves a sandbox permission request before execution
// (DSH `approveEscalation`). It returns the granted mode, consumed by the one
// call that asked. A `cancelled` outcome while approval.Signal is cancelled
// returns that signal's cause.
func ApproveEscalation(request EscalationRequest, approval EscalationApproval) (SandboxMode, error) {
	mode, effective := request.RequestedMode, request.EffectiveMode
	if mode == effective || slices.Contains(WIDER_MODES[mode], effective) {
		return effective, nil
	}
	if !slices.Contains(WIDER_MODES[effective], mode) {
		return "", NewSandboxEscalationError(
			fmt.Sprintf(`unsupported sandbox escalation from "%s" to "%s"`, effective, mode),
			"SANDBOX_ESCALATION_INVALID_ARGUMENT")
	}
	if approval.Approver == nil {
		return "", NewSandboxEscalationError(
			fmt.Sprintf(`sandbox escalation to "%s" requires approval, but no approval service is composed`, mode),
			"SANDBOX_ESCALATION_UNAVAILABLE")
	}
	if approval.Agent == nil {
		return "", NewSandboxEscalationError(
			fmt.Sprintf(`sandbox escalation to "%s" requires approval, but the call has no agent to route it through`, mode),
			"SANDBOX_ESCALATION_UNAVAILABLE")
	}
	outcome, err := approval.Approver.Request(EscalationRequestArgs{
		Agent:         approval.Agent,
		ToolName:      approval.ToolName,
		CallID:        approval.CallID,
		Reason:        "escalate sandbox to " + mode + ": " + request.Justification,
		DisplayReason: EscalationDisplayReason(mode, request.Justification),
		Signal:        approval.Signal,
	})
	if err != nil {
		return "", err
	}
	switch outcome {
	case "allowed-once":
		return mode, nil
	case "rejected":
		return "", NewSandboxEscalationError(
			fmt.Sprintf(`the user rejected escalating this %s to "%s"; it stays denied, so stop and explain instead of working around it`, request.Subject, mode),
			"SANDBOX_ESCALATION_REJECTED")
	case "cancelled":
		if approval.Signal != nil && approval.Signal.Err() != nil {
			return "", context.Cause(approval.Signal)
		}
		return "", NewSandboxEscalationError(fmt.Sprintf(`approval for escalating to "%s" was cancelled`, mode), "SANDBOX_ESCALATION_CANCELLED")
	case "unavailable":
		return "", NewSandboxEscalationError(
			fmt.Sprintf(`sandbox escalation to "%s" requires approval, but no approval channel is available`, mode),
			"SANDBOX_ESCALATION_UNAVAILABLE")
	}
	// DSH assertNever throws; the Go port returns the same message.
	return "", fmt.Errorf("unreachable variant in EscalationOutcome: %q", outcome)
}
