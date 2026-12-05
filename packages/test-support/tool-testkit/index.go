// Port of DSH packages/test-support/tool-testkit/src/index.ts.
//
// Canonical tool-definition fixtures for repository tests. The helpers adapt
// content blocks into a tool's canonical JSON value and delegate execution to
// the production pipeline or registry; they create no context and own no
// plugin registrations.

package tooltestkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// contentValueSchema is DSH's `CONTENT_VALUE_SCHEMA`:
// `{ type: 'array', items: { type: 'json' } }`.
var contentValueSchema = tools.ValueSchemaSpec{
	Type:  "array",
	Items: &tools.ValueSchemaSpec{Type: "json"},
}

// ContentToolFixtureOptions are the options of DefineContentToolFixture: the
// ordinary DefineTool fields whose canonical value is the rendered content
// array.
type ContentToolFixtureOptions[A any] struct {
	Name        string
	Description string
	Parameters  tools.ParameterSchemaSpec
	// DeferLoading requests deferred loading of the definition.
	DeferLoading bool
	// TimeoutMs is an optional positive cooperative timeout budget (0 = none).
	TimeoutMs float64
	// Guidance is existing prompt guidance.
	Guidance *tools.ToolGuidance
	// IsConcurrencySafe is the pure classifier for sibling overlap.
	IsConcurrencySafe func(args A) bool
	// PresentCall is the pure pending-state presenter.
	PresentCall func(args A) tools.ToolCallView
	// PresentResult is the pure completed-state presenter.
	PresentResult func(args A, result tools.ToolResult) tools.ToolResultView
	// Execute produces the fixture's content blocks as its canonical value.
	Execute func(args A, exec *tools.ToolExecution) ([]llm.ContentBlock, error)
}

// DefineContentToolFixture defines a test fixture that deliberately uses its
// content blocks as the canonical JSON value. Product tools must declare
// domain-owned DTOs instead.
//
// DSH implements this with `defineTool({ output: { schema, render } })`; Go's
// typed DefineTool decodes the canonical value back into []llm.ContentBlock,
// which is exactly what the fixture produced, so render can return it as is.
func DefineContentToolFixture[A any](options ContentToolFixtureOptions[A]) (*tools.ToolDefinition, error) {
	execute := options.Execute
	if execute == nil {
		return nil, fmt.Errorf("tool-testkit: fixture %q needs an execute body", options.Name)
	}
	return tools.DefineTool(tools.DefineToolOptions[A, []llm.ContentBlock]{
		Name:              options.Name,
		Description:       options.Description,
		Parameters:        options.Parameters,
		DeferLoading:      options.DeferLoading,
		TimeoutMs:         options.TimeoutMs,
		Guidance:          options.Guidance,
		IsConcurrencySafe: options.IsConcurrencySafe,
		PresentCall:       options.PresentCall,
		PresentResult:     options.PresentResult,
		Output: tools.DefineToolOutput[A, []llm.ContentBlock]{
			Schema: contentValueSchema,
			Render: func(_ A, value []llm.ContentBlock) []llm.ContentBlock { return value },
		},
		Execute: execute,
	})
}

// runStages prepares, dispatches when policy allows, and completes one
// invocation.
func runStages(pipeline *tools.ToolExecutionPipeline, input tools.ToolExecutionInput) (tools.ToolExecutionResult, error) {
	prepared := pipeline.Prepare(input)
	if prepared.Kind == tools.StageDispatch {
		return pipeline.Complete(prepared.Exec, pipeline.Dispatch(prepared.Exec)), nil
	}
	return pipeline.Complete(prepared.Exec, tools.ScheduledToolDispatch{Kind: prepared.Kind, Result: prepared.Result}), nil
}

// ExecuteToolFixture exercises invocation stages directly, preserving parsed
// and nested test inputs. The call resolves the entry ctx.tools.Get() returns,
// so the context needs a selected root; a PTC root resolves only its program
// entry. toolStep, when set, admits only the entries that step declared.
func ExecuteToolFixture(ctx cordis.Context, input tools.ToolExecutionInput) (tools.ToolExecutionResult, error) {
	pipeline, err := tools.NewToolExecutionPipeline(ctx, tools.ToolExecutionSource{
		Get: func(name string, viewing scope.ScopeKey, step *tools.ToolStep) (*tools.ToolDefinition, error) {
			service, ok := cordis.Get(ctx, tools.Key)
			if !ok || service == nil {
				return nil, errors.New("tool-testkit: the tools service is missing")
			}
			definition, err := service.Get(name, viewing)
			if err != nil {
				return nil, err
			}
			if definition == nil {
				return nil, nil
			}
			if step != nil && !step.Declares(definition) {
				return nil, nil
			}
			return definition, nil
		},
	})
	if err != nil {
		return tools.ToolExecutionResult{}, err
	}
	return runStages(pipeline, input)
}

