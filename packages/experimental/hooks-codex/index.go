// Port of DSH packages/experimental/hooks-codex/src/index.ts.
//
// Bridge for unmodified Codex command hooks on harness interception points. It
// supports five points (SessionStart, prompt/tool pre/post, Stop), regex-only
// matchers, snake_case payloads without a trailing newline, no hook environment
// or command substitution, and no pre-tool approval or rewrite path; only
// blocking decisions are honored. Shared execution and parsing live in
// packages/experimental/hook-protocol.

package hookscodex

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
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/experimental/hook-protocol"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the plugin name (DSH `export const name`).
const Name = "hooks-codex"

// Inject is DSH `export const inject = ['shell', 'agents', 'workingDirectory']`.
var Inject = []string{shell.ServiceName, coreagent.ServiceName, workingdirectory.ServiceName}

// Config is the plugin config: where the Codex hooks.json lives + the model
// name for payloads. Optional members are pointers because DSH distinguishes
// an absent (`undefined`) value from a present one.
type Config struct {
	// ConfigPath is a Codex `hooks.json`. Process-level: read once at load, a
	// relative path resolves against the process launch cwd.
	ConfigPath string `json:"configPath"`
	// Model is the model name stamped on every payload (Codex includes `model`
	// on each event).
	Model *string `json:"model"`
	// DefaultTimeoutMs is the per-hook timeout when a hook sets none (Codex
	// default: DefaultHookTimeoutMS).
	DefaultTimeoutMs *float64 `json:"defaultTimeoutMs"`
	// StderrSummaryMaxChars is the character cap for the `hook/result` event's
	// persisted stderr summary.
	StderrSummaryMaxChars *float64 `json:"stderrSummaryMaxChars"`
}

// ConfigSchema is DSH's `Config` schema.
var ConfigSchema = schemastery.Object(
	schemastery.Field("configPath", schemastery.String().Required()),
	schemastery.Field("model", schemastery.String().Default("")),
	schemastery.Field("defaultTimeoutMs", schemastery.Number().Default(hookprotocol.DefaultHookTimeoutMS)),
	schemastery.Field("stderrSummaryMaxChars", schemastery.Number().Default(hookprotocol.DefaultStderrSummaryMaxChars)),
)

// SourceKind is the `{kind:'hooks-codex'}` producer source stamped on every
// context this bridge injects.
const SourceKind = "hooks-codex"

// handlerCounter is the process-wide monotonic counter behind handler ids.
var handlerCounter atomic.Uint64

// nextHandlerID returns a stable per-handler id so an invoked/result pair
// correlates in the log.
func nextHandlerID(point string) string {
	return fmt.Sprintf("codex:%s:%d", point, handlerCounter.Add(1))
}

