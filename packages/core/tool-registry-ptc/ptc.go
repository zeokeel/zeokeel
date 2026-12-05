// Port of DSH packages/core/tool-registry-ptc/src/ptc.ts.
//
// Shared program transport. Programs call their admitted tools through
// nested executions scheduled under the native concurrency contract; each
// sub-dispatch is logged for reconstruction, while only the outer curated
// result enters model history.

package toolregistryptc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// RunCodeName is the model-facing name of the PTC mode tool.
const RunCodeName = tools.RunCodeName

// runCodeFlavor is the tool and code-parameter descriptions for one program
// format.
type runCodeFlavor struct {
	description     string
	codeDescription string
}

// newRunCodeFlavor keeps tool-call rules here; the runtime owns evaluation
// syntax and state retention.
func newRunCodeFlavor(language, outputInstruction, programDescription, codeDescription string) runCodeFlavor {
	if programDescription == "" {
		programDescription = "the program to execute"
		codeDescription = "The " + language + " program to execute, following this tool's execution instructions."
	}
	return runCodeFlavor{
		description: "Execute a " + language + " program against the available tools. Takes two required arguments: " +
			"`code`, " + programDescription + ", and `description`, a short summary of what the program does. " +
			"Call tools as `await tools.name(args)` per the declarations in the system prompt. " +
			outputInstruction,
		codeDescription: codeDescription,
	}
}

const typescriptOutputInstruction = "Show selected text and images with inspect(...values)."

var (
	typescriptFlavor         = newRunCodeFlavor("TypeScript", typescriptOutputInstruction, "", "")
	typescriptFunctionFlavor = newRunCodeFlavor("TypeScript", typescriptOutputInstruction,
		"the BODY of an async function (erasable syntax only; top-level `await` and `return` work)",
		"The program: the body of an async TypeScript function.")
)

// RequirePtcRuntime reads the active runtime, rejecting missing providers
// and unsupported languages.
func RequirePtcRuntime(ctx cordis.Context) (ptcruntime.PtcRuntime, error) {
	runtime, ok := cordis.Get(ctx, ptcruntime.Key)
	if !ok || runtime == nil {
		return nil, tools.NewToolContextUnavailableError("dsh-tools: mode \"ptc\" requires a PTC runtime — load a ctx.ptcRuntime implementation (e.g. @deepseek-ai/dsh-ptc-runtime-node) or load @deepseek-ai/dsh-tool-registry-native", nil)
	}
	return RequireRuntimeLanguage(runtime)
}

// RequireRuntimeLanguage rejects providers whose source language the
// registry cannot present (anything but TypeScript).
func RequireRuntimeLanguage(runtime ptcruntime.PtcRuntime) (ptcruntime.PtcRuntime, error) {
	if runtime.Language() != "typescript" {
		return nil, tools.NewToolContextUnavailableError("dsh-tools: unsupported PTC runtime language "+jsonStringify(runtime.Language())+"; use a TypeScript provider (language: \"typescript\")", nil)
	}
	return runtime, nil
}

// runCodeDescriptionParamDescription is the shared UI-label description.
const runCodeDescriptionParamDescription = "Clear, concise description of what this program does in active voice, " +
	"5-10 words (shown in the UI). " +
	"Examples: \"Count TODO markers across packages\"; " +
	"\"Read failing test and its fixture\"; \"Rename config key in every cordis.yml\"."

const (
	timeoutMsDescription          = "Positive elapsed-time budget in milliseconds, capped by the deployment maximum."
	sandboxPermissionsDescription = "Wider sandbox mode for this complete program execution; requires justification and approval."
	justificationDescription      = "Reason this complete program needs wider access, shown to the user for approval. Use the language of the user’s current request."
)

func escalationEnum() []any {
	values := make([]any, len(sandbox.ESCALATION_TARGETS))
	for index, mode := range sandbox.ESCALATION_TARGETS {
		values[index] = mode
	}
	return values
}

// runCodeControls are the static control parameters.
func runCodeControls() tools.ParameterSchemaSpec {
	return tools.ParameterSchemaSpec{
		tools.Prop("timeoutMs", tools.ValueSchemaSpec{Type: "number", Description: timeoutMsDescription}),
		tools.Prop("sandbox_permissions", tools.ValueSchemaSpec{Type: "string", Enum: escalationEnum(), Description: sandboxPermissionsDescription}),
		tools.Prop("justification", tools.ValueSchemaSpec{Type: "string", Description: justificationDescription}),
	}
}

