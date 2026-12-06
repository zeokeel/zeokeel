// Port of DSH packages/shell/tool-bash/src/index.ts.
//
// Model-facing Consumer of the `ctx.shell` capability seam. While a job
// registry is composed, every call registers its process with `ctx.jobs` as
// it starts: `run_in_background` returns the id at once, and a foreground call
// waits on its job until the command finishes or the wait times out, at which
// point it returns the same id. Without a registry the tool is foreground-only
// and the executor's deadline kills the command.

package toolbash

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	shellenv "github.com/zeokeel/zeokeel/packages/shell/shell-env"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "tool-bash"

// ToolName is the model-facing tool name.
const ToolName = "bash"

// Config is the configuration for the bash tool.
type Config struct {
	// EnableRunInBackground exposes `run_in_background` while a job registry
	// is composed (default true); disabled calls are also rejected. Without a
	// registry the tool is foreground-only regardless.
	EnableRunInBackground *bool `json:"enableRunInBackground"`
	// PromoteOnTimeout keeps a foreground command that reaches its timeout
	// running as a background job instead of killing it (default true).
	PromoteOnTimeout *bool `json:"promoteOnTimeout"`
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("enableRunInBackground", schemastery.Boolean().Default(true)),
	schemastery.Field("promoteOnTimeout", schemastery.Boolean().Default(true)),
)

// BashToolArgs are the parsed tool args; execute validates value constraints
// absent from the parameter schema.
type BashToolArgs struct {
	Command     string `json:"command"`
	Description string `json:"description"`
	// TimeoutMs overrides the executor timeout (nil = executor default).
	TimeoutMs *float64 `json:"timeoutMs,omitempty"`
	// Workdir overrides the working directory (nil = the session directory).
	Workdir *string `json:"workdir,omitempty"`
	// RunInBackground asks for a detached job (nil = foreground).
	RunInBackground *bool `json:"run_in_background,omitempty"`
	// SandboxPermissions names the narrowest wider mode for one retry.
	SandboxPermissions *string `json:"sandbox_permissions,omitempty"`
	// Justification explains a wider mode to the user; required with
	// SandboxPermissions, optional for an omitted or repeated effective mode.
	Justification *string `json:"justification,omitempty"`
}

// AdvertisedArgs are the optional argument groups the registered schema
// advertises in this composition.
type AdvertisedArgs struct {
	// Escalation advertises `sandbox_permissions` and `justification`;
	// only with a sandboxing executor.
	Escalation bool
	// Background advertises `run_in_background`; unless
	// `enableRunInBackground: false`.
	Background bool
}

// OutputValue is one captured stream in the canonical result.
type OutputValue struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
	// SpillPath is the complete-stream file, nil = absent.
	SpillPath *string `json:"spillPath,omitempty"`
}

// SandboxValue is the sandbox facts the executor acquired, absent when it
// acquired none.
type SandboxValue struct {
	Mode         string `json:"mode"`
	Denied       bool   `json:"denied"`
	Enforcement  string `json:"enforcement,omitempty"`
	RunnerFailed *bool  `json:"runnerFailed,omitempty"`
}

// BackgroundValue is the canonical `run_in_background` acknowledgement.
type BackgroundValue struct {
	Kind  string `json:"kind"`
	JobID string `json:"jobId"`
	Cwd   string `json:"cwd"`
}

// PromotedValue is the canonical result of a foreground call that stopped
// waiting: the job id, the wait that expired, and the output so far.
type PromotedValue struct {
	Kind      string  `json:"kind"`
	Cwd       string  `json:"cwd"`
	JobID     string  `json:"jobId"`
	TimeoutMs float64 `json:"timeoutMs"`
	Output    string  `json:"output"`
}

// ForegroundValue is the canonical foreground result (the `output.schema`
// foreground branch). `stopped` follows the sandbox facts because DSH appends
// it after spreading the executor's canonical result.
type ForegroundValue struct {
	Kind      string        `json:"kind"`
	Cwd       string        `json:"cwd"`
	ExitCode  *int          `json:"exitCode"`
	Signal    *string       `json:"signal"`
	TimedOut  bool          `json:"timedOut"`
	Aborted   bool          `json:"aborted"`
	TimeoutMs float64       `json:"timeoutMs"`
	Stdout    OutputValue   `json:"stdout"`
	Stderr    OutputValue   `json:"stderr"`
	Sandbox   *SandboxValue `json:"sandbox,omitempty"`
	Stopped   *string       `json:"stopped,omitempty"`
}

// Values are the canonical result kinds.
const (
	KindBackground = "background"
	KindPromoted   = "promoted"
	KindForeground = "foreground"
)

