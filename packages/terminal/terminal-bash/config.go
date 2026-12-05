// Port of DSH packages/terminal/terminal-bash/src/config.ts.
//
// Validated configuration for the local PTY backend.

package terminalbash

import (
	"errors"
	"fmt"
	"math"

	pwshlocal "github.com/zeokeel/zeokeel/packages/shell/pwsh-local"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ShellDialect is one supported interactive shell dialect: `bash` or `pwsh`.
type ShellDialect = string

// Dialects.
const (
	DialectBash ShellDialect = "bash"
	DialectPwsh ShellDialect = "pwsh"
)

// Config is the public plugin configuration (DSH `Config`); numeric fields
// are float64 so validation sees exactly the configured JSON numbers.
type Config struct {
	// BackendType is the backend registry type (default `shell`).
	BackendType string `json:"backendType"`
	// ShellDialect selects the argv/env/startup defaults (default `bash`).
	ShellDialect ShellDialect `json:"shellDialect"`
	// ShellPath is the interactive shell executable ("" = dialect default).
	ShellPath string `json:"shellPath"`
	// ShellArgs are the shell arguments (empty = dialect default).
	ShellArgs []string `json:"shellArgs"`
	// Rows and Cols are the terminal dimensions.
	Rows float64 `json:"rows"`
	Cols float64 `json:"cols"`
	// ScrollbackLines is the maximum retained logical lines.
	ScrollbackLines float64 `json:"scrollbackLines"`
	// ScrollbackMaxBytes is the maximum retained UTF-8 bytes.
	ScrollbackMaxBytes float64 `json:"scrollbackMaxBytes"`
	// MaxReadBytes is the maximum bytes returned by one read or settled viewport.
	MaxReadBytes float64 `json:"maxReadBytes"`
	// PollIntervalMs is the readiness polling interval.
	PollIntervalMs float64 `json:"pollIntervalMs"`
	// ExactProbeAfterMs is the delay before Linux exact syscall probes.
	ExactProbeAfterMs float64 `json:"exactProbeAfterMs"`
	// IdleSilenceMs is the silence duration that yields `inferred_idle`.
	IdleSilenceMs float64 `json:"idleSilenceMs"`
	// HandoffGraceMs is the extra wait beyond IdleSilenceMs, once a prompt
	// marker was seen, for the shell to regain the foreground.
	HandoffGraceMs float64 `json:"handoffGraceMs"`
	// PromptTailGraceMs is the extra wait, once a marker was seen but its
	// printable tail has not arrived, before `inferred_idle` settles.
	PromptTailGraceMs float64 `json:"promptTailGraceMs"`
	// TimeoutMs bounds one send and the complete pwsh startup sequence.
	TimeoutMs float64 `json:"timeoutMs"`
	// DisposeGraceMs is the grace before teardown escalates to SIGKILL.
	DisposeGraceMs float64 `json:"disposeGraceMs"`
}

// ResolvedConfig is Config after Schemastery defaults and dialect resolution.
type ResolvedConfig = Config

// DEFAULT_BASH_SHELL is the bash dialect default executable.
const DEFAULT_BASH_SHELL = "/bin/bash"

// DEFAULT_BASH_ARGS are the bash dialect default arguments (interactive,
// profile-free).
var DEFAULT_BASH_ARGS = []string{"--noprofile", "--norc", "-i"}

// DEFAULT_PWSH_ARGS are the pwsh dialect default arguments.
var DEFAULT_PWSH_ARGS = []string{"-NoLogo", "-NoProfile"}

// ResolveConfig resolves the effective per-dialect shell specification: an
// unset or empty ShellPath/ShellArgs selects the dialect's defaults, while a
// non-empty explicit value always wins.
func ResolveConfig(config Config) ResolvedConfig {
	resolved := config
	if resolved.ShellDialect == "" {
		resolved.ShellDialect = DialectBash
	}
	if resolved.ShellPath == "" {
		if resolved.ShellDialect == DialectPwsh {
			resolved.ShellPath = pwshlocal.ResolvePwshPath("", nil, "")
		} else {
			resolved.ShellPath = DEFAULT_BASH_SHELL
		}
	}
	if len(resolved.ShellArgs) == 0 {
		if resolved.ShellDialect == DialectPwsh {
			resolved.ShellArgs = append([]string{}, DEFAULT_PWSH_ARGS...)
		} else {
			resolved.ShellArgs = append([]string{}, DEFAULT_BASH_ARGS...)
		}
	}
	return resolved
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("backendType", schemastery.String().Default("shell")),
	schemastery.Field("shellDialect", schemastery.Union(schemastery.Const("bash"), schemastery.Const("pwsh")).Default("bash")),
	schemastery.Field("shellPath", schemastery.String().Required(false)),
	schemastery.Field("shellArgs", schemastery.Array(schemastery.String()).Required(false)),
	schemastery.Field("rows", schemastery.Number().Default(40)),
	schemastery.Field("cols", schemastery.Number().Default(160)),
	schemastery.Field("scrollbackLines", schemastery.Number().Default(10_000)),
	schemastery.Field("scrollbackMaxBytes", schemastery.Number().Default(4*1024*1024)),
	schemastery.Field("maxReadBytes", schemastery.Number().Default(256*1024)),
	schemastery.Field("pollIntervalMs", schemastery.Number().Default(50)),
	schemastery.Field("exactProbeAfterMs", schemastery.Number().Default(150)),
	schemastery.Field("idleSilenceMs", schemastery.Number().Default(3_000)),
	schemastery.Field("handoffGraceMs", schemastery.Number().Default(500)),
	schemastery.Field("promptTailGraceMs", schemastery.Number().Default(0)),
	schemastery.Field("timeoutMs", schemastery.Number().Default(30_000)),
	schemastery.Field("disposeGraceMs", schemastery.Number().Default(3_000)),
)

const maxSafeInteger = 1<<53 - 1

func isSafeInteger(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value == math.Trunc(value) && math.Abs(value) <= maxSafeInteger
}

// ValidateConfig asserts every effective numeric config field is a positive
// safe integer — except PromptTailGraceMs, whose zero is the documented "no
// extension" value — and that bounds compose.
func ValidateConfig(config ResolvedConfig) error {
	if config.BackendType == "" {
		return errors.New("terminal-bash: backendType must be non-empty")
	}
	if config.ShellPath == "" {
		return errors.New("terminal-bash: shellPath must be non-empty")
	}
	// DSH iterates Object.entries in declaration order.
	for _, field := range []struct {
		name  string
		value float64
	}{
		{"rows", config.Rows}, {"cols", config.Cols}, {"scrollbackLines", config.ScrollbackLines},
		{"scrollbackMaxBytes", config.ScrollbackMaxBytes}, {"maxReadBytes", config.MaxReadBytes},
		{"pollIntervalMs", config.PollIntervalMs}, {"exactProbeAfterMs", config.ExactProbeAfterMs},
		{"idleSilenceMs", config.IdleSilenceMs}, {"handoffGraceMs", config.HandoffGraceMs},
		{"timeoutMs", config.TimeoutMs}, {"disposeGraceMs", config.DisposeGraceMs},
	} {
		if !isSafeInteger(field.value) || field.value <= 0 {
			return fmt.Errorf("terminal-bash: %s must be a positive safe integer", field.name)
		}
	}
	if !isSafeInteger(config.PromptTailGraceMs) || config.PromptTailGraceMs < 0 {
		return errors.New("terminal-bash: promptTailGraceMs must be a non-negative safe integer")
	}
	if config.MaxReadBytes > config.ScrollbackMaxBytes {
		return errors.New("terminal-bash: maxReadBytes must not exceed scrollbackMaxBytes")
	}
	if config.HandoffGraceMs < config.PollIntervalMs {
		return errors.New("terminal-bash: handoffGraceMs must be at least pollIntervalMs so one readiness poll runs inside the grace window")
	}
	if config.PromptTailGraceMs != 0 && config.PromptTailGraceMs < config.PollIntervalMs {
		return errors.New("terminal-bash: promptTailGraceMs must be zero or at least pollIntervalMs so a nonzero tolerance contains one readiness poll")
	}
	return nil
}
