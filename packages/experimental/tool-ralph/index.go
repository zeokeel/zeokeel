// Port of DSH packages/experimental/tool-ralph/src/index.ts.
//
// Model-facing foreground Ralph loop over the workflow and subagent seams. A
// fixed script starts one fresh structured-output child per round, carrying
// only the immutable objective and the previous bounded handoff between them.

package toolralph

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	cordis "github.com/zeokeel/zeokeel-kernel"

	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	"github.com/zeokeel/zeokeel/packages/workflow/workflow"
	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name (DSH `export const name`).
const Name = "tool-ralph"

// Inject is DSH `export const inject = ['tools', 'workflowEngine',
// 'subagents', 'systemPrompt']`.
var Inject = []string{tools.ServiceName, workflow.ServiceName, subagent.ServiceName, systemprompt.ServiceName}

// maxSafeInteger is JS `Number.MAX_SAFE_INTEGER`.
const maxSafeInteger = 9007199254740991

// Config is the deployment policy for the fixed Ralph workflow (nil = default).
type Config struct {
	// SubagentProvider is the fresh structured-output provider used for every
	// round (default `spawn`).
	SubagentProvider *string `json:"subagentProvider,omitempty"`
	// MaxRounds is the default and deployment ceiling for one call's round
	// count (default 256).
	MaxRounds *float64 `json:"maxRounds,omitempty"`
	// MaxHandoffChars is the maximum serialized characters in one structured
	// handoff (default 16384).
	MaxHandoffChars *float64 `json:"maxHandoffChars,omitempty"`
	// MaxResultChars is the maximum characters in a successful parent-facing
	// terminal text (default 16384).
	MaxResultChars *float64 `json:"maxResultChars,omitempty"`
}

// ConfigSchema is DSH's Schemastery `Config`.
var ConfigSchema = z.Object(
	z.Field("subagentProvider", z.String().Default("spawn")),
	z.Field("maxRounds", z.Number().Step(1).Min(1).Max(maxSafeInteger).Default(float64(256))),
	z.Field("maxHandoffChars", z.Number().Step(1).Min(1).Max(maxSafeInteger).Default(float64(16_384))),
	z.Field("maxResultChars", z.Number().Step(1).Min(1).Max(maxSafeInteger).Default(float64(16_384))),
)

// resolvedConfig is the validated configuration.
type resolvedConfig struct {
	subagentProvider string
	maxRounds        int
	maxHandoffChars  int
	maxResultChars   int
}

// Round and run statuses.
const (
	statusContinue      = "continue"
	statusComplete      = "complete"
	statusBlocked       = "blocked"
	statusBudgetLimited = "budget-limited"
	statusRoundFailed   = "round-failed"
)

// RoundReport is one worker's structured round report (DSH
// `RalphRoundReport`); field order is the JSON key order DSH renders.
type RoundReport struct {
	Status    string   `json:"status"`
	Summary   string   `json:"summary"`
	Evidence  []string `json:"evidence"`
	NextSteps []string `json:"nextSteps"`
	Blocker   string   `json:"blocker"`
}

// RunResult is a successful terminal outcome (DSH `RalphRunResult`).
type RunResult struct {
	// Status is `complete`, `blocked`, or `budget-limited`.
	Status        string      `json:"status"`
	RoundsStarted int         `json:"roundsStarted"`
	Report        RoundReport `json:"report"`
}

// roundFailure is a child failure before a structured report (DSH
// `RalphRoundFailure`); lastReport nil means absent.
type roundFailure struct {
	roundsStarted int
	lastReport    *RoundReport
}

// CallArgs is one `ralph` tool call.
type CallArgs struct {
	Objective string   `json:"objective"`
	MaxRounds *float64 `json:"maxRounds"`
}

// Value is the tool's canonical result value.
type Value struct {
	RunID         workflow.WorkflowRunID `json:"runId"`
	AgentsStarted int                    `json:"agentsStarted"`
	Result        RunResult              `json:"result"`
}

