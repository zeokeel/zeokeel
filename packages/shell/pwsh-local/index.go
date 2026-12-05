// Port of DSH packages/shell/pwsh-local/src/index.ts.

package pwshlocal

import (
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	bashlocal "github.com/zeokeel/zeokeel/packages/shell/bash-local"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ENV_OVERRIDES are the model-friendly overrides (bash-local's set without
// TERM, which PowerShell does not consult).
var ENV_OVERRIDES = map[string]string{
	"NO_COLOR":  "1",
	"PAGER":     "cat",
	"GIT_PAGER": "cat",
}

// ENCODING_PREAMBLE forces UTF-8 console output for every command.
const ENCODING_PREAMBLE = "[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false); $OutputEncoding = [System.Text.UTF8Encoding]::new($false); "

// ConfigSchema is DSH `PwshLocalExecutor.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("cwd", schemastery.String().Volatile()),
	schemastery.Field("timeoutMs", schemastery.Number().Default(120_000).Volatile()),
	schemastery.Field("maxTimeoutMs", schemastery.Number().Default(600_000).Volatile()),
	schemastery.Field("maxOutputBytes", schemastery.Number().Default(64_000).Volatile()),
	schemastery.Field("maxSpillBytes", schemastery.Number().Default(bashlocal.DEFAULT_MAX_SPILL_BYTES).Volatile()),
	schemastery.Field("graceMs", schemastery.Number().Default(bashlocal.DEFAULT_GRACE_MS).Volatile()),
	schemastery.Field("pwshPath", schemastery.String().Volatile()),
)

// Config is the validated plugin configuration.
type Config struct {
	Cwd            *cosmokit.Volatile `json:"cwd"`
	TimeoutMs      *cosmokit.Volatile `json:"timeoutMs"`
	MaxTimeoutMs   *cosmokit.Volatile `json:"maxTimeoutMs"`
	MaxOutputBytes *cosmokit.Volatile `json:"maxOutputBytes"`
	MaxSpillBytes  *cosmokit.Volatile `json:"maxSpillBytes"`
	GraceMs        *cosmokit.Volatile `json:"graceMs"`
	PwshPath       *cosmokit.Volatile `json:"pwshPath"`
}

func (c *Config) budgets() *bashlocal.Config {
	return &bashlocal.Config{Cwd: c.Cwd, TimeoutMs: c.TimeoutMs, MaxTimeoutMs: c.MaxTimeoutMs, MaxOutputBytes: c.MaxOutputBytes, MaxSpillBytes: c.MaxSpillBytes, GraceMs: c.GraceMs}
}

// AssertServiceablePwshConfig is DSH `assertServiceablePwshConfig`.
func AssertServiceablePwshConfig(config *Config) error {
	return bashlocal.AssertServiceableConfig("pwsh-local", config.budgets())
}

// PwshLocalExecutor is the local PowerShell executor over `ctx.subprocess`.
type PwshLocalExecutor struct {
	*bashlocal.LocalBashExecutor
	Config *Config

	mu       sync.Mutex
	declared string
	resolved string
}

var _ shell.ShellExecutor = (*PwshLocalExecutor)(nil)

// NewPwshLocalExecutor builds the executor (DSH constructor).
func NewPwshLocalExecutor(ctx cordis.Context, config *Config) *PwshLocalExecutor {
	e := &PwshLocalExecutor{
		LocalBashExecutor: bashlocal.NewExecutor(ctx, config.budgets(), "pwsh-local", ENV_OVERRIDES),
		Config:            config,
	}
	e.declared, _ = bashlocal.OptionalString(config.PwshPath)
	e.resolved = ResolvePwshPath(e.declared, nil, "")
	return e
}

// PwshPath is the resolved executable, re-resolved when the live config
// declares a different path.
func (e *PwshLocalExecutor) PwshPath() string {
	declared, _ := bashlocal.OptionalString(e.Config.PwshPath)
	e.mu.Lock()
	defer e.mu.Unlock()
	if declared != e.declared {
		e.resolved = ResolvePwshPath(declared, nil, "")
		e.declared = declared
	}
	return e.resolved
}

// Argv is the spawn argv: the whole command as ONE element under the UTF-8
// encoding preamble.
func (e *PwshLocalExecutor) Argv(spec shell.ShellExecSpec) []string {
	return []string{e.PwshPath(), "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", ENCODING_PREAMBLE + spec.Command}
}

// Execute implements shell.ShellExecutor.
func (e *PwshLocalExecutor) Execute(spec shell.ShellExecSpec) (shell.ShellExecution, error) {
	proc, err := e.ExecuteArgv(spec, e.Argv(spec), nil, nil)
	if err != nil {
		return nil, err
	}
	return proc, nil
}

// Plugin mounts PwshLocalExecutor as `ctx.shell` (DSH default export).
type Plugin struct {
	// Executor is the mounted executor after Activate (Go-only test access).
	Executor *PwshLocalExecutor
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "PwshLocalExecutor" }

// Inject implements cordis.PluginInject.
func (*Plugin) Inject() []string { return []string{subprocess.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	executor := NewPwshLocalExecutor(ctx, &config)
	if _, err := ctx.Provide(shell.Key, shell.ShellExecutor(executor)); err != nil {
		return err
	}
	p.Executor = executor
	return nil
}
