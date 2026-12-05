// Port of DSH packages/core/tools/src/error-codes.ts.
//
// Error identities the registry records on failed tool results. The values
// are persisted contract; consumers compare the recorded strings.

package tools

// ApprovalErrorName is the error name the registry records when approval
// does not grant a call.
const ApprovalErrorName = "ApprovalError"

// Approval codes recorded under ApprovalErrorName.
const (
	// ApprovalRejected is a call the user rejected.
	ApprovalRejected = "APPROVAL_REJECTED"
	// ApprovalCancelled is an approval request cancelled without a caller
	// cancellation.
	ApprovalCancelled = "APPROVAL_CANCELLED"
	// ApprovalUnavailable is a call that needs approval when no approval
	// service, Agent, or channel can answer it.
	ApprovalUnavailable = "APPROVAL_UNAVAILABLE"
)

// ToolContextUnavailable is the code of ToolContextUnavailableError.
const ToolContextUnavailable = "TOOL_CONTEXT_UNAVAILABLE"
