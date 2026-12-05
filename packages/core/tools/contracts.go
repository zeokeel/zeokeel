// Port of DSH packages/core/tools/src/contracts.ts.
//
// Tool definitions and invocation data shared by tool registries.

package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// RunCodeName is the reserved model-facing program transport name.
const RunCodeName = "run_code"

// ToolOutputDefinition is the tool-owned canonical output contract used after
// the body returns a JSON value.
type ToolOutputDefinition struct {
	// Schema is the raw supported JSON Schema enforced against every
	// successful canonical value.
	Schema *JsonSchemaNode
	// Render is the pure projection from validated arguments and value to
	// Native/model content. An error (or panic) fails the call as invalid
	// output.
	Render func(args, value json.RawMessage) ([]llm.ContentBlock, error)
	// PresentationMeta is the optional pure replayable presentation
	// projection; its result must be lossless JSON.
	PresentationMeta func(args, value json.RawMessage) (any, error)
}

// ToolGuidance is a literal system prompt section that ToolsService.Register
// registers with a tool and renders only while the viewing scope's
// registrations resolve the tool's definition. New tools put what the model
// needs into their description and parameter descriptions instead.
type ToolGuidance struct {
	// Section names the section; "" is `tool:<name>`. Tools naming the same
	// section share it.
	Section string
	// Order is the named section placement (systemPrompt section order name).
	Order string
	// Text is the literal section text, unless TextFunc is set.
	Text string
	// TextFunc provides the text from the names of the section's tools the
	// viewing scope's registrations resolve, in name order.
	TextFunc func(available []string) string
	// Retirement is the notice for Sessions that saw the section once no
	// registration of it remains (nil = default notice).
	Retirement *string
}

// ToolDefinition is a registered tool: its schema plus the execution
// function. Definitions are compared by pointer identity.
type ToolDefinition struct {
	llm.ToolSchema
	// Output is the mandatory canonical output declaration.
	Output ToolOutputDefinition
	// Execute runs one accepted call and returns only its canonical
	// lossless-JSON value (any Go value encoding/json encodes, or raw JSON as
	// json.RawMessage). Work must observe exec.Signal and return only after
	// its owned work reaches quiescence. A panic is a thrown failure.
	Execute func(args json.RawMessage, exec *ToolExecution) (any, error)
	// ProjectContent installs execution-prepared content before
	// `tools/post-execute`; nil return preserves the renderer output.
	ProjectContent func(exec *ToolExecution, result *ToolExecutionResult) []llm.ContentBlock
	// FinalizeContent is the synchronous last-mile transform for
	// model-facing content, invoked exactly once for every normalized
	// outcome; nil return preserves the content. It must not panic.
	FinalizeContent func(exec *ToolExecution, result *ToolExecutionResult) []llm.ContentBlock
	// TimeoutMs is the cooperative tool-call timeout budget in milliseconds
	// (0 = no deadline). Never sent to the model.
	TimeoutMs float64
	// Guidance is existing system prompt guidance shown while the viewing
	// scope's registrations resolve this definition (ToolsService only).
	Guidance *ToolGuidance
	// IsConcurrencySafe classifies overlap with sibling calls. Only true
	// opts in; nil, a panic, and false are exclusive.
	IsConcurrencySafe func(args json.RawMessage) bool
	// PresentCall presents the pending state (nil return = generic).
	PresentCall func(args json.RawMessage) ToolCallView
	// PresentResult presents the completed state (nil return = keep the
	// pending title and render the raw content).
	PresentResult func(args json.RawMessage, result ToolResult) ToolResultView
	// SchemaProjection (Go-only) supplies the model-facing description and
	// parameters whenever the schema is projected (DSH: enumerable
	// `description`/`parameters` getters installed on the definition, as the
	// PTC program entry does); nil uses the static ToolSchema fields. An
	// error fails the projection.
	SchemaProjection func() (description string, parameters json.RawMessage, err error)
}

// ToolCompositionError is a tool name that resolves to more than one
// candidate in the scope that decides it, or a registry inclusion that
// reaches the registry being queried.
type ToolCompositionError struct{ *dsherror.HarnessError }

// NewToolCompositionError builds the error.
func NewToolCompositionError(message string) *ToolCompositionError {
	return &ToolCompositionError{dsherror.Named("ToolCompositionError", message, "INVALID_TOOL_COMPOSITION", nil)}
}

// ToolResult is the completed outcome handed to ToolDefinition.PresentResult.
type ToolResult struct {
	// Content is the final model-facing content (or the rendered error text).
	Content []llm.ContentBlock `json:"content"`
	// IsError reports whether the call failed.
	IsError bool `json:"isError"`
	// Meta is the tool-private presentation payload (nil = absent).
	Meta json.RawMessage `json:"meta,omitempty"`
}

// executionToken is the opaque identity behind ToolExecutionToken.
type executionToken struct{ _ byte }

// ToolExecutionToken is an opaque call identity that permits correlation
// without exposing mutable execution state (compare with ==).
type ToolExecutionToken = *executionToken

