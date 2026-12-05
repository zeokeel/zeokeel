// Package subagentforkinprocess is the Go port of DSH
// packages/subagent/subagent-fork-in-process
// (@deepseek-ai/dsh-subagent-fork-in-process): registers the in-process FORK
// subagent backend on `ctx.subagents`, which runs each child as a child Agent
// SEEDED with a prefix of the parent's session log — so the child inherits the
// parent's conversation context instead of starting fresh. The seed ends at the
// last `turn/end`: the current tool-call turn is unbalanced and cannot be
// replayed as a valid child session.
package subagentforkinprocess

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-subagent-fork-in-process"

// Name is the plugin name (DSH `export const name`).
const Name = "subagent-fork-in-process"

// Inject is DSH `export const inject = ['subagents']`. `tools` is deliberately
// not injected — the per-run structured runtime gates its capture-tool
// registration on `tools` itself, so this backend's apply timing (and the
// delegation tool's position in the model-visible tool list) is unchanged by
// structured output.
var Inject = []string{subagent.ServiceName}

// Config is the registry name to register the provider under.
type Config struct {
	// ProviderName is the provider name on `ctx.subagents` (default `fork`).
	ProviderName string `json:"providerName"`
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("providerName", schemastery.String().Default("fork")),
)

// completedTurnPrefix is the balanced completed-turn prefix of parent's log:
// every event up to and including the last `turn/end`. The in-flight turn is
// excluded; before any completed turn the child starts fresh. Because live
// sequence numbers equal array indexes, the result remains a valid seed
// beginning at sequence zero.
func completedTurnPrefix(parent agent.Agent) []session.SessionEvent {
	events := parent.Session().Events()
	lastEnd := -1
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type == session.EventTurnEnd {
			lastEnd = i
			break
		}
	}
	if lastEnd < 0 {
		return nil
	}
	// seq === array index (the append contract), so slice up to and including
	// it.
	seed := make([]session.SessionEvent, lastEnd+1)
	copy(seed, events[:lastEnd+1])
	return seed
}

// ForkInProcessProvider is the fork provider. It supports `depthLimit` and
// `outputSchema` (via the shared in-process structured runtime) and
// `agentOptions` (merged over the parent route). The child inherits its
// parent's preset composition.
type ForkInProcessProvider struct {
	providerName string
}

// Name implements subagent.Provider.
func (p *ForkInProcessProvider) Name() string { return p.providerName }

// Capabilities implements subagent.Provider.
func (*ForkInProcessProvider) Capabilities() subagent.Capabilities {
	return subagent.Capabilities{AgentOptions: true, AgentPreset: false, OutputSchema: true, DepthLimit: true}
}

// InheritsParentContext implements subagent.Provider: a forked child IS seeded
// with the parent's completed-turn prefix.
func (*ForkInProcessProvider) InheritsParentContext() bool { return true }

// PrepareContinuable implements subagent.ProviderContinuable. The fork prefix
// is captured ONCE, at creation: it becomes part of the child's own durable
// transcript, so a later cold resume replays that prefix instead of re-forking
// the parent's newer history.
func (*ForkInProcessProvider) PrepareContinuable(request subagent.ContinuableCreateRequest) (subagent.ContinuableCreateSpec, error) {
	seed := completedTurnPrefix(request.Parent)
	if len(seed) == 0 {
		return subagent.ContinuableCreateSpec{}, nil
	}
	return subagent.ContinuableCreateSpec{Seed: seed}, nil
}

// Plugin is the Loader row `@deepseek-ai/dsh-subagent-fork-in-process`.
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
		config.ProviderName = "fork"
	}
	runtime, ok := cordis.Get(ctx, subagent.Key)
	if !ok || runtime == nil {
		return subagent.NewSubagentError("subagent-fork-in-process: the subagents service is unavailable", subagent.CodeContinuationUnavailable, nil)
	}
	dispose, err := runtime.RegisterProvider(&ForkInProcessProvider{providerName: config.ProviderName})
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
