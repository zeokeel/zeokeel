//go:build unix && !linux

package subprocesslocal

import (
	"errors"
	"syscall"
)

// linuxDirectProcessAbsent reports process.kill(pid, 0) === ESRCH — DSH's
// signalLinuxDirectProcess probe is plain `process.kill`, so it answers the
// same on every POSIX platform (its spec runs on macOS too).
func linuxDirectProcessAbsent(pid int) bool {
	if pid <= 0 {
		return true
	}
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}
