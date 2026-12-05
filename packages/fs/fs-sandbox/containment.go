// Port of DSH packages/fs/fs-sandbox/src/containment.ts.
//
// Path-containment mechanics for the filesystem sandbox. Canonical spellings
// take the fast lexical path; filesystem identity supplies the conservative
// fallback for alias-equivalent roots such as Windows 8.3 names and casing.

package fssandbox

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
)

func isMissing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func comparablePath(path string, caseSensitive bool) string {
	if caseSensitive {
		return path
	}
	return strings.ToLower(path)
}

func isLexicallyUnder(path, root string, caseSensitive bool) bool {
	target := comparablePath(path, caseSensitive)
	comparableRoot := comparablePath(root, caseSensitive)
	if target == comparableRoot {
		return true
	}
	prefix := comparableRoot
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	return strings.HasPrefix(target, prefix)
}

func statIfPresent(path string) (os.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		if isMissing(err) {
			return nil, nil
		}
		return nil, dshfs.FsErrorFromErrno("stat", path, err)
	}
	return info, nil
}

// DefaultCaseSensitive is the host filesystem convention used by supported
// platforms: case-insensitive on Windows only.
var DefaultCaseSensitive = runtime.GOOS != "windows"

// IsPathUnder determines whether a canonical target (which may end in a
// missing suffix) is the canonical writable root or lies beneath it. The
// lexical fast path handles normal canonical spellings. When spellings
// differ, it walks the target's existing ancestors and compares filesystem
// identity with the root; this recognizes Windows long-name/8.3 aliases and
// casing without weakening containment to a textual approximation. It fails
// with an FsError, coded by the errno, when an ancestor or the root cannot be
// inspected.
func IsPathUnder(path, root string, caseSensitive bool) (bool, error) {
	if isLexicallyUnder(path, root, caseSensitive) {
		return true, nil
	}
	rootInfo, err := statIfPresent(root)
	if err != nil || rootInfo == nil {
		return false, err
	}
	ancestor := path
	for {
		info, err := statIfPresent(ancestor)
		if err != nil {
			return false, err
		}
		if info != nil && os.SameFile(info, rootInfo) {
			return true, nil
		}
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			return false, nil
		}
		ancestor = parent
	}
}