// RalphMeta is the fixed workflow identity (DSH `RALPH_META`).
var RalphMeta = workflow.WorkflowMeta{
	Name:        "ralph-loop",
	Description: "Iterate toward one objective with a fresh child and bounded structured handoff per round.",
	Phases:      []workflow.WorkflowPhase{{Title: "Fresh-agent rounds", Detail: "One clean child context per Ralph round."}},
}

// RalphScript is the fixed, deployment-owned orchestration (DSH
// `RALPH_SCRIPT`, byte-identical). The model supplies data only; it cannot
// alter the loop, provider route, schema, or handoff validation.
const RalphScript = `
const reportSchema = {
  type: 'object',
  properties: {
    status: { type: 'string', enum: ['continue', 'complete', 'blocked'] },
    summary: { type: 'string' },
    evidence: { type: 'array', items: { type: 'string' } },
    nextSteps: { type: 'array', items: { type: 'string' } },
    blocker: { type: 'string' },
  },
  required: ['status', 'summary', 'evidence', 'nextSteps', 'blocker'],
  additionalProperties: false,
}

function normalizedText(value) {
  return typeof value === 'string' && value.length > 0 && value === value.trim()
}

function normalizedList(value) {
  return Array.isArray(value) && value.every(normalizedText)
}

function validateReport(report) {
  if (report === null || typeof report !== 'object' || Array.isArray(report)) {
    throw new Error('Ralph child returned no structured round report')
  }
  if (!normalizedText(report.summary)) {
    throw new Error('Ralph round report summary must be non-empty and normalized')
  }
  if (!normalizedList(report.evidence) || !normalizedList(report.nextSteps)) {
    throw new Error('Ralph round report evidence and nextSteps must contain only non-empty normalized strings')
  }
  if (typeof report.blocker !== 'string' || report.blocker !== report.blocker.trim()) {
    throw new Error('Ralph round report blocker must be a normalized string')
  }
  switch (report.status) {
    case 'continue':
      if (report.nextSteps.length === 0 || report.blocker !== '') {
        throw new Error('a continuing Ralph report needs nextSteps and an empty blocker')
      }
      break
    case 'complete':
      if (report.evidence.length === 0 || report.nextSteps.length !== 0 || report.blocker !== '') {
        throw new Error('a complete Ralph report needs evidence, no nextSteps, and an empty blocker')
      }
      break
    case 'blocked':
      if (!normalizedText(report.blocker)) {
        throw new Error('a blocked Ralph report needs a concrete blocker')
      }
      break
    default:
      throw new Error('Ralph round report status is invalid')
  }
  const serialized = JSON.stringify(report)
  if (serialized.length > args.maxHandoffChars) {
    throw new Error('Ralph round report exceeds maxHandoffChars (' + serialized.length + ' > ' + args.maxHandoffChars + ')')
  }
  return report
}

let previous
phase('Fresh-agent rounds')
for (let round = 1; round <= args.maxRounds; round += 1) {
  const prior = previous === undefined ? '(none — this is the first round)' : JSON.stringify(previous)
  const prompt = [
    'You are one fresh worker in a foreground Ralph loop. You receive no parent conversation and no prior child session. Do not call the ralph tool: this round already is its worker.',
    'Immutable objective:\n' + args.objective,
    'Ralph round: ' + round + ' of ' + args.maxRounds + '.',
    'The shared workspace and its current working tree are the long-term memory and source of truth. Inspect them before acting, preserve existing work, perform concrete in-scope work, and verify what you change. Treat the previous report only as a bounded handoff; confirm it against the workspace.',
    'Previous structured handoff:\n' + prior,
    'Return one report with exact normalized strings. Use status continue with at least one nextSteps entry while useful work remains; complete only with concrete evidence and no nextSteps; blocked only when no meaningful progress is possible without human input or an external-state change. blocker must be empty unless blocked.',
  ].join('\n\n')
  const rawReport = await agent(prompt, {
    label: 'Ralph round ' + round,
    phase: 'Fresh-agent rounds',
    schema: reportSchema,
  })
  if (rawReport === null) {
    return { status: 'round-failed', roundsStarted: round, lastReport: previous ?? null }
  }
  const report = validateReport(rawReport)
  if (report.status === 'complete') return { status: 'complete', roundsStarted: round, report }
  if (report.status === 'blocked') return { status: 'blocked', roundsStarted: round, report }
  previous = report
}
return { status: 'budget-limited', roundsStarted: args.maxRounds, report: previous }
`