// RejectUnadvertisedArgs rejects arguments the schema does not advertise.
// Schema validation checks advertised keys only, so these still reach execute;
// the model fixes the call by dropping them, which makes them argument errors.
func RejectUnadvertisedArgs(args BashToolArgs, advertised AdvertisedArgs) error {
	if !advertised.Escalation && (args.SandboxPermissions != nil || (args.Justification != nil && strings.TrimSpace(*args.Justification) != "")) {
		return tools.NewToolArgsError([]string{"sandbox_permissions and justification are not available in this composition (no sandboxing executor to escalate)"})
	}
	if !advertised.Background && args.RunInBackground != nil && *args.RunInBackground {
		return tools.NewToolArgsError([]string{"run_in_background is disabled for this deployment (enableRunInBackground: false)"})
	}
	return nil
}

// ValidateBashArgs validates the value constraints the parameter schema
// cannot express. effectiveMode is the call's standing mode; a request that
// repeats it is not an escalation.
func ValidateBashArgs(args BashToolArgs, effectiveMode sandbox.SandboxMode, advertised AdvertisedArgs) error {
	if strings.TrimSpace(args.Command) == "" {
		return tools.NewToolArgsError([]string{"invalid command: expected a non-empty string"})
	}
	if strings.TrimSpace(args.Description) == "" {
		return tools.NewToolArgsError([]string{"invalid description: expected a non-empty string"})
	}
	if args.TimeoutMs != nil && (math.IsNaN(*args.TimeoutMs) || math.IsInf(*args.TimeoutMs, 0) || *args.TimeoutMs <= 0) {
		return tools.NewToolArgsError([]string{"invalid timeoutMs: expected a positive number, got " + jsonLiteral(*args.TimeoutMs)})
	}
	if err := RejectUnadvertisedArgs(args, advertised); err != nil {
		return err
	}
	if args.SandboxPermissions != nil && *args.SandboxPermissions == effectiveMode {
		return nil
	}
	justification := args.Justification
	if args.SandboxPermissions == nil && args.Justification != nil && strings.TrimSpace(*args.Justification) == "" {
		justification = nil
	}
	return sandbox.ValidateEscalationArgs(args.SandboxPermissions, justification)
}

