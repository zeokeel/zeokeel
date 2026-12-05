// Port of DSH packages/experimental/hooks-claude-code/src/index.ts.
//
// Bridge for unmodified Claude Code command hooks on harness interception
// extension points. It supports SessionStart, prompt/tool pre/post, Stop, and
// subagent start/stop. It owns Claude payloads, environment, substitution, and
// decision mapping; shared execution and parsing live in
// packages/experimental/hook-protocol. `updatedInput` is logged and warned but
// not honored. Bespoke behavior should use typed native plugins on the same
// extension points.

package hooksclaudecode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"sync"
	"sync/atomic"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/experimental/hook-protocol"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the plugin name (DSH `export const name`).
const Name = "hooks-claude-code"

// Inject is DSH `export const inject = ['shell', 'agents', 'workingDirectory']`:
// `shell` runs hooks and `agents` supplies turn numbers; the rest are read
// opportunistically via ctx.get so a deployment can omit them.
var Inject = []string{shell.ServiceName, coreagent.ServiceName, workingdirectory.ServiceName}

// Config is the plugin config: where the CC hook config lives + substitution
// roots. Optional members are pointers because DSH distinguishes an absent
// (`undefined`) value from a present one — an absent `pluginRoot` leaves
// `${CLAUDE_PLUGIN_ROOT}` verbatim, and an absent `projectDir` defaults the
// session workspace.
type Config struct {
	// ConfigPath is a `hooks.json` or a settings file whose `hooks` key holds
	// the config. Process-level: read once at load, a relative path resolves
	// against the process launch cwd, so one config applies to the whole
	// process.
	ConfigPath string `json:"configPath"`
	// PluginRoot replaces `${CLAUDE_PLUGIN_ROOT}` in command strings (the
	// plugin's root dir).
	PluginRoot *string `json:"pluginRoot"`
	// ProjectDir replaces `${CLAUDE_PROJECT_DIR}` in command strings AND is
	// exported as the `CLAUDE_PROJECT_DIR` env var for hook processes. When
	// omitted, the env var defaults per-run to the agent's current directory
	// (the same dir the hook runs in) — Claude Code always exports this var, and
	// common unmodified hooks reference `$CLAUDE_PROJECT_DIR` for
	// project-relative paths.
	ProjectDir *string `json:"projectDir"`
	// DefaultTimeoutMs is the per-hook timeout when a hook sets none (CC
	// default: DefaultHookTimeoutMS).
	DefaultTimeoutMs *float64 `json:"defaultTimeoutMs"`
	// StderrSummaryMaxChars is the character cap for the `hook/result` event's
	// persisted stderr summary.
	StderrSummaryMaxChars *float64 `json:"stderrSummaryMaxChars"`
}

// ConfigSchema is DSH's `Config` schema.
var ConfigSchema = schemastery.Object(
	schemastery.Field("configPath", schemastery.String().Required()),
	schemastery.Field("pluginRoot", schemastery.String()),
	schemastery.Field("projectDir", schemastery.String()),
	schemastery.Field("defaultTimeoutMs", schemastery.Number().Default(hookprotocol.DefaultHookTimeoutMS)),
	schemastery.Field("stderrSummaryMaxChars", schemastery.Number().Default(hookprotocol.DefaultStderrSummaryMaxChars)),
)

// SourceKind is the `{kind:'hooks-claude-code'}` producer source stamped on
// every context this bridge injects.
const SourceKind = "hooks-claude-code"

// subagentType is the `agent_type` value the bridge reports for
// SubagentStart/Stop. The harness subagent seam carries no per-kind label, so
// the bridge uses Claude Code's own Task-tool default — a hooks.json with a
// default/`*`/empty `agent_type` matcher fires; a config matching a specific
// kind (e.g. `code-reviewer`) does not.
const subagentType = "general-purpose"

// handlerCounter is the process-wide monotonic counter behind handler ids
// (DSH's module-level `let handlerCounter`).
var handlerCounter atomic.Uint64

