// Port of DSH packages/api/workspace-files/src/descent.ts.
//
// Directory paths spelled as a descent from a workspace root. `list` and
// `changes` accept such a directory when a link on its path resolves outside
// the root.

package workspacefiles

import (
	"regexp"
	"strings"
)

var (
	trailingSlashes     = regexp.MustCompile(`/+$`)
	trailingBackslashes = regexp.MustCompile(`\\+$`)
	win32Separators     = regexp.MustCompile(`[\\/]`)
)

// win32IsAbsolute is node `path.win32.isAbsolute`: a leading separator, or a
// drive letter followed by a separator.
func win32IsAbsolute(path string) bool {
	if path == "" {
		return false
	}
	if path[0] == '/' || path[0] == '\\' {
		return true
	}
	return len(path) > 2 && isLetter(path[0]) && path[1] == ':' && (path[2] == '/' || path[2] == '\\')
}

func isLetter(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

// WorkspaceDescent expresses a directory as child names below the workspace
// root, from the two spellings the filesystem backend resolved (FsTarget
// DisplayPath of the root and of the directory). It returns the `/`-joined
// child names, empty for the root itself, and ok false when the directory is
// not spelled below the root. A `..` segment disqualifies the path; a root
// spelling that is not absolute never qualifies; spellings compare exactly.
func WorkspaceDescent(root, directory string) (string, bool) {
	// A POSIX backend spells an absolute path from `/`; a Windows backend
	// spells it from a drive or `\\`.
	posix := strings.HasPrefix(root, "/")
	if !posix && !win32IsAbsolute(root) {
		return "", false
	}
	separator := "\\"
	base := trailingBackslashes.ReplaceAllString(root, "")
	if posix {
		separator = "/"
		base = trailingSlashes.ReplaceAllString(root, "")
	}
	if directory != base && !strings.HasPrefix(directory, base+separator) {
		return "", false
	}
	rest := directory[len(base):]
	var parts []string
	if posix {
		parts = strings.Split(rest, "/")
	} else {
		parts = win32Separators.Split(rest, -1)
	}
	names := make([]string, 0, len(parts))
	for _, name := range parts {
		if name == ".." {
			return "", false
		}
		if name != "" && name != "." {
			names = append(names, name)
		}
	}
	return strings.Join(names, "/"), true
}
