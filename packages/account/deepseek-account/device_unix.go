//go:build !windows

// Node `os.platform()`, `os.arch()` and `os.release()` for the device
// identity DSH sends (index.ts `deviceOsVersion`, `device_model`).

package deepseekaccount

import (
	"runtime"

	"golang.org/x/sys/unix"
)

func osRelease() string {
	var uts unix.Utsname
	if err := unix.Uname(&uts); err != nil {
		return ""
	}
	return unix.ByteSliceToString(uts.Release[:])
}

// nodePlatform is Node's `os.platform()`.
func nodePlatform() string { return runtime.GOOS }