// jsonLiteral renders a value the way `JSON.stringify` renders it.
func jsonLiteral(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return "null"
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// bashDescription is the model-facing tool description.
func bashDescription() string {
	return "Execute a bash command (`bash -c`) and return its stdout/stderr. " +
		"Each call runs in a fresh shell; pass `workdir` instead of using `cd`. " +
		"Managed `$" + shell.DSH_ENV_PREFIX + "*` variables expose current harness environment facts. " +
		"Long output is truncated to its tail; the full output is saved to a file whose path is reported when available. " +
		"Provide `description` before `command` in the arguments. " +
		"Before any delete or move, verify that the resolved absolute target path is the intended one; never run it against a computed path you have not checked. " +
		"An unset variable expands to an empty string, so guard variables in such paths with `${VAR:?}`. " +
		"Commands may run under a file sandbox; a blocked file operation is reported as `[sandbox: file access denied under <mode> mode]`, a policy denial: do not retry another way."
}

// presentBashCall presents foreground calls as terminals and background starts
// as generic cards. The command remains the title on both paths; foreground
// cwd is passed through for the bridge to resolve, while background
// descriptions remain card content.
func presentBashCall(args BashToolArgs) tools.ToolCallView {
	if args.RunInBackground != nil && *args.RunInBackground {
		return tools.GenericCallView{
			Title:    args.Command,
			Kind:     tools.KindExecute,
			RawInput: args.Command,
			Content:  []llm.ContentBlock{llm.TextBlock(args.Description)},
		}
	}
	view := tools.TerminalCallView{Title: args.Command, Description: args.Description}
	if args.Workdir != nil {
		view.Cwd = *args.Workdir
	}
	return view
}

// presentBashResult presents completed foreground output as a terminal;
// background acknowledgements and execution errors use generic fenced output
// without an exit-status pill.
func presentBashResult(args BashToolArgs, result tools.ToolResult) tools.ToolResultView {
	if len(result.Content) != 1 || result.Content[0].Type != llm.BlockText {
		return nil
	}
	raw := result.Content[0].Text
	isBackground := args.RunInBackground != nil && *args.RunInBackground
	// DSH reads the canonical value's `kind` (dsh-tool-bash/src/index.ts:166).
	// The presenter receives the rendered content plus the presentation meta,
	// so the kind travels in that meta: matching the marker text instead would
	// misfile a foreground result whose own stdout ends with it.
	isPromoted := metaKind(result.Meta) == KindPromoted
	// Background acknowledgements, promotions, and errors have no terminal exit status.
	if isBackground || isPromoted || result.IsError {
		return tools.GenericResultView{Content: []llm.ContentBlock{llm.TextBlock("```console\n" + strings.TrimRight(raw, "\n") + "\n```")}}
	}
	// The exit marker becomes the card's exit pill, so it leaves the output body.
	parsed := shell.ParseExitStatus(raw)
	return tools.TerminalResultView{Output: parsed.Body, ExitCode: parsed.ExitCode, Signal: parsed.Signal}
}

// metaKind reads the canonical result kind the presentation meta carries.
func metaKind(meta json.RawMessage) string {
	if len(meta) == 0 {
		return ""
	}
	var kind struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(meta, &kind); err != nil {
		return ""
	}
	return kind.Kind
}

// resolveWorkdir resolves a relative per-call override against the Session's
// current directory.
func resolveWorkdir(modelWorkdir *string, sessionCwd *string) *string {
	if modelWorkdir == nil {
		return sessionCwd
	}
	if sessionCwd != nil && !isAbsolute(*modelWorkdir) {
		joined := *sessionCwd + string(filepathSeparator) + *modelWorkdir
		return &joined
	}
	return modelWorkdir
}

// isAbsolute is `node:path` isAbsolute for the POSIX dialect bash runs in.
func isAbsolute(path string) bool { return strings.HasPrefix(path, "/") }

// filepathSeparator is the POSIX separator `node:path` joins with.
const filepathSeparator = '/'

// outputValue detaches one executor stream into the canonical output shape.
func outputValue(stream shell.CollectedOutput) OutputValue {
	value := OutputValue{Text: stream.Text, Truncated: stream.Truncated}
	if stream.SpillPath != "" {
		spill := stream.SpillPath
		value.SpillPath = &spill
	}
	return value
}

// sandboxValue detaches the executor's sandbox facts into the canonical shape.
func sandboxValue(info *shell.ShellSandboxInfo) *SandboxValue {
	if info == nil {
		return nil
	}
	value := &SandboxValue{Mode: info.Mode, Denied: info.Denied, Enforcement: string(info.Enforcement)}
	value.RunnerFailed = info.RunnerFailed
	return value
}

// canonicalResult detaches the executor DTO into plain JSON data.
func canonicalResult(result shell.ShellRunResult, cwd string) ForegroundValue {
	signal := result.Signal
	return ForegroundValue{
		Kind:      KindForeground,
		Cwd:       cwd,
		ExitCode:  result.ExitCode,
		Signal:    &signal,
		TimedOut:  result.TimedOut,
		Aborted:   result.Aborted,
		TimeoutMs: result.TimeoutMs,
		Stdout:    outputValue(result.Stdout),
		Stderr:    outputValue(result.Stderr),
		Sandbox:   sandboxValue(result.Sandbox),
	}
}

// toolAborted is the structured abort the foreground paths return when the
// caller cancels the call.
func toolAborted() error {
	return dsherror.Named("AbortError", "tool call aborted", tools.ToolAborted, nil)
}

// launchFailure reports a launch or preparation rejection as this tool's
// failure. This call's cancellation reason stays as returned so the registry
// records it as aborted; a platform spawn error is classified as a subprocess
// spawn failure with the original as cause; any other value, including a coded
// error, keeps its own identity.
func launchFailure(err error, signal context.Context) error {
	if signal != nil && signal.Err() != nil && errors.Is(err, context.Cause(signal)) {
		return err
	}
	return subprocess.SubprocessSpawnFailure(err, ToolName)
}

// startedJob is a registered command: its id, the process once the starter
// spawned it, and the reason an outside kill gave.
type startedJob struct {
	id      jobs.JobID
	process func() shell.ShellExecution
	stopped func() *string
	// failure is the original error of a registration whose preparation
	// failed before the process published.
	failure func() (error, bool)
}

// shellTool is one registered `bash` tool.
type shellTool struct {
	ctx         cordis.Context
	executor    shell.ShellExecutor
	shellEnv    *shellenv.ShellEnvRegistry
	directories *workingdirectory.WorkingDirectoryService
	policy      *sandboxpolicy.SandboxPolicyService
	// escalationModes are the escalation targets this composition advertises.
	escalationModes []sandbox.SandboxMode
	// backgroundEnabled is the config opt-in that `run_in_background` exists
	// at all.
	backgroundEnabled bool
	promoteOnTimeout  bool
}

// standingPolicy resolves the complete standing policy for this call when a
// confining executor is mounted.
func (t *shellTool) standingPolicy(exec *tools.ToolExecution) (*sandbox.SandboxExecutionPolicy, error) {
	if t.policy == nil {
		return nil, nil
	}
	request := sandboxpolicy.SandboxPolicyRequest{}
	if exec.Agent != nil {
		request.Session = exec.Agent.Session()
	}
	resolved, err := t.policy.Resolve(request)
	if err != nil {
		return nil, err
	}
	return &resolved, nil
}

// approveEscalation resolves a sandbox-escalation request through
// `ctx.approval` BEFORE anything executes.
func (t *shellTool) approveEscalation(mode, justification string, exec *tools.ToolExecution, standing *sandbox.SandboxExecutionPolicy) (sandbox.SandboxMode, error) {
	approval := sandbox.EscalationApproval{CallID: string(exec.CallID), ToolName: ToolName, Signal: exec.Signal}
	if service, ok := cordis.Get(t.ctx, userapproval.Key); ok && service != nil {
		approval.Approver = approvalAdapter{service}
	}
	if exec.Agent != nil {
		approval.Agent = exec.Agent
	}
	return sandbox.ApproveEscalation(sandbox.EscalationRequest{
		RequestedMode: mode, Justification: justification,
		EffectiveMode: standing.Mode, Subject: "command",
	}, approval)
}

// approvalAdapter routes sandbox escalation asks through ctx.approval.
type approvalAdapter struct{ service *userapproval.ApprovalService }

// Request implements sandbox.EscalationApprover.
func (a approvalAdapter) Request(req sandbox.EscalationRequestArgs) (sandbox.EscalationOutcome, error) {
	agent, _ := req.Agent.(coreagent.Agent)
	reason := req.Reason
	outcome, err := a.service.Request(userapproval.ApprovalRequest{
		Agent: agent, ToolName: req.ToolName, CallID: llm.ToolCallID(req.CallID),
		Reason: &reason, DisplayReason: req.DisplayReason, Signal: req.Signal,
	})
	return sandbox.EscalationOutcome(outcome), err
}

// startJob registers the command as a job; the process spawns inside the
// starter, after admission.
func (t *shellTool) startJob(registry jobs.JobRegistry, args BashToolArgs, exec *tools.ToolExecution, spec shell.ShellExecSpec) (*startedJob, error) {
	var mu sync.Mutex
	var execution shell.ShellExecution
	var stoppedReason *string
	var hooks *ProcessJobHooks
	// The pump reads the process (and its streams) from another goroutine: DSH
	// relies on its single-threaded event loop, so the Go port guards the
	// published handle.
	observed := func() *shell.ShellObservedStreams {
		mu.Lock()
		live := execution
		mu.Unlock()
		if live == nil {
			return nil
		}
		streams := live.Observed()
		return &streams
	}
	spec2 := jobs.JobSpec{
		Kind:     jobs.KindBash,
		Label:    args.Command,
		ToolCall: &jobs.JobToolCall{CallID: exec.CallID, RootCallID: exec.RootCallID},
		Output:   ProcessSources(observed),
		Run: func(_ jobs.JobHandle) (jobs.JobHooks, error) {
			hooks = ProcessJob(
				func(signal context.Context) (shell.ShellProcess, error) {
					runSpec := spec
					runSpec.Signal = signal
					started, err := t.executor.Execute(runSpec)
					if err != nil {
						return nil, err
					}
					mu.Lock()
					execution = started
					mu.Unlock()
					return started, nil
				},
				func(process shell.ShellProcess) jobs.JobOutcome { return ProcessOutcome(process, t.escalationModes) },
			)
			return jobs.JobHooks{
				// A kill from outside this call (the human's, a parallel
				// job_kill) reaches the process here; its reason is what the
				// model reads.
				Cancel: func(reason string) error {
					mu.Lock()
					stoppedReason = &reason
					live := hooks
					mu.Unlock()
					return live.Cancel(reason)
				},
				Done: hooks.Done,
			}, nil
		},
	}
	if exec.Agent != nil {
		owner := exec.Agent.ID()
		spec2.Owner = &owner
	}
	id, err := registry.Start(spec2)
	if err != nil {
		return nil, err
	}
	return &startedJob{
		id: id,
		process: func() shell.ShellExecution {
			mu.Lock()
			defer mu.Unlock()
			return execution
		},
		stopped: func() *string {
			mu.Lock()
			defer mu.Unlock()
			return stoppedReason
		},
		failure: func() (error, bool) {
			mu.Lock()
			live := hooks
			mu.Unlock()
			if live == nil {
				return nil, false
			}
			return live.Failure()
		},
	}, nil
}

// waitOnJob waits on a registered foreground command until it settles or the
// timeout passes.
func (t *shellTool) waitOnJob(registry jobs.JobRegistry, attached *startedJob, exec *tools.ToolExecution, spec shell.ShellExecSpec) (any, error) {
	var caller *session.SessionID
	if exec.Agent != nil {
		owner := exec.Agent.ID()
		caller = &owner
	}
	timeoutMs := spec.TimeoutMs
	// Stop the job on this call's own account and stay on it until it
	// settles, so the settlement is `awaited` and no completion notice follows
	// a result this call already carries; the record then leaves with the
	// call, as the model never saw the id.
	stop := func(reason string) {
		_, _ = registry.Kill(attached.id, caller, reason)
		settled, err := registry.Wait(context.Background(), attached.id, timeoutMs, caller)
		if err == nil && settled.Status != jobs.StatusRunning && settled.Status != jobs.StatusStopping {
			_ = registry.Remove(attached.id, caller)
		}
	}
	view, err := registry.Wait(exec.Signal, attached.id, timeoutMs, caller)
	if err != nil {
		// A wait on the caller's own live job fails only for the caller's
		// abort: the model's call is over, so the command goes with it.
		stop("tool call aborted")
		return nil, toolAborted()
	}
	if (view.Status == jobs.StatusRunning || view.Status == jobs.StatusStopping) && attached.process() == nil {
		// The wait expired while preparation still ran: nothing is running to
		// keep, so this is the deadline's preparation timeout.
		stop("timed out during preparation")
		value := canonicalResult(shell.ShellRunResult{TimedOut: true, TimeoutMs: timeoutMs}, spec.Workdir)
		if spec.SandboxPolicy != nil {
			value.Sandbox = &SandboxValue{Mode: spec.SandboxPolicy.Mode}
		}
		return value, nil
	}
	if view.Status == jobs.StatusRunning || view.Status == jobs.StatusStopping {
		// The wait timed out: the job keeps running. One consuming read seeds
		// the result with the output so far, so `job_output` continues
		// exactly where this result stops.
		read, err := registry.Read(attached.id, caller)
		if err != nil {
			return nil, err
		}
		var info *shell.ShellSandboxInfo
		if process := attached.process(); process != nil {
			info = process.Sandbox()
		}
		return PromotedValue{
			Kind:      KindPromoted,
			Cwd:       spec.Workdir,
			JobID:     string(attached.id),
			TimeoutMs: timeoutMs,
			Output:    RenderJobRead(RingDelta(read.Chunks), read.Lossy, read.Job.Output.SpillPaths, info, t.escalationModes),
		}, nil
	}
	// Settled while the call waited: the model never saw the id, so the record
	// leaves the registry with this result.
	_ = registry.Remove(attached.id, caller)
	process := attached.process()
	if process == nil {
		// No process was published: the starter failed before the spawn. The
		// original error keeps its class and code.
		failure, ok := attached.failure()
		if !ok {
			if view.Detail != nil {
				return nil, errors.New(*view.Detail)
			}
			return nil, errors.New("")
		}
		return nil, launchFailure(failure, exec.Signal)
	}
	result, err := process.Result()
	if err != nil {
		return nil, launchFailure(err, exec.Signal)
	}
	value := canonicalResult(result, spec.Workdir)
	value.Stopped = attached.stopped()
	return value, nil
}

// definition builds one registration of the `bash` tool. With a registry,
// every call registers its process as a job at its start; without one the tool
// is foreground-only and the executor's deadline kills the command.
func (t *shellTool) definition(registry jobs.JobRegistry) (*tools.ToolDefinition, error) {
	background := registry != nil && t.backgroundEnabled
	promote := background && t.promoteOnTimeout
	registered := *t
	timeoutDescription := "Timeout in milliseconds. The executor applies its configured default and cap, and kills the command on expiry."
	if promote {
		timeoutDescription = "Timeout in milliseconds. The executor applies its configured default and cap; on expiry the command moves to the background as a job instead of being killed."
	}
	parameters := tools.ParameterSchemaSpec{
		tools.Prop("description", tools.ValueSchemaSpec{
			Type: "string", Required: true,
			Description: "Clear, concise description of what this command does in active voice, " +
				"5-10 words (shown in the UI). Examples: \"ls\" → \"List files in current directory\"; " +
				"\"git status\" → \"Show working tree status\"; \"npm install\" → \"Install package dependencies\".",
		}),
		tools.Prop("command", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "The bash command to execute."}),
		tools.Prop("timeoutMs", tools.ValueSchemaSpec{Type: "number", Description: timeoutDescription}),
		tools.Prop("workdir", tools.ValueSchemaSpec{Type: "string", Description: "Working directory for this command. Defaults to the session workspace; a relative path is resolved against it."}),
	}
	if background {
		parameters = append(parameters, tools.Prop("run_in_background", tools.ValueSchemaSpec{
			Type:        "boolean",
			Description: "Run in the background and return a job id immediately (collect with job_output, stop with job_kill). No timeout applies.",
		}))
	}
	if len(t.escalationModes) > 0 {
		modes := make([]any, len(t.escalationModes))
		for i, mode := range t.escalationModes {
			modes[i] = mode
		}
		parameters = append(parameters,
			tools.Prop("sandbox_permissions", tools.ValueSchemaSpec{
				Type: "string", Enum: modes, Description: sandbox.SandboxPermissionsDescription("command"),
			}),
			tools.Prop("justification", tools.ValueSchemaSpec{
				Type: "string",
				Description: "Required with sandbox_permissions: one sentence for the user explaining why this exact command needs the wider access. " +
					"Use the language of the user’s current request.",
			}),
		)
	}
	outputSchema := OutputUnionSchema()
	retirement := "The bash tool is no longer available. Its guidance no longer applies."
	return tools.DefineTool[BashToolArgs, json.RawMessage](tools.DefineToolOptions[BashToolArgs, json.RawMessage]{
		Name:        ToolName,
		Description: bashDescription(),
		Parameters:  parameters,
		Guidance: &tools.ToolGuidance{
			Order:      "TOOL_BASH",
			Text:       "Check the [exit code: N] marker on every bash result; investigate failures before moving on.",
			Retirement: &retirement,
		},
		Output: tools.DefineToolOutput[BashToolArgs, json.RawMessage]{
			Schema: outputSchema,
			Render: func(_ BashToolArgs, value json.RawMessage) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(renderValue(value, t.escalationModes))}
			},
			PresentationMeta: func(_ BashToolArgs, value json.RawMessage) any {
				// The canonical kind rides along so the result presenter
				// classifies by kind rather than by rendered text.
				var meta struct {
					Cwd  string `json:"cwd"`
					Kind string `json:"kind"`
				}
				_ = json.Unmarshal(value, &meta)
				return meta
			},
		},
		Execute: func(args BashToolArgs, exec *tools.ToolExecution) (json.RawMessage, error) {
			value, err := registered.execute(args, exec, registry)
			if err != nil {
				return nil, err
			}
			return marshalValue(value)
		},
		PresentCall:   presentBashCall,
		PresentResult: presentBashResult,
	})
}