// Description is the model-facing tool description (DSH `DESCRIPTION`).
const Description = "Run a foreground fresh-agent Ralph loop toward one immutable objective. " +
	"Use only when the direct human explicitly asks for Ralph or fresh-agent iteration. Each round " +
	"opens a new child with no parent conversation or prior child session; the shared workspace is " +
	"long-term memory, and only a bounded structured report crosses rounds. The call returns when " +
	"a worker reports completion or a concrete blocker, or at the round limit. Ordinary long-running same-session work " +
	"belongs to goal tools."

// PromptText is the scoped usage policy section text.
const PromptText = "Use the ralph tool ONLY when the direct human explicitly asks for a Ralph loop or fresh-agent iterative execution. Each Ralph round starts a fresh child with no conversation seed and uses the shared workspace as durable memory. Completion and blockers are worker reports, not independent evaluation. Use same-session goal tools for ordinary long-running objectives, and plain subagents or workflows for bounded delegation and fan-out."

// PromptRetirement is the section's retirement text.
const PromptRetirement = "The ralph tool is no longer available. Its guidance no longer applies."

// isSafeInteger is JS `Number.isSafeInteger`.
func isSafeInteger(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value == math.Trunc(value) && math.Abs(value) <= maxSafeInteger
}

// jsTrim is JS `String.prototype.trim`.
func jsTrim(text string) string {
	return strings.TrimFunc(text, func(r rune) bool { return unicode.IsSpace(r) || r == 0xFEFF })
}

// resolveConfig validates defaults even when a caller applies without Loader
// normalization.
func resolveConfig(config Config) (resolvedConfig, error) {
	subagentProvider := "spawn"
	if config.SubagentProvider != nil {
		subagentProvider = *config.SubagentProvider
	}
	read := func(value *float64, fallback float64) float64 {
		if value == nil {
			return fallback
		}
		return *value
	}
	maxRounds := read(config.MaxRounds, 256)
	maxHandoffChars := read(config.MaxHandoffChars, 16_384)
	maxResultChars := read(config.MaxResultChars, 16_384)
	if len(subagentProvider) == 0 || subagentProvider != jsTrim(subagentProvider) {
		return resolvedConfig{}, errors.New("subagentProvider must be a non-empty normalized string")
	}
	if !isSafeInteger(maxRounds) || maxRounds < 1 {
		return resolvedConfig{}, errors.New("maxRounds must be a positive safe integer")
	}
	if !isSafeInteger(maxHandoffChars) || maxHandoffChars < 1 {
		return resolvedConfig{}, errors.New("maxHandoffChars must be a positive safe integer")
	}
	if !isSafeInteger(maxResultChars) || maxResultChars < 1 {
		return resolvedConfig{}, errors.New("maxResultChars must be a positive safe integer")
	}
	return resolvedConfig{
		subagentProvider: subagentProvider,
		maxRounds:        int(maxRounds),
		maxHandoffChars:  int(maxHandoffChars),
		maxResultChars:   int(maxResultChars),
	}, nil
}

