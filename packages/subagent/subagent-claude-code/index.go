// Port of DSH packages/subagent/subagent-claude-code/src/index.ts.
//
// Profile-named Claude Code one-shot subagent provider.

package subagentclaudecode

import (
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the plugin name (DSH `export const name`).
const Name = "subagent-claude-code"

// Inject is DSH `export const inject = ['subagents', 'subprocess']`.
var Inject = []string{subagent.ServiceName, subprocess.ServiceName}

// DefaultProviderName is the default registry name.
const DefaultProviderName = "claude-code"

// Config is the deployment-owned model, permission, environment, and
// process-release settings.
type Config struct {
	// ProviderName is the provider name on `ctx.subagents` (default
	// `claude-code`).
	ProviderName string `json:"providerName"`
	// Model is the native Claude model fixed for this instance ("" inherits
	// Claude settings).
	Model string `json:"model"`
	// Env holds explicit environment entries layered over the subprocess
	// seam's credential-scrubbed parent environment.
	Env map[string]string `json:"env"`
	// PermissionMode is the native non-interactive mode fixed for this
	// provider instance.
	PermissionMode PermissionMode `json:"permissionMode"`
	// DisposeGraceMs is the grace in milliseconds between Claude Code
	// managed-range termination tiers.
	DisposeGraceMs float64 `json:"disposeGraceMs"`
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("providerName", schemastery.String().Min(1).Default(DefaultProviderName)),
	schemastery.Field("model", schemastery.String().Min(1)),
	schemastery.Field("env", schemastery.Dict(schemastery.String()).Default(map[string]any{})),
	schemastery.Field("permissionMode", schemastery.Union(
		schemastery.Const(string(PermissionDontAsk)),
		schemastery.Const(string(PermissionAcceptEdits)),
		schemastery.Const(string(PermissionAuto)),
		schemastery.Const(string(PermissionPlan)),
		schemastery.Const(string(PermissionBypass)),
	).Default(string(DefaultPermissionMode))),
	schemastery.Field("disposeGraceMs", schemastery.Number().Default(float64(DefaultDisposeGraceMs))),
)

// ClaudeCodeProvider is the Claude Code subagent backend.
type ClaudeCodeProvider struct {
	name     string
	ctx      cordis.Context
	service  subprocess.Runtime
	config   Config
	hasModel bool
}

// Name implements subagent.Provider.
func (p *ClaudeCodeProvider) Name() string { return p.name }

// Capabilities implements subagent.Provider: an out-of-process child honors no
// parent-enforced start feature.
func (*ClaudeCodeProvider) Capabilities() subagent.Capabilities {
	return subagent.NO_START_CAPABILITIES
}

// InheritsParentContext implements subagent.Provider.
func (*ClaudeCodeProvider) InheritsParentContext() bool { return false }

// Start implements subagent.ProviderStarter.
func (p *ClaudeCodeProvider) Start(request subagent.ResolvedStartRequest) (*subagent.Run, error) {
	cwd, err := subagent.AssertUsableCwd("subagent-claude-code", "child cwd", request.Cwd)
	if err != nil {
		if isAborted(request.Signal) {
			return nil, newError("subagent-claude-code: request was aborted before SDK startup")
		}
		failure := ClaudeCodeStartupFailure(err)
		p.ctx.Logger().Warn("subagent-claude-code \""+p.name+"\": child start failed: "+failure.Error(), nil)
		return nil, failure
	}
	spec := ClaudeCodeRunSpec{
		Cwd:            cwd,
		Model:          p.config.Model,
		HasModel:       p.hasModel,
		PermissionMode: p.config.PermissionMode,
		Env:            p.config.Env,
		DisposeGraceMs: p.config.DisposeGraceMs,
		Spawn:          p.service.Spawn,
		OnError: func(runErr error, stopReason subagent.StopReason) {
			p.ctx.Logger().Warn("subagent-claude-code \""+p.name+"\": child run failed ("+string(stopReason)+"): "+runErr.Error(), nil)
		},
	}
	return StartClaudeCodeRun(request.StartRequest, spec)
}

// Plugin is the Loader row `@deepseek-ai/dsh-subagent-claude-code`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements the DSH `static inject`.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers one profile-named Claude Code provider.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	if config.ProviderName == "" {
		config.ProviderName = DefaultProviderName
	}
	if config.PermissionMode == "" {
		config.PermissionMode = DefaultPermissionMode
	}
	if config.Env == nil {
		config.Env = map[string]string{}
	}
	if err := subagent.AssertPositiveFinite("subagent-claude-code", "disposeGraceMs", config.DisposeGraceMs); err != nil {
		return err
	}
	if config.DisposeGraceMs > float64(timeout.MaxTimerDelayMs) {
		return fmt.Errorf("subagent-claude-code: disposeGraceMs must be no greater than %d", timeout.MaxTimerDelayMs)
	}
	runtime, ok := cordis.Get(ctx, subagent.Key)
	if !ok || runtime == nil {
		return newError("subagent-claude-code: the subagents service is unavailable")
	}
	service, ok := cordis.Get(ctx, subprocess.Key)
	if !ok || service == nil {
		return newError("subagent-claude-code: the subprocess service is unavailable")
	}
	provider := &ClaudeCodeProvider{
		name: config.ProviderName, ctx: ctx, service: service, config: config,
		hasModel: config.Model != "",
	}
	dispose, err := runtime.RegisterProvider(provider)
	if err != nil {
		return err
	}
	if _, err := ctx.Effect(func() cordis.Effect { return cordis.Effect{dispose} }); err != nil {
		return err
	}
	return nil
}
