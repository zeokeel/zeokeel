// Port of DSH packages/shell/pwsh-sandbox/src/index.ts.
//
// Sandbox-consuming PowerShell executor — the pwsh twin of
// dsh-bash-sandbox. Positive runner-executable evidence identifies a broken
// confinement runner: foreground calls fail with `SANDBOX_UNAVAILABLE`,
// while background processes carry `runnerFailed`; other provider
// rejections retain stage-neutral local-executor semantics. The tool layer
// owns the escalation approval flow; this executor reports the sandbox facts
// the tool renders.

package pwshsandbox

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	bashsandbox "github.com/zeokeel/zeokeel/packages/shell/bash-sandbox"
	pwshlocal "github.com/zeokeel/zeokeel/packages/shell/pwsh-local"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Config is the local pwsh executor's knobs, verbatim; the sandbox policy
// lives on `ctx.sandboxPolicy` and the runner choice on `ctx.sandbox`.
type Config = pwshlocal.Config

// ConfigSchema is DSH `SandboxPwshExecutor.Config` (inherited verbatim from
// PwshLocalExecutor).
var ConfigSchema = pwshlocal.ConfigSchema

// SandboxPwshExecutor registers as `ctx.shell` in place of the local pwsh
// executor and requires a `ctx.sandbox` provider plus `ctx.sandboxPolicy`.
// Tool calls pass the calling session's resolved policy; direct calls fall
// back to deployment policy.
type SandboxPwshExecutor struct {
	*pwshlocal.PwshLocalExecutor
	core *bashsandbox.Sandboxed
}

var _ shell.ShellExecutor = (*SandboxPwshExecutor)(nil)

// NewSandboxPwshExecutor builds the executor (DSH constructor).
func NewSandboxPwshExecutor(ctx cordis.Context, config *Config) (*SandboxPwshExecutor, error) {
	local := pwshlocal.NewPwshLocalExecutor(ctx, config)
	core, err := bashsandbox.NewSandboxed(ctx, local, local.Engine, local.Argv, "pwsh-sandbox")
	if err != nil {
		return nil, err
	}
	return &SandboxPwshExecutor{PwshLocalExecutor: local, core: core}, nil
}

// SandboxMode is the configured default mode — the capability fact the tool
// layer reads.
func (e *SandboxPwshExecutor) SandboxMode() sandbox.SandboxMode { return e.core.SandboxMode() }

// Resolve stamps a complete per-call policy onto the spec.
func (e *SandboxPwshExecutor) Resolve(request shell.ShellExecRequest) (shell.ShellExecSpec, error) {
	return e.core.Resolve(request)
}

// Execute confines the exact pwsh argv and runs the provider's argv.
func (e *SandboxPwshExecutor) Execute(spec shell.ShellExecSpec) (shell.ShellExecution, error) {
	return e.core.Execute(spec)
}

// Plugin mounts SandboxPwshExecutor as `ctx.shell` (DSH default export).
type Plugin struct {
	// Executor is the mounted executor after Activate (Go-only test access).
	Executor *SandboxPwshExecutor
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "SandboxPwshExecutor" }

// Inject implements cordis.PluginInject.
func (*Plugin) Inject() []string {
	return []string{subprocess.ServiceName, sandbox.ServiceName, sandboxpolicy.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	executor, err := NewSandboxPwshExecutor(ctx, &config)
	if err != nil {
		return err
	}
	if _, err := ctx.Provide(shell.Key, shell.ShellExecutor(executor)); err != nil {
		return err
	}
	p.Executor = executor
	return nil
}
