//go:build !windows

package atomicwrite

import (
	"errors"
	"syscall"
)

// platformErrCode maps POSIX errnos to their Node codes.
func platformErrCode(err error) string {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return ""
	}
	switch errno {
	case syscall.EEXIST:
		return "EEXIST"
	case syscall.EPERM:
		return "EPERM"
	case syscall.EACCES:
		return "EACCES"
	case syscall.EBUSY:
		return "EBUSY"
	case syscall.ESRCH:
		return "ESRCH"
	case syscall.ENOENT:
		return "ENOENT"
	case syscall.ENOTDIR:
		return "ENOTDIR"
	}
	return ""
}

// probeProcess is `process.kill(pid, 0)`: nil when the process exists,
// otherwise the failure (ESRCH: no such process; EPERM: another user's).
func probeProcess(pid int) error {
	return syscall.Kill(pid, 0)
}
