// Port of DSH packages/workflow/workflow-ptc/src/types.ts and
// src/guest-types.ts.
//
// Workflow guest inputs and the child callbacks consumed by its VM helpers.
// PTC transfers initialization data, requests and results as lossless JSON.

package workflowptc

import (
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/workflow/workflow"
)

// WorkerLimits are the ordinary script limits enforced by the guest helpers.
type WorkerLimits struct {
	// MaxConcurrentAgents is the concurrent `agent()` ceiling (already
	// auto-resolved; >= 1).
	MaxConcurrentAgents int `json:"maxConcurrentAgents"`
	// MaxTotalAgents is the total `agent()` calls per run (the runaway-loop
	// backstop).
	MaxTotalAgents int `json:"maxTotalAgents"`
	// MaxItemsPerCall is the items accepted by one `parallel()`/`pipeline()`
	// call.
	MaxItemsPerCall int `json:"maxItemsPerCall"`
	// SyncTimeoutMs is the VM timeout for the script's initial synchronous
	// slice.
	SyncTimeoutMs int `json:"syncTimeoutMs"`
}

// WorkerInit is the initialization data returned by the host before the
// script runs.
type WorkerInit struct {
	// Meta is the validated meta block.
	Meta workflow.WorkflowMeta `json:"meta"`
	// Body is the plain-JS script body, exactly as the start request carried
	// it.
	Body string `json:"body"`
	// Args is the run's `args` value (nil = absent).
	Args    any  `json:"args,omitempty"`
	HasArgs bool `json:"-"`
	// Limits are the guest helper limits.
	Limits WorkerLimits `json:"limits"`
}

// ChildStartRequest is one `agent()` child request after the guest validates
// script options.
type ChildStartRequest struct {
	// Prompt is the child's prompt text.
	Prompt string `json:"prompt"`
	// Schema is the structured-output schema, if the call passed one.
	Schema *tools.ObjectJsonSchema `json:"schema,omitempty"`
	// Provider is the per-child provider override ("" = none).
	Provider string `json:"provider,omitempty"`
	// Model is the per-child model override ("" = none).
	Model string `json:"model,omitempty"`
}

// ChildResult is the JSON projection of a child's `SubagentResult`.
type ChildResult struct {
	// Output is the child's final assistant output blocks.
	Output []llm.ContentBlock `json:"output"`
	// Structured is the structured value, present iff the request carried a
	// schema AND the provider honored it.
	Structured    any  `json:"structured,omitempty"`
	HasStructured bool `json:"-"`
	// StopReason is why the child run ended.
	StopReason string `json:"stopReason"`
}

// ChildHandle is the guest handle for one published child.
type ChildHandle interface {
	// ID is the child agent's id.
	ID() string
	// Result resolves with the child's terminal ChildResult.
	Result() ChildResult
	// Dispose asks the host to dispose the child.
	Dispose() error
}

// ChildPort are the child callbacks independent of the PTC transport.
type ChildPort interface {
	// StartAgent starts one child agent on the host (the `agent()` hook's
	// start half).
	StartAgent(request ChildStartRequest) (ChildHandle, error)
}

// StartedWorkflowChild is the host-allocated reference to one published child.
type StartedWorkflowChild struct {
	// CallID is the per-run callback identifier.
	CallID int `json:"callId"`
	// ChildID is the subagent provider's published child identity.
	ChildID string `json:"childId"`
}

// WorkflowChildRequest addresses one child owned by this workflow run.
type WorkflowChildRequest struct {
	// CallID is the host-allocated callback identifier.
	CallID int `json:"callId"`
}

// WorkflowProgress is progress sent before the guest's terminal result.
type WorkflowProgress struct {
	// Type is `phase`, `log`, `agent-start`, or `agent-end`.
	Type    string                      `json:"type"`
	Title   string                      `json:"title,omitempty"`
	Message string                      `json:"message,omitempty"`
	Info    *workflow.WorkflowAgentInfo `json:"info,omitempty"`
	// End is the agent-end outcome detail (`info` plus `outcome`).
	End *workflow.WorkflowAgentEndInfo `json:"-"`
}

// WorkflowGuestHost are the host functions exposed through the PTC runtime's
// JSON binding namespace.
type WorkflowGuestHost interface {
	// Begin reads the validated script and its inputs before execution.
	Begin(input map[string]any) (WorkerInit, error)
	// StartChild publishes a child through the configured subagent provider.
	StartChild(request ChildStartRequest) (StartedWorkflowChild, error)
	// ChildResult observes a published child's terminal result.
	ChildResult(request WorkflowChildRequest) (ChildResult, error)
	// DisposeChild joins disposal of one published child.
	DisposeChild(request WorkflowChildRequest) (any, error)
	// Progress publishes an ordered batch of progress for this workflow run.
	Progress(events []WorkflowProgress) (any, error)
}