// jsNumber renders a number the way JavaScript template literals do.
func jsNumber(value float64) string {
	if value == math.Trunc(value) && math.Abs(value) < 1e21 {
		return strconv.FormatFloat(value, 'f', -1, 64)
	}
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func controlParameters(runtime ptcruntime.PtcRuntime) tools.ParameterSchemaSpec {
	spec := tools.ParameterSchemaSpec{}
	if timeout := runtime.Timeout(); timeout != nil {
		spec = append(spec, tools.Prop("timeoutMs", tools.ValueSchemaSpec{Type: "number",
			Description: "Positive elapsed-time budget in milliseconds, including nested tool and approval waits. Default " + jsNumber(timeout.DefaultMs) + "; capped at " + jsNumber(timeout.MaxMs) + ". Zero does not disable the deadline."}))
	}
	if runtime.SandboxMode() != "" {
		spec = append(spec,
			tools.Prop("sandbox_permissions", tools.ValueSchemaSpec{Type: "string", Enum: escalationEnum(), Description: sandboxPermissionsDescription}),
			tools.Prop("justification", tools.ValueSchemaSpec{Type: "string", Description: justificationDescription}))
	}
	return spec
}

func escalationGuidance(mode sandbox.SandboxMode) string {
	if mode == "" {
		return ""
	}
	return " A sandbox escalation approves this complete program for one execution only. Nested tools retain their own policies and approvals. Request wider access only after evidence of a denial. Earlier effects may already have completed: inspect them before explicitly retrying. Programs are never replayed automatically."
}

// resolveFlavor matches schema text to the runtime program syntax.
func resolveFlavor(runtime ptcruntime.PtcRuntime) runCodeFlavor {
	if runtime.ProgramFormat() == ptcruntime.FormatFunctionBody {
		return typescriptFunctionFlavor
	}
	return typescriptFlavor
}

// jsonNormalizeArgs snapshots one binding call's argument as lossless JSON,
// then detaches a second copy so dispatch and logging stay independent.
func jsonNormalizeArgs(value any) (dispatched, logged json.RawMessage, err error) {
	if value == nil {
		return nil, nil, errors.New("tool arguments must be lossless JSON (call the tool with an arguments object, e.g. `{}`)")
	}
	if !losslessJSON(value) {
		return nil, nil, errors.New("tool arguments must be lossless JSON: value is not lossless JSON")
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, nil, fmt.Errorf("tool arguments must be lossless JSON: %s", err.Error())
	}
	return json.RawMessage(encoded), json.RawMessage(append([]byte(nil), encoded...)), nil
}

// losslessJSON rejects non-finite and negative-zero numbers.
func losslessJSON(value any) bool {
	switch typed := value.(type) {
	case float64:
		return !math.IsInf(typed, 0) && !math.IsNaN(typed) && !(typed == 0 && math.Signbit(typed))
	case []any:
		for _, item := range typed {
			if !losslessJSON(item) {
				return false
			}
		}
	case map[string]any:
		for _, item := range typed {
			if !losslessJSON(item) {
				return false
			}
		}
	}
	return true
}

// isCancellation is whether a failure is the caller's cancellation rather
// than a failure of its own.
func isCancellation(err error, signal context.Context) bool {
	if signal.Err() == nil {
		return false
	}
	if cause := context.Cause(signal); cause != nil && errors.Is(err, cause) {
		return true
	}
	var named interface{ ErrorName() string }
	if errors.As(err, &named) && named.ErrorName() == "AbortError" {
		return true
	}
	return errors.Is(err, context.Canceled)
}

// RunCodeOutput is the canonical value returned by the outer PTC mode
// transport.
type RunCodeOutput struct {
	Logs            []string                  `json:"logs"`
	OutputTruncated bool                      `json:"outputTruncated,omitempty"`
	Sandbox         *ptcruntime.PtcRunSandbox `json:"sandbox,omitempty"`
}

// renderRunOutput renders captured text, selected images, and the applied
// file policy in emission order; output nil uses the logs as text.
func renderRunOutput(value RunCodeOutput, guidance string, output []ptcruntime.PtcOutput, toolName string) []llm.ContentBlock {
	if output == nil {
		for _, text := range value.Logs {
			output = append(output, ptcruntime.PtcOutput{Type: "text", Text: text})
		}
	}
	content := []llm.ContentBlock{}
	appendText := func(text string) {
		if text != "" {
			content = append(content, llm.TextBlock(text))
		}
	}
	var remaining strings.Builder
	for _, block := range output {
		if block.Type == "text" {
			remaining.WriteString(block.Text)
			continue
		}
		appendText(remaining.String())
		remaining.Reset()
		if block.Attachment != nil {
			content = append(content, llm.ImageBlock(*block.Attachment))
		}
	}
	appendText(remaining.String())
	details := []string{}
	if value.OutputTruncated {
		details = append(details, "Program completed. Output was truncated; read current state for missing information without repeating completed actions.")
	}
	if value.Sandbox != nil && value.Sandbox.Enforcement == "partial" {
		details = append(details, "File sandbox enforcement is partial on this host.")
	}
	if value.Sandbox != nil && value.Sandbox.Denied {
		details = append(details, "The "+value.Sandbox.Mode+" file sandbox denied an operation."+guidance)
	}
	appendText(strings.Join(details, "\n"))
	if len(content) == 0 {
		return []llm.ContentBlock{llm.TextBlock("(" + toolName + " completed with no output)")}
	}
	return content
}

// resolveWorkingDirectory: unowned programs do not require Session
// directory state.
func resolveWorkingDirectory(ctx cordis.Context, exec *tools.ToolExecution, signal context.Context) (string, error) {
	if exec.Agent == nil {
		return "", nil
	}
	directories, ok := cordis.Get(ctx, workingdirectory.Key)
	if !ok || directories == nil {
		return "", tools.NewToolContextUnavailableError("dsh-tools: run_code with an Agent requires workingDirectory", nil)
	}
	return directories.Ensure(signal, exec.Agent)
}

// ProgramEntrySpec is the program entry a PTC registry exposes and the
// bindings its programs call.
type ProgramEntrySpec struct {
	// Name is the model-facing entry name.
	Name string
	// Description is capability instructions replacing the runtime's default
	// entry description (nil = default).
	Description *string
	// Runtime is the runtime for the next program; it fails when no
	// supported runtime is available.
	Runtime func() (ptcruntime.PtcRuntime, error)
	// SandboxMode is the sandbox mode of the current runtime for model-facing
	// guidance, "" when none is loaded.
	SandboxMode func() sandbox.SandboxMode
	// Bindings are the bindings one program call receives, pinned to the
	// call's model step when it has one.
	Bindings func(exec *tools.ToolExecution) ([]*tools.ToolDefinition, error)
}

// resolveSandboxPolicy resolves standing authority for a runtime that
// enforces file policy.
func resolveSandboxPolicy(ctx cordis.Context, exec *tools.ToolExecution) (sandbox.SandboxExecutionPolicy, error) {
	policy, ok := cordis.Get(ctx, sandboxpolicy.Key)
	if !ok || policy == nil {
		return sandbox.SandboxExecutionPolicy{}, tools.NewToolContextUnavailableError("dsh-tools: confined PTC runtime requires sandboxPolicy", nil)
	}
	request := sandboxpolicy.SandboxPolicyRequest{}
	if exec.Agent != nil {
		request.Session = exec.Agent.Session()
	}
	return policy.Resolve(request)
}

// approvalAdapter routes escalation asks through `ctx.approval`.
type approvalAdapter struct{ service *userapproval.ApprovalService }

func (a approvalAdapter) Request(req sandbox.EscalationRequestArgs) (sandbox.EscalationOutcome, error) {
	requester, _ := req.Agent.(agent.Agent)
	reason := req.Reason
	outcome, err := a.service.Request(userapproval.ApprovalRequest{
		Agent: requester, ToolName: req.ToolName, CallID: llm.ToolCallID(req.CallID),
		Reason: &reason, DisplayReason: req.DisplayReason, Signal: req.Signal,
	})
	return string(outcome), err
}

// settledReason is the string abort reason `<tool> settled`.
type settledReason struct{ text string }

func (r *settledReason) Error() string { return r.text }

// reasonString is JavaScript String(signal.reason).
func reasonString(reason error) string {
	if reason == nil {
		return "undefined"
	}
	var settled *settledReason
	if errors.As(reason, &settled) {
		return settled.text
	}
	name := "Error"
	var named interface{ ErrorName() string }
	if errors.As(reason, &named) {
		name = named.ErrorName()
	}
	return name + ": " + reason.Error()
}

type inspection struct {
	value   *RunCodeOutput
	failure *tools.ToolFailure
	content []llm.ContentBlock
	output  []ptcruntime.PtcOutput
}

type runCodeArgs struct {
	Code               string   `json:"code"`
	Description        string   `json:"description"`
	TimeoutMs          *float64 `json:"timeoutMs,omitempty"`
	SandboxPermissions *string  `json:"sandbox_permissions,omitempty"`
	Justification      *string  `json:"justification,omitempty"`
}

// transport is the state shared by one program entry's executions.
type transport struct {
	ctx                  cordis.Context
	executor             *tools.ToolExecutionPipeline
	tools                *tools.ToolsService
	logger               *cordis.Logger
	maxSubCallsPerMinute int
	maxParallel          int
	calls                *PtcCalls
	entry                ProgramEntrySpec

	mu          sync.Mutex
	inspections map[*tools.ToolExecution]*inspection
	stateOwners map[agent.Agent]map[ptcruntime.PtcRuntime]bool
}

// shapeDispatchLog runs the log-content waterfall; a failed listener keeps
// the settled content and cannot fail the dispatch.
func (t *transport) shapeDispatchLog(dispatch *PtcDispatchLog) (content []llm.ContentBlock) {
	defer func() {
		if r := recover(); r != nil {
			t.logger.Warn(fmt.Sprintf("tools: ptc-dispatch-log listener failed for %s: %s; logging the original settled content", dispatch.Name, tools.ToolErrorMessage(r)), nil)
			content = dispatch.Content
		}
	}()
	var key scope.ScopeKey
	if dispatch.Agent != nil {
		key = dispatch.Agent
	}
	raw := t.ctx.WaterfallAsync(context.Background(), EventPtcDispatchLog,
		[]cordis.Value{scope.ScopeTarget(t.tools, key), dispatch},
		func(context.Context, []cordis.Value) cordis.Value {
			return dispatchLogResult{content: dispatch.Content}
		})
	result, _ := raw.(dispatchLogResult)
	if result.err != nil {
		t.logger.Warn(fmt.Sprintf("tools: ptc-dispatch-log listener failed for %s: %s; logging the original settled content", dispatch.Name, tools.ToolErrorMessage(result.err)), nil)
		return dispatch.Content
	}
	if result.content == nil {
		return dispatch.Content
	}
	return result.content
}

// readableImage is the program image of one stored image, nil when the
// program filesystem cannot read it.
func (t *transport) readableImage(ref llm.ImageAttachmentRef) (*ptcruntime.PtcImage, error) {
	attachments, ok := cordis.Get(t.ctx, attachment.Key)
	files, ok2 := cordis.Get(t.ctx, fs.Key)
	if !ok || !ok2 || attachments == nil || files == nil {
		return nil, nil
	}
	paths, ok := attachments.(llm.AttachmentHostPaths)
	if !ok {
		return nil, nil
	}
	access, err := llm.ResolveImageAttachmentAccess(paths, files.ProcessPathFromHostPath, ref)
	if err != nil || access == nil {
		return nil, err
	}
	return ptcruntime.NewPtcImage(access.ReadonlyPath, ref), nil
}

func (t *transport) programImage(ref llm.ImageAttachmentRef) (*ptcruntime.PtcImage, error) {
	image, err := t.readableImage(ref)
	if err != nil {
		return nil, err
	}
	if image == nil {
		return nil, errors.New("Image storage must expose a readable path in the program filesystem")
	}
	return image, nil
}

// CreateRunCodeTransport builds a program transport using the shared
// nested-call scheduler. ctx owns policy listeners and active program
// cleanup; executor is the shared invocation pipeline for nested calls;
// config the validated limits; calls the registry-owned cancellation and
// reset coordination; entry the entry name, description, runtime, and
// program bindings. The definition projects runtime-dependent schema text.
func CreateRunCodeTransport(ctx cordis.Context, executor *tools.ToolExecutionPipeline, config Config, calls *PtcCalls, entry ProgramEntrySpec) (*tools.ToolDefinition, error) {
	service, _ := cordis.Get(ctx, tools.Key)
	t := &transport{
		ctx: ctx, executor: executor, tools: service, logger: ctx.Logger(),
		maxSubCallsPerMinute: config.MaxSubCallsPerMinute, maxParallel: config.MaxParallelSubCalls,
		calls: calls, entry: entry,
		inspections: map[*tools.ToolExecution]*inspection{},
		stateOwners: map[agent.Agent]map[ptcruntime.PtcRuntime]bool{},
	}
	toolName := entry.Name
	sandboxModes := escalationEnum()
	parameters := tools.ParameterSchemaSpec{
		tools.Prop("code", tools.ValueSchemaSpec{Type: "string", Required: true, Description: typescriptFlavor.codeDescription}),
		tools.Prop("description", tools.ValueSchemaSpec{Type: "string", Required: true, Description: runCodeDescriptionParamDescription}),
	}
	parameters = append(parameters, runCodeControls()...)
	definition, err := tools.DefineTool(tools.DefineToolOptions[runCodeArgs, RunCodeOutput]{
		Name: toolName,
		// The projection below supplies the current program format; argument
		// validation uses this static spec.
		Description: typescriptFlavor.description,
		Parameters:  parameters,
		Output: tools.DefineToolOutput[runCodeArgs, RunCodeOutput]{
			Schema: tools.ValueSchemaSpec{
				Type: "object", AdditionalProperties: tools.Bool(false),
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("logs", tools.ValueSchemaSpec{Type: "array", Required: true, Items: &tools.ValueSchemaSpec{Type: "string"}}),
					tools.Prop("outputTruncated", tools.ValueSchemaSpec{Type: "boolean"}),
					tools.Prop("sandbox", tools.ValueSchemaSpec{
						Type: "object", AdditionalProperties: tools.Bool(false),
						Properties: tools.ParameterSchemaSpec{
							tools.Prop("mode", tools.ValueSchemaSpec{Type: "string", Required: true, Enum: append([]any{sandbox.ModeReadOnly}, sandboxModes...)}),
							tools.Prop("denied", tools.ValueSchemaSpec{Type: "boolean", Required: true}),
							tools.Prop("enforcement", tools.ValueSchemaSpec{Type: "string", Enum: []any{"full", "partial"}}),
						},
					}),
				},
			},
			Render: func(_ runCodeArgs, value RunCodeOutput) []llm.ContentBlock {
				return renderRunOutput(value, escalationGuidance(entry.SandboxMode()), nil, toolName)
			},
		},
		Execute: t.execute,
		ProjectContent: func(exec *tools.ToolExecution, result *tools.ToolExecutionResult) []llm.ContentBlock {
			t.mu.Lock()
			selected := t.inspections[exec]
			delete(t.inspections, exec)
			t.mu.Unlock()
			if selected == nil {
				return nil
			}
			if result.IsError {
				if selected.failure == nil || !reflect.DeepEqual(selected.failure, result.Error) || !jsonEqual(selected.content, result.Content) {
					return nil
				}
				return append(append([]llm.ContentBlock{}, result.Content...), renderRunOutput(RunCodeOutput{Logs: []string{}}, "", selected.output, toolName)...)
			}
			if selected.value == nil || !jsonEqual(selected.value, result.Value) {
				return nil
			}
			return renderRunOutput(*selected.value, escalationGuidance(entry.SandboxMode()), selected.output, toolName)
		},
		// The model-authored description is the call's always-visible UI
		// label; the program itself rides rawInput. Deliberately no
		// PresentResult.
		PresentCall: func(args runCodeArgs) tools.ToolCallView {
			return tools.GenericCallView{Title: args.Description, Kind: tools.ToolCallKind("execute"), RawInput: args.Code}
		},
	})
	if err != nil {
		return nil, err
	}
	// Read current runtime instructions and controls whenever the schema is
	// projected.
	definition.SchemaProjection = func() (string, json.RawMessage, error) {
		runtime, err := entry.Runtime()
		if err != nil {
			return "", nil, err
		}
		description := resolveFlavor(runtime).description
		if entry.Description != nil {
			description = *entry.Description
		}
		if instructions := runtime.ExecutionInstructions(); instructions != "" {
			description += " " + instructions
		}
		description += " Each program starts in the Session's current directory. Running programs keep their initial directory." +
			escalationGuidance(runtime.SandboxMode())
		spec := tools.ParameterSchemaSpec{
			tools.Prop("code", tools.ValueSchemaSpec{Type: "string", Required: true, Description: resolveFlavor(runtime).codeDescription}),
			tools.Prop("description", tools.ValueSchemaSpec{Type: "string", Required: true, Description: runCodeDescriptionParamDescription}),
		}
		spec = append(spec, controlParameters(runtime)...)
		schema, err := tools.ParameterSchemaSpecToJsonSchema(spec)
		if err != nil {
			return "", nil, err
		}
		encoded, err := schema.MarshalJSON()
		if err != nil {
			return "", nil, err
		}
		return description, encoded, nil
	}
	return definition, nil
}

