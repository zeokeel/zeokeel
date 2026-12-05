// Port of DSH packages/subagent/subagent-acp/src/index.ts.
//
// Out-of-process ACP subagent backend. This plugin uses named exports only; a
// default would hide its loader metadata (see
// `docs/postmortem/0001-acp-default-export-drops-inject.md`).

package subagentacp

import (
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the plugin name (DSH `export const name`).
const Name = "subagent-acp"

// Inject is DSH `export const inject = ['subagents', 'subprocess']`.
var Inject = []string{subagent.ServiceName, subprocess.ServiceName}

// defaultProviderName is the default registry name.
const defaultProviderName = "acp"

// Config is how to spawn and drive the child ACP agent process.
type Config struct {
	// ProviderName is the provider name on `ctx.subagents` (default `acp`).
	ProviderName string `json:"providerName"`
	// Command is the executable to spawn for each run (the child ACP agent).
	Command string `json:"command"`
	// Args are passed to Command.
	Args []string `json:"args"`
	// Permission decides how to auto-answer the child's
	// `session/request_permission` prompts: `reject` (default) or `allow`.
	Permission PermissionPolicy `json:"permission"`
	// Env holds extra environment variables for the child process.
	Env map[string]string `json:"env"`
	// DisposeEofGraceMs is the child's EOF-driven quiesce window on dispose.
	DisposeEofGraceMs float64 `json:"disposeEofGraceMs"`
	// DisposeGraceMs is the failure-observation and termination-escalation
	// grace.
	DisposeGraceMs float64 `json:"disposeGraceMs"`
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("providerName", schemastery.String().Default(defaultProviderName)),
	schemastery.Field("command", schemastery.String().Required()),
	schemastery.Field("args", schemastery.Array(schemastery.String()).Default([]any{})),
	schemastery.Field("permission", schemastery.Union(
		schemastery.Const(string(PermissionAllow)),
		schemastery.Const(string(PermissionReject)),
	).Default(string(PermissionReject))),
	schemastery.Field("env", schemastery.Dict(schemastery.String()).Default(map[string]any{})),
	schemastery.Field("disposeEofGraceMs", schemastery.Number().Default(float64(DefaultDisposeEofGraceMs))),
	schemastery.Field("disposeGraceMs", schemastery.Number().Default(float64(DefaultDisposeGraceMs))),
)

// assertGrace validates one process grace.
func assertGrace(name string, value float64) error {
	if !isFinite(value) || value <= 0 || value > float64(timeout.MaxTimerDelayMs) {
		return fmt.Errorf("subagent-acp: %s must be a positive finite number no greater than %d", name, timeout.MaxTimerDelayMs)
	}
	return nil
}

// isFinite reports a finite float.
func isFinite(value float64) bool { return value == value && value < 1e308 && value > -1e308 }

// AcpProvider drives one child agent process per run.
type AcpProvider struct {
	name    string
	ctx     cordis.Context
	service subprocess.Runtime
	config  Config
}

// Name implements subagent.Provider.
func (p *AcpProvider) Name() string { return p.name }

// Capabilities implements subagent.Provider: an out-of-process child cannot
// honor any parent-enforced start feature.
func (*AcpProvider) Capabilities() subagent.Capabilities {
	return subagent.Capabilities{AgentOptions: false, AgentPreset: false, OutputSchema: false, DepthLimit: false}
}

// InheritsParentContext implements subagent.Provider: an out-of-process ACP
// child starts fresh.
func (*AcpProvider) InheritsParentContext() bool { return false }

// Start implements subagent.ProviderStarter.
func (p *AcpProvider) Start(request subagent.ResolvedStartRequest) (*subagent.Run, error) {
	if isAborted(request.Signal) {
		return nil, newError("subagent request was aborted before the ACP child started")
	}
	cwd, err := subagent.AssertUsableCwd("subagent-acp", "child cwd", request.Cwd)
	if err != nil {
		failure := AcpConfigurationFailure(err)
		p.ctx.Logger().Warn("subagent-acp \""+p.name+"\": child start failed: "+err.Error(), nil)
		return nil, failure
	}
	spec := AcpRunSpec{
		Command:           p.config.Command,
		Args:              p.config.Args,
		Cwd:               cwd,
		Permission:        p.config.Permission,
		Env:               p.config.Env,
		DisposeEofGraceMs: p.config.DisposeEofGraceMs,
		DisposeGraceMs:    p.config.DisposeGraceMs,
		Spawn:             p.service.Spawn,
		OnError: func(startErr error, stopReason subagent.StopReason) {
			p.ctx.Logger().Warn("subagent-acp \""+p.name+"\": child run failed ("+string(stopReason)+"): "+startErr.Error(), nil)
		},
	}
	return StartAcpRun(request.StartRequest, spec)
}

// Plugin is the Loader row `@deepseek-ai/dsh-subagent-acp`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements the DSH `static inject`.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the ACP provider.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	if config.ProviderName == "" {
		config.ProviderName = defaultProviderName
	}
	if config.Permission == "" {
		config.Permission = PermissionReject
	}
	if config.Env == nil {
		config.Env = map[string]string{}
	}
	if err := assertGrace("disposeEofGraceMs", config.DisposeEofGraceMs); err != nil {
		return err
	}
	if err := assertGrace("disposeGraceMs", config.DisposeGraceMs); err != nil {
		return err
	}
	runtime, ok := cordis.Get(ctx, subagent.Key)
	if !ok || runtime == nil {
		return newError("subagent-acp: the subagents service is unavailable")
	}
	service, ok := cordis.Get(ctx, subprocess.Key)
	if !ok || service == nil {
		return newError("subagent-acp: the subprocess service is unavailable")
	}
	dispose, err := runtime.RegisterProvider(&AcpProvider{
		name: config.ProviderName, ctx: ctx, service: service, config: config,
	})
	if err != nil {
		return err
	}
	if _, err := ctx.Effect(func() cordis.Effect { return cordis.Effect{dispose} }); err != nil {
		return err
	}
	return nil
}