// nextHandlerID returns a stable per-handler id so an invoked/result pair
// correlates in the log.
func nextHandlerID(point string) string {
	return fmt.Sprintf("claude-code:%s:%d", point, handlerCounter.Add(1))
}

// assertPositiveInteger rejects a bounds value that would make the persisted
// event field misbehave silently.
func assertPositiveInteger(name string, value float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) || value < 1 {
		return fmt.Errorf("hooks-claude-code: %s must be a positive integer", name)
	}
	return nil
}

// Plugin is the bridge plugin.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.Plugin.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate decodes the Loader config and applies it.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	return Apply(ctx, config)
}

// bridge is one mounted hook bridge: the parsed config, the resolved services,
// and the detached-run tracker emit-shaped points ride on.
type bridge struct {
	ctx                   cordis.Context
	config                ClaudeCodeHookConfig
	pluginRoot            *string
	projectDir            *string
	defaultTimeoutMs      float64
	stderrSummaryMaxChars int
	shell                 shell.ShellExecutor
	agents                *coreagent.AgentRegistry
	directory             *workingdirectory.WorkingDirectoryService
	detached              hookprotocol.DetachedRuns
	// subagentChildren retains each local child through its paired end so stop
	// hooks keep the session workspace after the handle unregisters the agent.
	// Every retained entry relies on that paired end; a producer that can omit
	// it must provide another release edge.
	subagentChildrenMu sync.Mutex
	subagentChildren   map[subagent.RunID]coreagent.Agent
}

// loadConfig reads and parses the configured file once. A read, JSON, or
// matcher failure is returned so the caller logs it and registers nothing.
func loadConfig(config Config) (ParsedClaudeConfig, error) {
	raw, err := os.ReadFile(config.ConfigPath)
	if err != nil {
		return ParsedClaudeConfig{}, err
	}
	value, err := sf.ParseJSON(raw)
	if err != nil {
		return ParsedClaudeConfig{}, err
	}
	return ParseClaudeCodeConfig(value, SubstitutionVars{PluginRoot: config.PluginRoot, ProjectDir: config.ProjectDir})
}

// Apply is DSH's `apply`: validate, load the config once, then register the
// interception listeners.
func Apply(ctx cordis.Context, config Config) error {
	// Validate before config parsing so a bad value cannot be hidden by its
	// early return.
	stderrSummaryMaxChars := hookprotocol.DefaultStderrSummaryMaxChars
	if config.StderrSummaryMaxChars != nil {
		if err := assertPositiveInteger("stderrSummaryMaxChars", *config.StderrSummaryMaxChars); err != nil {
			return err
		}
		stderrSummaryMaxChars = int(math.Min(*config.StderrSummaryMaxChars, math.MaxInt32))
	}
	defaultTimeoutMs := float64(hookprotocol.DefaultHookTimeoutMS)
	if config.DefaultTimeoutMs != nil {
		defaultTimeoutMs = *config.DefaultTimeoutMs
	}

	executor, ok := cordis.Get(ctx, shell.Key)
	if !ok || executor == nil {
		return errors.New("hooks-claude-code: the shell service is unavailable")
	}
	agents, ok := cordis.Get(ctx, coreagent.Key)
	if !ok || agents == nil {
		return errors.New("hooks-claude-code: the agents service is unavailable")
	}
	directory, ok := cordis.Get(ctx, workingdirectory.Key)
	if !ok || directory == nil {
		return errors.New("hooks-claude-code: the workingDirectory service is unavailable")
	}

	// Parse once at load. A read or parse failure logs and registers nothing.
	parsed, err := loadConfig(config)
	if err != nil {
		ctx.Logger().Warn(fmt.Sprintf("hooks-claude-code: could not load hook config %s: %v — no hooks registered",
			jsonQuote(config.ConfigPath), err), nil)
		return nil
	}
	for _, skipped := range parsed.Skipped {
		ctx.Logger().Warn(fmt.Sprintf("hooks-claude-code: skipping unsupported %s hook on %s (only command hooks run)",
			jsonQuote(skipped.Type), skipped.Event), nil)
	}
	parsedConfig := parsed.Config

	b := &bridge{
		ctx:                   ctx,
		config:                parsedConfig,
		pluginRoot:            config.PluginRoot,
		projectDir:            config.ProjectDir,
		defaultTimeoutMs:      defaultTimeoutMs,
		stderrSummaryMaxChars: stderrSummaryMaxChars,
		shell:                 executor,
		agents:                agents,
		directory:             directory,
		// Emit-shaped points run detached, so track their chains; disposal
		// aborts active hooks and drains continuations before resolving.
		detached:         hookprotocol.CreateDetachedRuns(),
		subagentChildren: map[subagent.RunID]coreagent.Agent{},
	}
	if _, err := ctx.EffectLabeled("hooks-claude-code: drain detached hook runs", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(b.detached.Drain)}
	}); err != nil {
		return err
	}
	return b.register()
}