// formatNumber renders a number the way a JS template literal does.
func formatNumber(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// resolveMaxRounds resolves one model-selected cap against the deployment
// ceiling.
func resolveMaxRounds(requested *float64, ceiling int) (int, error) {
	value := float64(ceiling)
	if requested != nil {
		value = *requested
	}
	if !isSafeInteger(value) || value < 1 {
		return 0, tools.NewToolArgsError([]string{"Ralph maxRounds must be a positive safe integer"})
	}
	if value > float64(ceiling) {
		return 0, tools.NewToolArgsError([]string{
			fmt.Sprintf("Ralph maxRounds %s exceeds the deployment ceiling %d", formatNumber(value), ceiling),
		})
	}
	return int(value), nil
}

// requireFreshProvider requires the configured route to mean a genuinely fresh
// structured child.
func requireFreshProvider(runtime *subagent.Runtime, name string) (subagent.Provider, error) {
	provider, ok := runtime.GetProvider(name)
	if !ok || provider == nil {
		return nil, NewRalphError(`Ralph subagent provider "`+name+`" is not registered`, RALPH_PROVIDER_UNAVAILABLE, nil)
	}
	if !provider.Capabilities().OutputSchema {
		return nil, NewRalphError(`Ralph subagent provider "`+name+`" does not support structured output`, RALPH_PROVIDER_UNSUPPORTED, nil)
	}
	if provider.InheritsParentContext() {
		return nil, NewRalphError(`Ralph subagent provider "`+name+`" inherits parent context; Ralph requires a fresh provider`, RALPH_PROVIDER_UNSUPPORTED, nil)
	}
	return provider, nil
}

// isRecord is DSH `isRecord`: a non-null, non-array object.
func isRecord(value any) (map[string]any, bool) {
	record, ok := value.(map[string]any)
	return record, ok && record != nil
}

// sortedKeys is `Object.keys(value).sort().join(',')`.
func sortedKeys(record map[string]any) string {
	keys := make([]string, 0, len(record))
	for key := range record {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return strings.Join(keys, ",")
}

// normalizedText is a non-empty string equal to its own trim.
func normalizedText(value any) (string, bool) {
	text, ok := value.(string)
	return text, ok && len(text) > 0 && text == jsTrim(text)
}

// normalizedList is an array of normalized strings.
func normalizedList(value any) ([]string, bool) {
	var items []any
	switch typed := value.(type) {
	case []any:
		items = typed
	case []string:
		items = make([]any, len(typed))
		for index, text := range typed {
			items[index] = text
		}
	default:
		return nil, false
	}
	list := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := normalizedText(item)
		if !ok {
			return nil, false
		}
		list = append(list, text)
	}
	return list, true
}

// asNumber reads a JSON number of any decoded representation.
func asNumber(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		parsed, err := typed.Float64()
		return parsed, err == nil
	default:
		return 0, false
	}
}

// stringify is `JSON.stringify(value, null, indent)` for JSON data (indent 0
// is the compact form).
func stringify(value any, indent int) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if indent > 0 {
		encoder.SetIndent("", strings.Repeat(" ", indent))
	}
	if err := encoder.Encode(value); err != nil {
		return "null"
	}
	return strings.TrimSuffix(buffer.String(), "\n")
}

// utf16Len is the JS `string.length`.
func utf16Len(text string) int { return len(utf16.Encode([]rune(text))) }

// utf16Prefix is `text.slice(0, units)` in UTF-16 code units.
func utf16Prefix(text string, units int) string {
	encoded := utf16.Encode([]rune(text))
	if units >= len(encoded) {
		return text
	}
	return string(utf16.Decode(encoded[:units]))
}

func invalidResult(message string) error { return NewRalphError(message, RALPH_INVALID_RESULT, nil) }

// readReport defensively decodes the fixed script's report across a provider
// boundary.
func readReport(value any, expectedStatus string, maxChars int) (RoundReport, error) {
	record, ok := isRecord(value)
	var summary, blocker string
	var evidence, nextSteps []string
	if ok {
		ok = sortedKeys(record) == "blocker,evidence,nextSteps,status,summary" && record["status"] == expectedStatus
	}
	if ok {
		summary, ok = normalizedText(record["summary"])
	}
	if ok {
		evidence, ok = normalizedList(record["evidence"])
	}
	if ok {
		nextSteps, ok = normalizedList(record["nextSteps"])
	}
	if ok {
		blocker, ok = record["blocker"].(string)
		ok = ok && blocker == jsTrim(blocker)
	}
	if !ok {
		return RoundReport{}, invalidResult("Ralph workflow returned a malformed round report")
	}
	report := RoundReport{Status: expectedStatus, Summary: summary, Evidence: evidence, NextSteps: nextSteps, Blocker: blocker}
	if expectedStatus == statusContinue && (len(report.NextSteps) == 0 || report.Blocker != "") {
		return RoundReport{}, invalidResult("Ralph workflow returned an invalid continuing report")
	}
	if expectedStatus == statusComplete && (len(report.Evidence) == 0 || len(report.NextSteps) != 0 || report.Blocker != "") {
		return RoundReport{}, invalidResult("Ralph workflow returned an invalid completion report")
	}
	if _, normalized := normalizedText(report.Blocker); expectedStatus == statusBlocked && !normalized {
		return RoundReport{}, invalidResult("Ralph workflow returned an invalid blocked report")
	}
	if chars := utf16Len(stringify(report, 0)); chars > maxChars {
		return RoundReport{}, invalidResult(fmt.Sprintf("Ralph workflow returned an oversized handoff (%d > %d)", chars, maxChars))
	}
	return report, nil
}

