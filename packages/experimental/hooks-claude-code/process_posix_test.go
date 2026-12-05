//go:build !windows

package hooksclaudecode

import "syscall"

// processAlive reports whether pid names a live process (POSIX
// `kill(pid, 0)`): DSH's `process.kill(pid, 0)` liveness probe, which throws
// ESRCH once the process is gone.
func processAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}
