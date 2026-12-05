// Package subagentspawninprocess is the Go port of DSH
// packages/subagent/subagent-spawn-in-process
// (@deepseek-ai/dsh-subagent-spawn-in-process): registers the in-process SPAWN
// subagent backend on `ctx.subagents`, which runs each child as a fresh child
// Agent on the same cordis context (its own session, own system prompt, zero
// parent context). The cheapest transport, reusing the agent factory's
// quiescent teardown.
package subagentspawninprocess

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-subagent-spawn-in-process"

// Name is the plugin name (DSH `export const name`).
const Name = "subagent-spawn-in-process"

// Inject is DSH `export const inject = ['subagents']`. `tools` is deliberately
// not injected: the child factory already provides it during setup, and adding
// it here would unnecessarily change this provider's apply timing.
var Inject = []string{subagent.ServiceName}

// Config is the registry name to register the provider under.
type Config struct {
	// ProviderName is the provider name on `ctx.subagents` (default `spawn`).
	ProviderName string `json:"providerName"`
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("providerName", schemastery.String().Default("spawn")),
)

// SpawnInProcessProvider is the spawn provider. It supports every start-time
// capability: `depthLimit` (it constructs the child, so it can enforce a
// recursion cap), `outputSchema` (the scoped structured runtime),
// `agentOptions` (merged over the parent route). The selected preset owns
// persona and tool composition.
type SpawnInProcessProvider struct {
	providerName string
}

// Name implements subagent.Provider.
func (p *SpawnInProcessProvider) Name() string { return p.providerName }

// Capabilities implements subagent.Provider.
func (*SpawnInProcessProvider) Capabilities() subagent.Capabilities {
	return subagent.Capabilities{AgentOptions: true, AgentPreset: true, OutputSchema: true, DepthLimit: true}
}

// InheritsParentContext implements subagent.Provider: a spawned child starts
// fresh — it never sees the parent conversation.
func (*SpawnInProcessProvider) InheritsParentContext() bool { return false }

// PrepareContinuable implements subagent.ProviderContinuable: a spawned child
// starts fresh, so it contributes no seed; the continuation manager owns every
// later operation on it.
func (*SpawnInProcessProvider) PrepareContinuable(subagent.ContinuableCreateRequest) (subagent.ContinuableCreateSpec, error) {
	return subagent.ContinuableCreateSpec{}, nil
}

// Plugin is the Loader row `@deepseek-ai/dsh-subagent-spawn-in-process`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements the DSH `static inject`.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the provider.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	if config.ProviderName == "" {
		config.ProviderName = "spawn"
	}
	runtime, ok := cordis.Get(ctx, subagent.Key)
	if !ok || runtime == nil {
		return subagent.NewSubagentError("subagent-spawn-in-process: the subagents service is unavailable", subagent.CodeContinuationUnavailable, nil)
	}
	dispose, err := runtime.RegisterProvider(&SpawnInProcessProvider{providerName: config.ProviderName})
	if err != nil {
		return err
	}
	// The registration is owned by this row's fiber, so unloading the row (HMR
	// replacement) unregisters the provider.
	_, err = ctx.Effect(func() cordis.Effect { return cordis.Effect{dispose} })
	return err
}

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