// ToolExecutionInput is the parsed input to the shared invocation pipeline;
// the pipeline adds its own token to form a ToolExecution.
type ToolExecutionInput struct {
	CallID llm.ToolCallID
	// RootCallID is the root model-requested call owning this execution
	// tree; "" for a root execution.
	RootCallID llm.ToolCallID
	Name       string
	// Schema is the binding-time tool schema of a PTC inner call (nil = absent).
	Schema *llm.ToolSchema
	// Arguments are the parsed arguments as lossless JSON.
	Arguments json.RawMessage
	// Agent is the agent on whose behalf the call runs (nil = standalone).
	Agent agent.Agent
	// ToolStep is the model step whose declarations admit this call (nil =
	// the registry's current entries).
	ToolStep *ToolStep
	// Parent is the opaque token of the enclosing program execution (nil =
	// a model-direct call).
	Parent ToolExecutionToken
	// Signal is the required caller-owned cancellation.
	Signal context.Context
}

// ToolExecutionMode is the scheduling mode of one pending call.
type ToolExecutionMode struct {
	// Kind is "parallel" or "exclusive".
	Kind string
}

// The execution mode kinds.
const (
	ModeParallel  = "parallel"
	ModeExclusive = "exclusive"
)

// ToolExecution is one pending tool call inside the executor pipeline (DSH
// ToolExecution, ToolDispatchExecution and ToolRunContext are one Go type).
// Its identity fields are fixed by the pipeline; only Signal may be
// replaced, by a `tools/execute` wrapper for its delegated lifetime. Tool
// bodies receive it as their run context (DeferContext, ConcludeTurn).
type ToolExecution struct {
	CallID llm.ToolCallID
	// RootCallID is resolved for every root and nested execution.
	RootCallID llm.ToolCallID
	Name       string
	Schema     *llm.ToolSchema
	// Arguments are the snapshotted arguments (nil when they were not
	// lossless JSON; such a call fails before policy).
	Arguments json.RawMessage
	Agent     agent.Agent
	ToolStep  *ToolStep
	Parent    ToolExecutionToken
	// Token is the executor-assigned identity.
	Token ToolExecutionToken
	// Definition is the definition the registry resolved before policy;
	// nil when none was visible (the call fails as UNKNOWN_TOOL).
	Definition *ToolDefinition
	// Signal is the cancellation visible to the next wrapper or tool body.
	Signal context.Context

	state *executionState
}

// executionState is the pipeline-owned state DSH keeps in WeakMaps keyed by
// the execution object.
type executionState struct {
	mu               sync.Mutex
	deferredContexts []llm.Message
	concludes        bool
	callerSignal     context.Context
	bodyInvoked      bool
	finalizer        func(exec *ToolExecution, result *ToolExecutionResult) []llm.ContentBlock
	projector        func(exec *ToolExecution, result *ToolExecutionResult) []llm.ContentBlock
	hasProjector     bool
}

// DeferContext defers one context until this tool's final result reaches the
// agent loop; contexts keep their source and are emitted in call order.
func (e *ToolExecution) DeferContext(context llm.Message) {
	if e.state == nil {
		return
	}
	e.state.mu.Lock()
	e.state.deferredContexts = append(e.state.deferredContexts, context)
	e.state.mu.Unlock()
}

// ConcludeTurn marks a successful final result as terminal for the current
// agent turn.
func (e *ToolExecution) ConcludeTurn() {
	if e.state == nil {
		return
	}
	e.state.mu.Lock()
	e.state.concludes = true
	e.state.mu.Unlock()
}

// ToolName is the called tool name (the `fs/*` actor view `actor.name`).
func (e *ToolExecution) ToolName() string { return e.Name }

// AgentSession is the calling agent's Session, or nil (the `fs/*` actor
// view `actor.agent?.session`).
func (e *ToolExecution) AgentSession() any {
	if e.Agent == nil {
		return nil
	}
	s := e.Agent.Session()
	if s == nil {
		return nil
	}
	return s
}

// Canonical error codes for cancellation.
const (
	// ToolAborted is cancellation after a tool body was invoked.
	ToolAborted = "ABORTED"
	// ToolAbortedBeforeDispatch is cancellation before a tool body was invoked.
	ToolAbortedBeforeDispatch = "ABORTED_BEFORE_DISPATCH"
)

// ToolErrorInfo is structured error metadata for a failed tool call.
type ToolErrorInfo struct {
	Name string `json:"name"`
	Code string `json:"code"`
	// Reason is optional raw user-facing detail ("" = absent).
	Reason string `json:"reason,omitempty"`
}

// ToolFailure is the canonical failure detail.
type ToolFailure struct {
	// Message is the human-readable failure without the `Error: ` envelope.
	Message string `json:"message"`
	// Info is the internal error class/code (nil = absent).
	Info *ToolErrorInfo `json:"info,omitempty"`
}

// ToolNotFoundError is a call that names no definition its caller may
// execute (code UNKNOWN_TOOL).
type ToolNotFoundError struct{ *dsherror.HarnessError }

