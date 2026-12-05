// Port of DSH packages/workflow/tool-workflow/src/index.ts.
//
// The model-facing `workflow` tool: run a JavaScript orchestration script that
// fans out subagents, and return the script's final value. Script parsing,
// execution, caps, and cancellation live behind `ctx.workflowEngine`, so a
// hardened engine swaps in without touching what the model sees. Foreground
// execution awaits the run and always disposes it; non-completed reasons become
// tool errors. `run_in_background` registers the run as an owned `ctx.jobs` job.

package toolworkflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/workflow/workflow"
	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name (DSH `export const name`).
const Name = "tool-workflow"

// Inject is DSH `export const inject = ['tools', 'workflowEngine',
// 'systemPrompt']`.
var Inject = []string{tools.ServiceName, workflow.ServiceName, systemprompt.ServiceName}

// Config is the model-facing tool name plus result rendering caps.
type Config struct {
	// ToolName is the model-facing tool name (default `workflow`).
	ToolName string `json:"toolName"`
	// MaxResultChars is the rendered-result ceiling in characters (default
	// 50000).
	MaxResultChars *int `json:"maxResultChars"`
	// EnableRunInBackground exposes `run_in_background` (default true).
	EnableRunInBackground *bool `json:"enableRunInBackground"`
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = z.Object(
	z.Field("toolName", z.String().Default("workflow")),
	z.Field("maxResultChars", z.Natural().Min(1).Default(50000)),
	z.Field("enableRunInBackground", z.Boolean().Default(true)),
)

// Description is the script-authoring contract embedded in the tool
// description.
const Description = `Run a JavaScript workflow script that orchestrates subagents at scale. Use this for work that fans out across many independent pieces — an audit over many files, a migration, multi-angle research, adversarial verification of findings — where you write the orchestration as a script instead of delegating turn by turn.

Script-body hooks:
- ` + "`agent(prompt, opts?): Promise<any>`" + ` — run one subagent to completion. Without ` + "`opts.schema`" + ` it resolves to the child's final text; with ` + "`opts.schema`" + ` (an object-rooted JSON Schema using ONLY type/properties/required/additionalProperties/items/enum/const/oneOf) it resolves to the validated object. Resolves ` + "`null`" + ` when the child fails (filter with ` + "`.filter(Boolean)`" + `). Other opts: ` + "`label`" + ` (display), ` + "`phase`" + ` (progress group), and independent ` + "`provider`" + `/` + "`model`" + ` LLM target overrides.
- ` + "`pipeline(items, ...stages): Promise<any[]>`" + ` — run each item through the stages independently with NO barrier between stages (prefer this for multi-stage work). Each stage receives ` + "`(prev, item, index)`" + `. A stage throw drops that ITEM to ` + "`null`" + ` and skips its remaining stages.
- ` + "`parallel(thunks): Promise<any[]>`" + ` — run zero-argument functions concurrently and await ALL of them (a barrier; use only when a stage genuinely needs every prior result together). A throwing thunk resolves to ` + "`null`" + `.
- ` + "`phase(title)`" + ` — start a progress phase; ` + "`log(message)`" + ` — narrate progress; ` + "`args`" + ` — the tool call's ` + "`args`" + ` input, verbatim.

Misused hooks (bad arguments, unknown options, unsupported schemas, tripped caps) end the whole script instead of producing ` + "`null`" + `. The script has no filesystem, network, timer, or Node.js APIs; the agents do the work.`

// PhaseArgs is one declared workflow phase.
type PhaseArgs struct {
	Title    string  `json:"title"`
	Detail   *string `json:"detail"`
	Provider *string `json:"provider"`
	Model    *string `json:"model"`
}

// MetaArgs is the workflow identity block.
type MetaArgs struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	WhenToUse   *string     `json:"whenToUse"`
	Phases      []PhaseArgs `json:"phases"`
}

// CallArgs is one `workflow` tool call.
type CallArgs struct {
	Script          string         `json:"script"`
	Meta            MetaArgs       `json:"meta"`
	Args            map[string]any `json:"args"`
	RunInBackground *bool          `json:"run_in_background"`
}

