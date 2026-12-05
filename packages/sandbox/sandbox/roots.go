// Port of DSH packages/sandbox/sandbox/src/roots.ts.
//
// The writable-root derivation shared by every enforcement dialect that
// expresses a mode as a canonical allow-list: `workspace-write` means "the
// workspace root, explicit extra directories, and platform temp areas", and
// this file is that meaning's one home. The Seatbelt profile
// (sandbox-local) and the in-process filesystem fence (dsh-fs-sandbox) both
// derive their allow-list here. The bwrap and Landlock dialects keep their
// own grant spellings (an ephemeral `/tmp` mount, launcher-owned flags).

package sandbox

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// SandboxInvalidRootError reports a workspace root or explicit directory
// grant that cannot be enforced without changing the caller's selected path
// (code SANDBOX_INVALID_ROOT).
type SandboxInvalidRootError struct {
	*dsherror.HarnessError
}

// Unwrap exposes the HarnessError so errors.As finds both layers.
func (e *SandboxInvalidRootError) Unwrap() error { return e.HarnessError }

// NewSandboxInvalidRootError builds the error; subject "" defaults to
// `additional writable directory`.
func NewSandboxInvalidRootError(path, detail, subject string) *SandboxInvalidRootError {
	if subject == "" {
		subject = "additional writable directory"
	}
	return &SandboxInvalidRootError{dsherror.Named("SandboxInvalidRootError",
		"Invalid "+subject+" "+jsonString(path)+": "+detail, "SANDBOX_INVALID_ROOT", nil)}
}

func jsonString(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

// samePath is Node's relative(a, b) being empty: both resolved against the cwd
// and normalized, compared case-insensitively on Windows.
func samePath(a, b string) bool {
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(absA, absB)
	}
	return absA == absB
}

// additionalRoot resolves an existing directory, rejecting aliases that
// differ under the host's path comparison.
func additionalRoot(path string) (string, error) {
	physical, err := realpathNative(path)
	var info os.FileInfo
	if err == nil {
		info, err = os.Stat(physical)
	}
	if err != nil {
		return "", NewSandboxInvalidRootError(path, "cannot read the directory: "+NodeErrorString(err, "realpath", path), "")
	}
	if !info.IsDir() {
		return "", NewSandboxInvalidRootError(path, "expected an existing directory", "")
	}
	if !samePath(path, physical) {
		return "", NewSandboxInvalidRootError(path, "use the physical directory path "+jsonString(physical)+"; symlinked grants are not supported", "")
	}
	return physical, nil
}

// CanonicalPath resolves a granted root to the path the enforcement layer
// actually compares: canonical (symlinks resolved), because both Seatbelt
// filters and the fs fence's containment check match resolved paths. It
// returns the spelling as-is when resolution fails (a missing root matches
// nothing until it exists — the conservative outcome).
func CanonicalPath(path string) string {
	resolved, err := realpathNative(path)
	if err != nil {
		return path
	}
	return resolved
}

// WorkspaceWritableRoots returns the workspace-owned writable roots — the
// policy's workspace root plus its explicit extra directories, as a
// canonical, deduplicated allow-list; empty under anything but
// `workspace-write`. An extra root that cannot be inspected, is not a
// directory, or uses a symlink fails with SandboxInvalidRootError.
func WorkspaceWritableRoots(policy SandboxExecutionPolicy) ([]string, error) {
	if policy.Mode != ModeWorkspaceWrite {
		return []string{}, nil
	}
	roots := []string{CanonicalPath(policy.WorkspaceRoot)}
	for _, extra := range policy.AdditionalWritableRoots {
		physical, err := additionalRoot(extra)
		if err != nil {
			return nil, err
		}
		roots = append(roots, physical)
	}
	return dedupe(roots), nil
}

// WritableRoots returns the roots one confined execution may WRITE under —
// the mode's meaning as a canonical, deduplicated allow-list. `read-only`
// allows nothing; `workspace-write` allows the policy's workspace root, its
// explicit extra directories, the host `/tmp`, and the per-user platform temp
// dir (`os.tmpdir()`).
func WritableRoots(policy SandboxExecutionPolicy) ([]string, error) {
	if policy.Mode != ModeWorkspaceWrite {
		return []string{}, nil
	}
	roots, err := WorkspaceWritableRoots(policy)
	if err != nil {
		return nil, err
	}
	return dedupe(append(roots, CanonicalPath("/tmp"), CanonicalPath(NodeTmpdir()))), nil
}

func dedupe(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}

// NodeTmpdir is Node's `os.tmpdir()`: TMPDIR/TMP/TEMP (POSIX) without a
// trailing separator, falling back to `/tmp`; Go's os.TempDir on Windows.
func NodeTmpdir() string {
	if runtime.GOOS == "windows" {
		return os.TempDir()
	}
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		if value := os.Getenv(name); value != "" {
			if len(value) > 1 && strings.HasSuffix(value, "/") {
				value = value[:len(value)-1]
			}
			return value
		}
	}
	return "/tmp"
}

// NodeErrorString renders a filesystem failure the way Node's String(error)
// does for a libuv errno (`Error: ENOENT: no such file or directory,
// realpath '/x'`); other errors render as `Error: <message>`.
func NodeErrorString(err error, syscallName, path string) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		if code := ErrnoCode(errno); code != "" {
			return "Error: " + code + ": " + errno.Error() + ", " + syscallName + " '" + path + "'"
		}
	}
	return "Error: " + err.Error()
}

// ErrnoCode maps an errno to its Node code name ("" for an unlisted errno).
func ErrnoCode(errno syscall.Errno) string {
	switch errno {
	case syscall.ENOENT:
		return "ENOENT"
	case syscall.ENOTDIR:
		return "ENOTDIR"
	case syscall.EACCES:
		return "EACCES"
	case syscall.EPERM:
		return "EPERM"
	case syscall.ELOOP:
		return "ELOOP"
	case syscall.EISDIR:
		return "EISDIR"
	case syscall.ENAMETOOLONG:
		return "ENAMETOOLONG"
	case syscall.EIO:
		return "EIO"
	case syscall.EINVAL:
		return "EINVAL"
	case syscall.EEXIST:
		return "EEXIST"
	case syscall.EBUSY:
		return "EBUSY"
	case syscall.ENOSPC:
		return "ENOSPC"
	case syscall.EROFS:
		return "EROFS"
	case syscall.EMFILE:
		return "EMFILE"
	case syscall.ENOEXEC:
		return "ENOEXEC"
	case syscall.ENOMEM:
		return "ENOMEM"
	case syscall.EAGAIN:
		return "EAGAIN"
	case syscall.E2BIG:
		return "E2BIG"
	case syscall.EXDEV:
		return "EXDEV"
	case syscall.ENOTEMPTY:
		return "ENOTEMPTY"
	}
	return ""
}
