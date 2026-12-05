// Port of DSH packages/sdk/client/src/launch.ts.
//
// Resolve the public SDK launch configuration to one runtime subprocess.

package sdkclient

import (
	"os"
	"path/filepath"
	"strconv"
)

// DefaultInitializeTimeoutMs is the default bound for a profile to answer the
// SDK initialize handshake.
const DefaultInitializeTimeoutMs = 10_000

// RuntimeProcessOptions is the internal generic process launch used by the
// transport and fake-runtime tests.
type RuntimeProcessOptions struct {
	// Command is the executable to spawn.
	Command string
	// Args are its arguments.
	Args []string
	// Cwd is the working directory for the process ("" = this process's).
	Cwd string
	// Environment materializes the complete child environment at Start.
	Environment func() []string
	// Description names the runtime in diagnostics.
	Description string
	// InitializeTimeoutMs bounds the handshake.
	InitializeTimeoutMs int
	// RequestTimeoutMs bounds each request (0 = unbounded).
	RequestTimeoutMs int
	// ShutdownTimeoutMs bounds the shutdown exchange (0 = default).
	ShutdownTimeoutMs int
	// DisposeEOFGraceMs is the stdin-EOF quiesce grace (0 = default).
	DisposeEOFGraceMs int
	// DisposeGraceMs is the termination confirmation window (0 = default).
	DisposeGraceMs int
}

// RuntimeHomeEnv is the home environment this build exports to the child. DSH
// exports DSH_HOME; ZeoKeel reads only ZEOKEEL_HOME (HANDOFF D15).
const RuntimeHomeEnv = "ZEOKEEL_HOME"

// ResolveDshLaunch resolves caller-relative filesystem inputs and constructs
// canonical runtime argv.
//
// DSH resolves the dsh executable and its Node launch through package manifests
// and `import.meta.resolve`. Go binaries have no module resolver, so this port
// spawns this build's own executable (or Options.DshBin) with the same
// `--profile <name> --patch <path>` grammar; see PARITY deviation 2.
func ResolveDshLaunch(options Options, callerCwd string) RuntimeProcessOptions {
	profile := options.Profile
	if profile == "" {
		profile = "sdk"
	}
	command := options.DshBin
	if command == "" {
		if executable, err := os.Executable(); err == nil {
			command = executable
		}
	} else {
		command = resolveAgainst(callerCwd, command)
	}
	args := make([]string, 0, 2+2*len(options.Patches))
	args = append(args, "--profile", profile)
	for _, patch := range options.Patches {
		args = append(args, "--patch", resolveAgainst(callerCwd, patch))
	}
	dshHome := ""
	if options.DshHome != "" {
		dshHome = resolveAgainst(callerCwd, options.DshHome)
	}
	cwd := ""
	if options.ProcessCwd != "" {
		cwd = resolveAgainst(callerCwd, options.ProcessCwd)
	}
	baseEnv := options.Env
	initialize := options.InitializeTimeoutMs
	if initialize == 0 {
		initialize = DefaultInitializeTimeoutMs
	}
	return RuntimeProcessOptions{
		Command: command,
		Args:    args,
		Cwd:     cwd,
		Environment: func() []string {
			environment := baseEnv
			if environment == nil {
				environment = os.Environ()
			}
			merged := append([]string{}, environment...)
			if dshHome != "" {
				merged = append(merged, RuntimeHomeEnv+"="+dshHome)
			}
			return merged
		},
		Description:         `dsh profile ` + strconv.Quote(profile),
		InitializeTimeoutMs: initialize,
		RequestTimeoutMs:    options.RequestTimeoutMs,
		ShutdownTimeoutMs:   options.ShutdownTimeoutMs,
		DisposeEOFGraceMs:   options.DisposeEOFGraceMs,
		DisposeGraceMs:      options.DisposeGraceMs,
	}
}

// resolveAgainst resolves path against base unless it is absolute.
func resolveAgainst(base, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(base, path)
}
