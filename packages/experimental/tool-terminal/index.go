// Port of DSH packages/experimental/tool-terminal/src/index.ts.
//
// Six model-facing persistent terminal tools. Owner identity comes from the
// exact tool execution Agent; generic `ctx.jobs` owns background ids and
// collection.

package toolterminal

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "tool-terminal"

// KindPtySend is the job kind of a background terminal send (DSH
// `JobKindMap['pty-send']`).
const KindPtySend jobs.JobKind = "pty-send"

// DEFAULT_MAX_RESULT_BYTES is the default cap for one complete model-facing
// terminal result.
const DEFAULT_MAX_RESULT_BYTES = 256 * 1024

// MIN_MAX_RESULT_BYTES is the smallest cap that preserves registry-issued
// PTY and job ids in creation acknowledgements.
const MIN_MAX_RESULT_BYTES = 64

const maxSafeInteger = float64(1<<53 - 1)

// Config is the model-facing terminal tool configuration.
type Config struct {
	// EnableRunInBackground exposes `run_in_background` and accepts
	// background sends (default true).
	EnableRunInBackground *bool `json:"enableRunInBackground"`
	// MaxResultBytes is the maximum UTF-8 bytes in one complete terminal or
	// task-output result (nil = default).
	MaxResultBytes *float64 `json:"maxResultBytes"`
}

// ConfigSchema is the Schemastery configuration for the terminal tool
// consumer (DSH `Config`).
var ConfigSchema = schemastery.Object(
	schemastery.Field("enableRunInBackground", schemastery.Boolean().Default(true)),
	schemastery.Field("maxResultBytes", schemastery.Number().Step(1).Min(MIN_MAX_RESULT_BYTES).Max(maxSafeInteger).Default(DEFAULT_MAX_RESULT_BYTES)),
)

type spawnArgs struct {
	Type string  `json:"type"`
	Name *string `json:"name"`
	Cwd  *string `json:"cwd"`
}

type sessionArgs struct {
	SessionID string `json:"sessionId"`
}

type sendArgs struct {
	SessionID       string `json:"sessionId"`
	Text            string `json:"text"`
	Submit          *bool  `json:"submit"`
	RunInBackground *bool  `json:"run_in_background"`
}

type readArgs struct {
	SessionID string   `json:"sessionId"`
	Offset    *float64 `json:"offset,omitempty"`
	Count     *float64 `json:"count,omitempty"`
}

type signalArgs struct {
	SessionID string `json:"sessionId"`
	Signal    string `json:"signal"`
}

func sessionStatusSchema(required bool) tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{
		Required: required,
		OneOf: []tools.ValueSchemaSpec{
			{Type: "object", AdditionalProperties: tools.Closed, Properties: tools.ParameterSchemaSpec{
				tools.Prop("kind", tools.ValueSchemaSpec{Type: "string", Required: true, Const: "running", HasConst: true}),
			}},
			{Type: "object", AdditionalProperties: tools.Closed, Properties: tools.ParameterSchemaSpec{
				tools.Prop("kind", tools.ValueSchemaSpec{Type: "string", Required: true, Const: "exited", HasConst: true}),
				tools.Prop("exitCode", tools.ValueSchemaSpec{Required: true, OneOf: []tools.ValueSchemaSpec{{Type: "integer"}, {Type: "null"}}}),
				tools.Prop("signal", tools.ValueSchemaSpec{Required: true, OneOf: []tools.ValueSchemaSpec{{Type: "string"}, {Type: "null"}}}),
			}},
		},
	}
}

func sessionSnapshotProperties() tools.ParameterSchemaSpec {
	return tools.ParameterSchemaSpec{
		tools.Prop("sessionId", tools.ValueSchemaSpec{Type: "string", Required: true}),
		tools.Prop("name", tools.ValueSchemaSpec{Type: "string"}),
		tools.Prop("type", tools.ValueSchemaSpec{Type: "string", Required: true}),
		tools.Prop("pid", tools.ValueSchemaSpec{Type: "integer"}),
		tools.Prop("status", sessionStatusSchema(true)),
	}
}

