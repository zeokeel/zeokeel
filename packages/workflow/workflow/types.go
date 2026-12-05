// Port of DSH packages/workflow/workflow/src/types.ts.
//
// Workflow seam vocabulary: the request/run/result types a workflow engine
// consumes and produces, plus the fields in the `workflow/*` event payloads.

package workflow

import "github.com/zeokeel/zeokeel/packages/core/session"

// WorkflowRunID identifies one workflow run (the engine mints UUIDs).
type WorkflowRunID = string

// WorkflowPhase is one phase declared in a script's `meta.phases` (progress
// vocabulary only).
type WorkflowPhase struct {
	// Title is matched by `phase()` calls by exact string.
	Title string `json:"title"`
	// Detail is an optional one-line description.
	Detail string `json:"detail,omitempty"`
	// Provider is an optional, informational provider override.
	Provider string `json:"provider,omitempty"`
	// Model is an optional, informational model override.
	Model string `json:"model,omitempty"`
}

// WorkflowMeta is the script's identity block; Name and Description are
// required.
type WorkflowMeta struct {
	// Name is the short kebab-case workflow name.
	Name string `json:"name"`
	// Description is one line describing what the workflow does.
	Description string `json:"description"`
	// WhenToUse is optional guidance shown in listings.
	WhenToUse string `json:"whenToUse,omitempty"`
	// Phases are optional phase declarations matched by `phase()` calls.
	Phases []WorkflowPhase `json:"phases,omitempty"`
}

// WorkflowStopReason is why a run settled (closed union).
type WorkflowStopReason = string

// Stop reasons.
const (
	StopCompleted WorkflowStopReason = "completed"
	StopCancelled WorkflowStopReason = "cancelled"
	StopError     WorkflowStopReason = "error"
)

// WorkflowResult is the outcome resolved by a live workflow run.
type WorkflowResult struct {
	// Value is the script's materialized return value (nil for no return).
	Value any `json:"value"`
	// StopReason is why the run settled.
	StopReason WorkflowStopReason `json:"stopReason"`
	// Error is the failure message (present iff StopReason is not completed).
	Error string `json:"error,omitempty"`
	// ErrorCode is the code of the fatal WorkflowError that ended an error run.
	ErrorCode WorkflowErrorCode `json:"errorCode,omitempty"`
	// AgentsStarted counts the `agent()` calls the run accepted.
	AgentsStarted int `json:"agentsStarted"`
}

// WorkflowRunInfo is identifying detail for a run, carried by every
// `workflow/*` event.
type WorkflowRunInfo struct {
	ID   WorkflowRunID `json:"id"`
	Meta WorkflowMeta  `json:"meta"`
}

// WorkflowAgentInfo is one `agent()` call's identity within a run.
type WorkflowAgentInfo struct {
	// Seq is the 1-based sequence number of the call within the run.
	Seq int `json:"seq"`
	// Label is the display label.
	Label string `json:"label"`
	// Phase is the phase this agent belongs to ("" = none).
	Phase string `json:"phase,omitempty"`
	// ChildID is the child agent's id on the subagent seam.
	ChildID session.SessionID `json:"childId"`
}

// WorkflowAgentOutcome is how one `agent()` call settled.
type WorkflowAgentOutcome = string

// Agent outcomes.
const (
	AgentCompleted WorkflowAgentOutcome = "completed"
	AgentFailed    WorkflowAgentOutcome = "failed"
	AgentCancelled WorkflowAgentOutcome = "cancelled"
)

// WorkflowAgentEndInfo is one `agent()` call's settlement.
type WorkflowAgentEndInfo struct {
	WorkflowAgentInfo
	// Outcome is how the call settled.
	Outcome WorkflowAgentOutcome `json:"outcome"`
}

// WorkflowResultInfo is a settled run's outcome as event data: the
// WorkflowResult minus Value.
type WorkflowResultInfo struct {
	StopReason    WorkflowStopReason `json:"stopReason"`
	Error         string             `json:"error,omitempty"`
	ErrorCode     WorkflowErrorCode  `json:"errorCode,omitempty"`
	AgentsStarted int                `json:"agentsStarted"`
}
