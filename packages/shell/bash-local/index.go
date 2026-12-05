// Port of DSH packages/shell/bash-local/src/index.ts (config, resolve,
// execute; the execution mechanics live in execution.go).

package bashlocal

import (
	"fmt"
	"math"
	"os"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ENV_OVERRIDES are the model-friendly environment overrides: disable colors,
// pagers, and interactive terminal features that would garble tool output.
// Merged first into the spawn's explicit env, so a trusted caller's own entry
// still wins.
var ENV_OVERRIDES = map[string]string{
	"NO_COLOR":  "1",
	"TERM":      "dumb",
	"PAGER":     "cat",
	"GIT_PAGER": "cat",
}

// DEFAULT_GRACE_MS is the default SIGTERM→SIGKILL grace period.
const DEFAULT_GRACE_MS = 3_000

// DEFAULT_MAX_SPILL_BYTES is the default per-stream spill cap.
const DEFAULT_MAX_SPILL_BYTES = 64 * 1024 * 1024

// ConfigSchema is DSH `LocalBashExecutor.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("cwd", schemastery.String().Volatile()),
	schemastery.Field("timeoutMs", schemastery.Number().Default(120_000).Volatile()),
	schemastery.Field("maxTimeoutMs", schemastery.Number().Default(600_000).Volatile()),
	schemastery.Field("maxOutputBytes", schemastery.Number().Default(64_000).Volatile()),
	schemastery.Field("maxSpillBytes", schemastery.Number().Default(DEFAULT_MAX_SPILL_BYTES).Volatile()),
	schemastery.Field("graceMs", schemastery.Number().Default(DEFAULT_GRACE_MS).Volatile()),
)

// Config is the validated plugin configuration with live command budgets.
type Config struct {
	Cwd            *cosmokit.Volatile `json:"cwd"`
	TimeoutMs      *cosmokit.Volatile `json:"timeoutMs"`
	MaxTimeoutMs   *cosmokit.Volatile `json:"maxTimeoutMs"`
	MaxOutputBytes *cosmokit.Volatile `json:"maxOutputBytes"`
	MaxSpillBytes  *cosmokit.Volatile `json:"maxSpillBytes"`
	GraceMs        *cosmokit.Volatile `json:"graceMs"`
}

// Number reads a numeric volatile (NaN when absent or not a number).
func Number(v *cosmokit.Volatile) float64 {
	if v == nil {
		return math.NaN()
	}
	switch n := v.Get().(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	}
	return math.NaN()
}

// OptionalString reads an optional string volatile.
func OptionalString(v *cosmokit.Volatile) (string, bool) {
	if v == nil {
		return "", false
	}
	s, ok := v.Get().(string)
	return s, ok
}

func assertPositiveFinite(prefix, name string, value float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
		return fmt.Errorf("%s: %s must be a positive finite number", prefix, name)
	}
	return nil
}

// AssertServiceableConfig rejects a resolved section the executor could not
// run with; prefix names the executor (`bash-local`, `pwsh-local`).
func AssertServiceableConfig(prefix string, config *Config) error {
	for _, f := range []struct {
		name string
		v    *cosmokit.Volatile
	}{
		{"timeoutMs", config.TimeoutMs},
		{"maxTimeoutMs", config.MaxTimeoutMs},
		{"maxOutputBytes", config.MaxOutputBytes},
		{"maxSpillBytes", config.MaxSpillBytes},
		{"graceMs", config.GraceMs},
	} {
		if err := assertPositiveFinite(prefix, f.name, Number(f.v)); err != nil {
			return err
		}
	}
	if Number(config.GraceMs) > timeout.MaxTimerDelayMs {
		return fmt.Errorf("%s: graceMs must be no greater than %d", prefix, int64(timeout.MaxTimerDelayMs))
	}
	return nil
}

// AssertServiceableBashConfig is DSH `assertServiceableBashConfig`.
func AssertServiceableBashConfig(config *Config) error {
	return AssertServiceableConfig("bash-local", config)
}

// LocalBashExecutor is the local bash executor over `ctx.subprocess`.
type LocalBashExecutor struct {
	ctx    cordis.Context
	Config *Config
	*Engine
	prefix string
}

