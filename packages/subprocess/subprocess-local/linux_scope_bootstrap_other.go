//go:build !linux

// Non-Linux halves of the Linux scope path: the transient user-scope launcher
// exists only on Linux (DSH selects it from `process.platform === 'linux'`),
// so these are compile-time stubs that report the same unavailability the
// selector already assumes.

package subprocesslocal

import (
	"errors"
	"io"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// ScopeBootstrapSubcommand is the reserved argv[1] of the Linux scope bootstrap.
const ScopeBootstrapSubcommand = "__subprocess-scope-bootstrap"

// bootstrapInvocation reports that this platform has no scope bootstrap.
func bootstrapInvocation(LinuxScopeInternals) ([]string, bool) { return nil, false }

// bootstrapInvocationAvailable reports an unusable invocation.
func bootstrapInvocationAvailable([]string) bool { return false }

// launchLinuxScope reports that the transient user scope exists only on Linux.
func launchLinuxScope(
	subprocess.SpawnSpec,
	map[string]string,
	LiteralArgvOptions,
	LinuxScopeInternals,
) (ManagedProcessLaunch, error) {
	return ManagedProcessLaunch{}, errors.New("subprocess-local: the Linux user-systemd scope exists only on Linux")
}

// prepareLinuxTerminalScope reports that the transient user scope exists only on Linux.
func prepareLinuxTerminalScope(
	subprocess.TerminalSpawnSpec,
	map[string]string,
	LiteralArgvOptions,
	LinuxScopeInternals,
) (*LinuxTerminalScopeLaunch, error) {
	return nil, errors.New("subprocess-local: the Linux user-systemd scope exists only on Linux")
}

// ScopeBootstrapMain is never reached off Linux; it fails loudly instead of
// pretending to start a target.
func ScopeBootstrapMain(_ []string, stderr io.Writer) int {
	_, _ = io.WriteString(stderr, "subprocess runner: the Linux scope bootstrap is unavailable on this platform\n")
	return 127
}
