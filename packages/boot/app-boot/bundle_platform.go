// Port of DSH packages/boot/app-boot/src/bundle-platform.ts.
//
// Host operating-system admission for optional bundle layers.

package appboot

import (
	"errors"
	"os"
	"slices"
	"strings"
)

var nodePlatforms = []string{
	"aix", "android", "darwin", "freebsd", "haiku", "linux", "openbsd", "sunos", "win32", "cygwin", "netbsd",
}

// UnsupportedBundlePlatformError is a valid bundle declaration that excludes
// the operating system running the Host.
type UnsupportedBundlePlatformError struct {
	// Platforms are the Node platform names or `wsl` supported by the bundle.
	Platforms []string
	// Platform is the operating system of the Host.
	Platform string
}

func (e *UnsupportedBundlePlatformError) Error() string {
	return "Bundle supports Host platforms " + strings.Join(e.Platforms, ", ") + "; the DSH Host is running " + e.Platform
}

// HostEnvironmentFacts are the environment and kernel facts used to admit
// `wsl` on a Linux Host (DSH @deepseek-ai/dsh-native-command isWsl).
type HostEnvironmentFacts struct {
	// LookupEnv reads the environment; nil uses os.LookupEnv.
	LookupEnv func(string) (string, bool)
	// KernelRelease is the Linux kernel release text; empty reads /proc.
	KernelRelease *string
}

// isWsl reports whether a Linux Host runs under Windows Subsystem for Linux.
func isWsl(platform string, facts HostEnvironmentFacts) bool {
	if platform != "linux" {
		return false
	}
	lookup := facts.LookupEnv
	if lookup == nil {
		lookup = os.LookupEnv
	}
	if v, ok := lookup("WSL_DISTRO_NAME"); ok && v != "" {
		return true
	}
	if v, ok := lookup("WSL_INTEROP"); ok && v != "" {
		return true
	}
	release := ""
	if facts.KernelRelease != nil {
		release = *facts.KernelRelease
	} else if data, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		release = string(data)
	}
	return strings.Contains(strings.ToLower(release), "microsoft")
}

// AssertBundlePlatform validates the optional `dsh.bundle.platforms` field and
// rejects an unsupported Host before a bundle is selected or composed;
// omission (nil) allows every platform. platform uses Node's spelling.
func AssertBundlePlatform(platforms any, platform string, facts HostEnvironmentFacts) error {
	if platforms == nil {
		return nil
	}
	list, ok := platforms.([]any)
	valid := ok && len(list) > 0
	names := make([]string, 0, len(list))
	for _, value := range list {
		s, isString := value.(string)
		if !isString || (s != "wsl" && !slices.Contains(nodePlatforms, s)) {
			valid = false
			break
		}
		names = append(names, s)
	}
	if !valid {
		return errors.New("dsh.bundle.platforms must be a nonempty list of Node platform names or wsl")
	}
	if !slices.Contains(names, platform) && !(slices.Contains(names, "wsl") && isWsl(platform, facts)) {
		return &UnsupportedBundlePlatformError{Platforms: names, Platform: platform}
	}
	return nil
}
