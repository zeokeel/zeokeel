// Port of DSH packages/fs/fs-local/src/win32.ts.
//
// Windows security-descriptor helpers for atomic local-file replacement.

//go:build windows

package fslocal

import (
	"fmt"
	"io/fs"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	advapi32             = windows.NewLazySystemDLL("advapi32.dll")
	kernel32             = windows.NewLazySystemDLL("kernel32.dll")
	procGetFileSecurityW = advapi32.NewProc("GetFileSecurityW")
	procSetFileSecurityW = advapi32.NewProc("SetFileSecurityW")
	procReplaceFileW     = kernel32.NewProc("ReplaceFileW")
)

const (
	daclSecurityInformation          = 0x00000004
	protectedDaclSecurityInformation = 0x80000000
)

// win32Error is DSH's Node-style errno exception for a Win32 failure.
type win32Error struct {
	syscall   string
	win32Code syscall.Errno
	path      string
}

func (e *win32Error) code() string {
	switch e.win32Code {
	case windows.ERROR_FILE_NOT_FOUND, windows.ERROR_PATH_NOT_FOUND:
		return "ENOENT"
	case windows.ERROR_ACCESS_DENIED:
		return "EACCES"
	}
	return "EIO"
}

func (e *win32Error) Error() string {
	return fmt.Sprintf("%s %s (Win32 %d): %s", e.syscall, e.code(), uint32(e.win32Code), e.path)
}

func (e *win32Error) ErrnoCode() string { return e.code() }

func (e *win32Error) Unwrap() error { return e.win32Code }

func lastError(err error) syscall.Errno {
	if errno, ok := err.(syscall.Errno); ok {
		return errno
	}
	return windows.ERROR_GEN_FAILURE
}

// namespacedPath is Node's path.toNamespacedPath.
func namespacedPath(path string) (*uint16, error) {
	return windows.UTF16PtrFromString(toNamespacedPath(path))
}

func toNamespacedPath(path string) string {
	if len(path) >= 3 && path[1] == ':' && (path[2] == '\\' || path[2] == '/') {
		return `\\?\` + path
	}
	if len(path) >= 2 && path[0] == '\\' && path[1] == '\\' && (len(path) < 3 || (path[2] != '?' && path[2] != '.')) {
		return `\\?\UNC\` + path[2:]
	}
	return path
}

// ReadFileDaclWin32 reads a file's self-relative DACL security descriptor.
func ReadFileDaclWin32(path string) ([]byte, error) {
	name, err := namespacedPath(path)
	if err != nil {
		return nil, &fs.PathError{Op: "GetFileSecurityW", Path: path, Err: err}
	}
	var needed uint32
	_, _, callErr := procGetFileSecurityW.Call(uintptr(unsafe.Pointer(name)), daclSecurityInformation, 0, 0, uintptr(unsafe.Pointer(&needed)))
	if needed == 0 {
		return nil, &win32Error{syscall: "GetFileSecurityW", win32Code: lastError(callErr), path: path}
	}
	descriptor := make([]byte, needed)
	ok, _, callErr := procGetFileSecurityW.Call(uintptr(unsafe.Pointer(name)), daclSecurityInformation,
		uintptr(unsafe.Pointer(&descriptor[0])), uintptr(len(descriptor)), uintptr(unsafe.Pointer(&needed)))
	if ok == 0 {
		return nil, &win32Error{syscall: "GetFileSecurityW", win32Code: lastError(callErr), path: path}
	}
	return descriptor[:needed], nil
}

// CopyFileDaclWin32 copies an existing file's DACL onto another file and
// protects it from staging-parent inheritance. The destination must still be
// empty when confidentiality depends on this call.
func CopyFileDaclWin32(source, destination string) error {
	descriptor, err := ReadFileDaclWin32(source)
	if err != nil {
		return err
	}
	name, err := namespacedPath(destination)
	if err != nil {
		return &fs.PathError{Op: "SetFileSecurityW", Path: destination, Err: err}
	}
	ok, _, callErr := procSetFileSecurityW.Call(uintptr(unsafe.Pointer(name)),
		uintptr(daclSecurityInformation|protectedDaclSecurityInformation), uintptr(unsafe.Pointer(&descriptor[0])))
	if ok == 0 {
		return &win32Error{syscall: "SetFileSecurityW", win32Code: lastError(callErr), path: destination}
	}
	return nil
}

// ReplaceFileWin32 replaces a Windows file while preserving the replaced
// file's ACL and other replace metadata; replacement is a closed staging file
// on the same volume.
func ReplaceFileWin32(replaced, replacement string) error {
	replacedName, err := namespacedPath(replaced)
	if err != nil {
		return &fs.PathError{Op: "ReplaceFileW", Path: replaced, Err: err}
	}
	replacementName, err := namespacedPath(replacement)
	if err != nil {
		return &fs.PathError{Op: "ReplaceFileW", Path: replacement, Err: err}
	}
	ok, _, callErr := procReplaceFileW.Call(uintptr(unsafe.Pointer(replacedName)), uintptr(unsafe.Pointer(replacementName)), 0, 0, 0, 0)
	if ok == 0 {
		return &win32Error{syscall: "ReplaceFileW", win32Code: lastError(callErr), path: replaced}
	}
	return nil
}
