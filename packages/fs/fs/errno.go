// Port of DSH packages/fs/fs/src/errno.ts.
//
// Classification of host errno failures into the shared filesystem codes.

package fs

import (
	"errors"
	"strconv"
	"syscall"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

// ErrnoCoder is implemented by errors that carry a Node-style string errno
// `code` directly (Go-only: lets non-syscall failures be classified).
type ErrnoCoder interface {
	error
	ErrnoCode() string
}

// errnoCodeOf is the string errno `code` of err ("" when none).
func errnoCodeOf(err error) string {
	var coder ErrnoCoder
	if errors.As(err, &coder) {
		return coder.ErrnoCode()
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		if code := sandbox.ErrnoCode(errno); code != "" {
			return code
		}
		return "E" + strconv.Itoa(int(errno))
	}
	return ""
}

// FsErrorFromErrno classifies a host filesystem rejection by its errno:
// ENOENT/ENOTDIR → FS_NOT_FOUND, EACCES/EPERM → FS_PERMISSION_DENIED, EISDIR
// → FS_NOT_REGULAR_FILE, any other errno → FS_IO_ERROR, each with the
// original error as cause. An *FsError, and an error without an errno, is
// returned unchanged.
func FsErrorFromErrno(operation, displayPath string, err error) error {
	var typed *FsError
	if err == nil || errors.As(err, &typed) {
		return err
	}
	code := errnoCodeOf(err)
	if code == "" {
		return err
	}
	failure := "cannot " + operation + " \"" + displayPath + "\""
	switch code {
	case "ENOENT", "ENOTDIR":
		return NewFsError(failure+": not found", "FS_NOT_FOUND", err)
	case "EACCES", "EPERM":
		return NewFsError(failure+": permission denied", "FS_PERMISSION_DENIED", err)
	case "EISDIR":
		return NewFsError(failure+": not a regular file", "FS_NOT_REGULAR_FILE", err)
	}
	return NewFsError(failure+": "+err.Error(), "FS_IO_ERROR", err)
}
