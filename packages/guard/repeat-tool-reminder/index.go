// Port of DSH packages/guard/repeat-tool-reminder/src/index.ts.
//
// Advisory per-agent detector for model-direct repeat calls. It enriches
// post-execute decisions with logged model context without vetoing or
// rewriting calls.

package repeattoolreminder

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "repeat-tool-reminder"

// SourceKind is the `{kind: 'repeat-tool-reminder'}` producer source stamped
// on every reminder this guard injects; the label is load-bearing (an
// unlabeled context would render as a user prompt in derived history).
const SourceKind = "repeat-tool-reminder"

// Config is the plugin config, validated by ConfigSchema plus the load-time
// checks in Apply (misconfiguration fails loud). Include/Exclude/
// RestartCountAfter entries are `*`-wildcard predicates over tool names at
// call time, not references to registry entries.
type Config struct {
	// Thresholds are consecutive-repeat counts that trigger a reminder
	// (default [3, 5, 8]).
	Thresholds []float64 `json:"thresholds"`
	// Include are tool-name patterns to track; empty means every tool.
	Include []string `json:"include"`
	// Exclude are tool-name patterns transparent to the chain (neither count
	// nor reset).
	Exclude []string `json:"exclude"`
	// RestartCountAfter are tool-name patterns whose successful calls end the
	// chain without counting. Matched before Include/Exclude; a failed call
	// is counted like any other call.
	RestartCountAfter []string `json:"restartCountAfter"`
	// ArgumentsPreviewChars is the maximum characters of canonical arguments
	// quoted in the detailed reminder (default 500); detection always
	// compares the full canonical string.
	ArgumentsPreviewChars float64 `json:"argumentsPreviewChars"`
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("thresholds", schemastery.Array(schemastery.Number()).Default([]any{3, 5, 8})),
	schemastery.Field("include", schemastery.Array(schemastery.String()).Default([]any{})),
	schemastery.Field("exclude", schemastery.Array(schemastery.String()).Default([]any{})),
	schemastery.Field("restartCountAfter", schemastery.Array(schemastery.String()).Default([]any{})),
	schemastery.Field("argumentsPreviewChars", schemastery.Number().Default(500)),
)

// gentleReminder is the first-threshold reminder. Keyed to thresholds[0], not
// a literal count, so a custom first threshold keeps the gentle-then-detailed
// escalation.
const gentleReminder = "You are repeating the exact same tool call with identical arguments. " +
	"Carefully analyze the previous result before calling again: if the task is " +
	"not complete, try a different approach or different arguments instead of " +
	"repeating the call."

// detailedReminder names the tool, the run length, and the canonical
// arguments.
func detailedReminder(toolName string, count int, canonicalArguments string) string {
	return "Repeated tool call detected:\n" +
		"- tool: " + toolName + "\n" +
		"- consecutive_calls: " + strconv.Itoa(count) + "\n" +
		"- arguments: " + canonicalArguments + "\n" +
		"The repeated calls are not making progress. Do not call this tool with " +
		"these exact arguments again. Inspect the latest result and choose a " +
		"different action, different arguments, or finish the task if enough " +
		"evidence has been gathered."
}

// sortJSONValue deep key-sorts a parsed JSON value so two argument objects
// that differ only in property order canonicalize identically.
func sortJSONValue(value sf.Value) sf.Value {
	if array, ok := sf.AsArray(value); ok {
		out := make([]sf.Value, len(array))
		for i, item := range array {
			out[i] = sortJSONValue(item)
		}
		return out
	}
	if record, ok := sf.AsObject(value); ok {
		sorted := sf.NewObject()
		for _, key := range sf.SortedKeys(record.Keys()) {
			sorted.Set(key, sortJSONValue(record.At(key)))
		}
		return sorted
	}
	return value
}

