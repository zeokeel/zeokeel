// Port of DSH packages/llm/llm-pi-ai/src/provider-row.ts: the
// `@deepseek-ai/dsh-llm-pi-ai/provider` row, one provider route per row.

package llmpiai

import (
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// ProviderRowName is the provider-row plugin name.
const ProviderRowName = "llm-pi-ai-provider"

// ProviderRow is the Loader row `@deepseek-ai/dsh-llm-pi-ai/provider`.
type ProviderRow struct{ entry *loader.Entry }

// Name implements cordis.Plugin.
func (*ProviderRow) Name() string { return ProviderRowName }

// Inject implements cordis.PluginInjector.
func (*ProviderRow) Inject() []string { return []string{ProvidersServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*ProviderRow) ConfigSchema() cordis.ConfigSchema { return ProviderConfig }

// BindEntry implements loader.EntryAware.
func (r *ProviderRow) BindEntry(entry *loader.Entry) { r.entry = entry }

// Activate implements cordis.Plugin. The DSH `internal/config` write-time
// check is AssertRowServiceable for hosts that validate before writing.
func (r *ProviderRow) Activate(ctx cordis.Context, config cordis.Value) error {
	source, ok := config.(map[string]any)
	if !ok {
		return errors.New("llm-pi-ai-provider: config must be an object")
	}
	provider, _ := source[providerRowField].(string)
	registry, err := cordis.Require(ctx, ProvidersKey)
	if err != nil {
		return err
	}
	registration, err := registry.Register(ctx, r.entry, provider, rowProfile(source))
	if err != nil {
		return err
	}
	if _, err := ctx.On("loader/volatile-update", func([]cordis.Value) cordis.EventResult {
		if err := registration.Replace(rowProfile(source)); err != nil {
			ctx.Logger().Error(err.Error(), nil)
		}
		return cordis.Continue()
	}); err != nil {
		return err
	}
	return dshsettings.ConfigurePresentation(ctx, dshsettings.Presentation{Auto: dshsettings.Bool(false)})
}

// AssertRowServiceable is the provider row's `internal/config` check: the
// candidate row's profile must resolve strictly.
func AssertRowServiceable(candidate map[string]any) error {
	provider, _ := candidate[providerRowField].(string)
	_, _, err := resolveProfiles(map[string]any{provider: cloneValue(rowProfile(candidate))}, true)
	return err
}