// register wires every interception point. A registration failure unwinds the
// earlier ones through the fiber.
func (b *bridge) register() error {
	ctx := b.ctx
	if _, err := coreagent.OnCreated(ctx, b.onAgentCreated); err != nil {
		return err
	}
	if _, err := coreagent.OnPreStep(ctx, b.onPreStep); err != nil {
		return err
	}
	if _, err := tools.OnPreExecute(ctx, b.onPreExecute); err != nil {
		return err
	}
	if _, err := tools.OnPostExecute(ctx, b.onPostExecute); err != nil {
		return err
	}
	if _, err := coreagent.OnTurnStopping(ctx, b.onTurnStopping); err != nil {
		return err
	}
	// The subagent lifecycle emits carry the subagent-tree-root scope carrier;
	// scope.On applies DSH's admission rule and strips it, so a bridge-sited
	// listener observes every tree.
	if _, err := scope.On(ctx, subagent.EventStart, func(args []cordis.Value) cordis.EventResult {
		if len(args) == 0 {
			return cordis.Continue()
		}
		if info, ok := args[0].(subagent.RunInfo); ok {
			b.onSubagentStart(info)
		}
		return cordis.Continue()
	}); err != nil {
		return err
	}
	if _, err := scope.On(ctx, subagent.EventEnd, func(args []cordis.Value) cordis.EventResult {
		if len(args) == 0 {
			return cordis.Continue()
		}
		if info, ok := args[0].(subagent.RunEndInfo); ok {
			b.onSubagentEnd(info)
		}
		return cordis.Continue()
	}); err != nil {
		return err
	}
	return nil
}

// runPointOptions are the per-point inputs beyond the payload itself.
type runPointOptions struct {
	// Agent scopes the hook to a session: its workspace is the hook's workdir
	// and its log receives the hook/* pair when Turn is set.
	Agent coreagent.Agent
	// Turn names the open turn the records live inside (nil = no records).
	Turn *int
	// Committed reads the agent's COMMITTED directory instead of ensuring it
	// (used by the observe-only SubagentStop edge, which follows child
	// disposal).
	Committed bool
	// Signal is the owning operation's cancellation.
	Signal context.Context
}

