// Port of DSH packages/util/native-command/src/host-environment.ts.
//
// Host facts used to distinguish Windows interoperation from an ordinary Linux
// desktop.

package nativecommand

import (
	"os"
	"runtime"
	"strings"
)

// Node `process.platform` names used by injected facts.
const (
	PlatformDarwin = "darwin"
	PlatformWin32  = "win32"
	PlatformLinux  = "linux"
)

// CurrentPlatform is Node's `process.platform` for this Go build.
func CurrentPlatform() string {
	switch runtime.GOOS {
	case "windows":
		return PlatformWin32
	case "solaris", "illumos":
		return "sunos"
	}
	return runtime.GOOS
}

// HostEnvironmentFacts are injectable process and kernel facts; detection
// does not establish desktop availability. Zero fields use the current host:
// an empty Platform is CurrentPlatform(), a nil Env is the process
// environment, an empty OSRelease is the kernel release (Node `os.release()`).
type HostEnvironmentFacts struct {
	Platform  string
	Env       map[string]string
	OSRelease string
}

// processEnv snapshots the process environment as DSH reads `process.env`.
func processEnv() map[string]string {
	env := map[string]string{}
	for _, entry := range os.Environ() {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || name == "" {
			continue
		}
		env[name] = value
	}
	return env
}

func envOr(env map[string]string) map[string]string {
	if env == nil {
		return processEnv()
	}
	return env
}

func platformOr(platform string) string {
	if platform == "" {
		return CurrentPlatform()
	}
	return platform
}

// IsWsl identifies a Linux process running under Windows Subsystem for Linux:
// WSL markers are present on a Linux host, even when interoperation is
// disabled.
func IsWsl(facts HostEnvironmentFacts) bool {
	if platformOr(facts.Platform) != PlatformLinux {
		return false
	}
	env := envOr(facts.Env)
	if env["WSL_DISTRO_NAME"] != "" || env["WSL_INTEROP"] != "" {
		return true
	}
	release := facts.OSRelease
	if release == "" {
		release = osRelease()
	}
	return strings.Contains(strings.ToLower(release), "microsoft")
}
