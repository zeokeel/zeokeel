// Port of DSH packages/test-support/llm-replay/src/index.ts (plugin half):
// the `llm-replay` Loader row, its config schema, environment defaulting, and
// provider-catalog validation.

package llmreplay

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name (DSH `export const name = 'llm-replay'`).
const Name = "llm-replay"

// Config is the plugin configuration; each fixture path defaults to its
// `DSH_SNAPSHOT_*` environment variable in Activate.
type Config struct {
	// File overrides the fixture path; defaults to $DSH_SNAPSHOT_FILE.
	File string `json:"file"`
	// OverrideFile overrides the sidecar path; defaults to
	// $DSH_SNAPSHOT_OVERRIDE.
	OverrideFile string `json:"overrideFile"`
	// ChildFiles overrides the child-log paths; defaults to
	// $DSH_SNAPSHOT_CHILD_FILES (a path-list-delimited value).
	ChildFiles []string `json:"childFiles"`
	// Providers is the optional replay-only provider catalog.
	Providers []ReplayProviderConfig `json:"providers"`
	// PaceMs is the optional per-chunk pacing delay in milliseconds.
	PaceMs *int `json:"paceMs"`
}

// ConfigSchema is the plugin's runtime schema.
var ConfigSchema = schemastery.Object(
	schemastery.Field("file", schemastery.String()),
	schemastery.Field("overrideFile", schemastery.String()),
	schemastery.Field("childFiles", schemastery.Array(schemastery.String())),
	schemastery.Field("providers", schemastery.Array(schemastery.Object(
		schemastery.Field("id", schemastery.String().Required()),
		schemastery.Field("name", schemastery.String()),
		schemastery.Field("models", schemastery.Array(schemastery.Object(
			schemastery.Field("id", schemastery.String().Required()),
			schemastery.Field("name", schemastery.String()),
			schemastery.Field("description", schemastery.String()),
			schemastery.Field("contextWindow", schemastery.Natural().Min(1)),
			schemastery.Field("inputModalities", schemastery.Array(schemastery.String())),
			schemastery.Field("defaultMaxTokens", schemastery.Natural().Min(1)),
			schemastery.Field("imageRequestTokens", schemastery.Natural().Min(1)),
			schemastery.Field("reasoningEfforts", schemastery.Array(schemastery.String())),
			schemastery.Field("defaultReasoningEffort", schemastery.String()),
			schemastery.Field("systemPromptUpdate", schemastery.String()),
			schemastery.Field("toolUpdate", schemastery.String()),
			// DSH declares no runtime schema for this row, so a badge is any
			// object `displayableBadge` judges; keeping it as `Any` lets both
			// the literal (`text: "beta"`) and translated (`text: {en: "beta"}`)
			// spellings through to that check.
			schemastery.Field("badge", schemastery.Any()),
		))),
		schemastery.Field("retryPolicy", schemastery.Dict(schemastery.Any())),
	))),
	schemastery.Field("paceMs", schemastery.Natural()),
)

// Plugin is the `@deepseek-ai/dsh-llm-replay` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `export const inject = ['llm']`.
func (*Plugin) Inject() []string { return []string{llm.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin: it resolves the fixture paths (config
// first, then environment), validates the provider catalog, and installs
// either a routed replay adapter or the catch-all waterfall.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	file := config.File
	if file == "" {
		file = os.Getenv("DSH_SNAPSHOT_FILE")
	}
	if file == "" {
		return errors.New("llm-replay: a fixture path is required (Config.file or $DSH_SNAPSHOT_FILE)")
	}
	if err := validateConfiguredModels(config.Providers); err != nil {
		return err
	}
	overrideFile := config.OverrideFile
	if overrideFile == "" {
		overrideFile = os.Getenv("DSH_SNAPSHOT_OVERRIDE")
	}
	childFiles := config.ChildFiles
	if childFiles == nil {
		if raw := os.Getenv("DSH_SNAPSHOT_CHILD_FILES"); raw != "" {
			childFiles = filepath.SplitList(raw)
		}
	}
	resolved := ReplayConfig{File: file, OverrideFile: overrideFile, ChildFiles: childFiles, Providers: config.Providers}
	if config.PaceMs != nil {
		resolved.PaceMs = *config.PaceMs
	}
	handle, err := InstallLlmReplay(ctx, resolved)
	if err != nil {
		return err
	}
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() { handle.Dispose() })}
	}); err != nil {
		handle.Dispose()
		return err
	}
	return nil
}

