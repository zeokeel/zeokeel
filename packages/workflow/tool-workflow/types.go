// Port of DSH packages/workflow/tool-workflow/src/types.ts.
//
// Browser-safe durable workflow-record events written by the model-facing
// workflow tool into its calling parent Session.

package toolworkflow

import (
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/workflow/workflow"
)

// Session event names of the tool's durable workflow record.
const (
	EventRunStart   = "tool-workflow/run-start"
	EventAgentStart = "tool-workflow/agent-start"
	EventAgentEnd   = "tool-workflow/agent-end"
	EventRunEnd     = "tool-workflow/run-end"
)

// ToolWorkflowRunStartData opens one durable top-level workflow run record.
type ToolWorkflowRunStartData struct {
	RunID workflow.WorkflowRunID `json:"runId"`
	Name  string                 `json:"name"`
}

// ToolWorkflowAgentStartData records one workflow member after its child
// Session is published.
type ToolWorkflowAgentStartData struct {
	RunID   workflow.WorkflowRunID `json:"runId"`
	Seq     int                    `json:"seq"`
	Label   string                 `json:"label"`
	Phase   string                 `json:"phase,omitempty"`
	ChildID session.SessionID      `json:"childId"`
}

// ToolWorkflowAgentEndData settles one previously started workflow member.
type ToolWorkflowAgentEndData struct {
	RunID   workflow.WorkflowRunID        `json:"runId"`
	Seq     int                           `json:"seq"`
	Outcome workflow.WorkflowAgentOutcome `json:"outcome"`
}

// ToolWorkflowRunEndData settles one workflow run after its live resources
// reach quiescence.
type ToolWorkflowRunEndData struct {
	RunID      workflow.WorkflowRunID      `json:"runId"`
	StopReason workflow.WorkflowStopReason `json:"stopReason"`
}

// KindWorkflow is the `workflow` job kind the tool registers (DSH
// `JobKindMap` merge).
const KindWorkflow = "workflow"
