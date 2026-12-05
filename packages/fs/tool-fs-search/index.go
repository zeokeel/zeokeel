// Port of DSH packages/fs/tool-fs-search/src/index.ts.
//
// The model-facing filesystem discovery tool suite (`glob`, `grep`) over the
// packaged ripgrep binary. This single plugin registers both tools; they
// execute through `ctx.subprocess` with fixed ripgrep argv templates — never
// a shell, never a model-visible background task. The package injects
// `tools`, `systemPrompt`, `subprocess`, and `workingDirectory` — not `fs` —
// and reads `ctx.spillStore` opportunistically.

package toolfssearch

import (
	"errors"
	"fmt"
	"math"

	cordis "github.com/zeokeel/zeokeel-kernel"

	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name used by loader diagnostics.
const Name = "tool-fs-search"

// Inject lists the services required by the search tool suite (`spillStore`
// is optional, read via cordis.Get).
var Inject = []string{tools.ServiceName, systemprompt.ServiceName, subprocess.ServiceName, workingdirectory.ServiceName}

// Config is the plugin config; over-cap glob sampling is an explicit
// deployment choice and the remaining fields have defaults.
type Config struct {
	// SampleOverCapGlobResults samples an over-cap `glob` page across
	// top-level entries instead of the modification-time head.
	SampleOverCapGlobResults bool `json:"sampleOverCapGlobResults"`
	// GlobMaxResults is the max paths one `glob` call retains inline.
	GlobMaxResults float64 `json:"globMaxResults"`
	// GrepMaxMatches is the max flat matches one `grep` call retains inline.
	GrepMaxMatches float64 `json:"grepMaxMatches"`
	// GrepMaxLineBytes is the max bytes retained for one matched-line preview.
	GrepMaxLineBytes float64 `json:"grepMaxLineBytes"`
	// SearchMetaMaxBytes is the max bytes of one search's serialized presentationMeta.
	SearchMetaMaxBytes float64 `json:"searchMetaMaxBytes"`
	// RawOutputMaxBytes is the max complete raw `rg` stdout bytes a search will parse.
	RawOutputMaxBytes float64 `json:"rawOutputMaxBytes"`
	// GraceMs is the terminate-escalation grace (ms).
	GraceMs float64 `json:"graceMs"`
	// StderrMaxBytes is the max bytes retained for one search's stderr tail.
	StderrMaxBytes float64 `json:"stderrMaxBytes"`
	// TimeoutMs is the cooperative tool-call timeout budget (ms) on both tools.
	TimeoutMs float64 `json:"timeoutMs"`
}

// ConfigSchema is the runtime configuration schema.
var ConfigSchema = schemastery.Object(
	schemastery.Field("sampleOverCapGlobResults", schemastery.Boolean().Required()),
	schemastery.Field("globMaxResults", schemastery.Number().Default(GLOB_MAX_RESULTS)),
	schemastery.Field("grepMaxMatches", schemastery.Number().Default(GREP_MAX_MATCHES)),
	schemastery.Field("grepMaxLineBytes", schemastery.Number().Default(GREP_MAX_LINE_BYTES)),
	schemastery.Field("searchMetaMaxBytes", schemastery.Number().Default(SEARCH_META_MAX_BYTES)),
	schemastery.Field("rawOutputMaxBytes", schemastery.Number().Default(RAW_OUTPUT_MAX_BYTES)),
	schemastery.Field("graceMs", schemastery.Number().Default(SEARCH_GRACE_MS)),
	schemastery.Field("stderrMaxBytes", schemastery.Number().Default(SEARCH_STDERR_MAX_BYTES)),
	schemastery.Field("timeoutMs", schemastery.Number().Default(SEARCH_TIMEOUT_MS)),
)

func assertPositiveInteger(name string, value float64) error {
	if value != math.Trunc(value) || math.IsInf(value, 0) || value < 1 {
		return fmt.Errorf("tool-fs-search: %s must be a positive integer", name)
	}
	return nil
}

// Plugin is the Loader row `@deepseek-ai/dsh-tool-fs-search`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.Plugin.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the `glob`/`grep` tool suite.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	wd, err := ctx.Require(workingdirectory.Key)
	if err != nil {
		return err
	}
	return activate(ctx, value, wd)
}

// activate is Apply over an explicit working-directory service (tests
// substitute DSH's working-directory fixture).
func activate(ctx cordis.Context, value cordis.Value, workingDirectory WorkingDirectory) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	for _, check := range []struct {
		name  string
		value float64
	}{
		{"globMaxResults", config.GlobMaxResults},
		{"grepMaxMatches", config.GrepMaxMatches},
		{"grepMaxLineBytes", config.GrepMaxLineBytes},
		{"searchMetaMaxBytes", config.SearchMetaMaxBytes},
		{"rawOutputMaxBytes", config.RawOutputMaxBytes},
		{"graceMs", config.GraceMs},
	} {
		if err := assertPositiveInteger(check.name, check.value); err != nil {
			return err
		}
	}
	if config.GraceMs > timeout.MaxTimerDelayMs {
		return fmt.Errorf("tool-fs-search: graceMs must be no greater than %d", timeout.MaxTimerDelayMs)
	}
	if err := assertPositiveInteger("stderrMaxBytes", config.StderrMaxBytes); err != nil {
		return err
	}
	if err := assertPositiveInteger("timeoutMs", config.TimeoutMs); err != nil {
		return err
	}
	service, err := ctx.Require(tools.Key)
	if err != nil {
		return err
	}
	runtime, err := ctx.Require(subprocess.Key)
	if err != nil {
		return err
	}
	if runtime == nil {
		return errors.New("tool-fs-search: ctx.subprocess is missing")
	}
	if err := applyGlobTool(ctx, service, runtime, workingDirectory, GlobToolCaps{
		SampleOverCapGlobResults: config.SampleOverCapGlobResults,
		MaxResults:               int(config.GlobMaxResults),
		MaxMetaBytes:             int(config.SearchMetaMaxBytes),
		RawOutputMaxBytes:        int(config.RawOutputMaxBytes),
		GraceMs:                  int(config.GraceMs),
		StderrMaxBytes:           int(config.StderrMaxBytes),
		TimeoutMs:                int(config.TimeoutMs),
	}); err != nil {
		return err
	}
	return applyGrepTool(ctx, service, runtime, workingDirectory, GrepToolCaps{
		MaxMatches:        int(config.GrepMaxMatches),
		MaxLineBytes:      int(config.GrepMaxLineBytes),
		MaxMetaBytes:      int(config.SearchMetaMaxBytes),
		RawOutputMaxBytes: int(config.RawOutputMaxBytes),
		GraceMs:           int(config.GraceMs),
		StderrMaxBytes:    int(config.StderrMaxBytes),
		TimeoutMs:         int(config.TimeoutMs),
	})
}
