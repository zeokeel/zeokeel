// Port of the platform-independent parts of DSH
// session-persistence-jsonl/src/win32.ts and the win32 branch of src/lease.ts:
// the Win32→errno vocabulary, the lease semaphore name, and the durable
// namespace publication algorithm.
//
// DSH unit-tests its Win32 helpers on every host by mocking the kernel32
// bindings (tests/win32.spec.ts); the Go port splits the same way: these
// pieces carry no build tag so the identical algorithm and vocabulary are
// verified on Linux, while win32_windows.go supplies the real MoveFileExW
// binding (and cross-vet covers that the Windows build still type-checks).

package sessionpersistencejsonl

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Win32 error codes DSH names.
const (
	win32ErrorFileNotFound      = 2
	win32ErrorPathNotFound      = 3
	win32ErrorAccessDenied      = 5
	win32ErrorNotSameDevice     = 17
	win32ErrorSharingViolation  = 32
	win32ErrorFileExists        = 80
	win32ErrorInvalidName       = 123
	win32ErrorAlreadyExists     = 183
	win32ErrorDirectory         = 267
	win32StagingPrefix          = ".dsh-mkdir-"
	win32MoveFileWriteThrough   = 0x00000008
	win32WaitObject0            = 0
	win32WaitTimeout            = 0x00000102
	win32MoveFileExSyscall      = "MoveFileExW"
	win32CreateSemaphoreSyscall = "CreateSemaphoreW"
	win32WaitSyscall            = "WaitForSingleObject"
	win32ReleaseSemaphore       = "ReleaseSemaphore"
)

// win32ErrnoName maps a Win32 code to DSH's errno spelling.
func win32ErrnoName(code uint32) string {
	switch code {
	case win32ErrorFileNotFound, win32ErrorPathNotFound:
		return "ENOENT"
	case win32ErrorAccessDenied:
		return "EACCES"
	case win32ErrorNotSameDevice:
		return "EXDEV"
	case win32ErrorSharingViolation:
		return "EBUSY"
	case win32ErrorFileExists, win32ErrorAlreadyExists:
		return "EEXIST"
	case win32ErrorInvalidName:
		return "EINVAL"
	}
	return "EIO"
}

// win32ErrnoSentinel is the portable error a Win32 code unwraps to, so
// errors.Is works the same on every host.
func win32ErrnoSentinel(code uint32) error {
	switch code {
	case win32ErrorFileNotFound, win32ErrorPathNotFound:
		return fs.ErrNotExist
	case win32ErrorAccessDenied:
		return fs.ErrPermission
	case win32ErrorNotSameDevice:
		return syscall.EXDEV
	case win32ErrorSharingViolation:
		return syscall.EBUSY
	case win32ErrorFileExists, win32ErrorAlreadyExists:
		return fs.ErrExist
	case win32ErrorInvalidName:
		return syscall.EINVAL
	}
	return nil
}

// win32PathError is DSH's Win32ErrnoException: the syscall, mapped code,
// original Win32 code, and both paths.
type win32PathError struct {
	syscall string
	code    uint32
	path    string
	dest    string
}

func newWin32PathError(syscall string, code uint32, path, dest string) error {
	return &win32PathError{syscall: syscall, code: code, path: path, dest: dest}
}

func (e *win32PathError) Error() string {
	return e.syscall + " " + win32ErrnoName(e.code) + " (Win32 " + itoa32(e.code) + "): " + e.path + " -> " + e.dest
}

func (e *win32PathError) Unwrap() error { return win32ErrnoSentinel(e.code) }

// Win32Code is the original Win32 error code.
func (e *win32PathError) Win32Code() uint32 { return e.code }

// notADirectoryError mirrors DSH's `error.code = 'ENOTDIR'` path error.
type notADirectoryError struct{ path string }

func (e *notADirectoryError) Error() string { return "path exists but is not a directory: " + e.path }

// Code is DSH's errno spelling.
func (*notADirectoryError) Code() string { return "ENOTDIR" }

// Path is the offending path.
func (e *notADirectoryError) Path() string { return e.path }

// lockSemaphoreName is DSH's Windows lease semaphore name for a lock path:
// the login-session local namespace plus the lower-cased absolute path hash
// (Windows paths are case-insensitive).
func lockSemaphoreName(path string) string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		absolute = path
	}
	sum := sha256.Sum256([]byte(strings.ToLower(absolute)))
	return `Local\dsh-session-lock-` + hex.EncodeToString(sum[:])
}

// namespaceOps are the kernel/filesystem primitives the durable-namespace
// algorithm needs; win32_windows.go binds them to MoveFileExW, the test to
// ordinary filesystem calls.
type namespaceOps struct {
	assert    func(path string) (bool, error)
	publish   func(staging, target string) error
	removeAll func(path string) error
}

// assertDirectory stat-probes path: true when it is a directory, false when
// absent, ENOTDIR when something else is there.
func assertDirectory(path string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if info.IsDir() {
		return true, nil
	}
	return false, &notADirectoryError{path: path}
}

// ensureDurableDirectory walks root then each segment, creating every missing
// directory by publishing a staging sibling, so a created directory is never
// observed half-made.
func ensureDurableDirectoryAt(root string, segments []string, ops namespaceOps) error {
	if _, err := ops.assert(root); err != nil {
		return err
	}
	current := root
	for _, segment := range segments {
		next := filepath.Join(current, segment)
		exists, err := ops.assert(next)
		if err != nil {
			return err
		}
		if !exists {
			if err := createLeafDirectory(current, next, ops); err != nil {
				return err
			}
		}
		current = next
	}
	return nil
}

func createLeafDirectory(parent, target string, ops namespaceOps) error {
	// Keep the staging component independent of the target basename so a legal
	// 255-byte target component does not make the sibling name too long.
	staging, err := os.MkdirTemp(parent, win32StagingPrefix)
	if err != nil {
		return err
	}
	if err := ops.publish(staging, target); err != nil {
		_ = ops.removeAll(staging)
		if errors.Is(err, fs.ErrExist) {
			if ok, _ := ops.assert(target); ok {
				return nil
			}
		}
		return err
	}
	return nil
}

// splitDurablePath splits an absolute path into its volume root and segments;
// windowsVolumeName is the platform-specific half.
func splitDurablePath(absolute, root string) []string {
	return strings.FieldsFunc(absolute[len(root):], func(r rune) bool { return r == '\\' || r == '/' })
}

func itoa32(n uint32) string {
	if n == 0 {
		return "0"
	}
	var b [10]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
