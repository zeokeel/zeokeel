// Port of DSH packages/subagent/tool-subagent/src/model-selection-settings.ts
// (the `@deepseek-ai/dsh-tool-subagent/model-selection-settings` Loader entry)
// and src/model-selection-state.ts (the retained Session event declaration,
// which needs no Go code: `KnownSessionEventTypes` already lists
// `subagent/model-selection-policy`).

package toolsubagent

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ModelSelectionSettingsName is the Loader row of the subpath entry.
const ModelSelectionSettingsName = "@deepseek-ai/dsh-tool-subagent/model-selection-settings"

// ModelSelectionServiceName is the DSH Context property
// (`ctx.subagentModelSelection`).
const ModelSelectionServiceName = "subagentModelSelection"

// ModelSelectionKey resolves `ctx.subagentModelSelection`.
var ModelSelectionKey = cordis.NewServiceKey[*SubagentModelSelectionConfig](ModelSelectionServiceName)

// ModelSelectionSettingsConfig is the optional deployment base for the
// preference; the shipped composition defaults it off.
type ModelSelectionSettingsConfig struct {
	// Enabled reports whether Agents may select a child route from
	// AllowedModels.
	Enabled *cosmokit.Volatile `json:"enabled"`
	// AllowedModels is the initial route list.
	AllowedModels *cosmokit.Volatile `json:"allowedModels"`
	// DefaultModel replaces parent inheritance for children started without
	// route fields.
	DefaultModel *cosmokit.Volatile `json:"defaultModel"`
}

// ModelSelectionSettingsSchema is DSH `SubagentModelSelectionConfig.Config`.
var ModelSelectionSettingsSchema = schemastery.Object(
	schemastery.Field("enabled", schemastery.Boolean().Default(false).Volatile()),
	schemastery.Field("allowedModels", schemastery.Array(AllowedModelRouteSchema).Default([]any{}).Volatile()),
	// DSH writes `.default(undefined)`: the schema JSON must not carry a
	// `default` key (see model-selection-settings.ts).
	schemastery.Field("defaultModel", AllowedModelRouteSchema.DefaultUndefined().Volatile()),
)

// SubagentModelSelectionConfig is the Host settings owner whose current value
// authorizes explicit child routes and names the default child route in every
// Session.
type SubagentModelSelectionConfig struct {
	config ModelSelectionSettingsConfig
}

// AllowedRoutes reads the routes the setting currently authorizes. Each call
// samples the live setting, so an edit applies to the next delegation in every
// Session. It returns nil when the setting is disabled.
func (s *SubagentModelSelectionConfig) AllowedRoutes() ([]AllowedModelRoute, error) {
	if s.config.Enabled != nil {
		if enabled, ok := s.config.Enabled.Get().(bool); !ok || !enabled {
			return nil, nil
		}
	} else {
		return nil, nil
	}
	raw := any([]any{})
	if s.config.AllowedModels != nil {
		raw = s.config.AllowedModels.Get()
	}
	routes, err := AssertAllowedModelRoutes(raw)
	if err != nil {
		return nil, err
	}
	if len(routes) == 0 {
		return nil, subagent.NewSubagentError("enabled subagent model selection requires at least one allowed model",
			subagent.CodeInvalidModelSelectionSettings, nil)
	}
	return routes, nil
}

// DefaultRoute reads the route a child uses when its delegation names none.
func (s *SubagentModelSelectionConfig) DefaultRoute() *AllowedModelRoute {
	if s.config.DefaultModel == nil {
		return nil
	}
	raw := s.config.DefaultModel.Get()
	record, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	provider, _ := record["provider"].(string)
	model, _ := record["model"].(string)
	if provider == "" || model == "" {
		return nil
	}
	return &AllowedModelRoute{Provider: provider, Model: model}
}

// ModelSelectionSettingsPlugin is the Loader row
// `@deepseek-ai/dsh-tool-subagent/model-selection-settings`.
type ModelSelectionSettingsPlugin struct{}

// Name implements cordis.Plugin.
func (*ModelSelectionSettingsPlugin) Name() string { return ModelSelectionSettingsName }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*ModelSelectionSettingsPlugin) ConfigSchema() cordis.ConfigSchema {
	return ModelSelectionSettingsSchema
}

// Activate provides `ctx.subagentModelSelection`.
func (*ModelSelectionSettingsPlugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config ModelSelectionSettingsConfig
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	_, err := ctx.Provide(ModelSelectionKey, &SubagentModelSelectionConfig{config: config})
	return err
}

func init() {
	registry.Register(ModelSelectionSettingsName, func() cordis.Plugin { return &ModelSelectionSettingsPlugin{} })
}
