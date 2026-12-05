// Port of DSH packages/subagent/subagent/src/structured.ts.
//
// Child-scoped structured-output tool, prompt instruction, terminal guard, and
// authoritative result capture for in-process subagents. Each child registers
// its real schema on its own scope, so concurrent runs do not interact and
// disposal leaves no global residue.

package subagent

import (
	"encoding/json"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// STRUCTURED_OUTPUT_TOOL is the model-facing tool name a structured child must
// call to finish.
const STRUCTURED_OUTPUT_TOOL = "structured_output"

// STRUCTURED_OUTPUT_INSTRUCTION is the instruction registered as the child's
// trailing scoped prompt section: the demand travels with the tool, as
// ordinary prompt state of exactly one agent.
const STRUCTURED_OUTPUT_INSTRUCTION = "When you have your final answer, you MUST report it by calling the " +
	"`" + STRUCTURED_OUTPUT_TOOL + "` tool with arguments matching its parameter schema exactly. " +
	"Do not finish with a plain text answer: only the tool call counts as your result."

// structured_output's declared output schema.
const structuredOutputSchema = `{"type":"object","properties":{"recorded":{"type":"boolean","const":true}},"required":["recorded"],"additionalProperties":false}`

// structuredAttachment is one structured run's live handle: read the captured
// value once the child settles.
type structuredAttachment struct {
	mu       sync.Mutex
	staged   map[*tools.ToolExecution]*stagedValue
	pending  *stagedValue
	captured *stagedValue
}

// stagedValue is one validated value awaiting its authoritative result.
type stagedValue struct {
	value any
	// parent is the enclosing program execution's token (nil = none).
	parent tools.ToolExecutionToken
}

// Captured returns the committed value once the child called the tool with
// valid arguments and the authoritative final tool result accepted that call.
func (s *structuredAttachment) Captured() (any, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.captured == nil {
		return nil, false
	}
	return s.captured.value, true
}

// AcceptsInput reports whether the activation can accept another message:
// input stays closed from capture staging through its final result, including
// an enclosing PTC execution. A failed result discards its capture and reopens
// input.
func (s *structuredAttachment) AcceptsInput() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.staged) == 0 && s.pending == nil && s.captured == nil
}

// attachStructuredRuntime attaches the scoped capture tool, instruction, and
// enforcement to a child during its creation window. Child disposal removes
// every registration.
func attachStructuredRuntime(
	childCtx cordis.Context,
	toolsService *tools.ToolsService,
	prompt *systemprompt.SystemPrompt,
	schema *tools.ObjectJsonSchema,
	canComplete func() bool,
) (*structuredAttachment, error) {
	attachment := &structuredAttachment{staged: map[*tools.ToolExecution]*stagedValue{}}
	parameters, err := json.Marshal(schema)
	if err != nil {
		return nil, err
	}
	outputSchema, err := tools.AssertObjectJsonSchema(json.RawMessage(structuredOutputSchema))
	if err != nil {
		return nil, err
	}
	definition := &tools.ToolDefinition{
		ToolSchema: llm.ToolSchema{
			Name: STRUCTURED_OUTPUT_TOOL,
			Description: "Report your final structured result. Call this exactly once, when your answer is complete; " +
				"the arguments must match this tool's parameter schema exactly.",
			Parameters: parameters,
		},
		Output: tools.ToolOutputDefinition{
			Schema: outputSchema,
			Render: func(json.RawMessage, json.RawMessage) ([]llm.ContentBlock, error) {
				return []llm.ContentBlock{llm.TextBlock("Structured output recorded.")}, nil
			},
		},
		Execute: func(args json.RawMessage, exec *tools.ToolExecution) (any, error) {
			var value any
			if len(args) > 0 {
				if err := json.Unmarshal(args, &value); err != nil {
					return nil, tools.NewToolArgsError([]string{err.Error()})
				}
			}
			// ToolArgsError → isError result with INVALID_ARGS: the model
			// retries within the same turn, exactly like a schema-validated
			// DefineTool call.
			if violations := tools.ValidateJsonSchemaValue(schema, value, ""); len(violations) > 0 {
				return nil, tools.NewToolArgsError(violations)
			}
			if !canComplete() {
				return nil, NewSubagentError("Process pending messages before submitting structured output.", CodeStructuredOutputPendingInput, nil)
			}
			// Two-phase commit, keyed by THIS execution: later transformable
			// waterfalls may still turn the success into an error.
			attachment.mu.Lock()
			attachment.staged[exec] = &stagedValue{value: value}
			attachment.mu.Unlock()
			exec.ConcludeTurn()
			return map[string]any{"recorded": true}, nil
		},
	}
	if _, err := toolsService.Register(childCtx, definition); err != nil {
		return nil, err
	}
	interpolate := false
	if _, err := prompt.Section(childCtx, systemprompt.PromptSection{
		Name:        "tool:" + STRUCTURED_OUTPUT_TOOL,
		Order:       prompt.GetSectionOrder("STRUCTURED_OUTPUT"),
		Text:        STRUCTURED_OUTPUT_INSTRUCTION,
		Interpolate: &interpolate,
	}); err != nil {
		return nil, err
	}
	// Terminal WITHIN the step. Guards run after the whole pre-execute
	// waterfall and compose monotonically (deny or abstain, never allow), so a
	// later prepended listener cannot resurrect dispatch. Calls that precede
	// capture in the same response remain untouched.
	if _, err := toolsService.Guard(childCtx, func(exec *tools.ToolExecution) *tools.ToolGuardDenial {
		attachment.mu.Lock()
		recorded := attachment.captured != nil || attachment.pending != nil
		attachment.mu.Unlock()
		if !recorded {
			return nil
		}
		return &tools.ToolGuardDenial{Reason: "structured output already recorded: the run is complete, so `" + exec.Name + "` is not executed"}
	}); err != nil {
		return nil, err
	}
	// The capture COMMIT observes the immutable, authoritative result after
	// the complete pipeline and outer error normalization.
	if _, err := tools.OnResult(childCtx, func(exec *tools.ToolExecution, result tools.ToolExecutionResult) error {
		if exec.Name == STRUCTURED_OUTPUT_TOOL {
			attachment.mu.Lock()
			entry, ok := attachment.staged[exec]
			if !ok {
				attachment.mu.Unlock()
				return nil
			}
			delete(attachment.staged, exec)
			if result.IsError {
				attachment.mu.Unlock()
				return nil
			}
			if exec.Parent == nil {
				if attachment.captured == nil {
					attachment.captured = entry
				}
			} else if attachment.captured == nil && attachment.pending == nil {
				entry.parent = exec.Parent
				attachment.pending = entry
			}
			attachment.mu.Unlock()
			return nil
		}
		attachment.mu.Lock()
		defer attachment.mu.Unlock()
		if attachment.pending == nil || attachment.pending.parent != exec.Token {
			return nil
		}
		entry := attachment.pending
		attachment.pending = nil
		if result.IsError {
			return nil
		}
		if attachment.captured == nil {
			attachment.captured = entry
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return attachment, nil
}