// canonicalize is the canonical string form of a call's arguments: deep
// key-sort, then JSON.stringify.
func canonicalize(arguments json.RawMessage) string {
	if arguments == nil {
		arguments = json.RawMessage("{}")
	}
	value, err := sf.ParseJSON(arguments)
	if err != nil {
		// Unreachable for pipeline-snapshotted arguments; keep the raw bytes
		// as a JSON string (the raw-string fallback of the loop).
		value = string(arguments)
	}
	return sf.Stringify(sortJSONValue(value))
}

// wildcardToRegExp compiles one `*`-wildcard pattern to an anchored regexp
// (every other DSH-escaped regex metacharacter is matched literally).
func wildcardToRegExp(pattern string) (*regexp.Regexp, error) {
	var escaped strings.Builder
	for _, r := range pattern {
		if strings.ContainsRune(`|\{}()[]^$+?.`, r) {
			escaped.WriteByte('\\')
		}
		escaped.WriteRune(r)
	}
	return regexp.Compile("^" + strings.ReplaceAll(escaped.String(), "*", ".*") + "$")
}

func compilePatterns(patterns []string) ([]*regexp.Regexp, error) {
	out := make([]*regexp.Regexp, 0, len(patterns))
	for _, pattern := range patterns {
		compiled, err := wildcardToRegExp(pattern)
		if err != nil {
			return nil, err
		}
		out = append(out, compiled)
	}
	return out, nil
}

func matchesAny(patterns []*regexp.Regexp, name string) bool {
	return slices.ContainsFunc(patterns, func(pattern *regexp.Regexp) bool { return pattern.MatchString(name) })
}

// previewArguments head-truncates the canonical arguments for quoting in the
// detailed reminder (lengths in UTF-16 code units, as DSH).
func previewArguments(canonical string, limit int) string {
	units := utf16.Encode([]rune(canonical))
	if len(units) <= limit {
		return canonical
	}
	return string(utf16.Decode(units[:limit])) + "… (+" + strconv.Itoa(len(units)-limit) + " more chars)"
}

func isInteger(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value == math.Trunc(value)
}

// validateThresholds validates thresholds per the fail-loud contract and
// returns them sorted ascending.
func validateThresholds(values []float64) ([]int, error) {
	if len(values) == 0 {
		return nil, errors.New("repeat-tool-reminder: `thresholds` must not be empty")
	}
	for _, value := range values {
		if !isInteger(value) || value < 2 {
			return nil, fmt.Errorf("repeat-tool-reminder: invalid threshold %s — every threshold must be an integer >= 2", sf.FormatNumber(value))
		}
	}
	out := make([]int, len(values))
	seen := map[int]bool{}
	for i, value := range values {
		out[i] = int(value)
		if seen[out[i]] {
			return nil, errors.New("repeat-tool-reminder: `thresholds` must not contain duplicates")
		}
		seen[out[i]] = true
	}
	slices.Sort(out)
	return out, nil
}

// reminderSource is the notice-form source; field order follows DSH's
// `{ ...REMINDER_SOURCE, form, summary }`.
func reminderSource(summary string) llm.MessageSource {
	var raw bytes.Buffer
	encoder := json.NewEncoder(&raw)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(struct {
		Kind    string `json:"kind"`
		Form    string `json:"form"`
		Summary string `json:"summary"`
	}{SourceKind, llm.ContextFormNotice, summary})
	return llm.MessageSource{Kind: SourceKind, Raw: bytes.TrimSpace(raw.Bytes())}
}

// chain is one agent's consecutive-repeat chain: the last tracked call's
// identity key and its run length.
type chain struct {
	key   string
	count int
}

// guard is one installed reminder policy.
type guard struct {
	thresholds            []int
	include               []*regexp.Regexp
	exclude               []*regexp.Regexp
	restart               []*regexp.Regexp
	argumentsPreviewChars int

	mu     sync.Mutex
	chains map[coreagent.Agent]chain
}

// tracked reports whether a tool participates in the chain (untracked calls
// are transparent: they neither count nor reset).
func (g *guard) tracked(toolName string) bool {
	if len(g.include) > 0 && !matchesAny(g.include, toolName) {
		return false
	}
	return !matchesAny(g.exclude, toolName)
}