// renderValue renders one canonical result value into the model-facing text.
func renderValue(value json.RawMessage, escalationModes []sandbox.SandboxMode) string {
	var kind struct {
		Kind string `json:"kind"`
	}
	_ = json.Unmarshal(value, &kind)
	switch kind.Kind {
	case KindBackground:
		var background BackgroundValue
		_ = json.Unmarshal(value, &background)
		return "started background job " + background.JobID
	case KindPromoted:
		var promoted PromotedValue
		_ = json.Unmarshal(value, &promoted)
		return RenderPromoted(promoted)
	default:
		var foreground ForegroundValue
		_ = json.Unmarshal(value, &foreground)
		return RenderResult(RenderableResult{
			ExitCode: foreground.ExitCode, Signal: signalValue(foreground.Signal),
			TimedOut: foreground.TimedOut, Aborted: foreground.Aborted, Stopped: foreground.Stopped,
			TimeoutMs: foreground.TimeoutMs,
			Stdout:    shell.CollectedOutput{Text: foreground.Stdout.Text, Truncated: foreground.Stdout.Truncated, SpillPath: spillValue(foreground.Stdout.SpillPath)},
			Stderr:    shell.CollectedOutput{Text: foreground.Stderr.Text, Truncated: foreground.Stderr.Truncated, SpillPath: spillValue(foreground.Stderr.SpillPath)},
			Sandbox:   sandboxInfo(foreground.Sandbox),
		}, escalationModes)
	}
}