// metaOf converts the tool's meta arguments into the seam's meta value.
func (a CallArgs) metaOf() workflow.WorkflowMeta {
	meta := workflow.WorkflowMeta{Name: a.Meta.Name, Description: a.Meta.Description}
	if a.Meta.WhenToUse != nil {
		meta.WhenToUse = *a.Meta.WhenToUse
	}
	for _, phase := range a.Meta.Phases {
		entry := workflow.WorkflowPhase{Title: phase.Title}
		if phase.Detail != nil {
			entry.Detail = *phase.Detail
		}
		if phase.Provider != nil {
			entry.Provider = *phase.Provider
		}
		if phase.Model != nil {
			entry.Model = *phase.Model
		}
		meta.Phases = append(meta.Phases, entry)
	}
	return meta
}

// Value is the tool's canonical result value (the background/foreground
// union).
type Value struct {
	Kind          string                 `json:"kind"`
	JobID         string                 `json:"jobId,omitempty"`
	RunID         workflow.WorkflowRunID `json:"runId"`
	AgentsStarted int                    `json:"agentsStarted,omitempty"`
	Result        any                    `json:"result,omitempty"`
	HasResult     bool                   `json:"-"`
}

// MarshalJSON writes the union member's own shape.
func (v Value) MarshalJSON() ([]byte, error) {
	if v.Kind == "background" {
		return json.Marshal(struct {
			Kind  string `json:"kind"`
			JobID string `json:"jobId"`
			RunID string `json:"runId"`
		}{v.Kind, v.JobID, v.RunID})
	}
	return json.Marshal(struct {
		Kind          string `json:"kind"`
		RunID         string `json:"runId"`
		AgentsStarted int    `json:"agentsStarted"`
		Result        any    `json:"result"`
	}{v.Kind, v.RunID, v.AgentsStarted, v.Result})
}

// workflowValueSchema is the canonical output schema of the tool.
var workflowValueSchema = tools.ValueSchemaSpec{
	OneOf: []tools.ValueSchemaSpec{
		{
			Type: "object", AdditionalProperties: tools.Closed,
			Properties: tools.ParameterSchemaSpec{
				tools.Prop("kind", tools.ValueSchemaSpec{Type: "string", Required: true, Const: "background", HasConst: true}),
				tools.Prop("jobId", tools.ValueSchemaSpec{Type: "string", Required: true}),
				tools.Prop("runId", tools.ValueSchemaSpec{Type: "string", Required: true}),
			},
		},
		{
			Type: "object", AdditionalProperties: tools.Closed,
			Properties: tools.ParameterSchemaSpec{
				tools.Prop("kind", tools.ValueSchemaSpec{Type: "string", Required: true, Const: "foreground", HasConst: true}),
				tools.Prop("runId", tools.ValueSchemaSpec{Type: "string", Required: true}),
				tools.Prop("agentsStarted", tools.ValueSchemaSpec{Type: "integer", Required: true}),
				tools.Prop("result", tools.ValueSchemaSpec{Type: "json", Required: true}),
			},
		},
	},
}

// WorkflowRecorder projects active top-level workflow runs into their parent
// Sessions without letting recording failure affect tool execution.
type WorkflowRecorder interface {
	Start(s *session.Session, run workflow.WorkflowRun)
	Finish(runID workflow.WorkflowRunID, stopReason workflow.WorkflowStopReason)
	Abandon(runID workflow.WorkflowRunID)
}

// recorder is the DSH `createWorkflowRecorder` state.
type recorder struct {
	ctx    cordis.Context
	mu     sync.Mutex
	active map[workflow.WorkflowRunID]*session.Session
}

// renderRecordingError renders a contained recording failure without trusting
// the thrown value.
func renderRecordingError(err error) (text string) {
	defer func() {
		if recover() != nil {
			text = "[unrenderable thrown value]"
		}
	}()
	if err == nil {
		return "null"
	}
	return err.Error()
}

// append appends one record event, containing failures.
func (r *recorder) append(s *session.Session, eventType string, data any) bool {
	if _, err := s.Append(eventType, data, nil); err != nil {
		r.ctx.Logger().Warn("tool-workflow: disabled durable record after "+eventType+" append failed: "+renderRecordingError(err), nil)
		return false
	}
	return true
}

