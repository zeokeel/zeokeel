//go:build !unix

package subprocesslocal

// linuxDirectProcessAbsent: without POSIX signals there is no direct-process
// probe; only a non-positive pid is known absent.
func linuxDirectProcessAbsent(pid int) bool { return pid <= 0 }
