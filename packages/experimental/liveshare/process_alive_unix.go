// Process liveness for the owner state claim (host/owner-host-claim.ts
// `processAlive`, which asks whether a pid still runs).

//go:build !windows

package liveshare

import (
	"errors"
	"syscall"
)

// processAlive reports whether one pid still runs, including a process this
// user may not signal.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	if err == nil {
		return true
	}
	return errors.Is(err, syscall.EPERM)
}
