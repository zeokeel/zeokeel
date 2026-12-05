// Port of DSH packages/subagent/subagent-codex/src/index.ts.
//
// Profile-named Codex one-shot subagent provider. Every accepted run starts a
// fresh app-server process in the delegating Session's workspace and publishes
// only after an ephemeral thread exists.

package subagentcodex

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the plugin name (DSH `export const name`).
const Name = "subagent-codex"

// Inject is DSH `export const inject = ['subagents', 'subprocess']`.
var Inject = []string{subagent.ServiceName, subprocess.ServiceName}

// DefaultProviderName is the default registry name.
const DefaultProviderName = "codex"

// Config is the deployment-owned model, permission, environment, and
// process-release settings.
type Config struct {
	// ProviderName is the provider name on `ctx.subagents` (default `codex`).
	ProviderName string `json:"providerName"`
	// Model is the native Codex model fixed for this instance ("" inherits
	// Codex settings).
	Model string `json:"model"`
	// Env holds explicit environment entries layered over the subprocess
	// seam's credential-scrubbed parent environment.
	Env map[string]string `json:"env"`
	// PermissionMode is the native non-interactive permission mode fixed for
	// this provider instance.
	PermissionMode PermissionMode `json:"permissionMode"`
	// DisposeGraceMs is the grace in milliseconds between app-server
	// managed-range termination tiers.
	DisposeGraceMs float64 `json:"disposeGraceMs"`
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("providerName", schemastery.String().Min(1).Default(DefaultProviderName)),
	schemastery.Field("model", schemastery.String().Min(1)),
	schemastery.Field("env", schemastery.Dict(schemastery.String()).Default(map[string]any{})),
	schemastery.Field("permissionMode", schemastery.Union(
		schemastery.Const(string(PermissionNever)),
		schemastery.Const(string(PermissionApproveForMe)),
		schemastery.Const(string(PermissionDangerouslyBypass)),
	).Default(string(DefaultPermissionMode))),
	schemastery.Field("disposeGraceMs", schemastery.Number().Default(float64(DefaultDisposeGraceMs))),
)

// CodexProvider is the Codex subagent backend.
type CodexProvider struct {
	name       string
	ctx        cordis.Context
	service    subprocess.Runtime
	config     resolvedConfig
	disposeMs  float64
	permission PermissionMode
}

// resolvedConfig is the config after defaults are applied (`model` stays
// optional).
type resolvedConfig struct {
	providerName   string
	model          string
	hasModel       bool
	env            map[string]string
	permissionMode PermissionMode
	disposeGraceMs float64
}

// Name implements subagent.Provider.
func (p *CodexProvider) Name() string { return p.name }

// Capabilities implements subagent.Provider: an out-of-process child honors no
// parent-enforced start feature.
func (*CodexProvider) Capabilities() subagent.Capabilities {
	return subagent.NO_START_CAPABILITIES
}

// InheritsParentContext implements subagent.Provider.
func (*CodexProvider) InheritsParentContext() bool { return false }

// Start implements subagent.ProviderStarter.
func (p *CodexProvider) Start(request subagent.ResolvedStartRequest) (*subagent.Run, error) {
	cwd, err := subagent.AssertUsableCwd("subagent-codex", "child cwd", request.Cwd)
	if err != nil {
		if isAborted(request.Signal) {
			return nil, newError("subagent-codex: request was aborted before app-server startup")
		}
		return nil, CodexStartupFailure(err)
	}
	spec := CodexRunSpec{
		Cwd:            cwd,
		Model:          p.config.model,
		HasModel:       p.config.hasModel,
		PermissionMode: p.config.permissionMode,
		Env:            p.config.env,
		DisposeGraceMs: p.config.disposeGraceMs,
		Spawn:          p.service.Spawn,
		OnError: func(err error, stopReason subagent.StopReason) {
			p.ctx.Logger().Warn("subagent-codex \""+p.name+"\": child run failed ("+string(stopReason)+"): "+err.Error(), nil)
		},
	}
	return StartCodexRun(request.StartRequest, spec)
}

// Plugin is the Loader row `@deepseek-ai/dsh-subagent-codex`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements the DSH `static inject`.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers one profile-named Codex provider.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	resolved := resolvedConfig{
		providerName:   config.ProviderName,
		env:            config.Env,
		permissionMode: config.PermissionMode,
		disposeGraceMs: config.DisposeGraceMs,
	}
	if resolved.providerName == "" {
		resolved.providerName = DefaultProviderName
	}
	if config.Model != "" {
		resolved.model = config.Model
		resolved.hasModel = true
	}
	if resolved.env == nil {
		resolved.env = map[string]string{}
	}
	if resolved.permissionMode == "" {
		resolved.permissionMode = DefaultPermissionMode
	}
	if err := subagent.AssertPositiveFinite("subagent-codex", "disposeGraceMs", resolved.disposeGraceMs); err != nil {
		return err
	}
	if resolved.disposeGraceMs > float64(timeout.MaxTimerDelayMs) {
		return newError("subagent-codex: disposeGraceMs must be no greater than " + itoa(timeout.MaxTimerDelayMs))
	}
	runtime, ok := cordis.Get(ctx, subagent.Key)
	if !ok || runtime == nil {
		return subagent.NewSubagentError("subagent-codex: the subagents service is unavailable", subagent.CodeContinuationUnavailable, nil)
	}
	service, ok := cordis.Get(ctx, subprocess.Key)
	if !ok || service == nil {
		return newError("subagent-codex: the subprocess service is unavailable")
	}
	dispose, err := runtime.RegisterProvider(&CodexProvider{
		name:       resolved.providerName,
		ctx:        ctx,
		service:    service,
		config:     resolved,
		disposeMs:  resolved.disposeGraceMs,
		permission: resolved.permissionMode,
	})
	if err != nil {
		return err
	}
	// The registration is scoped to this plugin's fiber: unloading the row
	// removes the provider (DSH registers providers inside `apply`).
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{dispose}
	}); err != nil {
		return err
	}
	return nil
}
