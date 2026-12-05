// Port of DSH packages/deliverables/workspace-changes/src/paths.ts: path
// classification and display forms for changed files.

package workspacechanges

import (
	"os"
	"path/filepath"
	"strings"
)

// ToPosix is the slash-separated form of a native relative path.
func ToPosix(path string) string {
	return strings.Join(strings.Split(path, string(filepath.Separator)), "/")
}

// relative is Node `path.relative` for two absolute paths ("" for the same
// path). A path on another volume yields the target itself.
func relative(from, to string) string {
	rel, err := filepath.Rel(from, to)
	if err != nil {
		return to
	}
	if rel == "." {
		return ""
	}
	return rel
}

// IsInside reports whether path is root or lies under it.
func IsInside(root, path string) bool {
	rel := relative(root, path)
	return rel == "" || (!strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel))
}

// tmpdir is Node `os.tmpdir()`: the platform temp directory without a
// trailing separator.
func tmpdir() string {
	dir := os.TempDir()
	if len(dir) > 1 && strings.HasSuffix(dir, string(filepath.Separator)) {
		dir = strings.TrimSuffix(dir, string(filepath.Separator))
	}
	return dir
}

// TemporaryRoots returns the canonical spellings of the temporary
// directories a workspace-write sandbox grants: the host `/tmp` and the
// platform temp area, each also in its symlink-resolved form so `/tmp` and
// `/private/tmp` match alike. nil candidates means the defaults.
func TemporaryRoots(candidates []string) []string {
	if candidates == nil {
		candidates = []string{"/tmp", tmpdir()}
	}
	roots := []string{}
	seen := map[string]bool{}
	add := func(root string) {
		if !seen[root] {
			seen[root] = true
			roots = append(roots, root)
		}
	}
	for _, root := range candidates {
		add(root)
		add(CanonicalPath(root))
	}
	return roots
}

// CanonicalPath returns the symlink-resolved path. A path that does not
// exist yet is resolved through its nearest existing ancestor, so a file
// created through a directory symlink has the same canonical spelling before
// and after it exists.
func CanonicalPath(path string) string {
	var missing []string
	head := path
	for {
		if resolved, err := filepath.EvalSymlinks(head); err == nil {
			if absolute, err := filepath.Abs(resolved); err == nil {
				resolved = absolute
			}
			return filepath.Join(append([]string{resolved}, missing...)...)
		}
		// A missing or unreadable component is kept lexically under its nearest resolvable ancestor;
		// a path with no existing ancestor but the root keeps its spelling entirely.
		parent := filepath.Dir(head)
		if parent == head || filepath.Dir(parent) == parent {
			return path
		}
		missing = append([]string{filepath.Base(head)}, missing...)
		head = parent
	}
}

// IsTemporaryPath reports whether a file lives under a temporary root, where
// the model keeps scratch work.
func IsTemporaryPath(path string, roots []string) bool {
	for _, root := range roots {
		if IsInside(root, path) {
			return true
		}
	}
	return false
}

// DisplayPathOf is the sort key and label of a changed file; see
// WorkspaceChangedFile.Display. home "" skips the `~` form.
func DisplayPathOf(absolute, cwd, root, home string) string {
	if IsInside(cwd, absolute) || IsInside(root, absolute) {
		return ToPosix(relative(cwd, absolute))
	}
	if home != "" && IsInside(home, absolute) {
		return "~/" + ToPosix(relative(home, absolute))
	}
	return ToPosix(absolute)
}

// DurablePathOf is the durable `path` field: relative inside the working
// directory, absolute elsewhere.
func DurablePathOf(absolute, cwd string) string {
	if IsInside(cwd, absolute) {
		return ToPosix(relative(cwd, absolute))
	}
	return absolute
}

// compareStrings is JavaScript `<` on strings: UTF-16 code-unit order.
func compareStrings(a, b string) int {
	if a == b {
		return 0
	}
	ua, ub := utf16Units(a), utf16Units(b)
	for i := 0; i < len(ua) && i < len(ub); i++ {
		if ua[i] != ub[i] {
			if ua[i] < ub[i] {
				return -1
			}
			return 1
		}
	}
	if len(ua) < len(ub) {
		return -1
	}
	if len(ua) > len(ub) {
		return 1
	}
	return 0
}

func utf16Units(s string) []uint16 {
	out := make([]uint16, 0, len(s))
	for _, r := range s {
		if r >= 0x10000 {
			r -= 0x10000
			out = append(out, uint16(0xD800+(r>>10)), uint16(0xDC00+(r&0x3FF)))
		} else {
			out = append(out, uint16(r))
		}
	}
	return out
}

// CompareDisplay is the code-unit order of display paths, which places `../`
// and absolute paths before letters and matches git's own listing order for
// relative paths.
func CompareDisplay(a, b WorkspaceChangedFile) int {
	return compareStrings(a.Display, b.Display)
}