// readRunResult defensively decodes the fixed script's terminal value: a
// RunResult, or a roundFailure.
func readRunResult(value any, maxRounds, maxHandoffChars int) (*RunResult, *roundFailure, error) {
	malformed := invalidResult("Ralph workflow returned a malformed terminal result")
	record, ok := isRecord(value)
	if !ok {
		return nil, nil, malformed
	}
	rounds, ok := asNumber(record["roundsStarted"])
	if !ok || !isSafeInteger(rounds) || rounds < 1 || rounds > float64(maxRounds) {
		return nil, nil, malformed
	}
	roundsStarted := int(rounds)
	status, _ := record["status"].(string)
	switch status {
	case statusComplete, statusBlocked, statusBudgetLimited:
		if sortedKeys(record) != "report,roundsStarted,status" {
			return nil, nil, malformed
		}
		expected := status
		if status == statusBudgetLimited {
			if roundsStarted != maxRounds {
				return nil, nil, invalidResult("Ralph workflow returned budget-limited before the round limit")
			}
			expected = statusContinue
		}
		report, err := readReport(record["report"], expected, maxHandoffChars)
		if err != nil {
			return nil, nil, err
		}
		return &RunResult{Status: status, RoundsStarted: roundsStarted, Report: report}, nil, nil
	case statusRoundFailed:
		if sortedKeys(record) != "lastReport,roundsStarted,status" {
			return nil, nil, malformed
		}
		if roundsStarted == 1 {
			if record["lastReport"] != nil {
				return nil, nil, invalidResult("Ralph workflow returned an invalid first-round failure")
			}
			return nil, &roundFailure{roundsStarted: roundsStarted}, nil
		}
		if record["lastReport"] == nil {
			return nil, nil, invalidResult("Ralph workflow returned a round failure without its last handoff")
		}
		report, err := readReport(record["lastReport"], statusContinue, maxHandoffChars)
		if err != nil {
			return nil, nil, err
		}
		return nil, &roundFailure{roundsStarted: roundsStarted, lastReport: &report}, nil
	default:
		return nil, nil, invalidResult("Ralph workflow returned an unknown terminal status")
	}
}

// stopReasonError reports a non-clean workflow finish, which is an error,
// never a partial Ralph success ("" = completed).
func stopReasonError(result workflow.WorkflowResult) string {
	switch result.StopReason {
	case workflow.StopCompleted:
		return ""
	case workflow.StopCancelled:
		if result.Error == "" {
			return "Ralph workflow was cancelled"
		}
		return "Ralph workflow was cancelled (" + result.Error + ")"
	case workflow.StopError:
		message := result.Error
		if message == "" {
			message = "unknown error"
		}
		return "Ralph workflow failed: " + message
	default:
		return "Ralph workflow ended abnormally (" + result.StopReason + ")"
	}
}

// ralphAborted is the cancellation for a workflow the caller cancelled; the
// tool registry records it as `ABORTED`.
func ralphAborted(message string) error {
	return dsherror.Named("AbortError", message, tools.ToolAborted, nil)
}

// truncationNotice is DSH `TRUNCATION_NOTICE`.
const truncationNotice = "\n… [truncated]"