// signalValue reads a nullable signal string.
func signalValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// spillValue reads a nullable spill path.
func spillValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// sandboxInfo reads the canonical sandbox facts back into the seam type.
func sandboxInfo(value *SandboxValue) *shell.ShellSandboxInfo {
	if value == nil {
		return nil
	}
	return &shell.ShellSandboxInfo{
		Mode: value.Mode, Denied: value.Denied,
		Enforcement: sandbox.SandboxEnforcement(value.Enforcement), RunnerFailed: value.RunnerFailed,
	}
}

// marshalValue encodes a canonical value as lossless JSON.
func marshalValue(value any) (json.RawMessage, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("tool-bash: canonical result is not JSON: %w", err)
	}
	return data, nil
}

// execute runs one accepted call: it validates, resolves the escalation, and
// dispatches the foreground or job-backed path.
func (t *shellTool) execute(args BashToolArgs, exec *tools.ToolExecution, registry jobs.JobRegistry) (any, error) {
	// Description is display metadata; workdir defaults to the caller's session.
	standing, err := t.standingPolicy(exec)
	if err != nil {
		return nil, err
	}
	effectiveMode := sandbox.SandboxMode("")
	if standing != nil {
		effectiveMode = standing.Mode
	}
	if err := ValidateBashArgs(args, effectiveMode, AdvertisedArgs{Escalation: len(t.escalationModes) > 0, Background: t.backgroundEnabled}); err != nil {
		return nil, err
	}
	var approved *sandbox.SandboxMode
	if args.SandboxPermissions != nil && args.Justification != nil {
		granted, err := t.approveEscalation(*args.SandboxPermissions, *args.Justification, exec, standing)
		if err != nil {
			return nil, err
		}
		approved = &granted
	}
	policy := standing
	if approved != nil && standing != nil {
		granted := *standing
		granted.Mode = *approved
		policy = &granted
	}
	var sessionCwd *string
	if exec.Agent != nil {
		if t.directories == nil {
			return nil, tools.NewToolContextUnavailableError("working directory: ctx.workingDirectory is not available", nil)
		}
		directory, err := t.directories.Ensure(exec.Signal, exec.Agent)
		if err != nil {
			return nil, err
		}
		sessionCwd = &directory
	}
	request := shell.ShellExecRequest{
		Command:       args.Command,
		Workdir:       resolveWorkdir(args.Workdir, sessionCwd),
		TimeoutMs:     args.TimeoutMs,
		SandboxPolicy: policy,
	}
	dshEnv, err := t.shellEnv.Collect(exec)
	if err != nil {
		return nil, err
	}
	request.DshEnv = dshEnv
	if args.RunInBackground != nil && *args.RunInBackground {
		if registry == nil {
			return nil, tools.NewToolContextUnavailableError("background jobs unavailable: load @deepseek-ai/dsh-jobs and @deepseek-ai/dsh-tool-jobs", nil)
		}
		// The caller owns cancellation until ctx.jobs commits detached ownership.
		if exec.Signal != nil && exec.Signal.Err() != nil {
			return toolAborted(), nil
		}
		background := request
		background.OnExpiry = shell.ExpiryNone
		spec, err := t.executor.Resolve(background)
		if err != nil {
			return nil, err
		}
		attached, err := t.startJob(registry, args, exec, spec)
		if err != nil {
			return nil, err
		}
		return BackgroundValue{Kind: KindBackground, JobID: string(attached.id), Cwd: spec.Workdir}, nil
	}
	// A foreground call is a job the tool waits on, so the command is visible
	// and killable from the moment it starts and outlives the wait when the
	// timeout passes. Admission refused at the start runs the command under the
	// deadline kill instead, exactly as a composition without a registry does.
	if registry != nil && t.promoteOnTimeout {
		// DSH resolves a *copy* with `onExpiry: 'none'`; the request itself
		// keeps the executor's default so the fallback below still arms the
		// deadline kill when admission is refused.
		promoted := request
		promoted.OnExpiry = shell.ExpiryNone
		spec, err := t.executor.Resolve(promoted)
		if err != nil {
			return nil, err
		}
		attached, err := t.startJob(registry, args, exec, spec)
		if err != nil {
			t.ctx.Logger().Warn("bash: job registration refused, running in the foreground with the timeout kill instead: "+err.Error(), nil)
		} else {
			return t.waitOnJob(registry, attached, exec, spec)
		}
	}
	request.Signal = exec.Signal
	spec, err := t.executor.Resolve(request)
	if err != nil {
		return nil, err
	}
	execution, err := t.executor.Execute(spec)
	if err != nil {
		return nil, launchFailure(err, exec.Signal)
	}
	result, err := execution.Result()
	if err != nil {
		return nil, launchFailure(err, exec.Signal)
	}
	if result.Aborted {
		return nil, toolAborted()
	}
	return canonicalResult(result, spec.Workdir), nil
}

