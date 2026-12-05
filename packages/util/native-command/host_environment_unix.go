//go:build unix

// Platform half of host_environment.go: Node `os.release()` on POSIX.

package nativecommand

import "golang.org/x/sys/unix"

// osRelease is `uname -r`.
func osRelease() string {
	var name unix.Utsname
	if unix.Uname(&name) != nil {
		return ""
	}
	return unix.ByteSliceToString(name.Release[:])
}