var _ shell.ShellExecutor = (*LocalBashExecutor)(nil)

// NewLocalBashExecutor builds the executor (DSH constructor).
func NewLocalBashExecutor(ctx cordis.Context, config *Config) *LocalBashExecutor {
	return NewExecutor(ctx, config, "bash-local", ENV_OVERRIDES)
}

// NewExecutor builds an executor sharing the bash-local mechanics under a
// different diagnostic prefix and override set (used by pwsh-local).
func NewExecutor(ctx cordis.Context, config *Config, prefix string, overrides map[string]string) *LocalBashExecutor {
	e := &LocalBashExecutor{ctx: ctx, Config: config, prefix: prefix}
	e.Engine = &Engine{
		Prefix: prefix,
		Subprocess: func() (subprocess.Runtime, bool) {
			return cordis.Get(ctx, subprocess.Key)
		},
		Budgets: func() Budgets {
			return Budgets{
				MaxOutputBytes: Number(config.MaxOutputBytes),
				MaxSpillBytes:  Number(config.MaxSpillBytes),
				GraceMs:        Number(config.GraceMs),
			}
		},
		EnvOverrides: overrides,
	}
	return e
}

// SandboxMode implements shell.ShellExecutor: this executor never sandboxes.
func (*LocalBashExecutor) SandboxMode() sandbox.SandboxMode { return "" }

// Resolve fills workdir from config.cwd (else the process cwd) and timeoutMs
// from config.timeoutMs capped at config.maxTimeoutMs.
func (e *LocalBashExecutor) Resolve(request shell.ShellExecRequest) (shell.ShellExecSpec, error) {
	if err := AssertServiceableConfig(e.prefix, e.Config); err != nil {
		return shell.ShellExecSpec{}, err
	}
	timeoutMs, err := timeout.ClampTimeout(request.TimeoutMs, Number(e.Config.TimeoutMs), Number(e.Config.MaxTimeoutMs), e.prefix+": request.timeoutMs")
	if err != nil {
		return shell.ShellExecSpec{}, err
	}
	stdoutMaxBytes := Number(e.Config.MaxOutputBytes)
	if request.StdoutMaxBytes != nil {
		stdoutMaxBytes = *request.StdoutMaxBytes
	}
	if err := assertPositiveFinite(e.prefix, "request.stdoutMaxBytes", stdoutMaxBytes); err != nil {
		return shell.ShellExecSpec{}, err
	}
	workdir := ""
	switch {
	case request.Workdir != nil:
		workdir = *request.Workdir
	default:
		if cwd, ok := OptionalString(e.Config.Cwd); ok {
			workdir = cwd
		} else if workdir, err = os.Getwd(); err != nil {
			return shell.ShellExecSpec{}, err
		}
	}
	onExpiry := request.OnExpiry
	if onExpiry == "" {
		onExpiry = shell.ExpiryKill
	}
	return shell.ShellExecSpec{
		Command:        request.Command,
		Workdir:        workdir,
		TimeoutMs:      timeoutMs,
		OnExpiry:       onExpiry,
		StdoutMaxBytes: stdoutMaxBytes,
		Signal:         request.Signal,
		Stdin:          request.Stdin,
		Env:            request.Env,
		DshEnv:         request.DshEnv,
		SandboxPolicy:  request.SandboxPolicy,
	}, nil
}

// Execute implements shell.ShellExecutor: `bash -c <command>`.
func (e *LocalBashExecutor) Execute(spec shell.ShellExecSpec) (shell.ShellExecution, error) {
	proc, err := e.ExecuteArgv(spec, []string{"bash", "-c", spec.Command}, nil, nil)
	if err != nil {
		return nil, err
	}
	return proc, nil
}

// Plugin mounts LocalBashExecutor as `ctx.shell` (DSH default export).
type Plugin struct {
	// Executor is the mounted executor after Activate (Go-only test access).
	Executor *LocalBashExecutor
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "LocalBashExecutor" }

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
	executor := NewLocalBashExecutor(ctx, &config)
	if _, err := ctx.Provide(shell.Key, shell.ShellExecutor(executor)); err != nil {
		return err
	}
	p.Executor = executor
	return nil
}
