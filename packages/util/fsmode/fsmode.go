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

// MakeReadOnly drops the owner's write bit where the platform has one.
//
// It deliberately does nothing on Windows: there the same call sets the
// read-only ATTRIBUTE, and a file with that attribute cannot be deleted (DeleteFile
// returns ERROR_ACCESS_DENIED) or hard-linked over. A content-addressed store
// that later removes or re-links its objects therefore must not set it — the
// per-user directory already carries the access boundary, and the objects are
// verified byte for byte by digest.
func MakeReadOnly(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	return os.Chmod(path, 0o400)
}

// IsUnsupported reports a mode call the platform cannot make.
func IsUnsupported(err error) bool { return errors.Is(err, ErrNoPOSIXMode) }