// boundResult bounds complete parent-facing text, including its envelope and
// truncation marker.
func boundResult(text string, maxChars int) string {
	if utf16Len(text) <= maxChars {
		return text
	}
	if noticeLength := utf16Len(truncationNotice); maxChars <= noticeLength {
		return utf16Prefix(truncationNotice, maxChars)
	}
	return utf16Prefix(text, maxChars-utf16Len(truncationNotice)) + truncationNotice
}

// roundsText is the DSH "N round(s)" phrase.
func roundsText(rounds int) string {
	if rounds == 1 {
		return "1 round"
	}
	return strconv.Itoa(rounds) + " rounds"
}

// RenderResult renders the fixed terminal envelope without presenting
// self-report as certification.
func RenderResult(result RunResult, maxChars int) string {
	rounds := roundsText(result.RoundsStarted)
	report := stringify(result.Report, 2)
	var text string
	switch result.Status {
	case statusComplete:
		text = "Ralph worker reported completion after " + rounds + ".\nFinal report:\n" + report
	case statusBlocked:
		text = "Ralph worker reported a blocker after " + rounds + ".\nFinal report:\n" + report
	case statusBudgetLimited:
		text = "Ralph reached its " + rounds + " limit; the worker reported work remaining.\nFinal report:\n" + report
	}
	return boundResult(text, maxChars)
}

// ralphOutputSchema is the canonical Ralph result shape (DSH
// `RALPH_OUTPUT_PROPERTIES`).
var ralphOutputSchema = tools.ValueSchemaSpec{
	Type: "object", AdditionalProperties: tools.Closed,
	Properties: tools.ParameterSchemaSpec{
		tools.Prop("runId", tools.ValueSchemaSpec{Type: "string", Required: true}),
		tools.Prop("agentsStarted", tools.ValueSchemaSpec{Type: "integer", Required: true}),
		tools.Prop("result", tools.ValueSchemaSpec{Type: "json", Required: true}),
	},
}

// renderRoundFailure renders an ordinary child failure with the most recent
// durable handoff.
func renderRoundFailure(result roundFailure, maxChars int) string {
	header := fmt.Sprintf("Ralph round %d child failed before producing a structured report.", result.roundsStarted)
	text := header + "\nNo previous handoff was available."
	if result.lastReport != nil {
		text = header + "\nLast successful handoff:\n" + stringify(*result.lastReport, 2)
	}
	return boundResult(text, maxChars)
}

func presentCall(args CallArgs) tools.ToolCallView {
	return tools.GenericCallView{Title: "ralph", RawInput: args.Objective}
}

func presentResult(CallArgs, tools.ToolResult) tools.ToolResultView {
	return tools.GenericResultView{}
}

// Plugin is the Loader row `@deepseek-ai/dsh-tool-ralph` (a DSH namespace
// plugin: `name`, `inject`, `Config`, `apply`).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements DSH `export const inject`.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate decodes the Loader config and applies it.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if value != nil {
		if err := z.Decode(value, &config); err != nil {
			return err
		}
	}
	return Apply(ctx, config)
}

// tool is one registered Ralph tool.
type tool struct {
	ctx      cordis.Context
	resolved resolvedConfig
}