// assertPositiveInteger rejects a bounds value that would make the persisted
// event field misbehave silently.
func assertPositiveInteger(name string, value float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) || value < 1 {
		return fmt.Errorf("hooks-codex: %s must be a positive integer", name)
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

// bridge is one mounted hook bridge.
type bridge struct {
	ctx                   cordis.Context
	config                CodexHookConfig
	model                 string
	defaultTimeoutMs      float64
	stderrSummaryMaxChars int
	shell                 shell.ShellExecutor
	agents                *coreagent.AgentRegistry
	directory             *workingdirectory.WorkingDirectoryService
	detached              hookprotocol.DetachedRuns
}

// loadConfig reads and parses the configured file once. A read, JSON, or
// matcher failure is returned so the caller logs it and registers nothing.
func loadConfig(path string) (ParsedCodexConfig, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ParsedCodexConfig{}, err
	}
	value, err := sf.ParseJSON(raw)
	if err != nil {
		return ParsedCodexConfig{}, err
	}
	return ParseCodexConfig(value)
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
		return errors.New("hooks-codex: the shell service is unavailable")
	}
	agents, ok := cordis.Get(ctx, coreagent.Key)
	if !ok || agents == nil {
		return errors.New("hooks-codex: the agents service is unavailable")
	}
	directory, ok := cordis.Get(ctx, workingdirectory.Key)
	if !ok || directory == nil {
		return errors.New("hooks-codex: the workingDirectory service is unavailable")
	}

	parsed, err := loadConfig(config.ConfigPath)
	if err != nil {
		ctx.Logger().Warn(fmt.Sprintf("hooks-codex: could not load hook config %s: %v — no hooks registered",
			jsonQuote(config.ConfigPath), err), nil)
		return nil
	}
	for _, skipped := range parsed.Skipped {
		ctx.Logger().Warn(fmt.Sprintf("hooks-codex: skipping %s on %s (only sync command hooks run)",
			skipped.Reason, skipped.Event), nil)
	}

	model := ""
	if config.Model != nil {
		model = *config.Model
	}

	b := &bridge{
		ctx:                   ctx,
		config:                parsed.Config,
		model:                 model,
		defaultTimeoutMs:      defaultTimeoutMs,
		stderrSummaryMaxChars: stderrSummaryMaxChars,
		shell:                 executor,
		agents:                agents,
		directory:             directory,
		// SessionStart is the one emit-shaped (detached) point Codex has: track
		// its run chains so disposal aborts a still-running hook process and
		// drains the continuation.
		detached: hookprotocol.CreateDetachedRuns(),
	}
	if _, err := ctx.EffectLabeled("hooks-codex: drain detached hook runs", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(b.detached.Drain)}
	}); err != nil {
		return err
	}
	return b.register()
}

// register wires every interception point.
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
	return nil
}

// runPointOptions are the per-point inputs beyond the payload itself.
type runPointOptions struct {
	Agent coreagent.Agent
	Turn  *int
	// Signal is the owning operation's cancellation.
	Signal context.Context
	// PlainStdoutAsContext feeds a clean hook's PLAIN (non-JSON) stdout as
	// `additionalContext` (Codex SessionStart/UserPromptSubmit).
	PlainStdoutAsContext bool
}