// observe advances the calling agent's chain for one model-direct attempt
// and returns the reminder at a configured threshold. Nested executions
// neither count nor reset. Counting happens in post-execute because denied
// calls also flow through it.
func (g *guard) observe(exec *tools.ToolExecution, result tools.ToolExecutionResult) *llm.Message {
	if exec.Agent == nil || exec.Parent != nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !result.IsError && matchesAny(g.restart, exec.Name) {
		delete(g.chains, exec.Agent)
		return nil
	}
	if !g.tracked(exec.Name) {
		return nil
	}
	canonical := canonicalize(exec.Arguments)
	key := sf.Stringify([]sf.Value{exec.Name, canonical})
	count := 1
	if previous, ok := g.chains[exec.Agent]; ok && previous.key == key {
		count = previous.count + 1
	}
	g.chains[exec.Agent] = chain{key: key, count: count}
	if !slices.Contains(g.thresholds, count) {
		return nil
	}
	text := gentleReminder
	if count != g.thresholds[0] {
		text = detailedReminder(exec.Name, count, previewArguments(canonical, g.argumentsPreviewChars))
	}
	message := llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock(text)},
		reminderSource(exec.Name+" × "+strconv.Itoa(count)),
	)
	return &message
}

func (g *guard) forget(agent coreagent.Agent) {
	g.mu.Lock()
	delete(g.chains, agent)
	g.mu.Unlock()
}

// Apply installs the guard's listeners; they are scoped to ctx and disposed
// with it. config must already be schema-validated; thresholds and
// argumentsPreviewChars are re-checked fail-loud here.
func Apply(ctx cordis.Context, config Config) error {
	thresholds, err := validateThresholds(config.Thresholds)
	if err != nil {
		return err
	}
	g := &guard{thresholds: thresholds, chains: map[coreagent.Agent]chain{}}
	if g.include, err = compilePatterns(config.Include); err != nil {
		return err
	}
	if g.exclude, err = compilePatterns(config.Exclude); err != nil {
		return err
	}
	if g.restart, err = compilePatterns(config.RestartCountAfter); err != nil {
		return err
	}
	if !isInteger(config.ArgumentsPreviewChars) || config.ArgumentsPreviewChars < 1 {
		return fmt.Errorf("repeat-tool-reminder: invalid argumentsPreviewChars %s — must be an integer >= 1", sf.FormatNumber(config.ArgumentsPreviewChars))
	}
	g.argumentsPreviewChars = int(math.Min(config.ArgumentsPreviewChars, math.MaxInt32))

	// Observe-and-enrich, never veto: count first, delegate so a later
	// listener can still block or replace, then fold the reminder onto
	// whatever came back — AdditionalContexts rides both decision variants.
	if _, err := tools.OnPostExecute(ctx, func(_ context.Context, exec *tools.ToolExecution, result tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		reminder := g.observe(exec, result)
		downstream, err := next()
		if err != nil || reminder == nil {
			return downstream, err
		}
		folded := downstream
		folded.AdditionalContexts = append([]llm.Message{*reminder}, downstream.AdditionalContexts...)
		return folded, nil
	}); err != nil {
		return err
	}

	// A user interjection changes the context; repetition across it is not a
	// loop. Pure reset hook: always delegates.
	if _, err := coreagent.OnPreStep(ctx, func(_ context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		if slices.ContainsFunc(payload.Messages, func(message llm.Message) bool { return message.Source.Kind == llm.SourceUser }) {
			g.forget(payload.Agent)
		}
		return next()
	}); err != nil {
		return err
	}

	// Go-only: DSH keys chains in a WeakMap; the Go map drops an agent's
	// chain when the agent leaves the registry.
	_, err = coreagent.OnDisposed(ctx, func(payload coreagent.DisposedPayload) error {
		g.forget(payload.Agent)
		return nil
	})
	return err
}

// Plugin is the `repeat-tool-reminder` Cordis plugin (no inject).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin (DSH `apply`).
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	return Apply(ctx, config)
}
