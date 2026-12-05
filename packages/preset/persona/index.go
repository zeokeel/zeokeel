// Port of DSH packages/preset/persona/src/index.ts.
//
// Persona prefix and suffix overrides as a composable row. Registers prefix
// and suffix as ordinary scoped system sections. Disposing the plugin
// reveals any inherited or earlier same-scope persona definitions.

package persona

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Re-exported section names (DSH re-exports them from dsh-system-prompt).
const (
	PersonaPrefixSection = systemprompt.PersonaPrefixSection
	PersonaSuffixSection = systemprompt.PersonaSuffixSection
)

// Name is the Cordis plugin name.
const Name = "persona"

// Inject is the prompt registry this row contributes to.
var Inject = []string{systemprompt.ServiceName}

// Config is the plugin config: the persona text this composition contributes.
type Config struct {
	// Prefix is persona prose rendered as the `deployment:persona-prefix`
	// section. A template: complete `{{…}}` groups interpolate strictly
	// against registered prompt variables. Empty text drops the section at
	// render.
	Prefix string `json:"prefix"`
	// Suffix is the persona suffix template rendered after first-party
	// guidance. Omitted or empty text shadows the deployment suffix away.
	Suffix string `json:"suffix"`
	// Complete makes the prefix the complete system prompt, suppressing the
	// suffix and every other section.
	Complete bool `json:"complete"`
	// IncludeRuntimeContext false suppresses dynamic runtime-context
	// snapshots for this persona's agent scope; nil = true.
	IncludeRuntimeContext *bool `json:"includeRuntimeContext"`
}

// ConfigSchema is the runtime schema for the persona row.
var ConfigSchema = schemastery.Object(
	schemastery.Field("prefix", schemastery.String().Required()),
	schemastery.Field("suffix", schemastery.String().Default("")),
	schemastery.Field("complete", schemastery.Boolean().Default(false)),
	schemastery.Field("includeRuntimeContext", schemastery.Boolean().Default(true)),
)

// Apply registers persona prefix and suffix overrides in the mounting
// context: ctx owns the registrations and their scope visibility.
func Apply(ctx cordis.Context, config Config) error {
	prompt, err := cordis.Require(ctx, systemprompt.Key)
	if err != nil {
		return err
	}
	if _, err := prompt.Section(ctx, systemprompt.PromptSection{
		Name:     PersonaPrefixSection,
		Order:    prompt.GetSectionOrder("DEPLOYMENT_PERSONA_PREFIX"),
		Text:     config.Prefix,
		Complete: config.Complete,
	}); err != nil {
		return err
	}
	if _, err := prompt.Section(ctx, systemprompt.PromptSection{
		Name:  PersonaSuffixSection,
		Order: prompt.GetSectionOrder("DEPLOYMENT_PERSONA_SUFFIX"),
		Text:  config.Suffix,
	}); err != nil {
		return err
	}
	if config.IncludeRuntimeContext != nil && !*config.IncludeRuntimeContext {
		if _, err := prompt.SuppressRuntimeContext(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Plugin is the Loader row `@deepseek-ai/dsh-persona`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements the DSH `inject`.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if value != nil {
		if err := schemastery.Decode(value, &config); err != nil {
			return err
		}
	}
	return Apply(ctx, config)
}