func backgroundJobOutputSchema() tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{Type: "object", AdditionalProperties: tools.Closed, Properties: tools.ParameterSchemaSpec{
		tools.Prop("kind", tools.ValueSchemaSpec{Type: "string", Required: true, Const: "background", HasConst: true}),
		tools.Prop("jobId", tools.ValueSchemaSpec{Type: "string", Required: true}),
	}}
}

func requireAgent(agent coreagent.Agent) (coreagent.Agent, error) {
	if agent == nil {
		return nil, tools.NewToolContextUnavailableError("terminal tools require an initiating agent", nil)
	}
	return agent, nil
}

// sendAbortedError is the cancellation for a foreground send the caller
// cancelled (DSH `DOMException('terminal send aborted', 'AbortError')`); it
// unwraps to the caller's cancellation, so the tool registry records it as
// `ABORTED`.
type sendAbortedError struct{ cause error }

func (e *sendAbortedError) Error() string { return "terminal send aborted" }
func (e *sendAbortedError) Unwrap() error { return e.cause }

func sessionID(id string) (terminal.TerminalSessionID, error) {
	if id == "" {
		return "", tools.NewToolArgsError([]string{"sessionId must be a non-empty string"})
	}
	return id, nil
}

func textResult(text string, maxBytes int) []llm.ContentBlock {
	return []llm.ContentBlock{llm.TextBlock(BoundTerminalText(text, maxBytes))}
}

func rawContentText(content []llm.ContentBlock) (string, bool) {
	if len(content) != 1 || content[0].Type != "text" {
		return "", false
	}
	return content[0].Text, true
}

func sendDetail(result terminal.TerminalSendResult) string {
	if result.SessionStatus.Kind == "running" {
		return "wait: " + result.WaitReason
	}
	switch {
	case result.SessionStatus.ExitCode != nil:
		return fmt.Sprintf("session exited: %d", *result.SessionStatus.ExitCode)
	case result.SessionStatus.Signal != nil:
		return "session exited: " + *result.SessionStatus.Signal
	}
	return "session exited: unknown"
}

// jsString is JavaScript `String(error)`.
func jsString(err error) string {
	if named, ok := err.(interface{ ErrorName() string }); ok {
		return named.ErrorName() + ": " + err.Error()
	}
	return "Error: " + err.Error()
}

// readPosition converts a model-supplied page position; DSH backends reject
// a non-integer with the same message.
func readPosition(value *float64, message string) (*int, error) {
	if value == nil {
		return nil, nil
	}
	if math.IsNaN(*value) || math.IsInf(*value, 0) || *value != math.Trunc(*value) || math.Abs(*value) > maxSafeInteger {
		return nil, errors.New(message)
	}
	position := int(*value)
	return &position, nil
}

