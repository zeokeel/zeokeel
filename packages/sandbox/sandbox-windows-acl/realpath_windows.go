//go:build windows

package sandboxwindowsacl

import (
	"strings"

	"golang.org/x/sys/windows"
)

// realpathNative is Node's realpathSync.native on Windows (libuv
// uv_fs_realpath): open the path, GetFinalPathNameByHandleW, and strip the
// `\\?\` / `\\?\UNC\` prefixes.
func realpathNative(path string) (string, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	handle, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", &pathError{op: "realpath", path: path, err: err}
	}
	defer windows.CloseHandle(handle)
	buffer := make([]uint16, windows.MAX_LONG_PATH)
	for {
		n, err := windows.GetFinalPathNameByHandle(handle, &buffer[0], uint32(len(buffer)), volumeNameDOS|fileNameNormalized)
		if err != nil {
			return "", &pathError{op: "realpath", path: path, err: err}
		}
		if int(n) < len(buffer) {
			resolved := windows.UTF16ToString(buffer[:n])
			switch {
			case strings.HasPrefix(resolved, `\\?\UNC\`):
				return `\\` + resolved[len(`\\?\UNC\`):], nil
			case strings.HasPrefix(resolved, `\\?\`):
				return resolved[len(`\\?\`):], nil
			}
			return resolved, nil
		}
		buffer = make([]uint16, n)
	}
}

type pathError struct {
	op, path string
	err      error
}

func (e *pathError) Error() string { return e.op + " " + e.path + ": " + e.err.Error() }
func (e *pathError) Unwrap() error { return e.err }

// GetFinalPathNameByHandleW flags (libuv: VOLUME_NAME_DOS, FILE_NAME_NORMALIZED).
const (
	volumeNameDOS      = 0x0
	fileNameNormalized = 0x0
)