// runPoint runs every command hook configured for point whose matcher selects
// matchQuery, with the per-event payload on stdin, and folds the results.
// Writes a hook/invoked-hook/result pair per hook when opts.Turn names an open
// turn. Detached lifecycle points omit the pair. The merged outcome is a
// neutral, already-most-restrictive view for the caller to map onto its
// extension point decision. matchQuery is the event's matcher subject (tool
// name, session source, …); "" for events that ignore matchers.
func (b *bridge) runPoint(point, matchQuery string, payload *sf.Object, opts runPointOptions) (hookprotocol.MergedHookOutcome, error) {
	groups := hookprotocol.SelectHookGroups(b.config[point], matchQuery, hookprotocol.MatcherModeClaudeCode)
	if len(groups) == 0 {
		return hookprotocol.MergeHookOutputs(nil), nil
	}
	var workdir *string
	if opts.Agent != nil {
		if opts.Committed {
			current := b.directory.Get(opts.Agent.Session())
			workdir = &current
		} else {
			ensured, err := b.directory.Ensure(opts.Signal, opts.Agent)
			if err != nil {
				return hookprotocol.MergedHookOutcome{}, err
			}
			workdir = &ensured
		}
	}
	// CLAUDE_PROJECT_DIR: an explicit config value wins; otherwise default it
	// to the session workspace (the same dir the hook runs in).
	projectDir := b.projectDir
	if projectDir == nil {
		projectDir = workdir
	}
	var hookEnv map[string]string
	if projectDir != nil {
		hookEnv = map[string]string{"CLAUDE_PROJECT_DIR": *projectDir}
	}
	// `{ ...payload, cwd: workdir ?? process.cwd() }`: cwd is appended last.
	cwd := processCwd()
	if workdir != nil {
		cwd = *workdir
	}
	payload.Set("cwd", cwd)

	outputs := []hookprotocol.HookOutput{}
	for _, group := range groups {
		for _, hook := range group.Hooks {
			handlerID := nextHandlerID(point)
			var target *session.Session
			if opts.Agent != nil {
				target = opts.Agent.Session()
			}
			if target != nil && opts.Turn != nil {
				if err := hookprotocol.AppendHookInvoked(target, hookprotocol.HookInvocation{
					Turn: float64(*opts.Turn), Point: point, Dialect: hookprotocol.HookDialectClaudeCode,
					HandlerID: handlerID, Matcher: group.Matcher,
				}); err != nil {
					return hookprotocol.MergedHookOutcome{}, err
				}
			}
			result := hookprotocol.RunHook(b.shell, hook, hookprotocol.RunHookOptions{
				Payload:          payload,
				Env:              hookEnv,
				Cwd:              workdir,
				Signal:           opts.Signal,
				TrailingNewline:  true,
				DefaultTimeoutMs: b.defaultTimeoutMs,
				// Discard a `hookSpecificOutput` block whose `hookEventName` names
				// a different event than the one firing (the schemas key it by
				// event).
				ExpectedEventName: &point,
			}, millisecondClock())
			output := result.Output
			outputs = append(outputs, output)
			if output.UpdatedInput != nil {
				b.ctx.Logger().Warn(fmt.Sprintf("hooks-claude-code: %s hook requested updatedInput, which is not yet honored (ignored)", point), nil)
			}
			if output.SystemMessage != "" {
				b.ctx.Logger().Warn(fmt.Sprintf("hooks-claude-code: %s hook emitted a systemMessage, which is not yet surfaced (ignored)", point), nil)
			}
			if target != nil && opts.Turn != nil {
				if err := hookprotocol.AppendHookResult(target, hookprotocol.HookResultRecord{
					Turn: float64(*opts.Turn), Point: point, HandlerID: handlerID, Output: output,
					StderrSummaryMaxChars: b.stderrSummaryMaxChars, DurationMs: result.DurationMs,
				}); err != nil {
					return hookprotocol.MergedHookOutcome{}, err
				}
			}
		}
	}
	return hookprotocol.MergeHookOutputs(outputs), nil
}

// TODO(hook-continue-false): the merged stop is recorded but needs a run-level
// halt mechanism.

// contextFrom builds additional model context from hook output, or nil when
// empty.
func contextFrom(merged hookprotocol.MergedHookOutcome) *llm.Message {
	if len(merged.AdditionalContext) == 0 {
		return nil
	}
	content := make([]llm.ContentBlock, 0, len(merged.AdditionalContext))
	for _, text := range merged.AdditionalContext {
		content = append(content, llm.TextBlock(text))
	}
	message := llm.CreateUserMessage(content, llm.MessageSource{Kind: SourceKind})
	return &message
}

// prependContext prepends one context without flattening source fields or
// other downstream metadata.
func prependContext(ours llm.Message, theirs []llm.Message) []llm.Message {
	return append([]llm.Message{ours}, theirs...)
}

