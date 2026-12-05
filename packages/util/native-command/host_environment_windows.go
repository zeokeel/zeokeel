//go:build windows

// Platform half of host_environment.go: Node `os.release()` on Windows.

package nativecommand

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// osRelease is `major.minor.build`, as Node reports it.
func osRelease() string {
	version := windows.RtlGetVersion()
	return fmt.Sprintf("%d.%d.%d", version.MajorVersion, version.MinorVersion, version.BuildNumber)
}
