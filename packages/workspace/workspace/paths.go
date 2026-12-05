// Port of DSH packages/workspace/workspace/src/paths.ts.
//
// Path canonicalization for workspace identity.

package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// hostPlatform is Node's `process.platform` for the running host.
func hostPlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// FullyQualifiedWorkspacePath checks whether a path names one fixed Host
// location without process cwd or current-drive resolution. platform is a
// Node platform name ("" = the host).
func FullyQualifiedWorkspacePath(p string, platform string) bool {
	if platform == "" {
		platform = hostPlatform()
	}
	if platform != "win32" {
		return strings.HasPrefix(p, "/")
	}
	root := Win32Root(p)
	return win32IsAbsolute(p) && root != `\` && root != "/"
}

// DefaultWorkspaceTitle derives a non-empty default title from a canonical
// Workspace path: the final segment when present, otherwise the complete
// root spelling. platform is a Node platform name ("" = the host).
func DefaultWorkspaceTitle(p string, platform string) string {
	if platform == "" {
		platform = hostPlatform()
	}
	if platform == "win32" {
		if base := win32Basename(p); base != "" {
			return base
		}
		return Win32Root(p)
	}
	if base := posixBasename(p); base != "" {
		return base
	}
	if strings.HasPrefix(p, "/") {
		return "/"
	}
	return ""
}

// RealpathNormalize canonicalizes a fully qualified directory path via
// realpath: trailing slashes, `..` segments, and symlinks are all resolved.
// This is the ONE uniqueness canon of the package. Relative paths reject
// before realpath can resolve them from the Host cwd; a path that does not
// exist rejects with the original ENOENT failure.
func RealpathNormalize(p string) (string, error) {
	if !FullyQualifiedWorkspacePath(p, "") {
		return "", fmt.Errorf("Workspace path is not fully qualified: '%s'", p)
	}
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", nodeFsError(err, "realpath", p)
	}
	return filepath.Abs(resolved)
}

// --- node:path helpers ---

func isLetter(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

func isWin32Separator(c byte) bool { return c == '/' || c == '\\' }

// win32IsAbsolute is node `path.win32.isAbsolute`.
func win32IsAbsolute(p string) bool {
	if p == "" {
		return false
	}
	if isWin32Separator(p[0]) {
		return true
	}
	return len(p) > 2 && isLetter(p[0]) && p[1] == ':' && isWin32Separator(p[2])
}

// Win32Root is `path.win32.parse(p).root`: `C:\`, `C:`, a UNC
// `\\server\share\`, or a leading separator.
func Win32Root(p string) string {
	if len(p) >= 2 && isLetter(p[0]) && p[1] == ':' {
		if len(p) >= 3 && isWin32Separator(p[2]) {
			return p[:3]
		}
		return p[:2]
	}
	if len(p) >= 2 && isWin32Separator(p[0]) && isWin32Separator(p[1]) {
		// UNC: \\server\share[\]
		rest := p[2:]
		i := strings.IndexAny(rest, `\/`)
		if i > 0 {
			j := strings.IndexAny(rest[i+1:], `\/`)
			if j > 0 {
				return p[:2+i+1+j+1]
			}
			if j == -1 && len(rest) > i+1 {
				return p
			}
		}
		return p[:1]
	}
	if p != "" && isWin32Separator(p[0]) {
		return p[:1]
	}
	return ""
}

func win32Basename(p string) string {
	rest := strings.TrimRight(p[len(Win32Root(p)):], `\/`)
	if i := strings.LastIndexAny(rest, `\/`); i >= 0 {
		return rest[i+1:]
	}
	return rest
}

func posixBasename(p string) string {
	rest := strings.TrimRight(p, "/")
	if i := strings.LastIndex(rest, "/"); i >= 0 {
		return rest[i+1:]
	}
	return rest
}

// PosixNormalize is `path.posix.normalize`.
func PosixNormalize(p string) string {
	if p == "" {
		return "."
	}
	trailing := strings.HasSuffix(p, "/")
	out := path.Clean(p)
	if trailing && out != "/" {
		out += "/"
	}
	return out
}

// Win32Normalize is `path.win32.normalize` for fully qualified paths.
func Win32Normalize(p string) string {
	root := Win32Root(p)
	var names []string
	for _, name := range strings.FieldsFunc(p[len(root):], func(r rune) bool { return r == '/' || r == '\\' }) {
		switch name {
		case ".":
		case "..":
			if len(names) > 0 {
				names = names[:len(names)-1]
			}
		default:
			names = append(names, name)
		}
	}
	out := strings.ReplaceAll(root, "/", `\`) + strings.Join(names, `\`)
	if len(names) > 0 && isWin32Separator(p[len(p)-1]) {
		out += `\`
	}
	return out
}

// --- Node-compatible filesystem failures ---

// FsError is a Node `fs` failure: `<code>: <description>, <syscall> '<path>'`.
type FsError struct {
	Code    string
	Syscall string
	Path    string
	Err     error
}

func (e *FsError) Error() string {
	return fmt.Sprintf("%s: %s, %s '%s'", e.Code, nodeErrnoDescription(e.Code, e.Err), e.Syscall, e.Path)
}

// Unwrap exposes the Go failure.
func (e *FsError) Unwrap() error { return e.Err }

// ErrorCode is the Node `error.code`.
func (e *FsError) ErrorCode() string { return e.Code }

var errnoNames = map[syscall.Errno]string{
	syscall.ENOENT:  "ENOENT",
	syscall.ENOTDIR: "ENOTDIR",
	syscall.EACCES:  "EACCES",
	syscall.EPERM:   "EPERM",
	syscall.EEXIST:  "EEXIST",
	syscall.ELOOP:   "ELOOP",
	syscall.EISDIR:  "EISDIR",
}

var errnoDescriptions = map[string]string{
	"ENOENT":  "no such file or directory",
	"ENOTDIR": "not a directory",
	"EACCES":  "permission denied",
	"EPERM":   "operation not permitted",
	"EEXIST":  "file already exists",
	"ELOOP":   "too many symbolic links encountered",
	"EISDIR":  "illegal operation on a directory",
}

func nodeErrnoDescription(code string, err error) string {
	if text, ok := errnoDescriptions[code]; ok {
		return text
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno.Error()
	}
	if err != nil {
		return err.Error()
	}
	return "unknown error"
}

// nodeFsError wraps a Go filesystem failure as Node reports it.
func nodeFsError(err error, syscallName, p string) error {
	code := "UNKNOWN"
	var errno syscall.Errno
	switch {
	case errors.As(err, &errno):
		if name, ok := errnoNames[errno]; ok {
			code = name
		}
	case errors.Is(err, fs.ErrNotExist):
		code = "ENOENT"
	case errors.Is(err, fs.ErrPermission):
		code = "EACCES"
	case errors.Is(err, fs.ErrExist):
		code = "EEXIST"
	}
	if errors.Is(err, fs.ErrNotExist) {
		code = "ENOENT"
	}
	return &FsError{Code: code, Syscall: syscallName, Path: p, Err: err}
}

// isENOENT reports a Node ENOENT failure.
func isENOENT(err error) bool {
	var fsErr *FsError
	return errors.As(err, &fsErr) && fsErr.Code == "ENOENT"
}

// statDir is `(await stat(p)).isDirectory()` with Node failures.
func statDir(p string) (bool, error) {
	info, err := os.Stat(p)
	if err != nil {
		return false, nodeFsError(err, "stat", p)
	}
	return info.IsDir(), nil
}

// mkdirAll is `mkdir(p, { recursive: true })` with Node failures.
func mkdirAll(p string) error {
	if err := os.MkdirAll(p, 0o777); err != nil {
		if info, statErr := os.Stat(p); statErr == nil && !info.IsDir() {
			return &FsError{Code: "EEXIST", Syscall: "mkdir", Path: p, Err: err}
		}
		return nodeFsError(err, "mkdir", p)
	}
	return nil
}