// NewToolNotFoundError builds the error; callable lists the entries the
// caller can call directly when the name is reachable only through them.
func NewToolNotFoundError(toolName string, callable []string) *ToolNotFoundError {
	message := fmt.Sprintf("unknown tool %q", toolName)
	if len(callable) > 0 {
		message = fmt.Sprintf("unknown tool %q; tools you can call directly: %s", toolName, strings.Join(callable, ", "))
	}
	return &ToolNotFoundError{dsherror.Named("ToolNotFoundError", message, "UNKNOWN_TOOL", nil)}
}

// ToolContextUnavailableError is thrown by a tool body when its composition
// or call lacks context the tool requires.
type ToolContextUnavailableError struct{ *dsherror.HarnessError }

// NewToolContextUnavailableError builds the error.
func NewToolContextUnavailableError(message string, cause error) *ToolContextUnavailableError {
	return &ToolContextUnavailableError{dsherror.Named("ToolContextUnavailableError", message, ToolContextUnavailable, cause)}
}

// ToolOutputError is a tool body or post-policy value that violates its
// declared output.
type ToolOutputError struct {
	*dsherror.HarnessError
	Violations []string
}

// NewToolOutputError builds the error.
func NewToolOutputError(toolName string, violations []string) *ToolOutputError {
	return &ToolOutputError{
		HarnessError: dsherror.Named("ToolOutputError", fmt.Sprintf("tool %q returned invalid output: %s", toolName, strings.Join(violations, "; ")), "INVALID_TOOL_OUTPUT", nil),
		Violations:   violations,
	}
}

// ToolExecutionResult is the discriminated, execution-local outcome of one
// tool call. A success carries Value (never Error); a failure carries Error
// (never Value or ConcludesTurn).
type ToolExecutionResult struct {
	IsError bool
	// Value is the execution-local canonical value of a success; omitted
	// from durable events.
	Value   json.RawMessage
	Content []llm.ContentBlock
	Error   *ToolFailure
	// Meta is the presentation projection (nil = absent).
	Meta               json.RawMessage
	AdditionalContexts []llm.Message
	// ConcludesTurn stops the agent loop after committing this success.
	ConcludesTurn bool

	// canonical is the dispatch token that normalized this result.
	canonical ToolExecutionToken
}

// PreToolDecision kinds.
const (
	DecisionAllow  = "allow"
	DecisionDeny   = "deny"
	DecisionCancel = "cancel"
	DecisionAsk    = "ask"
)

// PreToolDecision is the pre-dispatch decision: allow, deny (Reason and
// optional Info), cancel, or ask (optional Reason and DisplayReason, which
// requires `en`).
type PreToolDecision struct {
	Kind          string
	Reason        string
	Info          *ToolErrorInfo
	DisplayReason map[string]string
}

// AllowDecision is `{kind: 'allow'}`.
func AllowDecision() PreToolDecision { return PreToolDecision{Kind: DecisionAllow} }

// DenyDecision is `{kind: 'deny', reason, info?}`.
func DenyDecision(reason string, info *ToolErrorInfo) PreToolDecision {
	return PreToolDecision{Kind: DecisionDeny, Reason: reason, Info: info}
}

// CancelDecision is `{kind: 'cancel'}`.
func CancelDecision() PreToolDecision { return PreToolDecision{Kind: DecisionCancel} }

// AskDecision is `{kind: 'ask', reason?, displayReason?}` ("" reason = absent).
func AskDecision(reason string, displayReason map[string]string) PreToolDecision {
	return PreToolDecision{Kind: DecisionAsk, Reason: reason, DisplayReason: displayReason}
}

// PostToolDecision kinds.
const (
	DecisionAccept = "accept"
	DecisionBlock  = "block"
)

// PostToolDecision is the post-dispatch decision: accept (optionally
// replacing Content or Value, never both), or block with corrective Feedback
// and optional Info. Either may attach AdditionalContexts.
type PostToolDecision struct {
	Kind string
	// Content replaces the projection of an accept (nil = keep).
	Content []llm.ContentBlock
	// Value replaces the canonical value of an accept when HasValue.
	Value    any
	HasValue bool
	// Feedback is the corrective content of a block.
	Feedback           []llm.ContentBlock
	Info               *ToolErrorInfo
	AdditionalContexts []llm.Message
}

// AcceptDecision is `{kind: 'accept'}`.
func AcceptDecision() PostToolDecision { return PostToolDecision{Kind: DecisionAccept} }

// ToolRestriction is a per-scope filter over inherited tools (nil = absent).
type ToolRestriction struct {
	Allow []string
	Deny  []string
}

// ToolGuardDenial is a guard denial: the model-facing reason and optional
// structured error identity.
type ToolGuardDenial struct {
	Reason string
	Info   *ToolErrorInfo
}

// ToolGuard is a monotonic execution guard evaluated after every
// `tools/pre-execute` listener and before the tool body; nil leaves the
// call allowed.
type ToolGuard func(execution *ToolExecution) *ToolGuardDenial