// ExecuteDefinitionFixture exercises invocation stages for one known
// definition without a registry lookup, such as a program binding under a PTC
// root, which ctx.tools.Get() does not resolve.
func ExecuteDefinitionFixture(ctx cordis.Context, definition *tools.ToolDefinition, input tools.ToolExecutionInput) (tools.ToolExecutionResult, error) {
	pipeline, err := tools.NewToolExecutionPipeline(ctx, tools.ToolExecutionSource{
		Get: func(name string, _ scope.ScopeKey, _ *tools.ToolStep) (*tools.ToolDefinition, error) {
			if definition != nil && name == definition.Name {
				return definition, nil
			}
			return nil, nil
		},
	})
	if err != nil {
		return tools.ToolExecutionResult{}, err
	}
	return runStages(pipeline, input)
}

// ModelToolFixtureInput is the slice of ToolExecutionInput
// ExecuteModelToolFixture forwards (DSH's `Pick<...>`).
type ModelToolFixtureInput struct {
	CallID llm.ToolCallID
	Name   string
	// Arguments are the raw JSON arguments (nil is not JSON, as DSH's
	// JSON.stringify(undefined) is not a string).
	Arguments json.RawMessage
	Signal    context.Context
	Agent     agent.Agent
	ToolStep  *tools.ToolStep
}

// ExecuteModelToolFixture runs one raw call through ctx.tools.Execute()
// without root Session logging.
func ExecuteModelToolFixture(ctx cordis.Context, input ModelToolFixtureInput) (tools.ToolExecutionResult, error) {
	if len(input.Arguments) == 0 {
		return tools.ToolExecutionResult{}, errors.New("Model tool fixture arguments must encode as JSON")
	}
	service, ok := cordis.Get(ctx, tools.Key)
	if !ok || service == nil {
		return tools.ToolExecutionResult{}, errors.New("tool-testkit: the tools service is missing")
	}
	batch, err := service.Execute(tools.ToolBatchInput{
		Calls:    []llm.ContentBlock{llm.ToolCallBlock(input.CallID, input.Name, string(input.Arguments))},
		Signal:   input.Signal,
		Agent:    input.Agent,
		ToolStep: input.ToolStep,
	})
	if err != nil {
		return tools.ToolExecutionResult{}, err
	}
	if len(batch.Results) == 0 {
		return tools.ToolExecutionResult{}, errors.New("ctx.tools.execute() omitted the model tool fixture result")
	}
	return batch.Results[0].Result, nil
}

// StepToolAssembly is the parts of a prompt assembly that name the tools one
// model step can call.
type StepToolAssembly struct {
	Tools    []llm.ToolSchema
	Sections []PromptSection
}

// PromptSection is one named prompt section.
type PromptSection struct {
	Name string
	Text string
}

// toolArgsMember matches one `ToolArgsMap` member line.
var toolArgsMember = regexp.MustCompile(`(?m)^ {2}("(?:[^"\\]|\\.)*"|[A-Za-z_$][\w$]*)\??: `)

// toolArgsBlock extracts the `interface ToolArgsMap { ... }` body.
var toolArgsBlock = regexp.MustCompile(`(?ms)^interface ToolArgsMap \{\n([\s\S]*?)\n\}$`)

// StepToolNames lists the tools one assembled model step can call: its
// declared entries, or, when the step declares a PTC program entry, the
// bindings its `tools:sdk` section declares in ToolArgsMap. Names are sorted.
func StepToolNames(assembly StepToolAssembly) ([]string, error) {
	sdk := ""
	for _, section := range assembly.Sections {
		if section.Name == "tools:sdk" {
			sdk = section.Text
			break
		}
	}
	names := make([]string, 0, len(assembly.Tools))
	if sdk == "" {
		for _, tool := range assembly.Tools {
			names = append(names, tool.Name)
		}
		sort.Strings(names)
		return names, nil
	}
	block := toolArgsBlock.FindStringSubmatch(sdk)
	if len(block) < 2 {
		return names, nil
	}
	for _, match := range toolArgsMember.FindAllStringSubmatch(block[1], -1) {
		key := match[1]
		if strings.HasPrefix(key, `"`) {
			var decoded string
			if err := json.Unmarshal([]byte(key), &decoded); err != nil {
				return nil, err
			}
			names = append(names, decoded)
			continue
		}
		names = append(names, key)
	}
	sort.Strings(names)
	return names, nil
}