// Plugin is the `tool-bash` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `inject = ['tools', 'shell', 'systemPrompt', 'shellEnv', 'workingDirectory']`.
func (*Plugin) Inject() []string {
	return []string{tools.ServiceName, shell.ServiceName, systemprompt.ServiceName, shellenv.ServiceName, workingdirectory.ServiceName}
}

// ConfigSchema implements cordis config validation.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the bash tool, preferring the job-backed variant for as
// long as a job registry is composed.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	if value == nil {
		value = map[string]any{}
	}
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	backgroundEnabled := config.EnableRunInBackground == nil || *config.EnableRunInBackground
	// Keeping a timed-out command needs the whole background surface: the job
	// tools to collect and stop it, and the registry itself at execution time.
	promoteOnTimeout := (config.PromoteOnTimeout == nil || *config.PromoteOnTimeout) && backgroundEnabled

	executor, err := ctx.Require(shell.Key)
	if err != nil {
		return err
	}
	directories, err := ctx.Require(workingdirectory.Key)
	if err != nil {
		return err
	}
	envRegistry, err := ctx.Require(shellenv.Key)
	if err != nil {
		return err
	}
	prompt, err := ctx.Require(systemprompt.Key)
	if err != nil {
		return err
	}
	defaultMode := executor.SandboxMode()
	escalationModes := []sandbox.SandboxMode{}
	var policy *sandboxpolicy.SandboxPolicyService
	if defaultMode != "" {
		escalationModes = append(escalationModes, sandbox.ESCALATION_TARGETS...)
		resolved, ok := cordis.Get(ctx, sandboxpolicy.Key)
		if !ok || resolved == nil {
			return errors.New("tool-bash: the mounted bash executor confines but ctx.sandboxPolicy is missing")
		}
		policy = resolved
	}
	tool := &shellTool{
		ctx: ctx, executor: executor, shellEnv: envRegistry, directories: directories, policy: policy,
		escalationModes: escalationModes, backgroundEnabled: backgroundEnabled, promoteOnTimeout: promoteOnTimeout,
	}
	// Cross-call guidance belongs in the prompt rather than one-call schema prose.
	retirement := "The bash tool is no longer available. Its guidance no longer applies."
	if _, err := prompt.Section(ctx, systemprompt.PromptSection{
		Name: "tool:bash", Order: prompt.GetSectionOrder("TOOL_BASH"),
		Text:       "Check the [exit code: N] marker on every bash result; investigate failures before moving on.",
		Retirement: &retirement,
	}); err != nil {
		return err
	}
	register := func(owner cordis.Context, registry jobs.JobRegistry) (func(), error) {
		definition, err := tool.definition(registry)
		if err != nil {
			return nil, err
		}
		service, err := ctx.Require(tools.Key)
		if err != nil {
			return nil, err
		}
		disposer, err := service.Register(owner, definition)
		if err != nil {
			return nil, err
		}
		return disposer.Dispose, nil
	}
	// The background surface follows the registry: the foreground-only variant
	// registers now unless a registry is already composed, the job-backed
	// variant replaces it for as long as `ctx.jobs` is present, and the
	// foreground-only one returns when the registry unloads while this plugin
	// stays.
	if !backgroundEnabled {
		_, err := register(ctx, nil)
		return err
	}
	var foregroundOnly func()
	if _, ok := cordis.Get(ctx, jobs.Key); !ok {
		foregroundOnly, err = register(ctx, nil)
		if err != nil {
			return err
		}
	}
	_, err = ctx.Inject([]string{jobs.ServiceName}, func(jobCtx cordis.Context) error {
		if foregroundOnly != nil {
			foregroundOnly()
			foregroundOnly = nil
		}
		registry, err := jobCtx.Require(jobs.Key)
		if err != nil {
			return err
		}
		unregister, err := register(jobCtx, registry)
		if err != nil {
			return err
		}
		_, err = jobCtx.Effect(func() cordis.Effect {
			return cordis.Effect{cordis.CleanupOf(func() {
				unregister()
				if fiber := ctx.Fiber(); fiber != nil && fiber.IsActive() {
					if restore, err := register(ctx, nil); err == nil {
						foregroundOnly = restore
					}
				}
			})}
		})
		return err
	})
	return err
}