// onAgentCreated runs the SessionStart hook for a newly entered agent. The
// hook is detached but awaited: creation observes the injected context.
func (b *bridge) onAgentCreated(c context.Context, payload coreagent.CreatedPayload) error {
	ownerSignal, cancel := mergeContexts(c, b.detached.Signal())
	defer cancel()
	// Track the run so disposal aborts a still-running hook process and drains
	// the continuation before resolving; the listener awaits the same run.
	settled := make(chan struct{})
	b.detached.Track(func() error { <-settled; return nil })
	defer close(settled)
	merged, err := b.runPoint("SessionStart", string(payload.Source), sessionStartPayload(payload.Agent, string(payload.Source)), runPointOptions{
		Agent: payload.Agent, Signal: ownerSignal,
	})
	if err != nil {
		b.ctx.Logger().Warn(fmt.Sprintf("hooks-claude-code: SessionStart hook failed: %v", err), nil)
		return nil
	}
	if context := contextFrom(merged); context != nil {
		if err := payload.Agent.Inject(*context); err != nil {
			b.ctx.Logger().Warn(fmt.Sprintf("hooks-claude-code: SessionStart hook failed: %v", err), nil)
		}
	}
	return nil
}

// onPreStep maps UserPromptSubmit onto the pre-step decision: the prompt text
// is the payload; no matcher subject (CC ignores matchers for this event).
func (b *bridge) onPreStep(c context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
	if len(payload.Messages) == 0 {
		return next()
	}
	content := []llm.ContentBlock{}
	for _, message := range payload.Messages {
		content = append(content, message.Content...)
	}
	turn := payload.Turn
	merged, err := b.runPoint("UserPromptSubmit", "", promptPayload(payload.Agent, content), runPointOptions{
		Agent: payload.Agent, Turn: &turn, Signal: c,
	})
	if err != nil {
		return coreagent.PreStepDecision{}, err
	}
	if merged.Decision == hookprotocol.MergedDecisionDeny {
		return coreagent.PreStepDecision{Kind: coreagent.DecisionReject}, nil
	}
	// Delegate so later listeners may still rewrite or reject, then prepend our
	// context only to a downstream enter decision.
	downstream, err := next()
	if err != nil {
		return downstream, err
	}
	ours := contextFrom(merged)
	if ours == nil || downstream.Kind != coreagent.DecisionEnter {
		return downstream, nil
	}
	downstream.Messages = append(downstream.Messages, *ours)
	return downstream, nil
}

// onPreExecute maps PreToolUse onto the pre-execute decision. Matcher subject
// is the tool name.
func (b *bridge) onPreExecute(_ context.Context, exec *tools.ToolExecution, next func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
	turn := b.lastTurn(exec.Agent)
	merged, err := b.runPoint("PreToolUse", exec.Name, preToolPayload(exec), runPointOptions{
		Agent: exec.Agent, Turn: &turn, Signal: exec.Signal,
	})
	if err != nil {
		return tools.PreToolDecision{}, err
	}
	if merged.Decision == hookprotocol.MergedDecisionDeny {
		reason := "blocked by PreToolUse hook"
		if merged.Reason != nil {
			reason = *merged.Reason
		}
		return tools.DenyDecision(reason, &tools.ToolErrorInfo{Name: hookprotocol.HookErrorName, Code: hookprotocol.HookDenied}), nil
	}
	if merged.Decision == hookprotocol.MergedDecisionAsk {
		reason := ""
		if merged.Reason != nil {
			reason = *merged.Reason
		}
		return tools.AskDecision(reason, nil), nil
	}
	return next()
}

// onPostExecute maps PostToolUse onto the post-execute decision. Matcher
// subject is the tool name.
func (b *bridge) onPostExecute(_ context.Context, exec *tools.ToolExecution, result tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
	turn := b.lastTurn(exec.Agent)
	merged, err := b.runPoint("PostToolUse", exec.Name, postToolPayload(exec, result), runPointOptions{
		Agent: exec.Agent, Turn: &turn, Signal: exec.Signal,
	})
	if err != nil {
		return tools.PostToolDecision{}, err
	}
	context := contextFrom(merged)
	if merged.Decision == hookprotocol.MergedDecisionDeny {
		reason := "blocked by PostToolUse hook"
		if merged.Reason != nil {
			reason = *merged.Reason
		}
		decision := tools.PostToolDecision{
			Kind:     tools.DecisionBlock,
			Feedback: []llm.ContentBlock{llm.TextBlock(reason)},
			Info:     &tools.ToolErrorInfo{Name: hookprotocol.HookErrorName, Code: hookprotocol.HookBlocked},
		}
		if context != nil {
			decision.AdditionalContexts = []llm.Message{*context}
		}
		return decision, nil
	}
	// Our hooks did not block. DELEGATE so a later listener can still
	// block/replace, then fold our context onto its decision (a downstream block
	// carries it too).
	downstream, err := next()
	if err != nil {
		return downstream, err
	}
	if context == nil {
		return downstream, nil
	}
	downstream.AdditionalContexts = prependContext(*context, downstream.AdditionalContexts)
	return downstream, nil
}

