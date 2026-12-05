// Node-compatible system error texts. DSH surfaces Node's `fs`/`net` errors
// unchanged (for example `ENOENT: no such file or directory, access '<path>'`
// with code ENOENT); the Go host renders the same text and code from the
// underlying errno so activation and connection failures read the same.

package cuawindows

import (
	"errors"
	"io/fs"
	"syscall"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// nodeError is a system error carrying Node's errno code.
type nodeError struct {
	code    string
	message string
	cause   error
}

func (e *nodeError) Error() string { return e.message }

// Unwrap exposes the Go error.
func (e *nodeError) Unwrap() error { return e.cause }

// NodeErrorCode is Node's `error.code`.
func (e *nodeError) NodeErrorCode() string { return e.code }

// libuvText is libuv's uv_strerror for the errnos file and pipe operations
// report.
var libuvText = map[string]string{
	"ENOENT":       "no such file or directory",
	"EISDIR":       "illegal operation on a directory",
	"ENOTDIR":      "not a directory",
	"EACCES":       "permission denied",
	"EPERM":        "operation not permitted",
	"EEXIST":       "file already exists",
	"ECONNREFUSED": "connection refused",
	"EBUSY":        "resource busy or locked",
}

// errnoNames are the errnos subprocess.SpawnErrno does not name.
var errnoNames = map[syscall.Errno]string{
	syscall.EISDIR:       "EISDIR",
	syscall.ENOTDIR:      "ENOTDIR",
	syscall.EEXIST:       "EEXIST",
	syscall.ECONNREFUSED: "ECONNREFUSED",
	syscall.EBUSY:        "EBUSY",
	syscall.EPERM:        "EPERM",
}

// errnoCode is Node's errno code for err ("" when it carries none).
func errnoCode(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		if name, ok := errnoNames[errno]; ok {
			return name
		}
	}
	return subprocess.SpawnErrno(err)
}

// nodeFSError renders a failed file operation as Node's
// `<CODE>: <description>, <syscall> '<path>'`.
func nodeFSError(syscallName, path string, err error) error {
	if err == nil {
		return nil
	}
	code := errnoCode(err)
	if code == "" {
		return err
	}
	description, ok := libuvText[code]
	if !ok {
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			description = pathErr.Err.Error()
		} else {
			description = err.Error()
		}
	}
	return &nodeError{code: code, message: code + ": " + description + ", " + syscallName + " '" + path + "'", cause: err}
}

// NodeErrorCode reports the Node errno code of a returned system error.
func NodeErrorCode(err error) string {
	var coded interface{ NodeErrorCode() string }
	if errors.As(err, &coded) {
		return coded.NodeErrorCode()
	}
	return errnoCode(err)
}
