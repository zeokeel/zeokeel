//go:build windows

package dingtalk

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// DSH creates the link with `symlinkSync(target, link, 'junction')`, which
// libuv fulfils (src/win/fs.c `fs__create_junction`) by creating the link
// directory and setting an `IO_REPARSE_TAG_MOUNT_POINT` reparse point on it
// through `DeviceIoControl(FSCTL_SET_REPARSE_POINT)` — no shell and no
// symlink privilege. This file performs the same steps so the link is a
// junction with the same target names and the same failures.

const (
	// fsctlSetReparsePoint is `FSCTL_SET_REPARSE_POINT`.
	fsctlSetReparsePoint = 0x000900A4
	// ioReparseTagMountPoint is `IO_REPARSE_TAG_MOUNT_POINT`, the tag a
	// directory junction carries.
	ioReparseTagMountPoint = 0xA0000003
	// mountPointHeaderBytes is the tag, the data length, and the reserved
	// field in front of the mount point payload.
	mountPointHeaderBytes = 8
	// mountPointPayloadHeaderBytes is the four name offsets and lengths
	// before the path buffer.
	mountPointPayloadHeaderBytes = 8
	// junctionPrefix is the NT namespace prefix libuv writes in front of the
	// substitute name (`JUNCTION_PREFIX`).
	junctionPrefix = `\??\`
	// longPathPrefix is the extended-length path prefix libuv strips from
	// both names (`LONG_PATH_PREFIX`).
	longPathPrefix = `\\?\`
)

// linkDirectory creates a junction at link to the directory target, which
// needs no symlink privilege (DSH `symlinkSync(target, link, 'junction')`).
func linkDirectory(target, link string) error {
	substitute, printName, ok := junctionNames(target)
	if !ok {
		// libuv refuses a relative junction target as unsupported, which
		// Node reports as `EINVAL: invalid argument, symlink ...`.
		return newNodeSymlinkError("EINVAL", "invalid argument", target, link, windows.ERROR_NOT_SUPPORTED)
	}
	reparse, err := mountPointReparseData(substitute, printName)
	if err != nil {
		return newNodeSymlinkError("UNKNOWN", "unknown error", target, link, err)
	}
	// The junction is the link directory itself, so it has to exist first;
	// libuv creates it and removes it again when any later step fails.
	if err := os.Mkdir(link, 0o777); err != nil {
		return nodeSymlinkErrorOf(err, target, link)
	}
	if err := setMountPoint(link, reparse); err != nil {
		_ = os.Remove(link)
		return newNodeSymlinkError(nodeErrnoCode(err), nodeErrnoDescription(err), target, link, err)
	}
	return nil
}

// setMountPoint writes the reparse point onto the existing directory at link.
func setMountPoint(link string, reparse []byte) error {
	path, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(
		path,
		windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	var returned uint32
	return windows.DeviceIoControl(handle, fsctlSetReparsePoint, &reparse[0], uint32(len(reparse)), nil, 0, &returned, nil)
}

// mountPointReparseData builds the `REPARSE_DATA_BUFFER` a mount point
// reparse point carries: the tag, the payload length, and the substitute and
// print names, which start at the path buffer's first byte.
func mountPointReparseData(substitute, printName string) ([]byte, error) {
	substitute16, err := windows.UTF16FromString(substitute)
	if err != nil {
		return nil, err
	}
	print16, err := windows.UTF16FromString(printName)
	if err != nil {
		return nil, err
	}
	// The declared name lengths exclude their NUL terminators; the buffer
	// keeps them.
	substituteLength := (len(substitute16) - 1) * 2
	printLength := (len(print16) - 1) * 2
	payloadLength := mountPointPayloadHeaderBytes + len(substitute16)*2 + len(print16)*2
	buffer := make([]byte, mountPointHeaderBytes+payloadLength)
	binary.LittleEndian.PutUint32(buffer[0:], ioReparseTagMountPoint)
	binary.LittleEndian.PutUint16(buffer[4:], uint16(payloadLength))
	binary.LittleEndian.PutUint16(buffer[6:], 0) // Reserved
	binary.LittleEndian.PutUint16(buffer[8:], 0) // SubstituteNameOffset
	binary.LittleEndian.PutUint16(buffer[10:], uint16(substituteLength))
	binary.LittleEndian.PutUint16(buffer[12:], uint16(substituteLength+2)) // PrintNameOffset
	binary.LittleEndian.PutUint16(buffer[14:], uint16(printLength))
	putUTF16(buffer[mountPointHeaderBytes+mountPointPayloadHeaderBytes:], substitute16)
	putUTF16(buffer[mountPointHeaderBytes+mountPointPayloadHeaderBytes+len(substitute16)*2:], print16)
	return buffer, nil
}

// junctionNames is libuv's job on the target: the substitute name is the
// target in the NT namespace (`\??\C:\path\`), the print name is the same
// path without that prefix, and both collapse either separator to one `\`,
// keeping a trailing `\` the target wrote. Only fully qualified targets are
// supported (`X:\…` or `\\?\…`), as libuv requires.
func junctionNames(target string) (substitute, printName string, ok bool) {
	rest := target
	if strings.HasPrefix(target, longPathPrefix) {
		rest = target[len(longPathPrefix):]
	} else if len(target) < 3 || target[1] != ':' || !isPathSeparator(target[2]) || !isDriveLetter(target[0]) {
		return "", "", false
	}
	normalized := make([]byte, 0, len(rest)+1)
	trailing := false
	for i := 0; i < len(rest); i++ {
		if isPathSeparator(rest[i]) {
			trailing = true
			continue
		}
		if trailing && len(normalized) > 0 {
			normalized = append(normalized, '\\')
		}
		trailing = false
		normalized = append(normalized, rest[i])
	}
	printName = strings.ReplaceAll(string(normalized), "/", `\`)
	substitute = junctionPrefix + printName
	if trailing || len(printName) == 2 {
		printName += `\`
	}
	if trailing {
		substitute += `\`
	}
	return substitute, printName, true
}

func isPathSeparator(c byte) bool { return c == '\\' || c == '/' }

func isDriveLetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// putUTF16 writes code units without a terminator.
func putUTF16(dst []byte, units []uint16) {
	for i, unit := range units {
		binary.LittleEndian.PutUint16(dst[i*2:], unit)
	}
}

// nodeSymlinkError is the failure Node reports for `symlinkSync`, including
// its junction path: `<code>: <description>, symlink '<target>' -> '<link>'`.
type nodeSymlinkError struct {
	code        string
	description string
	target      string
	link        string
	err         error
}

func newNodeSymlinkError(code, description, target, link string, err error) error {
	return &nodeSymlinkError{code: code, description: description, target: target, link: link, err: err}
}

// nodeSymlinkErrorOf reports a failure of the link directory's creation.
func nodeSymlinkErrorOf(err error, target, link string) error {
	return newNodeSymlinkError(nodeErrnoCode(err), nodeErrnoDescription(err), target, link, err)
}

func (e *nodeSymlinkError) Error() string {
	return fmt.Sprintf("%s: %s, symlink '%s' -> '%s'", e.code, e.description, e.target, e.link)
}

// ErrorCode is the Node `error.code`.
func (e *nodeSymlinkError) ErrorCode() string { return e.code }

// Unwrap exposes the Win32 failure.
func (e *nodeSymlinkError) Unwrap() error { return e.err }

// nodeErrnoCode is libuv's `uv_translate_sys_error` for the failures a
// junction creation reports.
func nodeErrnoCode(err error) string {
	var errno windows.Errno
	if !errors.As(err, &errno) {
		return "UNKNOWN"
	}
	switch errno {
	case windows.ERROR_FILE_NOT_FOUND, windows.ERROR_PATH_NOT_FOUND, windows.ERROR_INVALID_NAME, windows.ERROR_BAD_PATHNAME:
		return "ENOENT"
	case windows.ERROR_ACCESS_DENIED, windows.ERROR_PRIVILEGE_NOT_HELD:
		return "EPERM"
	case windows.ERROR_ALREADY_EXISTS:
		return "EEXIST"
	case windows.ERROR_DIR_NOT_EMPTY:
		return "ENOTEMPTY"
	case windows.ERROR_DISK_FULL, windows.ERROR_HANDLE_DISK_FULL:
		return "ENOSPC"
	case windows.ERROR_NOT_SAME_DEVICE:
		return "EXDEV"
	case windows.ERROR_NOT_SUPPORTED, windows.ERROR_INVALID_PARAMETER:
		return "ENOTSUP"
	}
	return "UNKNOWN"
}

// nodeErrnoDescription is `uv_strerror` for those codes.
func nodeErrnoDescription(err error) string {
	switch nodeErrnoCode(err) {
	case "ENOENT":
		return "no such file or directory"
	case "EPERM":
		return "operation not permitted"
	case "EEXIST":
		return "file already exists"
	case "ENOTEMPTY":
		return "directory not empty"
	case "ENOSPC":
		return "no space left on device"
	case "EXDEV":
		return "cross-device link not permitted"
	case "ENOTSUP":
		return "not supported"
	}
	return "unknown error"
}
