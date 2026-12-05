// Port of DSH packages/experimental/timeline/src/config.ts.

package timeline

import (
	"fmt"

	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const numberEpsilon = 2.220446049250313e-16

func anyStrings(values []string) []any {
	out := make([]any, len(values))
	for index, value := range values {
		out[index] = value
	}
	return out
}

func anyNumbers(values []float64) []any {
	out := make([]any, len(values))
	for index, value := range values {
		out[index] = value
	}
	return out
}

// ConfigSchema is DSH `Config`: no tool-call or browser-visibility gate is
// applied to timed reports. Its Validate also rejects report cadences whose
// periods do not increase within seven days (DSH's `~standard.validate`
// override).
var ConfigSchema = schemastery.Object(
	schemastery.Field("reportsEnabled", schemastery.Boolean().
		Default(true).
		Description("Generate new interval reports. Saved reports remain available when disabled.").
		Volatile()),
	schemastery.Field("intervalMs", schemastery.Number().
		Min(MinuteMs).
		Max(86400000).
		Step(1).
		Default(defaultReportCadence.IntervalMs).
		Description("Minimum elapsed time between reports, at least one minute. Overdue work is reported on resume.").
		Volatile()),
	schemastery.Field("rollupFactors", schemastery.Array(schemastery.Number().
		Min(1+numberEpsilon).
		Max(10080)).
		Max(4).
		Default(anyNumbers(defaultReportCadence.RollupFactors)).
		Description("Ratios between strictly increasing hierarchy periods. Fractional ratios are supported.").
		Volatile()),
	schemastery.Field("language", schemastery.Union(anyStrings(Languages)...).
		Default("ui").
		Description("Language for Timeline task-tree text and background summaries only; other work is unchanged.").
		Volatile()),
	schemastery.Field("progressDecimals", schemastery.Union(anyNumbers(ProgressPrecisions)...).
		Default(float64(2)).
		Description("Decimal places shown for task progress, from zero to three.").
		Volatile()),
	schemastery.Field("segmentedProgress", schemastery.Boolean().
		Default(true).
		Description("Show completed, active, pending or paused, and blocked work as weighted progress segments.").
		Volatile()),
	schemastery.Field("allowTodo", schemastery.Boolean().
		Default(false).
		Description("Allow agents to use Todo when it is already provided by their preset.").
		Volatile()),
	schemastery.Field("autoOpenSidebar", schemastery.Boolean().
		Default(true).
		Description("Open the sidebar when the first task tree appears in a conversation.").
		Volatile()),
	schemastery.Field("reminderIterations", schemastery.Number().
		Min(1).
		Max(1<<53-1).
		Step(1).
		Default(float64(24)).
		Description("Agent iterations without a successful task update before a task-tree reminder.").
		Volatile()),
	schemastery.Field("maxTasks", schemastery.Number().Min(1).Max(1000).Step(1).Default(float64(500))),
	schemastery.Field("maxTrees", schemastery.Number().Min(1).Max(100).Step(1).Default(float64(30))),
	schemastery.Field("maxConcurrent", schemastery.Number().Min(1).Max(8).Step(1).Default(float64(2))),
	schemastery.Field("timeoutMs", schemastery.Number().Min(1).Max(600000).Step(1).Default(float64(120000))),
	schemastery.Field("maxResponseBytes", schemastery.Number().Min(1).Max(1048576).Step(1).Default(float64(65536))),
	schemastery.Field("reportMaxTokens", schemastery.Number().Min(1).Max(32768).Step(1).Default(float64(4096)).
		Description("Maximum model tokens in a report response.")),
	schemastery.Field("reportReasoningEffort", schemastery.String().Max(64).Required(false).
		Description("Optional reasoning effort id supported by the report model.")),
	schemastery.Field("taskPrompt", schemastery.String().
		Max(PromptLimit).
		Role("textarea").
		Default(DefaultTaskPrompt).
		Description("Task-writing guidance in the timeline_tasks tool description; not added to the system prompt.").
		Volatile()),
	schemastery.Field("summaryPrompt", schemastery.String().
		Min(1).
		Max(PromptLimit).
		Role("textarea").
		Default(DefaultSummaryPrompt).
		Description("Instructions for both interval summaries and hierarchical rollups. Output must keep progress, uncertainties, and userActions arrays.").
		Volatile()),
	schemastery.Field("levelPrompts", schemastery.Array(schemastery.String().Max(PromptLimit).Role("textarea")).
		Max(5).
		Default([]any{}).
		Description("Optional extra instructions for each level, added to the global summaryPrompt.").
		Volatile()),
).WithRefine(validateCadence)

func validateCadence(value any) error {
	// A config object read from YAML is an ordered session-format object (D12);
	// its members read the same way.
	input, ok := sf.Members(value)
	if !ok {
		return nil
	}
	interval, _ := volatileValue(input["intervalMs"]).(float64)
	factors := numbers(volatileValue(input["rollupFactors"]))
	if !validReportPeriods(reportPeriods(interval, factors)) {
		return &schemastery.ValidationError{
			Message: "Timeline report periods must increase and stay within seven days.",
			Path:    []any{"rollupFactors"},
			Detail:  "Timeline report periods must increase and stay within seven days.",
		}
	}
	return nil
}

func volatileValue(value any) any {
	if ref, ok := value.(*cosmokit.Volatile); ok {
		return ref.Get()
	}
	return value
}

func numbers(value any) []float64 {
	switch items := value.(type) {
	case []float64:
		return append([]float64(nil), items...)
	case []any:
		out := make([]float64, 0, len(items))
		for _, item := range items {
			if number, ok := cosmokit.ToNumber(item); ok {
				out = append(out, number)
			}
		}
		return out
	}
	return nil
}

func strs(value any) []string {
	switch items := value.(type) {
	case []string:
		return append([]string(nil), items...)
	case []any:
		out := make([]string, 0, len(items))
		for _, item := range items {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
		return out
	}
	return nil
}

// PluginConfig is the Loader input with live references for settings that
// can change without a restart.
type PluginConfig struct {
	ReportsEnabled        *cosmokit.Volatile `json:"reportsEnabled"`
	IntervalMs            *cosmokit.Volatile `json:"intervalMs"`
	RollupFactors         *cosmokit.Volatile `json:"rollupFactors"`
	Language              *cosmokit.Volatile `json:"language"`
	ProgressDecimals      *cosmokit.Volatile `json:"progressDecimals"`
	SegmentedProgress     *cosmokit.Volatile `json:"segmentedProgress"`
	AllowTodo             *cosmokit.Volatile `json:"allowTodo"`
	AutoOpenSidebar       *cosmokit.Volatile `json:"autoOpenSidebar"`
	ReminderIterations    *cosmokit.Volatile `json:"reminderIterations"`
	MaxTasks              float64            `json:"maxTasks"`
	MaxTrees              float64            `json:"maxTrees"`
	MaxConcurrent         float64            `json:"maxConcurrent"`
	TimeoutMs             float64            `json:"timeoutMs"`
	MaxResponseBytes      float64            `json:"maxResponseBytes"`
	ReportMaxTokens       float64            `json:"reportMaxTokens"`
	ReportReasoningEffort *string            `json:"reportReasoningEffort"`
	TaskPrompt            *cosmokit.Volatile `json:"taskPrompt"`
	SummaryPrompt         *cosmokit.Volatile `json:"summaryPrompt"`
	LevelPrompts          *cosmokit.Volatile `json:"levelPrompts"`
}

// ParsePluginConfig validates a raw config (DSH `Config(value)`).
func ParsePluginConfig(value any) (*PluginConfig, error) {
	if value == nil {
		value = map[string]any{}
	}
	validated, err := ConfigSchema.Validate(value)
	if err != nil {
		return nil, err
	}
	out := &PluginConfig{}
	if err := schemastery.Decode(validated, out); err != nil {
		return nil, err
	}
	if out.IntervalMs == nil {
		return nil, fmt.Errorf("timeline: config is missing volatile settings")
	}
	return out, nil
}

// Config is the live view of Timeline settings: each method reads the
// current value of its live setting.
type Config struct {
	input        *PluginConfig
	readLanguage func() string
}

// liveConfig keeps loader-owned references; reparsing them here would detach
// live settings updates.
func liveConfig(input *PluginConfig, readLanguage func() string) *Config {
	if readLanguage == nil {
		readLanguage = systemLocale
	}
	return &Config{input: input, readLanguage: readLanguage}
}

func getBool(ref *cosmokit.Volatile) bool {
	value, _ := ref.Get().(bool)
	return value
}

func getNumber(ref *cosmokit.Volatile) float64 {
	value, _ := cosmokit.ToNumber(ref.Get())
	return value
}

func getString(ref *cosmokit.Volatile) string {
	value, _ := ref.Get().(string)
	return value
}

func (c *Config) ReportsEnabled() bool        { return getBool(c.input.ReportsEnabled) }
func (c *Config) IntervalMs() float64         { return getNumber(c.input.IntervalMs) }
func (c *Config) RollupFactors() []float64    { return numbers(c.input.RollupFactors.Get()) }
func (c *Config) Language() string            { return getString(c.input.Language) }
func (c *Config) UILanguage() string          { return appLanguage(c.readLanguage()) }
func (c *Config) ProgressDecimals() float64   { return getNumber(c.input.ProgressDecimals) }
func (c *Config) SegmentedProgress() bool     { return getBool(c.input.SegmentedProgress) }
func (c *Config) AllowTodo() bool             { return getBool(c.input.AllowTodo) }
func (c *Config) AutoOpenSidebar() bool       { return getBool(c.input.AutoOpenSidebar) }
func (c *Config) ReminderIterations() float64 { return getNumber(c.input.ReminderIterations) }
func (c *Config) MaxTasks() int               { return int(c.input.MaxTasks) }
func (c *Config) MaxTrees() int               { return int(c.input.MaxTrees) }
func (c *Config) MaxConcurrent() int          { return int(c.input.MaxConcurrent) }
func (c *Config) TimeoutMs() float64          { return c.input.TimeoutMs }
func (c *Config) MaxResponseBytes() int       { return int(c.input.MaxResponseBytes) }
func (c *Config) SummaryPrompt() string       { return getString(c.input.SummaryPrompt) }
func (c *Config) TaskPrompt() string          { return getString(c.input.TaskPrompt) }
func (c *Config) ReportMaxTokens() int        { return int(c.input.ReportMaxTokens) }
func (c *Config) LevelPrompts() []string      { return strs(c.input.LevelPrompts.Get()) }

// ReportReasoningEffort is the optional reasoning effort; ok is false when unset.
func (c *Config) ReportReasoningEffort() (string, bool) {
	if c.input.ReportReasoningEffort == nil {
		return "", false
	}
	return *c.input.ReportReasoningEffort, true
}
