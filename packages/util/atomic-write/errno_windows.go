//go:build windows

package atomicwrite

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"
)

// platformErrCode maps Windows error codes to the Node codes libuv's
// uv_translate_sys_error produces for them.
func platformErrCode(err error) string {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return ""
	}
	switch errno {
	case windows.ERROR_FILE_EXISTS, windows.ERROR_ALREADY_EXISTS:
		return "EEXIST"
	case windows.ERROR_ACCESS_DENIED, windows.ERROR_PRIVILEGE_NOT_HELD:
		return "EPERM"
	case windows.ERROR_NOACCESS, windows.ERROR_CANT_ACCESS_FILE:
		return "EACCES"
	case windows.ERROR_SHARING_VIOLATION, windows.ERROR_LOCK_VIOLATION:
		return "EBUSY"
	case windows.ERROR_FILE_NOT_FOUND, windows.ERROR_PATH_NOT_FOUND:
		return "ENOENT"
	case windows.ERROR_DIRECTORY:
		return "ENOTDIR"
	case windows.ERROR_INVALID_PARAMETER:
		return "EINVAL"
	}
	return ""
}

// errESRCH is the code libuv reports for an absent process.
var errESRCH = &codeError{code: "ESRCH", message: "ESRCH: no such process"}

// probeProcess is libuv's uv_kill(pid, 0): OpenProcess failing with
// ERROR_INVALID_PARAMETER, or an exit code other than STILL_ACTIVE, is ESRCH.
func probeProcess(pid int) error {
	const access = windows.PROCESS_TERMINATE | windows.PROCESS_QUERY_INFORMATION | windows.SYNCHRONIZE
	handle, err := windows.OpenProcess(access, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return errESRCH
		}
		return err
	}
	defer windows.CloseHandle(handle)
	var status uint32
	if err := windows.GetExitCodeProcess(handle, &status); err != nil {
		return err
	}
	if status != 259 { // STILL_ACTIVE
		return errESRCH
	}
	return nil
}