// runPoint runs and folds one configured Codex hook point. A supplied turn
// records the hook invocation/result pair inside that open turn; the detached
// lifecycle point omits it.
func (b *bridge) runPoint(point, matchQuery string, payload *sf.Object, opts runPointOptions) (hookprotocol.MergedHookOutcome, error) {
	groups := hookprotocol.SelectHookGroups(b.config[point], matchQuery, hookprotocol.MatcherModeCodex)
	if len(groups) == 0 {
		return hookprotocol.MergeHookOutputs(nil), nil
	}
	var workdir *string
	if opts.Agent != nil {
		ensured, err := b.directory.Ensure(opts.Signal, opts.Agent)
		if err != nil {
			return hookprotocol.MergedHookOutcome{}, err
		}
		workdir = &ensured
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
					Turn: float64(*opts.Turn), Point: point, Dialect: hookprotocol.HookDialectCodex,
					HandlerID: handlerID, Matcher: group.Matcher,
				}); err != nil {
					return hookprotocol.MergedHookOutcome{}, err
				}
			}
			result := hookprotocol.RunHook(b.shell, hook, hookprotocol.RunHookOptions{
				Payload:          payload,
				Cwd:              workdir,
				Signal:           opts.Signal,
				TrailingNewline:  false, // Codex writes stdin without a trailing newline.
				DefaultTimeoutMs: b.defaultTimeoutMs,
				// Discard a `hookSpecificOutput` block naming a different event.
				ExpectedEventName: &point,
			}, millisecondClock())
			output := result.Output
			// Clean plain stdout becomes context only when no structured context
			// exists; nonzero output and raw JSON never leak as prose.
			if opts.PlainStdoutAsContext && output.ExitCode != nil && *output.ExitCode == 0 &&
				output.AdditionalContext == "" && len(output.Stdout) > 0 && !hasJSONPrefix(output.Stdout) {
				output.AdditionalContext = output.Stdout
			}
			outputs = append(outputs, output)
			// Execution and decision mapping remain in each bridge so dialect
			// differences stay explicit at their owning extension point.
			if output.SystemMessage != "" {
				b.ctx.Logger().Warn(fmt.Sprintf("hooks-codex: %s hook emitted a systemMessage, which is not yet surfaced (ignored)", point), nil)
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

// onAgentCreated runs the SessionStart hook for a newly entered agent.
func (b *bridge) onAgentCreated(c context.Context, payload coreagent.CreatedPayload) error {
	ownerSignal, cancel := mergeContexts(c, b.detached.Signal())
	defer cancel()
	settled := make(chan struct{})
	b.detached.Track(func() error { <-settled; return nil })
	defer close(settled)
	sessionStart := base(payload.Agent, "SessionStart", b.model)
	sessionStart.Set("source", string(payload.Source))
	merged, err := b.runPoint("SessionStart", string(payload.Source), sessionStart, runPointOptions{
		Agent: payload.Agent, Signal: ownerSignal, PlainStdoutAsContext: true,
	})
	if err != nil {
		b.ctx.Logger().Warn(fmt.Sprintf("hooks-codex: SessionStart hook failed: %v", err), nil)
		return nil
	}
	if context := contextFrom(merged); context != nil {
		if err := payload.Agent.Inject(*context); err != nil {
			b.ctx.Logger().Warn(fmt.Sprintf("hooks-codex: SessionStart hook failed: %v", err), nil)
		}
	}
	return nil
}

// onPreStep maps UserPromptSubmit onto the pre-step decision. Codex supports
// reject, not rewrite or ask.
func (b *bridge) onPreStep(c context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
	if len(payload.Messages) == 0 {
		return next()
	}
	content := []llm.ContentBlock{}
	for _, message := range payload.Messages {
		content = append(content, message.Content...)
	}
	turn := payload.Turn
	prompt := base(payload.Agent, "UserPromptSubmit", b.model)
	prompt.Set("turn_id", intString(payload.Turn))
	prompt.Set("prompt", llm.ExtractTextContent(content))
	merged, err := b.runPoint("UserPromptSubmit", "", prompt, runPointOptions{
		Agent: payload.Agent, Turn: &turn, Signal: c, PlainStdoutAsContext: true,
	})
	if err != nil {
		return coreagent.PreStepDecision{}, err
	}
	if merged.Decision == hookprotocol.MergedDecisionDeny {
		return coreagent.PreStepDecision{Kind: coreagent.DecisionReject}, nil
	}
	// Context alone is not a veto: DELEGATE so a later pre-step listener can
	// still reject/rewrite, then fold our context onto its decision.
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

// onPreExecute maps PreToolUse onto the pre-execute decision. Codex blocks only
// (no allow/ask honored).
func (b *bridge) onPreExecute(_ context.Context, exec *tools.ToolExecution, next func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
	turn := b.lastTurn(exec.Agent)
	merged, err := b.runPoint("PreToolUse", exec.Name, preToolPayload(exec, b.model, turn), runPointOptions{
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
	return next()
}

// onPostExecute maps PostToolUse onto the post-execute decision (block with
// feedback, or attach context).
func (b *bridge) onPostExecute(_ context.Context, exec *tools.ToolExecution, result tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
	turn := b.lastTurn(exec.Agent)
	merged, err := b.runPoint("PostToolUse", exec.Name, postToolPayload(exec, result, b.model, turn), runPointOptions{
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
	// Context alone is not a veto: DELEGATE, then fold our context onto the
	// downstream decision (a downstream block carries it too).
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
// TODO(stop-loop-guard): Codex supplies `stop_hook_active` so a Stop hook can
// avoid continuing the same turn indefinitely. It is always false here, so an
// unconditionally blocking hook force-continues every step until it
// self-limits.
func (b *bridge) onTurnStopping(c context.Context, payload coreagent.TurnStoppingPayload) error {
	turn := payload.Turn
	stop := turnBase(payload.Agent, "Stop", b.model, turn)
	stop.Set("stop_hook_active", false)
	stop.Set("last_assistant_message", nil)
	merged, err := b.runPoint("Stop", "", stop, runPointOptions{
		Agent: payload.Agent, Turn: &turn, Signal: c,
	})
	if err != nil {
		return err
	}
	if merged.Decision == hookprotocol.MergedDecisionDeny {
		// A blocking Stop hook forces continuation; a block with no reason (exit
		// 2, empty stderr) still forces it — fall back to a generic steering line
		// rather than letting the turn stop.
		text := "continue: blocked by Stop hook"
		if merged.Reason != nil {
			text = *merged.Reason
		}
		return payload.Agent.Steer(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: SourceKind}))
	}
	return nil
}

// lastTurn reads the last open turn number in the agent's log, or 0 without an
// agent.
func (b *bridge) lastTurn(agent coreagent.Agent) int {
	if agent == nil {
		return 0
	}
	return b.agents.TurnBoundaryOf(agent.Session()).LastTurn
}

// --- Codex DIALECT payloads: snake_case, model on every event, turn_id on
// turn-scoped events. ---

// base is the fields on every Codex payload (no turn_id).
func base(agent coreagent.Agent, event, model string) *sf.Object {
	sessionID := ""
	if agent != nil {
		sessionID = string(agent.Session().ID())
	}
	return sf.NewObject(
		"session_id", sessionID,
		// The persistence seam exposes no artifact path; the field stays null
		// (a durable consumer gap recorded in this package's README).
		"transcript_path", nil,
		"hook_event_name", event,
		"model", model,
		"permission_mode", "default",
	)
}

// turnBase is base + turn_id, for the turn-scoped events
// (PreToolUse/PostToolUse/UserPromptSubmit/Stop).
func turnBase(agent coreagent.Agent, event, model string, turn int) *sf.Object {
	payload := base(agent, event, model)
	payload.Set("turn_id", intString(turn))
	return payload
}

// commandOf extracts a `command` string from a tool call's parsed arguments,
// else "".
func commandOf(arguments json.RawMessage) string {
	if len(arguments) == 0 {
		return ""
	}
	parsed, err := sf.ParseJSON(arguments)
	if err != nil {
		return ""
	}
	object, ok := parsed.(*sf.Object)
	if !ok {
		return ""
	}
	command, ok := object.Get("command")
	if !ok {
		return ""
	}
	text, _ := command.(string)
	return text
}

func preToolPayload(exec *tools.ToolExecution, model string, turn int) *sf.Object {
	// `tool_name` is the REAL tool name (matching the `exec.name` matcher
	// subject); a hardcoded constant would disagree with what the matcher tests
	// and make a config's tool matcher never fire. `tool_input` keeps Codex's
	// `{ command }` shape (its shell payload), derived from the call's
	// `command` arg when present.
	payload := turnBase(exec.Agent, "PreToolUse", model, turn)
	payload.Set("tool_name", exec.Name)
	payload.Set("tool_input", sf.NewObject("command", commandOf(exec.Arguments)))
	payload.Set("tool_use_id", string(exec.CallID))
	return payload
}

func postToolPayload(exec *tools.ToolExecution, result tools.ToolExecutionResult, model string, turn int) *sf.Object {
	payload := turnBase(exec.Agent, "PostToolUse", model, turn)
	payload.Set("tool_name", exec.Name)
	payload.Set("tool_input", sf.NewObject("command", commandOf(exec.Arguments)))
	payload.Set("tool_use_id", string(exec.CallID))
	payload.Set("tool_response", llm.ExtractTextContent(result.Content))
	return payload
}

// hasJSONPrefix reports whether stdout starts a JSON document (the
// plain-stdout gate).
func hasJSONPrefix(stdout string) bool {
	return len(stdout) > 0 && stdout[0] == '{'
}

// intString renders an integer the way DSH's `String(turn)` does.
func intString(value int) string {
	return fmt.Sprintf("%d", value)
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

// millisecondClock is DSH's `() => performance.now()`.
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