// jsonEqual compares two values by their JSON meaning.
func jsonEqual(a, b any) bool {
	decode := func(value any) (any, bool) {
		var raw []byte
		switch typed := value.(type) {
		case json.RawMessage:
			raw = typed
		default:
			encoded, err := json.Marshal(value)
			if err != nil {
				return nil, false
			}
			raw = encoded
		}
		var out any
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, false
		}
		return out, true
	}
	left, ok := decode(a)
	right, ok2 := decode(b)
	return ok && ok2 && reflect.DeepEqual(left, right)
}

func (t *transport) execute(args runCodeArgs, exec *tools.ToolExecution) (RunCodeOutput, error) {
	if strings.TrimSpace(args.Description) == "" {
		return RunCodeOutput{}, tools.NewToolArgsError([]string{"invalid description: expected a non-empty string"})
	}
	runtime, err := t.entry.Runtime()
	if err != nil {
		return RunCodeOutput{}, err
	}
	if exec.Agent == nil || (runtime.SandboxMode() == "" && !runtime.RetainsState()) {
		return t.run(args, exec, runtime, exec.Signal)
	}
	var output RunCodeOutput
	err = t.calls.Run(exec.Agent.Session().ID(), exec.Signal, func() sandbox.SandboxMode {
		if runtime.SandboxMode() == "" {
			return ""
		}
		policy, err := resolveSandboxPolicy(t.ctx, exec)
		if err != nil {
			return ""
		}
		return policy.Mode
	}, func(signal context.Context) error {
		var err error
		output, err = t.run(args, exec, runtime, signal)
		return err
	})
	return output, err
}