// emptyBadge reports a schema-materialized zero badge (absent in DSH).
func emptyBadge(badge *llm.LlmModelBadge) bool {
	return badge.Tone == "" && badge.Text.Text == "" && len(badge.Text.Locales) == 0
}

// badgeToneKnown reports one of DSH's badge tones.
func badgeToneKnown(tone string) bool {
	switch tone {
	case "neutral", "info", "success", "warning":
		return true
	}
	return false
}

// displayableBadge reports whether a configured badge has non-blank literal or
// English-keyed text and a known tone.
func displayableBadge(badge *llm.LlmModelBadge) bool {
	if badge == nil || !badgeToneKnown(badge.Tone) {
		return false
	}
	if badge.Text.IsPlain() {
		return strings.TrimSpace(badge.Text.Text) != ""
	}
	if len(badge.Text.Locales) == 0 {
		return false
	}
	hasEnglish := false
	for _, entry := range badge.Text.Locales {
		if strings.TrimSpace(entry.Text) == "" {
			return false
		}
		if entry.Language == "en" {
			hasEnglish = true
		}
	}
	return hasEnglish
}

// validateConfiguredModels enforces the catalog's value rules.
func validateConfiguredModels(providers []ReplayProviderConfig) error {
	for _, provider := range providers {
		for _, model := range provider.Models {
			if model.InputModalities != nil {
				for _, modality := range model.InputModalities {
					if modality != llm.ModalityText && modality != llm.ModalityImage {
						return fmt.Errorf(
							"llm-replay: provider %q model %q inputModalities must be an array containing only \"text\" and \"image\"",
							provider.ID, model.ID)
					}
				}
			}
			if model.ImageRequestTokens != nil && *model.ImageRequestTokens <= 0 {
				return fmt.Errorf(
					"llm-replay: provider %q model %q imageRequestTokens must be a positive safe integer",
					provider.ID, model.ID)
			}
			if model.ImageRequestTokens != nil {
				supportsImage := false
				for _, modality := range model.InputModalities {
					if modality == llm.ModalityImage {
						supportsImage = true
					}
				}
				if !supportsImage {
					return fmt.Errorf(
						"llm-replay: provider %q model %q imageRequestTokens requires inputModalities to include \"image\"",
						provider.ID, model.ID)
				}
			}
			if model.DefaultReasoningEff != "" {
				known := false
				for _, effort := range model.ReasoningEfforts {
					if effort == model.DefaultReasoningEff {
						known = true
					}
				}
				if !known {
					return fmt.Errorf(
						"llm-replay: provider %q model %q defaultReasoningEffort must appear in reasoningEfforts",
						provider.ID, model.ID)
				}
			}
			if model.SystemPromptUpdate != "" && model.SystemPromptUpdate != llm.SystemPromptUpdateInHistory {
				return fmt.Errorf(
					"llm-replay: provider %q model %q systemPromptUpdate must be \"in-history\" when present",
					provider.ID, model.ID)
			}
			if model.ToolUpdate != "" && model.ToolUpdate != llm.ToolUpdateInHistory && model.ToolUpdate != llm.ToolUpdateAdditionOnly {
				return fmt.Errorf(
					"llm-replay: provider %q model %q toolUpdate must be \"in-history\" or \"addition-only\" when present",
					provider.ID, model.ID)
			}
			if model.Badge != nil && !emptyBadge(model.Badge) && !displayableBadge(model.Badge) {
				return fmt.Errorf(
					"llm-replay: provider %q model %q badge needs non-blank text or translations with an \"en\" entry, and a neutral, info, success, or warning tone",
					provider.ID, model.ID)
			}
		}
	}
	return nil
}