// Plugin is the Loader row `@deepseek-ai/dsh-tool-terminal`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.PluginInject: required capability, registry, and
// prompt services.
func (*Plugin) Inject() []string {
	return []string{terminal.ServiceName, tools.ServiceName, systemprompt.ServiceName, workingdirectory.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	return Apply(ctx, config)
}

// Apply registers all terminal tools and the minimal usage guidance (DSH
// `apply(ctx, config = {})`).
func Apply(ctx cordis.Context, config Config) error {
	enableRunInBackground := config.EnableRunInBackground == nil || *config.EnableRunInBackground
	maxResult := float64(DEFAULT_MAX_RESULT_BYTES)
	if config.MaxResultBytes != nil {
		maxResult = *config.MaxResultBytes
	}
	if math.IsNaN(maxResult) || maxResult != math.Trunc(maxResult) || math.Abs(maxResult) > maxSafeInteger || maxResult < MIN_MAX_RESULT_BYTES {
		return fmt.Errorf("tool-terminal: maxResultBytes must be a safe integer of at least %d", MIN_MAX_RESULT_BYTES)
	}
	maxResultBytes := int(maxResult)
	terminals, ok := cordis.Get(ctx, terminal.Key)
	registry, ok2 := cordis.Get(ctx, tools.Key)
	prompt, ok3 := cordis.Get(ctx, systemprompt.Key)
	if !ok || !ok2 || !ok3 || terminals == nil || registry == nil || prompt == nil {
		return errors.New("tool-terminal: required services are unavailable")
	}
	finalizeContent := func(_ *tools.ToolExecution, result *tools.ToolExecutionResult) []llm.ContentBlock {
		raw, ok := rawContentText(result.Content)
		if !ok {
			return nil
		}
		return textResult(raw, maxResultBytes)
	}
	retirement := "The pty tool is no longer available. Its guidance no longer applies."
	if _, err := prompt.Section(ctx, systemprompt.PromptSection{
		Name:       "tool:pty",
		Order:      prompt.GetSectionOrder("TOOL_PTY"),
		Text:       "Use a terminal session only when work needs persistent terminal state or interactive stdin; prefer shell/read/write/edit for bounded one-shot operations. Track every terminal session id and close sessions that no longer matter. An inferred_idle or timeout result does not prove the foreground command exited.",
		Retirement: &retirement,
	}); err != nil {
		return err
	}
	register := func(definition *tools.ToolDefinition, err error) error {
		if err != nil {
			return err
		}
		_, err = registry.Register(ctx, definition)
		return err
	}

	openProperties := append(sessionSnapshotProperties(), tools.Prop("motd", tools.ValueSchemaSpec{Type: "string", Required: true}))
	if err := register(tools.DefineTool(tools.DefineToolOptions[spawnArgs, SpawnValue]{
		Name:        "terminal_open",
		Description: "Create a persistent, owner-isolated terminal session from a registered backend type. Use this for shell or REPL state that must survive across tool calls.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("type", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Registered terminal backend type, usually \"shell\"."}),
			tools.Prop("name", tools.ValueSchemaSpec{Type: "string", Description: "Optional owner-local display name such as \"main\" or \"gdb\"."}),
			tools.Prop("cwd", tools.ValueSchemaSpec{Type: "string", Description: "Initial working directory, relative to the Session current directory when not absolute."}),
		},
		FinalizeContent: finalizeContent,
		Output: tools.DefineToolOutput[spawnArgs, SpawnValue]{
			Schema: tools.ValueSchemaSpec{Type: "object", AdditionalProperties: tools.Closed, Properties: openProperties},
			Render: func(_ spawnArgs, value SpawnValue) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(RenderSpawn(value, maxResultBytes))}
			},
		},
		Execute: func(args spawnArgs, exec *tools.ToolExecution) (SpawnValue, error) {
			if args.Type == "" {
				return SpawnValue{}, tools.NewToolArgsError([]string{"type must be a non-empty string"})
			}
			owner, err := requireAgent(exec.Agent)
			if err != nil {
				return SpawnValue{}, err
			}
			directories, ok := cordis.Get(ctx, workingdirectory.Key)
			if !ok || directories == nil {
				return SpawnValue{}, errors.New("tool-terminal: workingDirectory service unavailable")
			}
			cwd, err := directories.Ensure(exec.Signal, owner)
			if err != nil {
				return SpawnValue{}, err
			}
			if args.Cwd != nil {
				if filepath.IsAbs(*args.Cwd) {
					cwd = filepath.Clean(*args.Cwd)
				} else {
					cwd = filepath.Join(cwd, *args.Cwd)
				}
			}
			result, err := terminals.Spawn(owner, terminal.TerminalSpawnRequest{Type: args.Type, Name: args.Name, Cwd: &cwd}, exec.Signal)
			if err != nil {
				return SpawnValue{}, err
			}
			return SpawnValue{SessionSnapshot: snapshotOf(result.TerminalSessionSnapshot), Motd: result.Motd}, nil
		},
		PresentCall: func(args spawnArgs) tools.ToolCallView {
			label := args.Type
			if args.Name != nil {
				label = *args.Name
			}
			return tools.GenericCallView{Title: "Open terminal " + label, Kind: tools.KindExecute}
		},
	})); err != nil {
		return err
	}

	sendDescription := "Send text to a persistent terminal. By default Enter is submitted and the call waits for a prompt, stdin wait, output silence, timeout, or session exit."
	sendParameters := tools.ParameterSchemaSpec{
		tools.Prop("sessionId", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Terminal session id returned by terminal_open or terminal_list."}),
		tools.Prop("text", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "UTF-8 text to write to the terminal."}),
		tools.Prop("submit", tools.ValueSchemaSpec{Type: "boolean", Description: "Submit Enter after text (default true). Set false for control characters or incomplete REPL input."}),
	}
	if enableRunInBackground {
		sendDescription += " Background mode returns a job id for job_output/job_kill."
		sendParameters = append(sendParameters, tools.Prop("run_in_background", tools.ValueSchemaSpec{Type: "boolean", Description: "Return a job id immediately; collect with job_output or stop with job_kill."}))
	}
	if err := register(tools.DefineTool(tools.DefineToolOptions[sendArgs, SendValue]{
		Name:            "terminal_send",
		Description:     sendDescription,
		Parameters:      sendParameters,
		FinalizeContent: finalizeContent,
		Output: tools.DefineToolOutput[sendArgs, SendValue]{
			Schema: tools.ValueSchemaSpec{OneOf: []tools.ValueSchemaSpec{
				backgroundJobOutputSchema(),
				{Type: "object", AdditionalProperties: tools.Closed, Properties: tools.ParameterSchemaSpec{
					tools.Prop("kind", tools.ValueSchemaSpec{Type: "string", Required: true, Const: "foreground", HasConst: true}),
					tools.Prop("viewport", tools.ValueSchemaSpec{Type: "string", Required: true}),
					tools.Prop("waitReason", tools.ValueSchemaSpec{Type: "string", Required: true, Enum: []any{"stdin_read", "inferred_idle", "timeout", "session_exit"}}),
					tools.Prop("sessionStatus", sessionStatusSchema(true)),
					tools.Prop("truncated", tools.ValueSchemaSpec{Type: "boolean", Required: true}),
				}},
			}},
			Render: func(_ sendArgs, value SendValue) []llm.ContentBlock {
				if value.Kind == "background" {
					return []llm.ContentBlock{llm.TextBlock("started background job " + value.JobID)}
				}
				return []llm.ContentBlock{llm.TextBlock(RenderSend(value.result(), maxResultBytes))}
			},
			PresentationMeta: func(_ sendArgs, value SendValue) any {
				if value.Kind == "foreground" {
					return value.meta()
				}
				return nil
			},
		},
		Execute: func(args sendArgs, exec *tools.ToolExecution) (SendValue, error) {
			owner, err := requireAgent(exec.Agent)
			if err != nil {
				return SendValue{}, err
			}
			id, err := sessionID(args.SessionID)
			if err != nil {
				return SendValue{}, err
			}
			request := terminal.TerminalSendRequest{Text: args.Text, Submit: args.Submit == nil || *args.Submit}
			if args.RunInBackground != nil && *args.RunInBackground {
				if !enableRunInBackground {
					return SendValue{}, tools.NewToolArgsError([]string{"run_in_background is disabled by tool-terminal configuration (enableRunInBackground: false)"})
				}
				registry, ok := cordis.Get(ctx, jobs.Key)
				if !ok || registry == nil {
					return SendValue{}, tools.NewToolContextUnavailableError("background terminal sends require @deepseek-ai/dsh-jobs and @deepseek-ai/dsh-tool-jobs", nil)
				}
				jobID, err := startBackgroundSend(registry, terminals, owner, id, args.Text, request, exec, maxResultBytes)
				if err != nil {
					return SendValue{}, err
				}
				return SendValue{Kind: "background", JobID: jobID}, nil
			}
			request.Signal = exec.Signal
			operation, err := terminals.StartSend(owner, id, request)
			if err != nil {
				return SendValue{}, err
			}
			result, err := operation.Done()
			if err != nil {
				return SendValue{}, err
			}
			if exec.Signal != nil && exec.Signal.Err() != nil {
				return SendValue{}, &sendAbortedError{cause: context.Cause(exec.Signal)}
			}
			return SendValue{Kind: "foreground", Viewport: result.Viewport, WaitReason: result.WaitReason,
				SessionStatus: SessionStatus{result.SessionStatus}, Truncated: result.Truncated}, nil
		},
		PresentCall: func(args sendArgs) tools.ToolCallView {
			if args.RunInBackground != nil && *args.RunInBackground {
				return tools.GenericCallView{Title: fmt.Sprintf("Send to terminal %s in background", args.SessionID), Kind: tools.KindExecute, RawInput: args.Text}
			}
			// Keep these Host-only fallbacks aligned with the conversation
			// locale keys `terminal.sendInput` and `terminal.session` used by Web.
			title := args.Text
			if title == "" {
				title = "(send input)"
			}
			return tools.TerminalCallView{Title: title, Description: "Terminal " + args.SessionID}
		},
		PresentResult: func(args sendArgs, result tools.ToolResult) tools.ToolResultView {
			if (args.RunInBackground != nil && *args.RunInBackground) || result.IsError {
				return nil
			}
			raw, ok := rawContentText(result.Content)
			if !ok {
				return nil
			}
			return tools.TerminalResultView{Output: raw}
		},
	})); err != nil {
		return err
	}

	if err := register(tools.DefineTool(tools.DefineToolOptions[readArgs, terminal.TerminalReadResult]{
		Name:        "terminal_read",
		Description: "Read a bounded page of retained output from a persistent terminal without sending input.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("sessionId", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Terminal session id."}),
			tools.Prop("offset", tools.ValueSchemaSpec{Type: "number", Description: "Newest-relative line offset (default 0)."}),
			tools.Prop("count", tools.ValueSchemaSpec{Type: "number", Description: "Requested line count (default 500; backend caps apply)."}),
		},
		FinalizeContent: finalizeContent,
		Output: tools.DefineToolOutput[readArgs, terminal.TerminalReadResult]{
			Schema: tools.ValueSchemaSpec{Type: "object", AdditionalProperties: tools.Closed, Properties: tools.ParameterSchemaSpec{
				tools.Prop("text", tools.ValueSchemaSpec{Type: "string", Required: true}),
				tools.Prop("totalLines", tools.ValueSchemaSpec{Type: "integer", Required: true}),
				tools.Prop("lineBegin", tools.ValueSchemaSpec{Type: "integer", Required: true}),
				tools.Prop("lineEnd", tools.ValueSchemaSpec{Type: "integer", Required: true}),
				tools.Prop("truncated", tools.ValueSchemaSpec{Type: "boolean", Required: true}),
			}},
			Render: func(_ readArgs, value terminal.TerminalReadResult) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(RenderRead(value, maxResultBytes))}
			},
		},
		Execute: func(args readArgs, exec *tools.ToolExecution) (terminal.TerminalReadResult, error) {
			owner, err := requireAgent(exec.Agent)
			if err != nil {
				return terminal.TerminalReadResult{}, err
			}
			id, err := sessionID(args.SessionID)
			if err != nil {
				return terminal.TerminalReadResult{}, err
			}
			offset, err := readPosition(args.Offset, "PTY read offset must be a non-negative safe integer")
			if err != nil {
				return terminal.TerminalReadResult{}, err
			}
			count, err := readPosition(args.Count, "PTY read count must be a positive safe integer")
			if err != nil {
				return terminal.TerminalReadResult{}, err
			}
			return terminals.Read(owner, id, terminal.TerminalReadRequest{Offset: offset, Count: count})
		},
		PresentCall: func(args readArgs) tools.ToolCallView {
			return tools.GenericCallView{Title: "Read terminal " + args.SessionID, Kind: tools.KindRead, RawInput: args}
		},
	})); err != nil {
		return err
	}

	if err := register(tools.DefineTool(tools.DefineToolOptions[signalArgs, terminal.TerminalSignalResult]{
		Name:        "terminal_signal",
		Description: "Send an allowed signal to the current foreground process group of a persistent terminal.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("sessionId", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Terminal session id."}),
			tools.Prop("signal", tools.ValueSchemaSpec{Type: "string", Required: true, Enum: []any{"SIGINT", "SIGTERM", "SIGKILL", "SIGTSTP", "SIGHUP"}, Description: "Signal to deliver. Shell-targeted SIGKILL is rejected; use terminal_close."}),
		},
		FinalizeContent: finalizeContent,
		Output: tools.DefineToolOutput[signalArgs, terminal.TerminalSignalResult]{
			Schema: tools.ValueSchemaSpec{Type: "object", AdditionalProperties: tools.Closed, Properties: tools.ParameterSchemaSpec{
				tools.Prop("delivered", tools.ValueSchemaSpec{Type: "boolean", Required: true, Const: true, HasConst: true}),
				tools.Prop("targetPgid", tools.ValueSchemaSpec{Type: "integer", Required: true}),
			}},
			Render: func(args signalArgs, value terminal.TerminalSignalResult) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(fmt.Sprintf("delivered %s to foreground process group %d", args.Signal, value.TargetPgid))}
			},
		},
		Execute: func(args signalArgs, exec *tools.ToolExecution) (terminal.TerminalSignalResult, error) {
			owner, err := requireAgent(exec.Agent)
			if err != nil {
				return terminal.TerminalSignalResult{}, err
			}
			id, err := sessionID(args.SessionID)
			if err != nil {
				return terminal.TerminalSignalResult{}, err
			}
			return terminals.Signal(owner, id, args.Signal)
		},
		PresentCall: func(args signalArgs) tools.ToolCallView {
			return tools.GenericCallView{Title: "Signal terminal " + args.SessionID, Kind: tools.KindExecute, RawInput: args}
		},
	})); err != nil {
		return err
	}

	if err := register(tools.DefineTool(tools.DefineToolOptions[sessionArgs, CloseValue]{
		Name:        "terminal_close",
		Description: "Close one persistent terminal and wait until its captured owned process tree is gone.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("sessionId", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Terminal session id."}),
		},
		FinalizeContent: finalizeContent,
		Output: tools.DefineToolOutput[sessionArgs, CloseValue]{
			Schema: tools.ValueSchemaSpec{Type: "object", AdditionalProperties: tools.Closed, Properties: tools.ParameterSchemaSpec{
				tools.Prop("sessionId", tools.ValueSchemaSpec{Type: "string", Required: true}),
				tools.Prop("outcome", tools.ValueSchemaSpec{Type: "string", Required: true, Enum: []any{"closed", "already-closing"}}),
			}},
			Render: func(_ sessionArgs, value CloseValue) []llm.ContentBlock {
				if value.Outcome == "closed" {
					return []llm.ContentBlock{llm.TextBlock("closed terminal session " + value.SessionID)}
				}
				return []llm.ContentBlock{llm.TextBlock(fmt.Sprintf("terminal session %s was already closing", value.SessionID))}
			},
		},
		Execute: func(args sessionArgs, exec *tools.ToolExecution) (CloseValue, error) {
			id, err := sessionID(args.SessionID)
			if err != nil {
				return CloseValue{}, err
			}
			owner, err := requireAgent(exec.Agent)
			if err != nil {
				return CloseValue{}, err
			}
			closed, err := terminals.Kill(owner, id, "")
			if err != nil {
				return CloseValue{}, err
			}
			outcome := "already-closing"
			if closed {
				outcome = "closed"
			}
			return CloseValue{SessionID: id, Outcome: outcome}, nil
		},
		PresentCall: func(args sessionArgs) tools.ToolCallView {
			return tools.GenericCallView{Title: "Close terminal " + args.SessionID, Kind: tools.KindDelete}
		},
	})); err != nil {
		return err
	}

	return register(tools.DefineTool(tools.DefineToolOptions[struct{}, []SessionSnapshot]{
		Name:            "terminal_list",
		Description:     "List persistent terminal sessions owned by the current agent.",
		Parameters:      tools.ParameterSchemaSpec{},
		FinalizeContent: finalizeContent,
		Output: tools.DefineToolOutput[struct{}, []SessionSnapshot]{
			Schema: tools.ValueSchemaSpec{Type: "array", Items: &tools.ValueSchemaSpec{Type: "object", AdditionalProperties: tools.Closed, Properties: sessionSnapshotProperties()}},
			Render: func(_ struct{}, value []SessionSnapshot) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(RenderList(value, maxResultBytes))}
			},
		},
		Execute: func(_ struct{}, exec *tools.ToolExecution) ([]SessionSnapshot, error) {
			owner, err := requireAgent(exec.Agent)
			if err != nil {
				return nil, err
			}
			listed := []SessionSnapshot{}
			for _, snapshot := range terminals.List(owner) {
				listed = append(listed, snapshotOf(snapshot))
			}
			return listed, nil
		},
		PresentCall: func(struct{}) tools.ToolCallView {
			return tools.GenericCallView{Title: "List terminal sessions", Kind: tools.KindRead}
		},
	}))
}

