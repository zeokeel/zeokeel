// Port of DSH packages/preset/agent-preset/src/index.ts: a declarative preset
// row that registers its child plugin configuration with the registry
// without owning Agents that use older revisions.

package agentpreset

import (
	"errors"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ConfigSchema is DSH `AgentPreset.Config`. Cordis owns individual plugin
// schemas; the registry validates entry structure.
var ConfigSchema = schemastery.Object(
	schemastery.Field("id", schemastery.String().Required()),
	schemastery.Field("name", schemastery.String()),
	schemastery.Field("description", schemastery.String()),
	schemastery.Field("order", schemastery.Number()),
	schemastery.Field("plugins", schemastery.Array(schemastery.Any()).Required()),
)

// Definition reads a validated config as the registry definition.
func Definition(value cordis.Value) (agentpresetregistry.PresetDefinition, error) {
	config, ok := sf.Members(value)
	if !ok {
		return agentpresetregistry.PresetDefinition{}, errors.New("agent-preset: config must be an object")
	}
	out := agentpresetregistry.PresetDefinition{Plugins: config["plugins"]}
	out.ID, _ = config["id"].(string)
	if name, ok := config["name"].(string); ok {
		out.Name = &name
	}
	if description, ok := config["description"].(string); ok {
		out.Description = &description
	}
	if order, ok := config["order"].(float64); ok {
		out.Order = &order
	}
	return out, nil
}

// Plugin is the `@deepseek-ai/dsh-agent-preset` Loader row. It is a Loader
// tree carrier (DSH `[EntryGroup.key] = true`): the child rows keep their
// `!!js` expressions until their own plugins activate.
type Plugin struct {
	mu         sync.Mutex
	ctx        cordis.Context
	registry   *agentpresetregistry.AgentPresetRegistry
	unregister func() error
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "agent-preset" }

// Inject is DSH `static inject = ['agentPresets']`.
func (*Plugin) Inject() []string { return []string{agentpresetregistry.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin (`[Service.init]`): register the
// definition; the yielded disposer unregisters it with the row.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	registry, ok := ctx.Get(agentpresetregistry.Key)
	if !ok || registry == nil {
		return errors.New("agent-preset: the agentPresets service is not available")
	}
	p.mu.Lock()
	p.ctx, p.registry = ctx, registry
	p.mu.Unlock()
	if err := p.register(value); err != nil {
		return err
	}
	_, err := ctx.EffectLabeled("agent-preset.register", func() cordis.Effect {
		return cordis.Effect{func() { _ = p.release() }}
	})
	return err
}

func (p *Plugin) register(value cordis.Value) error {
	definition, err := Definition(value)
	if err != nil {
		return err
	}
	unregister, err := p.registry.Register(p.ctx, definition)
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.unregister = unregister
	p.mu.Unlock()
	return nil
}

func (p *Plugin) release() error {
	p.mu.Lock()
	unregister := p.unregister
	p.unregister = nil
	p.mu.Unlock()
	if unregister == nil {
		return nil
	}
	return unregister()
}

// UpdateConfig implements loader.TreeCarrier: a config change re-registers
// the definition (DSH restarts the row, which disposes and re-runs
// `[Service.init]`). seq orders the delivery against the tree's writes; this
// carrier mounts no nested tree, so it needs none.
func (p *Plugin) UpdateConfig(config any, seq uint64) error {
	validated, err := ConfigSchema.Validate(config)
	if err != nil {
		return err
	}
	if err := p.release(); err != nil {
		return err
	}
	return p.register(validated)
}
