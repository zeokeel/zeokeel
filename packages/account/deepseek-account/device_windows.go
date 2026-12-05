//go:build windows

// Node `os.platform()`, `os.arch()` and `os.release()` for the device
// identity DSH sends (index.ts `deviceOsVersion`, `device_model`).

package deepseekaccount

import (
	"fmt"

	"golang.org/x/sys/windows"
)

func osRelease() string {
	version := windows.RtlGetVersion()
	return fmt.Sprintf("%d.%d.%d", version.MajorVersion, version.MinorVersion, version.BuildNumber)
}

// nodePlatform is Node's `os.platform()`.
func nodePlatform() string { return "win32" }
