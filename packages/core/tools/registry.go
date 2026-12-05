// Port of DSH packages/core/tools/src/registry.ts.
//
// Composable tool registries and the batches ToolsService.Execute runs.

package tools

import (
	"context"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// ToolRegistry is a set of directly callable entries. Native registries
// expose their tools as entries; a PTC registry exposes one program entry and
// calls its other tools from programs. Registrations and inclusions return
// their exact disposers. ToolsService.Execute runs the entries of the
// selected root, so a registry owns no batch execution of its entries.
type ToolRegistry interface {
	ToolSource
	// Register adds one tool; duplicate names in the same place fail.
	Register(tool *ToolDefinition) (func(), error)
	// Include reads another registry's entries at every query.
	Include(registry ToolSource) (func(), error)
}

// ToolBatchLog is the committed model step receiving root call/result events.
type ToolBatchLog struct {
	Turn int
	Step int
}

// ToolBatchInput is raw model calls, with optional Agent ownership and
// model-step logging.
type ToolBatchInput struct {
	// Calls are `tool-call` content blocks.
	Calls  []llm.ContentBlock
	Signal context.Context
	// MaxParallelToolCalls limits how many concurrency-safe calls run at once
	// (0 = DefaultMaxParallelToolCalls; negative fails).
	MaxParallelToolCalls int
	// Agent supplies scoped tools and execution context (nil = standalone).
	Agent agent.Agent
	// ToolStep is the model step whose declarations admit the calls.
	ToolStep *ToolStep
	// Log receives root call/result events in Agent's Session (nil = omit);
	// requires Agent.
	Log *ToolBatchLog
}

// ToolCallResult is one settled result correlated with its original call.
type ToolCallResult struct {
	CallID llm.ToolCallID
	Result ToolExecutionResult
}

// ToolBatchResult is the model-ordered outcomes and context accepted for the
// next step.
type ToolBatchResult struct {
	Results            []ToolCallResult
	AdditionalContexts []llm.Message
	Concluded          bool
}

// ToolBatchExecutionError is a drained batch that failed internally; only
// the included results are committed.
type ToolBatchExecutionError struct {
	Cause   error
	Partial ToolBatchResult
}

func (e *ToolBatchExecutionError) Error() string { return "Tool batch execution failed" }

// Unwrap returns the cause.
func (e *ToolBatchExecutionError) Unwrap() error { return e.Cause }

// ToolRegistryUnavailableError is a selected root registry that is missing
// or unloaded; another registry must not take its calls.
type ToolRegistryUnavailableError struct{ *dsherror.HarnessError }

// NewToolRegistryUnavailableError builds the error.
func NewToolRegistryUnavailableError() *ToolRegistryUnavailableError {
	return &ToolRegistryUnavailableError{dsherror.Named("ToolRegistryUnavailableError",
		"The selected tool registry is unavailable. Load a native or PTC tool registry in this composition before running the agent.",
		"TOOL_REGISTRY_UNAVAILABLE", nil)}
}