// onTurnStopping runs the Stop hook. A blocking Stop hook steers at the
// stopping boundary, which makes the machine observe pending input and run
// another step.
//
// TODO(stop-loop-guard): cap consecutive forced continuations; hooks must
// self-limit meanwhile.
func (b *bridge) onTurnStopping(c context.Context, payload coreagent.TurnStoppingPayload) error {
	turn := payload.Turn
	merged, err := b.runPoint("Stop", "", stopPayload(payload.Agent), runPointOptions{
		Agent: payload.Agent, Turn: &turn, Signal: c,
	})
	if err != nil {
		return err
	}
	if merged.Decision == hookprotocol.MergedDecisionDeny {
		// A blocking Stop hook forces continuation.
		text := "continue: blocked by Stop hook"
		if merged.Reason != nil {
			text = *merged.Reason
		}
		return payload.Agent.Steer(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: SourceKind}))
	}
	return nil
}

// onSubagentStart may inject child context: both subagent points use the
// child's directory and the generic agent-type matcher subject.
func (b *bridge) onSubagentStart(info subagent.RunInfo) {
	child, _ := b.agents.Get(info.ID)
	if child != nil {
		b.subagentChildrenMu.Lock()
		b.subagentChildren[info.RunID] = child
		b.subagentChildrenMu.Unlock()
	}
	b.detached.Track(func() error {
		opts := runPointOptions{Signal: b.detached.Signal()}
		if child != nil {
			opts.Agent = child
		}
		merged, err := b.runPoint("SubagentStart", subagentType, subagentPayload("SubagentStart", info.ID, child), opts)
		if err != nil {
			b.ctx.Logger().Warn(fmt.Sprintf("hooks-claude-code: SubagentStart hook failed: %v", err), nil)
			return nil
		}
		context := contextFrom(merged)
		if context != nil && child != nil {
			if err := child.Inject(*context); err != nil {
				b.ctx.Logger().Warn(fmt.Sprintf("hooks-claude-code: SubagentStart hook failed: %v", err), nil)
			}
		}
		return nil
	})
}

// onSubagentEnd only observes.
func (b *bridge) onSubagentEnd(info subagent.RunEndInfo) {
	b.subagentChildrenMu.Lock()
	child, retained := b.subagentChildren[info.RunID]
	delete(b.subagentChildren, info.RunID)
	b.subagentChildrenMu.Unlock()
	if !retained {
		child, _ = b.agents.Get(info.ID)
	}
	b.detached.Track(func() error {
		// The end edge follows child disposal; committed Session state remains
		// readable.
		opts := runPointOptions{Signal: b.detached.Signal()}
		if child != nil {
			opts.Agent = child
			opts.Committed = true
		}
		if _, err := b.runPoint("SubagentStop", subagentType, subagentPayload("SubagentStop", info.ID, child), opts); err != nil {
			b.ctx.Logger().Warn(fmt.Sprintf("hooks-claude-code: SubagentStop hook failed: %v", err), nil)
		}
		return nil
	})
}

// lastTurn reads the last open turn number in the agent's log, or 0 without an
// agent.
func (b *bridge) lastTurn(agent coreagent.Agent) int {
	if agent == nil {
		return 0
	}
	return b.agents.TurnBoundaryOf(agent.Session()).LastTurn
}

// --- Per-event stdin payloads (the CC DIALECT shape). Field names match CC's
// hook input schema; this is the part a bridge owns. ---

