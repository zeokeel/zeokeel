// Package fsmode holds the platform rule for POSIX permission bits.
//
// Node's `chmod` and `mkdir({mode})` carry POSIX access bits. On Windows the Go
// file mode reflects the READ-ONLY attribute instead, so `os.Chmod(path, 0o400)`
// marks a file read-only and `os.Chmod(path, 0o700)` clears that mark: the call
// cannot express the intent, and treating its failure as fatal turns a platform
// difference into a spurious error. DSH takes the same view — its POSIX-only
// checks are guarded by `process.platform === 'win32'`.
//
// Every Go port of a DSH mode call therefore routes through here: on POSIX the
// call is made and its error returned; on Windows the caller is told the
// platform cannot express it, so the rest of the operation still runs.
package fsmode

import (
	"errors"
	"os"
	"runtime"
)

// ErrNoPOSIXMode reports that the platform has no POSIX mode to set.
var ErrNoPOSIXMode = errors.New("fsmode: this platform has no POSIX permission bits")

// Chmod applies a POSIX mode where the platform has one.
//
// On Windows it returns ErrNoPOSIXMode instead of calling os.Chmod: that call
// would only toggle the read-only attribute, which is not what a caller asking
// for 0o700/0o400 means.
func Chmod(path string, mode os.FileMode) error {
	if runtime.GOOS == "windows" {
		return ErrNoPOSIXMode
	}
	return os.Chmod(path, mode)
}

// Restrict applies a POSIX mode when the platform has one and ignores
// ErrNoPOSIXMode, so a platform without POSIX bits keeps working.
func Restrict(path string, mode os.FileMode) error {
	err := Chmod(path, mode)
	if IsUnsupported(err) {
		return nil
	}
	return err
}

// MakeReadOnly marks a file immutable where the platform has such a notion: the
// POSIX 0o400 mode, or the Windows read-only attribute (0o444), which is the
// platform's own expression of the same intent.
func MakeReadOnly(path string) error {
	if runtime.GOOS == "windows" {
		return os.Chmod(path, 0o444)
	}
	return os.Chmod(path, 0o400)
}

// IsUnsupported reports a mode call the platform cannot make.
func IsUnsupported(err error) bool { return errors.Is(err, ErrNoPOSIXMode) }