// CreateWorkflowRecorder builds the recorder and subscribes member events.
func CreateWorkflowRecorder(ctx cordis.Context) (WorkflowRecorder, error) {
	r := &recorder{ctx: ctx, active: map[workflow.WorkflowRunID]*session.Session{}}
	if _, err := workflow.OnAgentStart(ctx, func(info workflow.WorkflowRunInfo, member workflow.WorkflowAgentInfo) error {
		target := r.session(info.ID)
		if target == nil {
			return nil
		}
		data := ToolWorkflowAgentStartData{
			RunID: info.ID, Seq: member.Seq, Label: member.Label, Phase: member.Phase, ChildID: member.ChildID,
		}
		if !r.append(target, EventAgentStart, data) {
			r.Abandon(info.ID)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if _, err := workflow.OnAgentEnd(ctx, func(info workflow.WorkflowRunInfo, member workflow.WorkflowAgentEndInfo) error {
		target := r.session(info.ID)
		if target == nil {
			return nil
		}
		data := ToolWorkflowAgentEndData{RunID: info.ID, Seq: member.Seq, Outcome: member.Outcome}
		if !r.append(target, EventAgentEnd, data) {
			r.Abandon(info.ID)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return r, nil
}

// session reads the recorded parent of one run.
func (r *recorder) session(runID workflow.WorkflowRunID) *session.Session {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active[runID]
}

// Start opens one run's record.
func (r *recorder) Start(s *session.Session, run workflow.WorkflowRun) {
	if r.append(s, EventRunStart, ToolWorkflowRunStartData{RunID: run.ID(), Name: run.Meta().Name}) {
		r.mu.Lock()
		r.active[run.ID()] = s
		r.mu.Unlock()
	}
}

// Finish closes one run's record.
func (r *recorder) Finish(runID workflow.WorkflowRunID, stopReason workflow.WorkflowStopReason) {
	target := r.session(runID)
	if target != nil {
		r.append(target, EventRunEnd, ToolWorkflowRunEndData{RunID: runID, StopReason: stopReason})
	}
	r.Abandon(runID)
}

// Abandon stops tracking one run.
func (r *recorder) Abandon(runID workflow.WorkflowRunID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.active, runID)
}

// StopReasonError reports a non-`completed` stop reason.
func StopReasonError(result workflow.WorkflowResult) error {
	switch result.StopReason {
	case workflow.StopCompleted:
		return nil
	case workflow.StopCancelled:
		detail := ""
		if result.Error != "" {
			detail = " (" + result.Error + ")"
		}
		return workflow.NewWorkflowError("workflow run was cancelled"+detail, workflow.CANCELLED, nil)
	case workflow.StopError:
		message := result.Error
		if message == "" {
			message = "unknown error"
		}
		code := result.ErrorCode
		if code == "" {
			code = workflow.RUN_FAILED
		}
		return workflow.NewWorkflowError("workflow run failed: "+message, code, nil)
	default:
		return workflow.NewWorkflowError(fmt.Sprintf("workflow run ended abnormally (%q)", result.StopReason), workflow.RUN_FAILED, nil)
	}
}

// RenderResult renders the run's outcome text: the meta name, agent count, and
// the JSON value (capped).
func RenderResult(name string, agentsStarted int, value any, maxChars int) string {
	rendered := stringifyJSON(value, 2)
	clipped := rendered
	if utf16Len(rendered) > maxChars {
		clipped = utf16Prefix(rendered, maxChars) + "\n… [truncated: " +
			strconv.Itoa(utf16Len(rendered)-maxChars) + " more characters]"
	}
	return `workflow "` + name + `" completed (` + strconv.Itoa(agentsStarted) + " agent" + plural(agentsStarted) + ").\nReturn value:\n" + clipped
}

// plural is the DSH `agent${n === 1 ? ” : 's'}` suffix.
func plural(count int) string {
	if count == 1 {
		return ""
	}
	return "s"
}

// stringifyJSON is `JSON.stringify(value, null, indent)` for JSON data.
func stringifyJSON(value any, indent int) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", strings.Repeat(" ", indent))
	if err := encoder.Encode(value); err != nil {
		return "null"
	}
	return strings.TrimSuffix(buffer.String(), "\n")
}

// utf16Len is the JS `string.length` (UTF-16 code units).
func utf16Len(text string) int { return len(utf16.Encode([]rune(text))) }

// utf16Prefix is `text.slice(0, units)` measured in UTF-16 code units.
func utf16Prefix(text string, units int) string {
	encoded := utf16.Encode([]rune(text))
	if units >= len(encoded) {
		return text
	}
	return string(utf16.Decode(encoded[:units]))
}

// itoa formats one int.
func itoa(value int) string { return strconv.Itoa(value) }

// JobOutcomeOf maps a settled background run onto the job outcome vocabulary.
func JobOutcomeOf(result workflow.WorkflowResult, name string, maxChars int) jobs.JobOutcome {
	switch result.StopReason {
	case workflow.StopCompleted:
		detail := strconv.Itoa(result.AgentsStarted) + " agent" + plural(result.AgentsStarted)
		rendered := RenderResult(name, result.AgentsStarted, result.Value, maxChars)
		return jobs.JobOutcome{Status: jobs.StatusCompleted, Detail: &detail, Result: &rendered}
	case workflow.StopCancelled:
		return jobs.JobOutcome{Status: jobs.StatusKilled}
	case workflow.StopError:
		message := result.Error
		if message == "" {
			message = "unknown error"
		}
		return jobs.JobOutcome{Status: jobs.StatusFailed, Detail: &message}
	default:
		message := fmt.Sprintf("workflow run ended abnormally (%q)", result.StopReason)
		return jobs.JobOutcome{Status: jobs.StatusFailed, Detail: &message}
	}
}

// Plugin is the Loader row `@deepseek-ai/dsh-tool-workflow`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements DSH `export const inject`.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// tool is one registered tool composition.
type tool struct {
	ctx        cordis.Context
	engine     workflow.WorkflowEngine
	recorder   WorkflowRecorder
	mirror     WorkflowRecordMirror
	toolName   string
	maxChars   int
	background bool
}

// Activate registers the prompt section and the tool.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := z.Decode(value, &config); err != nil {
		return err
	}
	if config.ToolName == "" {
		config.ToolName = "workflow"
	}
	maxChars := 50000
	if config.MaxResultChars != nil {
		maxChars = *config.MaxResultChars
	}
	background := true
	if config.EnableRunInBackground != nil {
		background = *config.EnableRunInBackground
	}
	registry, ok := cordis.Get(ctx, tools.Key)
	if !ok || registry == nil {
		return errors.New("tool-workflow: the tools service is unavailable")
	}
	engine, ok := cordis.Get(ctx, workflow.Key)
	if !ok || engine == nil {
		return errors.New("tool-workflow: the workflowEngine service is unavailable")
	}
	prompt, ok := cordis.Get(ctx, systemprompt.Key)
	if !ok || prompt == nil {
		return errors.New("tool-workflow: the systemPrompt service is unavailable")
	}
	recorder, err := CreateWorkflowRecorder(ctx)
	if err != nil {
		return err
	}
	mirror, err := CreateWorkflowRecordMirror(ctx)
	if err != nil {
		return err
	}
	t := &tool{ctx: ctx, engine: engine, recorder: recorder, mirror: mirror,
		toolName: config.ToolName, maxChars: maxChars, background: background}
	// Usage policy ships with the tool.
	retirement := "The " + t.toolName + " tool is no longer available. Its instructions no longer apply."
	if _, err := prompt.Section(ctx, systemprompt.PromptSection{
		Name:       "tool:" + t.toolName,
		Order:      prompt.GetSectionOrder("TOOL_WORKFLOW"),
		Retirement: &retirement,
		Text: "Use the " + t.toolName + " tool ONLY when the user explicitly asks for a workflow or for large " +
			"multi-agent orchestration: you write a JavaScript script (the tool description documents the exact " +
			"format) that fans work out across many subagents with phases and structured results. For one or two " +
			"delegations, prefer plain subagent calls.",
	}); err != nil {
		return err
	}
	definition, err := t.definition()
	if err != nil {
		return err
	}
	_, err = registry.Register(ctx, definition)
	return err
}

// definition builds the tool.
func (t *tool) definition() (*tools.ToolDefinition, error) {
	parameters := tools.ParameterSchemaSpec{
		tools.Prop("script", tools.ValueSchemaSpec{Type: "string", Required: true,
			Description: "The plain JavaScript body, not TypeScript and without an `export const meta` statement; top-level await is allowed. " +
				"End with `return <value>`; the JSON-serializable value is this tool's result."}),
		tools.Prop("meta", tools.ValueSchemaSpec{
			Type: "object", AdditionalProperties: tools.Open, Required: true,
			Description: "The workflow identity as plain JSON, not code.",
			Properties: tools.ParameterSchemaSpec{
				tools.Prop("name", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Short kebab-case workflow name."}),
				tools.Prop("description", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "One-line description of what the workflow does."}),
				tools.Prop("whenToUse", tools.ValueSchemaSpec{Type: "string", Description: "Optional guidance on when this workflow applies."}),
				tools.Prop("phases", tools.ValueSchemaSpec{Type: "array",
					Description: "Optional phase declarations matched by phase() calls.",
					Items: &tools.ValueSchemaSpec{
						Type: "object", AdditionalProperties: tools.Open,
						Properties: tools.ParameterSchemaSpec{
							tools.Prop("title", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "The phase title phase() calls match by exact string."}),
							tools.Prop("detail", tools.ValueSchemaSpec{Type: "string", Description: "Optional one-line description of the phase."}),
							tools.Prop("provider", tools.ValueSchemaSpec{Type: "string", Description: "Optional provider override this phase is expected to use."}),
							tools.Prop("model", tools.ValueSchemaSpec{Type: "string", Description: "Optional model override this phase is expected to use."}),
						},
					}}),
			},
		}),
		tools.Prop("args", tools.ValueSchemaSpec{Type: "object", AdditionalProperties: tools.Open,
			Description: "Optional JSON input exposed to the script as the `args` global (wrap a bare list as a field, e.g. {\"files\": [...]})."}),
	}
	if t.background {
		parameters = append(parameters, tools.Prop("run_in_background", tools.ValueSchemaSpec{Type: "boolean",
			Description: "Run as a background job: return a job id immediately instead of waiting; the return value arrives with the completion notice."}))
	}
	return tools.DefineTool(tools.DefineToolOptions[CallArgs, Value]{
		Name:        t.toolName,
		Description: Description,
		Parameters:  parameters,
		Output: tools.DefineToolOutput[CallArgs, Value]{
			Schema: workflowValueSchema,
			Render: func(args CallArgs, value Value) []llm.ContentBlock {
				if value.Kind == "background" {
					return []llm.ContentBlock{llm.TextBlock(
						`workflow "` + args.Meta.Name + `" started in the background as job ` + value.JobID +
							". Its return value arrives with the completion notice; check on it with job_output, stop it with job_kill.")}
				}
				return []llm.ContentBlock{llm.TextBlock(
					RenderResult(args.Meta.Name, value.AgentsStarted, value.Result, t.maxChars))}
			},
		},
		Execute:       t.execute,
		PresentCall:   t.presentCall,
		PresentResult: t.presentResult,
	})
}

// presentCall is the pending-state card: a generic card titled by the
// workflow's meta name.
func (t *tool) presentCall(args CallArgs) tools.ToolCallView {
	return tools.GenericCallView{Title: "workflow: " + args.Meta.Name, RawInput: args.Script}
}

// presentResult keeps the pending title; the content renders as-is.
func (t *tool) presentResult(CallArgs, tools.ToolResult) tools.ToolResultView {
	return tools.GenericResultView{}
}

// execute runs one tool call.
func (t *tool) execute(args CallArgs, exec *tools.ToolExecution) (Value, error) {
	// Snapshot the call's identity and signal: the pipeline restores
	// `exec.Signal` when the body returns, and the abort bridge below outlives
	// that point.
	signal := exec.Signal
	callID, rootCallID, parent := exec.CallID, exec.RootCallID, exec.Agent
	if parent == nil {
		return Value{}, tools.NewToolContextUnavailableError(
			"workflow tool requires a calling agent (exec.agent was undefined)", nil)
	}
	if args.RunInBackground != nil && *args.RunInBackground {
		if !t.background {
			return Value{}, tools.NewToolArgsError([]string{"run_in_background is disabled for this tool"})
		}
		return t.startBackgroundRun(args, parent, jobs.JobToolCall{CallID: callID, RootCallID: rootCallID}, exec.Parent == nil)
	}

	// Meta/body validation failures throw synchronously here and become
	// isError results via the registry.
	run, err := t.engine.Start(workflow.WorkflowStartRequest{
		Script: args.Script,
		Meta:   args.metaOf(),
		Args:   args.Args,
		Parent: parent,
		Signal: signal,
	})
	if err != nil {
		return Value{}, err
	}
	recordsRun := exec.Parent == nil
	if recordsRun {
		t.recorder.Start(parent.Session(), run)
	}
	// Bridge the tool's abort signal to the run.
	abortDone := make(chan struct{})
	if signal != nil {
		go func() {
			select {
			case <-signal.Done():
				run.Cancel("parent step aborted")
			case <-abortDone:
			}
		}()
	}
	defer close(abortDone)
	result := run.Result()
	// DSH's `finally`: dispose first, then close the record, then abandon it —
	// on every outcome.
	defer func() {
		_ = run.Dispose()
		if recordsRun {
			t.recorder.Finish(run.ID(), result.StopReason)
			t.recorder.Abandon(run.ID())
		}
	}()
	if failure := StopReasonError(result); failure != nil {
		// Caller cancellation keeps its own identity; any other non-clean
		// finish becomes a coded isError result. Report the reason, not
		// partial output.
		if signal != nil && signal.Err() != nil {
			return Value{}, context.Cause(signal)
		}
		return Value{}, failure
	}
	return Value{Kind: "foreground", RunID: run.ID(), AgentsStarted: result.AgentsStarted, Result: result.Value, HasResult: true}, nil
}

// startBackgroundRun registers a background run as an owned job.
func (t *tool) startBackgroundRun(args CallArgs, parent agent.Agent, toolCall jobs.JobToolCall, recordsRun bool) (Value, error) {
	registry, ok := cordis.Get(t.ctx, jobs.Key)
	if !ok || registry == nil {
		return Value{}, tools.NewToolContextUnavailableError(
			"background jobs unavailable: load @deepseek-ai/dsh-jobs and @deepseek-ai/dsh-tool-jobs", nil)
	}
	var runID workflow.WorkflowRunID
	owner := parent.ID()
	jobID, err := registry.Start(jobs.JobSpec{
		Kind:     KindWorkflow,
		Label:    args.Meta.Name,
		Owner:    &owner,
		ToolCall: &toolCall,
		Run: func(job jobs.JobHandle) (jobs.JobHooks, error) {
			// A synchronous engine rejection (META_INVALID/SCRIPT_PARSE)
			// propagates out of the starter, so the registry registers nothing.
			run, err := t.engine.Start(workflow.WorkflowStartRequest{
				Script: args.Script,
				Meta:   args.metaOf(),
				Args:   args.Args,
				Parent: parent,
			})
			if err != nil {
				return jobs.JobHooks{}, err
			}
			runID = run.ID()
			t.mirror.Start(run.ID(), job)
			if recordsRun {
				t.recorder.Start(parent.Session(), run)
			}
			done := make(chan jobs.JobOutcome, 1)
			go func() {
				settled := run.Result()
				// Keep member listeners alive through disposal.
				if disposeErr := run.Dispose(); disposeErr != nil {
					t.ctx.Logger().Warn("background workflow run "+string(run.ID())+" dispose failed: "+renderRecordingError(disposeErr), nil)
				}
				t.mirror.Stop(run.ID())
				if recordsRun {
					t.recorder.Finish(run.ID(), settled.StopReason)
					t.recorder.Abandon(run.ID())
				}
				done <- JobOutcomeOf(settled, args.Meta.Name, t.maxChars)
			}()
			return jobs.JobHooks{
				Cancel: func(reason string) error {
					if reason == "" {
						reason = "background workflow job killed"
					}
					run.Cancel(reason)
					return nil
				},
				Done: func() (jobs.JobOutcome, error) {
					return <-done, nil
				},
			}, nil
		},
	})
	if err != nil {
		return Value{}, err
	}
	return Value{Kind: "background", JobID: jobID, RunID: runID}, nil
}