// base is the CC payload prefix shared by every event.
func base(agent coreagent.Agent, event string) *sf.Object {
	sessionID := ""
	if agent != nil {
		sessionID = string(agent.Session().ID())
	}
	return sf.NewObject(
		"session_id", sessionID,
		// The persistence seam exposes no artifact path; the field stays empty
		// (a durable consumer gap recorded in this package's README).
		"transcript_path", "",
		"hook_event_name", event,
	)
}

func sessionStartPayload(agent coreagent.Agent, source string) *sf.Object {
	payload := base(agent, "SessionStart")
	payload.Set("source", source)
	return payload
}

func promptPayload(agent coreagent.Agent, content []llm.ContentBlock) *sf.Object {
	payload := base(agent, "UserPromptSubmit")
	payload.Set("prompt", llm.ExtractTextContent(content))
	return payload
}

func preToolPayload(exec *tools.ToolExecution) *sf.Object {
	payload := base(exec.Agent, "PreToolUse")
	payload.Set("tool_name", exec.Name)
	payload.Set("tool_input", toolInput(exec.Arguments))
	payload.Set("tool_use_id", string(exec.CallID))
	return payload
}

func postToolPayload(exec *tools.ToolExecution, result tools.ToolExecutionResult) *sf.Object {
	payload := preToolPayload(exec)
	payload.Set("hook_event_name", "PostToolUse")
	payload.Set("tool_response", llm.ExtractTextContent(result.Content))
	return payload
}

func stopPayload(agent coreagent.Agent) *sf.Object {
	payload := base(agent, "Stop")
	payload.Set("stop_hook_active", false)
	return payload
}

// subagentPayload builds a SubagentStart/SubagentStop payload from the CC base
// (the child's `session_id`/`cwd` when the child agent is available) plus the
// subagent-hook fields. `agent_type` is the CC-default subagentType;
// `stop_hook_active` is present on SubagentStop only (the loop-guard flag,
// always false).
func subagentPayload(event string, id session.SessionID, child coreagent.Agent) *sf.Object {
	payload := base(child, event)
	payload.Set("agent_id", string(id))
	payload.Set("agent_type", subagentType)
	if event == "SubagentStop" {
		payload.Set("stop_hook_active", false)
	}
	return payload
}

// toolInput is the call's parsed arguments object (`exec.arguments` in DSH).
// The value is the lossless JSON value so `tool_input` keeps the caller's own
// shape and number formatting. A call whose arguments were not lossless JSON
// fails before policy, so it never reaches a hook; nil stays JSON null.
func toolInput(arguments json.RawMessage) sf.Value {
	if len(arguments) == 0 {
		return nil
	}
	parsed, err := sf.ParseJSON(arguments)
	if err != nil {
		return nil
	}
	return parsed
}

// processCwd is DSH's `process.cwd()`. A process whose working directory was
// removed reports "" instead of throwing; the payload keeps the field present.
func processCwd() string {
	directory, err := os.Getwd()
	if err != nil {
		return ""
	}
	return directory
}

// millisecondClock is DSH's `() => performance.now()`: a monotonic millisecond
// clock used for the reported hook duration.
func millisecondClock() func() float64 {
	origin := time.Now()
	return func() float64 {
		return float64(time.Since(origin).Microseconds()) / float64(time.Millisecond)
	}
}

// mergeContexts combines cancellation only (DSH `AbortSignal.any`): the result
// is cancelled when any parent is, with that parent's cause. Values do not
// travel, as an AbortSignal carries none.
func mergeContexts(parents ...context.Context) (context.Context, func()) {
	merged, cancel := context.WithCancelCause(context.Background())
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for _, parent := range parents {
		if parent == nil {
			continue
		}
		wg.Add(1)
		go func(parent context.Context) {
			defer wg.Done()
			select {
			case <-parent.Done():
				cancel(context.Cause(parent))
			case <-stop:
			}
		}(parent)
	}
	return merged, func() {
		close(stop)
		wg.Wait()
		cancel(context.Canceled)
	}
}