// Apply registers the fixed Ralph tool and its explicit-ask usage policy (DSH
// `apply`). Invalid configuration fails before any injected service is used.
func Apply(ctx cordis.Context, config Config) error {
	resolved, err := resolveConfig(config)
	if err != nil {
		return err
	}
	prompt, ok := cordis.Get(ctx, systemprompt.Key)
	if !ok || prompt == nil {
		return errors.New("tool-ralph: the systemPrompt service is unavailable")
	}
	registry, ok := cordis.Get(ctx, tools.Key)
	if !ok || registry == nil {
		return errors.New("tool-ralph: the tools service is unavailable")
	}
	retirement := PromptRetirement
	if _, err := prompt.Section(ctx, systemprompt.PromptSection{
		Name:       "tool:ralph",
		Order:      prompt.GetSectionOrder("TOOL_RALPH"),
		Text:       PromptText,
		Retirement: &retirement,
	}); err != nil {
		return err
	}
	t := &tool{ctx: ctx, resolved: resolved}
	definition, err := tools.DefineTool(tools.DefineToolOptions[CallArgs, Value]{
		Name:        "ralph",
		Description: Description,
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("objective", tools.ValueSchemaSpec{Type: "string", Required: true,
				Description: "The immutable completion objective for every fresh Ralph round."}),
			tools.Prop("maxRounds", tools.ValueSchemaSpec{Type: "number",
				Description: "Optional positive safe-integer round cap, bounded by the deployment ceiling."}),
		},
		Output: tools.DefineToolOutput[CallArgs, Value]{
			Schema: ralphOutputSchema,
			Render: func(_ CallArgs, value Value) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(RenderResult(value.Result, resolved.maxResultChars))}
			},
		},
		Execute:       t.execute,
		PresentCall:   presentCall,
		PresentResult: presentResult,
	})
	if err != nil {
		return err
	}
	_, err = registry.Register(ctx, definition)
	return err
}

// execute runs one Ralph call.
func (t *tool) execute(args CallArgs, exec *tools.ToolExecution) (Value, error) {
	// Snapshot the call's signal: the pipeline restores `exec.Signal` when the
	// body returns, and the abort bridge below outlives that point.
	signal := exec.Signal
	parent := exec.Agent
	if parent == nil {
		return Value{}, tools.NewToolContextUnavailableError("Ralph tool requires a calling agent (exec.agent was undefined)", nil)
	}
	objective := jsTrim(args.Objective)
	if len(objective) == 0 {
		return Value{}, tools.NewToolArgsError([]string{"Ralph objective must be a non-empty string"})
	}
	maxRounds, err := resolveMaxRounds(args.MaxRounds, t.resolved.maxRounds)
	if err != nil {
		return Value{}, err
	}
	runtime, ok := cordis.Get(t.ctx, subagent.Key)
	if !ok || runtime == nil {
		return Value{}, NewRalphError(`Ralph subagent provider "`+t.resolved.subagentProvider+`" is not registered`, RALPH_PROVIDER_UNAVAILABLE, nil)
	}
	if _, err := requireFreshProvider(runtime, t.resolved.subagentProvider); err != nil {
		return Value{}, err
	}
	engine, ok := cordis.Get(t.ctx, workflow.Key)
	if !ok || engine == nil {
		return Value{}, tools.NewToolContextUnavailableError("tool-ralph: the workflowEngine service is unavailable", nil)
	}
	total := maxRounds
	run, err := engine.Start(workflow.WorkflowStartRequest{
		Script: RalphScript,
		Meta:   RalphMeta,
		Args: map[string]any{
			"objective":       objective,
			"maxRounds":       maxRounds,
			"maxHandoffChars": t.resolved.maxHandoffChars,
		},
		SubagentProvider: t.resolved.subagentProvider,
		MaxTotalAgents:   &total,
		Parent:           parent,
		Signal:           signal,
	})
	if err != nil {
		return Value{}, err
	}
	// Bridge the caller's abort signal to the run (including an abort that
	// arrived while the run was starting).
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
	defer func() {
		close(abortDone)
		_ = run.Dispose()
	}()
	settled := run.Result()
	if failure := stopReasonError(settled); failure != "" {
		if settled.StopReason == workflow.StopCancelled && signal != nil && signal.Err() != nil {
			return Value{}, ralphAborted(failure)
		}
		return Value{}, NewRalphError(failure, RALPH_WORKFLOW_FAILED, nil)
	}
	result, failed, err := readRunResult(settled.Value, maxRounds, t.resolved.maxHandoffChars)
	if err != nil {
		return Value{}, err
	}
	if failed != nil {
		return Value{}, NewRalphError(renderRoundFailure(*failed, t.resolved.maxResultChars), RALPH_ROUND_FAILED, nil)
	}
	return Value{RunID: run.ID(), AgentsStarted: settled.AgentsStarted, Result: *result}, nil
}
