// Port of DSH packages/util/native-command/tests/host-environment.spec.ts.

package nativecommand

import (
	"fmt"
	"testing"
)

func TestIsWslClassifiesHosts(t *testing.T) {
	for _, c := range []struct {
		platform string
		env      map[string]string
		release  string
		want     bool
	}{
		{"win32", map[string]string{"WSL_DISTRO_NAME": "Ubuntu"}, "microsoft", false},
		{"darwin", map[string]string{"WSL_INTEROP": "/run/WSL/1_interop"}, "Darwin", false},
		{"linux", map[string]string{"WSL_DISTRO_NAME": "Ubuntu"}, "generic", true},
		{"linux", map[string]string{"WSL_INTEROP": "/run/WSL/1_interop"}, "generic", true},
		{"linux", map[string]string{}, "5.15.153.1-microsoft-standard-WSL2", true},
		{"linux", map[string]string{}, "4.4.0-19041-Microsoft", true},
		{"linux", map[string]string{"WSL_DISTRO_NAME": "", "WSL_INTEROP": ""}, "6.8.0-generic", false},
	} {
		t.Run(fmt.Sprintf("%s %v %s", c.platform, c.env, c.release), func(t *testing.T) {
			eq(t, IsWsl(HostEnvironmentFacts{Platform: c.platform, Env: c.env, OSRelease: c.release}), c.want)
		})
	}
}

func TestIsWslUsesCurrentPlatformWhenOnlyMarkersAreSupplied(t *testing.T) {
	eq(t, IsWsl(HostEnvironmentFacts{Env: map[string]string{"WSL_DISTRO_NAME": "Ubuntu"}, OSRelease: "generic"}),
		CurrentPlatform() == PlatformLinux)
}