// dispatchOutcome is what a binding call receives.
type dispatchOutcome struct {
	abandoned    error
	isError      bool
	message      string
	value        any
	content      []llm.ContentBlock
	imageRemoved bool
}

type parkedResult struct {
	kind   string
	exec   *tools.ToolExecution
	result tools.ToolExecutionResult
}

// pendingDispatch is one submitted binding call in the per-run scheduler.
type pendingDispatch struct {
	input     tools.ToolExecutionInput
	name      string
	subCallID llm.ToolCallID
	logged    json.RawMessage
	mode      string
	settled   bool
	parked    *parkedResult
	outcome   chan dispatchOutcome
}

// scheduler is the per-run nested-call scheduler. It follows the native
// loop's sequencing: every ordered stage (the dispatch-start append, prepare
// = pre-execute/guards, complete = post-execute, context deferral, the
// settle append) runs inside ONE driver lane, so ordered policy stages never
// overlap and only the dispatch/body stage runs concurrently. Starts are
// strictly submission-ordered; results commit in submission order.
// Consecutive parallel calls overlap up to maxParallel; an exclusive call
// waits for the pool to drain, runs alone, and holds its barrier until its
// commit completes. Classification is re-read immediately before each start.
type scheduler struct {
	t        *transport
	exec     *tools.ToolExecution
	toolName string
	run      context.Context

	mu              sync.Mutex
	cond            *sync.Cond
	pending         []*pendingDispatch
	commits         []*pendingDispatch
	inFlight        int
	exclusiveActive bool
	driving         bool
	driverDone      chan struct{}
	wake            chan struct{}
	logWork         int
	// appendTail is the settle-append chain: closed when the previous append
	// finished (commit order == submission order).
	appendTail chan struct{}
}