// startBackgroundSend registers one background send as a generic job; the
// send starts inside the job starter, after admission.
func startBackgroundSend(registry jobs.JobRegistry, terminals *terminal.TerminalSessionService, owner coreagent.Agent, id terminal.TerminalSessionID,
	text string, request terminal.TerminalSendRequest, exec *tools.ToolExecution, maxResultBytes int) (jobs.JobID, error) {
	var mu sync.Mutex
	cancelRequested := false
	var operation terminal.TerminalSendOperation
	label := text
	if label == "" {
		label = "(input)"
	}
	ownerID := owner.ID()
	limit := int64(maxResultBytes)
	return registry.Start(jobs.JobSpec{
		Kind:             KindPtySend,
		Label:            fmt.Sprintf("%s: %s", id, label),
		ToolCall:         &jobs.JobToolCall{CallID: exec.CallID, RootCallID: exec.RootCallID},
		Owner:            &ownerID,
		OutputLimitBytes: &limit,
		Output: []jobs.JobOutputSource{SendSource(func() terminal.TerminalSendOperation {
			mu.Lock()
			defer mu.Unlock()
			return operation
		})},
		Run: func(jobs.JobHandle) (jobs.JobHooks, error) {
			started, err := terminals.StartSend(owner, id, request)
			if err != nil {
				return jobs.JobHooks{}, err
			}
			mu.Lock()
			operation = started
			mu.Unlock()
			return jobs.JobHooks{
				Cancel: func(string) error {
					mu.Lock()
					cancelRequested = true
					mu.Unlock()
					started.Cancel()
					return nil
				},
				Done: func() (jobs.JobOutcome, error) {
					result, err := started.Done()
					if err != nil {
						detail := jsString(err)
						return jobs.JobOutcome{Status: "failed", Detail: &detail}, nil
					}
					mu.Lock()
					status := "completed"
					if cancelRequested {
						status = "killed"
					}
					mu.Unlock()
					detail := sendDetail(result)
					return jobs.JobOutcome{Status: status, Detail: &detail}, nil
				},
			}, nil
		},
	})
}
