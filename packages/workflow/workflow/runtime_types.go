// Port of DSH packages/workflow/workflow/src/runtime-types.ts.
//
// Host-only workflow request and live-run handles.

package workflow

import (
	"context"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
)

// WorkflowStartRequest is what a caller asks for when starting a run.
type WorkflowStartRequest struct {
	// Script is the plain-JS script body.
	Script string
	// Meta is the workflow's identity block (shape-validated by the engine).
	Meta WorkflowMeta
	// Args is optional input exposed verbatim to the script as `args`.
	Args any
	// SubagentProvider is an optional engine-wide child-provider override.
	SubagentProvider string
	// MaxTotalAgents is an optional per-run total-child ceiling.
	MaxTotalAgents *int
	// Parent is the agent on whose behalf the run executes.
	Parent coreagent.Agent
	// Signal cancels the run when done; nil never cancels.
	Signal context.Context
}

// WorkflowRun is a holder-owned live workflow. Result never fails;
// consumers may cancel and must call the idempotent Dispose to await script
// and child quiescence.
type WorkflowRun interface {
	// ID is the run id.
	ID() WorkflowRunID
	// Meta is the validated meta block, available before the body runs.
	Meta() WorkflowMeta
	// Result blocks until the run settles (DSH `result` Promise).
	Result() WorkflowResult
	// Cancel cancels the run and its children; reason "" means absent.
	Cancel(reason string)
	// Dispose cancels if needed and awaits script and child cleanup.
	Dispose() error
}