func (s *scheduler) wakeup() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// drive starts the single ordered lane unless it runs; the channel closes at
// quiescence.
func (s *scheduler) drive() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.driving {
		return s.driverDone
	}
	s.driving = true
	s.driverDone = make(chan struct{})
	go s.loop(s.driverDone)
	return s.driverDone
}

func (s *scheduler) loop(done chan struct{}) {
	for {
		s.mu.Lock()
		if len(s.commits) > 0 && s.commits[0].settled {
			head := s.commits[0]
			s.commits = s.commits[1:]
			s.mu.Unlock()
			s.commit(head)
			if head.mode == tools.ModeExclusive {
				s.mu.Lock()
				s.exclusiveActive = false
				s.mu.Unlock()
			}
			continue
		}
		if len(s.pending) > 0 {
			head := s.pending[0]
			if s.run.Err() != nil {
				s.pending = s.pending[1:]
				s.mu.Unlock()
				head.outcome <- dispatchOutcome{abandoned: fmt.Errorf("%s run is over (%s); %s tool call abandoned", s.toolName, reasonString(context.Cause(s.run)), head.name)}
				continue
			}
			s.mu.Unlock()
			// Reclassify at start time (fail-closed on registry changes).
			mode := s.t.executor.ExecutionMode(head.input).Kind
			s.mu.Lock()
			capacity := !s.exclusiveActive && ((mode == tools.ModeExclusive && s.inFlight == 0) || (mode != tools.ModeExclusive && s.inFlight < s.t.maxParallel))
			if capacity {
				if mode == tools.ModeExclusive {
					s.exclusiveActive = true
				}
				head.mode = mode
				s.pending = s.pending[1:]
				// Joined before start so the commit cursor sees submission order.
				s.commits = append(s.commits, head)
				s.mu.Unlock()
				s.start(head)
				continue
			}
		}
		if len(s.pending) == 0 && len(s.commits) == 0 && s.inFlight == 0 {
			s.driving = false
			close(done)
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		<-s.wake
	}
}

// start is the ordered stage: append the start event, await prepare
// (pre-execute/guards), launch the body.
func (s *scheduler) start(head *pendingDispatch) {
	if a := s.exec.Agent; a != nil {
		if _, err := a.Session().Append(EventPtcDispatchStart, PtcDispatchStartEventData{
			RootCallID: s.exec.RootCallID, ParentCallID: s.exec.CallID, SubCallID: head.subCallID,
			Name: head.name, Arguments: head.logged,
		}, nil); err != nil {
			s.t.logger.Warn(fmt.Sprintf("tools: %s dispatch start was not logged: %s", head.name, err.Error()), nil)
		}
	}
	prepared := s.t.executor.Prepare(head.input)
	if prepared.Kind == tools.StageDispatch {
		s.mu.Lock()
		s.inFlight++
		s.mu.Unlock()
		go func() {
			outcome := s.t.executor.Dispatch(prepared.Exec)
			s.mu.Lock()
			head.parked = &parkedResult{kind: outcome.Kind, exec: prepared.Exec, result: outcome.Result}
			head.settled = true
			s.inFlight--
			s.mu.Unlock()
			s.wakeup()
		}()
		return
	}
	s.mu.Lock()
	head.parked = &parkedResult{kind: prepared.Kind, exec: prepared.Exec, result: prepared.Result}
	head.settled = true
	s.mu.Unlock()
}

func decodeValue(raw json.RawMessage) any {
	if raw == nil {
		return nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil
	}
	return value
}

func hasImage(content []llm.ContentBlock) bool {
	for _, block := range content {
		if block.Type == llm.BlockImage {
			return true
		}
	}
	return false
}

// commit is the ordered stage: post-execute + context deferral + settle
// event, in submission order.
func (s *scheduler) commit(head *pendingDispatch) {
	parked := head.parked
	if parked == nil {
		return
	}
	exec := s.exec
	name := head.name
	usesProgramImage := name == "read_image" || name == "cua"
	result := s.t.executor.Complete(parked.exec, tools.ScheduledToolDispatch{Kind: parked.kind, Result: parked.result})
	var images []llm.ContentBlock
	for _, block := range result.Content {
		if block.Type == llm.BlockImage {
			images = append(images, block)
		}
	}
	value := decodeValue(result.Value)
	// A value carrying every result image goes to the program; otherwise the
	// content reaches the model directly.
	var programValue any
	substituted := false
	if !usesProgramImage && !result.IsError && len(images) > 0 {
		var failure error
		candidate, ok := SubstituteProgramImages(value, images, func(ref llm.ImageAttachmentRef) *ptcruntime.PtcImage {
			image, err := s.t.readableImage(ref)
			if err != nil && failure == nil {
				failure = err
			}
			return image
		})
		if failure != nil {
			s.t.logger.Warn(fmt.Sprintf("tools: %s result images stay in model context: %s", name, tools.ToolErrorMessage(failure)), nil)
		} else if ok {
			programValue, substituted = candidate, true
		}
	}
	if !usesProgramImage && !result.IsError && len(images) > 0 && !substituted {
		exec.DeferContext(llm.CreateUserMessage(result.Content, llm.MessageSource{Kind: SourcePtcMode}))
	}
	for _, context := range result.AdditionalContexts {
		exec.DeferContext(context)
	}
	// Only a successful nested result can carry the terminal marker.
	if result.ConcludesTurn {
		exec.ConcludeTurn()
	}
	imageRemoved := hasImage(parked.result.Content) && len(images) == 0
	// The program gets its value NOW: the log-content listener must never
	// delay the binding or occupy a dispatch slot.
	if result.IsError {
		message := ""
		if result.Error != nil {
			message = result.Error.Message
		}
		head.outcome <- dispatchOutcome{isError: true, message: message}
	} else {
		if substituted {
			value = programValue
		}
		head.outcome <- dispatchOutcome{value: value, content: result.Content, imageRemoved: imageRemoved}
	}
	if a := exec.Agent; a != nil {
		s.mu.Lock()
		s.logWork++
		// Append tasks settle out of order (listeners run concurrently), but the
		// durable dispatch events keep commit order: DSH's microtask queue
		// appends them in submission order, so the chain is captured here, in
		// the ordered lane, and only the Append itself waits for its turn.
		prev := s.appendTail
		next := make(chan struct{})
		s.appendTail = next
		s.mu.Unlock()
		go func() {
			defer func() {
				s.mu.Lock()
				s.logWork--
				s.cond.Broadcast()
				s.mu.Unlock()
			}()
			// The listener may replace the durable copy with a preview and
			// locator; the program's value and model-visible result are
			// untouched.
			logged := s.t.shapeDispatchLog(&PtcDispatchLog{Exec: exec, Agent: a, SubCallID: head.subCallID, Name: name, IsError: result.IsError, Content: result.Content})
			data := PtcDispatchEventData{
				RootCallID: exec.RootCallID, ParentCallID: exec.CallID, SubCallID: head.subCallID,
				Name: name, Arguments: head.logged, IsError: result.IsError, Content: logged, Meta: result.Meta,
			}
			if result.Error != nil {
				data.Error = result.Error.Info
			}
			// A failed append must not stall the chain for later dispatches.
			defer close(next)
			<-prev
			if _, err := a.Session().Append(EventPtcDispatch, data, nil); err != nil {
				s.t.logger.Warn(fmt.Sprintf("tools: %s dispatch was not logged: %s", name, err.Error()), nil)
			}
		}()
	}
	// Backpressure on pending event-append tasks: beyond the pool cap the
	// ordered lane waits.
	s.mu.Lock()
	for s.logWork > s.t.maxParallel {
		s.cond.Wait()
	}
	s.mu.Unlock()
}

// drain waits until every dispatch settled AND committed and every settle
// event was appended; nothing can start (the run is aborted at call time).
func (s *scheduler) drain() {
	<-s.drive()
	s.mu.Lock()
	for s.logWork > 0 {
		s.cond.Wait()
	}
	s.mu.Unlock()
}

func (t *transport) run(args runCodeArgs, exec *tools.ToolExecution, runtime ptcruntime.PtcRuntime, callSignal context.Context) (RunCodeOutput, error) {
	toolName := t.entry.Name
	// The schema omits both fields without runtime confinement; reject them
	// before pairing checks.
	if runtime.SandboxMode() == "" && (args.SandboxPermissions != nil || args.Justification != nil) {
		return RunCodeOutput{}, tools.NewToolArgsError([]string{"sandbox_permissions and justification are not available for this PTC runtime"})
	}
	if err := sandbox.ValidateEscalationArgs(args.SandboxPermissions, args.Justification); err != nil {
		return RunCodeOutput{}, err
	}
	if args.TimeoutMs != nil && runtime.Timeout() == nil {
		return RunCodeOutput{}, tools.NewToolArgsError([]string{"timeoutMs is not available for this PTC runtime"})
	}
	if args.TimeoutMs != nil && (math.IsInf(*args.TimeoutMs, 0) || math.IsNaN(*args.TimeoutMs) || *args.TimeoutMs <= 0) {
		return RunCodeOutput{}, tools.NewToolArgsError([]string{"invalid timeoutMs: expected a positive finite number"})
	}
	var standingPolicy, policy *sandbox.SandboxExecutionPolicy
	if runtime.SandboxMode() != "" {
		resolved, err := resolveSandboxPolicy(t.ctx, exec)
		if err != nil {
			return RunCodeOutput{}, err
		}
		standingPolicy = &resolved
		policy = standingPolicy
	}
	if args.SandboxPermissions != nil && args.Justification != nil {
		approval := sandbox.EscalationApproval{CallID: string(exec.CallID), ToolName: toolName, Signal: callSignal}
		if service, ok := cordis.Get(t.ctx, userapproval.Key); ok && service != nil {
			approval.Approver = approvalAdapter{service: service}
		}
		if exec.Agent != nil {
			approval.Agent = exec.Agent
		}
		approved, err := sandbox.ApproveEscalation(sandbox.EscalationRequest{
			RequestedMode: *args.SandboxPermissions, Justification: *args.Justification,
			EffectiveMode: standingPolicy.Mode, Subject: "program",
		}, approval)
		if err != nil {
			return RunCodeOutput{}, err
		}
		escalated := *standingPolicy
		escalated.Mode = approved
		policy = &escalated
	}
	cwd, err := resolveWorkingDirectory(t.ctx, exec, callSignal)
	if err != nil {
		return RunCodeOutput{}, err
	}
	if callSignal.Err() != nil {
		return RunCodeOutput{}, context.Cause(callSignal)
	}

	// The run-scoped abort: follows the outer signal in, and fires when the
	// run settles for ANY reason, so an in-flight sub-dispatch is aborted
	// instead of orphaned, and queued-unstarted dispatches are abandoned.
	runSignal, abortRun := context.WithCancelCause(callSignal)
	defer abortRun(nil)
	s := &scheduler{t: t, exec: exec, toolName: toolName, run: runSignal, wake: make(chan struct{}, 1)}
	s.cond = sync.NewCond(&s.mu)
	s.appendTail = make(chan struct{})
	close(s.appendTail)
	var toolCallAttempts atomic.Int64
	maxSubCalls := int64(math.MaxInt64)
	runOver := func() bool { return runSignal.Err() != nil }

	binding := func(schema llm.ToolSchema) ptcruntime.PtcBindingFunction {
		name := schema.Name
		return func(_ context.Context, rawArgs any) (ptcruntime.PtcJsonValue, error) {
			// FIXME (DSH): let image-producing tools declare their program
			// result adaptation.
			usesProgramImage := name == "read_image" || name == "cua"
			if runOver() {
				return nil, fmt.Errorf("%s run is over (%s); %s not dispatched", toolName, reasonString(context.Cause(runSignal)), name)
			}
			// Count before validation and queuing so repeated failed calls also
			// exhaust the allowance.
			n := toolCallAttempts.Add(1)
			if n > maxSubCalls {
				limit := NewToolCallLimitExceededError(int(maxSubCalls), int(n), t.maxSubCallsPerMinute, toolName)
				abortRun(limit)
				return nil, limit
			}
			dispatched, logged, err := jsonNormalizeArgs(rawArgs)
			if err != nil {
				return nil, err
			}
			schemaCopy := schema
			head := &pendingDispatch{
				name:      name,
				subCallID: llm.ToolCallID(fmt.Sprintf("%s:ptc:%d", exec.CallID, n)),
				logged:    logged,
				outcome:   make(chan dispatchOutcome, 1),
			}
			head.input = tools.ToolExecutionInput{
				CallID: head.subCallID, RootCallID: exec.RootCallID, Name: name, Schema: &schemaCopy,
				Arguments: dispatched, Agent: exec.Agent, ToolStep: exec.ToolStep, Parent: exec.Token, Signal: runSignal,
			}
			s.mu.Lock()
			s.pending = append(s.pending, head)
			s.mu.Unlock()
			s.wakeup()
			s.drive()
			outcome := <-head.outcome
			if outcome.abandoned != nil {
				return nil, outcome.abandoned
			}
			// A budget expiry or outer cancel that occurs while this call was
			// in flight already aborted the dispatch; stop the program now.
			if runOver() {
				return nil, fmt.Errorf("%s run is over (%s); %s result discarded", toolName, reasonString(context.Cause(runSignal)), name)
			}
			// Native content and internal error metadata stay outside the
			// program-facing failure contract.
			if outcome.isError {
				return nil, errors.New(outcome.message)
			}
			if usesProgramImage {
				var images []llm.ContentBlock
				for _, block := range outcome.content {
					if block.Type == llm.BlockImage && block.Image != nil {
						images = append(images, block)
					}
				}
				if len(images) == 1 {
					return t.programImage(*images[0].Image)
				}
				if outcome.imageRemoved {
					return nil, errors.New("Image output was removed by a tool output policy.\n" +
						llm.ExtractTextContent(outcome.content, llm.ExtractTextOptions{Separator: "\n"}))
				}
				if name == "read_image" || len(images) > 1 {
					return nil, errors.New("Image-producing tools must return exactly one image")
				}
			}
			switch outcome.value.(type) {
			case map[string]any, []any:
				texts := make([]string, 0, len(outcome.content))
				for _, block := range outcome.content {
					if block.Type != llm.BlockText {
						return outcome.value, nil
					}
					texts = append(texts, block.Text)
				}
				return ptcruntime.NewPtcInspectableValue(outcome.value, strings.Join(texts, "\n")), nil
			}
			return outcome.value, nil
		}
	}

	// Bindings come from the owning registry, pinned to the call's model
	// step when it has one.
	definitions, err := t.entry.Bindings(exec)
	if err != nil {
		return RunCodeOutput{}, err
	}
	functions := make(map[string]ptcruntime.PtcBindingFunction, len(definitions))
	for _, definition := range definitions {
		schema, err := tools.ProjectToolSchema(definition, true)
		if err != nil {
			return RunCodeOutput{}, err
		}
		functions[schema.Name] = binding(schema)
	}

	result, err := func() (result ptcruntime.PtcRunResult, err error) {
		defer func() {
			if r := recover(); r != nil {
				err = errors.New(tools.ToolErrorMessage(r))
			}
			// Abort sub-dispatches and drain every in-flight dispatch before
			// closing the turn (queued-unstarted ones are abandoned unlogged).
			abortRun(&settledReason{text: toolName + " settled"})
			s.drain()
		}()
		if a := exec.Agent; a != nil {
			t.retainOwner(a, runtime)
		}
		request := ptcruntime.PtcRunRequest{
			Program:           args.Code,
			DiscardCompletion: true,
			Bindings: []ptcruntime.PtcBindingNamespace{{
				Global:     "tools",
				Functions:  functions,
				ErrorClass: &ptcruntime.PtcBindingErrorClass{Name: "ToolCallError", MemberNameProperty: "toolName"},
			}},
			Signal:        runSignal,
			Cwd:           cwd,
			SandboxPolicy: policy,
			TimeoutMs:     args.TimeoutMs,
		}
		if exec.Agent != nil && policyMode(policy) == policyMode(standingPolicy) {
			request.StateOwner = exec.Agent
		}
		spec, err := runtime.Resolve(request)
		if err != nil {
			return result, err
		}
		if spec.TimeoutMs != nil && !spec.NoTimeout {
			maxSubCalls = int64(math.Floor(*spec.TimeoutMs / 60_000 * float64(t.maxSubCallsPerMinute)))
		}
		return runtime.Run(spec)
	}()
	if err != nil {
		// Runtimes reject only contract misuse; a rejection without its own
		// code becomes CODE_RUN_FAILED. Cancellation passes through for the
		// registry to classify as ABORTED.
		var harness *dsherror.HarnessError
		if errors.As(err, &harness) || isCancellation(err, callSignal) {
			return RunCodeOutput{}, err
		}
		return RunCodeOutput{}, NewCodeRunFailedError("code run failed: "+tools.ToolErrorMessage(err), CODE_RUN_FAILED, err)
	}

	logs := []string{}
	hasImages := false
	for _, block := range result.Output {
		if block.Type == "text" {
			logs = append(logs, block.Text)
		} else if block.Type == "image" {
			hasImages = true
		}
	}
	if result.Error != nil {
		var limitError *ToolCallLimitExceededError
		_ = errors.As(context.Cause(runSignal), &limitError)
		var failure *dsherror.HarnessError
		if result.Error.Kind == "abort" && exec.Signal != nil && exec.Signal.Err() != nil && limitError == nil {
			message := "tool call aborted"
			if runtime.RetainsState() {
				message = "tool call aborted: " + result.Error.Message
			}
			if result.OutputTruncated {
				message += "\nOutput was truncated."
			}
			failure = dsherror.Named("AbortError", message, tools.ToolAborted, nil)
		} else {
			logsText := ""
			if len(logs) > 0 && !hasImages {
				logsText = "\nCaptured output:\n" + strings.Join(logs, "")
			}
			sandboxText := ""
			if result.Sandbox != nil {
				if !strings.HasSuffix(logsText, "\n") {
					sandboxText = "\n"
				}
				sandboxText += "File sandbox: " + result.Sandbox.Mode
				if result.Sandbox.Enforcement != "" {
					sandboxText += "; enforcement: " + result.Sandbox.Enforcement
				}
				if result.Sandbox.Denied {
					sandboxText += "; operation denied"
				}
				sandboxText += "."
			}
			failureText := result.Error.Message
			if limitError != nil && limitError.Error() != result.Error.Message {
				failureText = limitError.Error() + "\n" + result.Error.Message
			}
			truncation := ""
			if result.OutputTruncated {
				truncation = "\nOutput was truncated."
			}
			guidance := ""
			if result.Sandbox != nil && result.Sandbox.Denied {
				guidance = escalationGuidance(runtime.SandboxMode())
			}
			failure = NewCodeRunFailedError("code run failed ("+result.Error.Kind+"): "+failureText+logsText+sandboxText+guidance+truncation, CODE_RUN_FAILED, nil).HarnessError
		}
		if hasImages {
			t.mu.Lock()
			t.inspections[exec] = &inspection{
				failure: &tools.ToolFailure{Message: failure.Message, Info: &tools.ToolErrorInfo{Name: failure.Name, Code: failure.Code}},
				content: []llm.ContentBlock{llm.TextBlock("Error: " + failure.Message)},
				output:  result.Output,
			}
			t.mu.Unlock()
		}
		if failure.Name == "CodeRunFailedError" {
			return RunCodeOutput{}, &CodeRunFailedError{failure}
		}
		return RunCodeOutput{}, failure
	}
	value := RunCodeOutput{Logs: logs, OutputTruncated: result.OutputTruncated, Sandbox: result.Sandbox}
	if hasImages {
		t.mu.Lock()
		stored := value
		t.inspections[exec] = &inspection{value: &stored, output: result.Output}
		t.mu.Unlock()
	}
	return value, nil
}

func policyMode(policy *sandbox.SandboxExecutionPolicy) sandbox.SandboxMode {
	if policy == nil {
		return ""
	}
	return policy.Mode
}

// retainOwner registers, once per Agent and provider, the release of the
// Agent's retained environment when the Agent's context is disposed.
func (t *transport) retainOwner(a agent.Agent, runtime ptcruntime.PtcRuntime) {
	t.mu.Lock()
	runtimes := t.stateOwners[a]
	if runtimes == nil {
		runtimes = map[ptcruntime.PtcRuntime]bool{}
		t.stateOwners[a] = runtimes
	}
	if runtimes[runtime] {
		t.mu.Unlock()
		return
	}
	runtimes[runtime] = true
	t.mu.Unlock()
	_, _ = a.Ctx().EffectLabeled("PTC retained environment", func() cordis.Effect {
		return cordis.Effect{func() {
			t.mu.Lock()
			delete(t.stateOwners, a)
			t.mu.Unlock()
			if err := runtime.Release(context.Background(), a); err != nil {
				t.logger.Warn("PTC retained environment release failed: "+err.Error(), nil)
			}
		}}
	})
}