// StreamValueSchema is the canonical captured-stream shape both shell tools
// declare (shared by dsh-tool-pwsh, whose output contract mirrors this one).
func StreamValueSchema() tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{
		Type: "object", AdditionalProperties: tools.Closed, Required: true,
		Properties: tools.ParameterSchemaSpec{
			tools.Prop("text", tools.ValueSchemaSpec{Type: "string", Required: true}),
			tools.Prop("truncated", tools.ValueSchemaSpec{Type: "boolean", Required: true}),
			tools.Prop("spillPath", tools.ValueSchemaSpec{Type: "string"}),
		},
	}
}

// OutputUnionSchema is the canonical result schema of the shell tools: the
// background ack, the promoted hand-over, and the foreground projection.
func OutputUnionSchema() tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{
		OneOf: []tools.ValueSchemaSpec{
			{
				Type: "object", AdditionalProperties: tools.Closed,
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("kind", tools.ValueSchemaSpec{Type: "string", Required: true, Const: KindBackground, HasConst: true}),
					tools.Prop("jobId", tools.ValueSchemaSpec{Type: "string", Required: true}),
					tools.Prop("cwd", tools.ValueSchemaSpec{Type: "string", Required: true}),
				},
			},
			{
				Type: "object", AdditionalProperties: tools.Closed,
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("kind", tools.ValueSchemaSpec{Type: "string", Required: true, Const: KindPromoted, HasConst: true}),
					tools.Prop("cwd", tools.ValueSchemaSpec{Type: "string", Required: true}),
					tools.Prop("jobId", tools.ValueSchemaSpec{Type: "string", Required: true}),
					tools.Prop("timeoutMs", tools.ValueSchemaSpec{Type: "number", Required: true}),
					tools.Prop("output", tools.ValueSchemaSpec{Type: "string", Required: true}),
				},
			},
			{
				Type: "object", AdditionalProperties: tools.Closed,
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("kind", tools.ValueSchemaSpec{Type: "string", Required: true, Const: KindForeground, HasConst: true}),
					tools.Prop("cwd", tools.ValueSchemaSpec{Type: "string", Required: true}),
					tools.Prop("exitCode", tools.ValueSchemaSpec{Type: "", Required: true, OneOf: []tools.ValueSchemaSpec{
						{Type: "integer"}, {Type: "null"},
					}}),
					tools.Prop("signal", tools.ValueSchemaSpec{Type: "", Required: true, OneOf: []tools.ValueSchemaSpec{
						{Type: "string"}, {Type: "null"},
					}}),
					tools.Prop("timedOut", tools.ValueSchemaSpec{Type: "boolean", Required: true}),
					tools.Prop("aborted", tools.ValueSchemaSpec{Type: "boolean", Required: true}),
					tools.Prop("stopped", tools.ValueSchemaSpec{Type: "string"}),
					tools.Prop("timeoutMs", tools.ValueSchemaSpec{Type: "number", Required: true}),
					tools.Prop("stdout", StreamValueSchema()),
					tools.Prop("stderr", StreamValueSchema()),
					tools.Prop("sandbox", tools.ValueSchemaSpec{
						Type: "object", AdditionalProperties: tools.Closed,
						Properties: tools.ParameterSchemaSpec{
							tools.Prop("mode", tools.ValueSchemaSpec{Type: "string", Required: true}),
							tools.Prop("denied", tools.ValueSchemaSpec{Type: "boolean", Required: true}),
							tools.Prop("enforcement", tools.ValueSchemaSpec{Type: "string"}),
							tools.Prop("runnerFailed", tools.ValueSchemaSpec{Type: "boolean"}),
						},
					}),
				},
			},
		},
	}
}
