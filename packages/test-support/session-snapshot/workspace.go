// Port of DSH packages/test-support/session-snapshot/src/workspace.ts.
//
// Capture readable, path-stable workspace state for recorded-session tests.

package sessionsnapshot

import (
	"encoding/base64"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// EmptyWorkspaceMarker lets Git retain an expected empty directory without
// becoming expected workspace state.
const EmptyWorkspaceMarker = ".empty"

// Workspace entry kinds.
const (
	WorkspaceKindText           = "text"
	WorkspaceKindBinary         = "binary"
	WorkspaceKindSymlink        = "symlink"
	WorkspaceKindEmptyDirectory = "empty-directory"
)

// WorkspaceSnapshotEntry is one captured file, link, or empty directory.
type WorkspaceSnapshotEntry struct {
	// Path is the cwd-relative POSIX path.
	Path string
	// Kind is one of the WorkspaceKind* values.
	Kind string
	// Content is the exact UTF-8 contents of a text entry.
	Content string
	// Base64 is the exact bytes of a binary entry.
	Base64 string
	// Target is the exact link text of a symlink entry (never resolved).
	Target string
}

// CaptureWorkspaceOptions are the exclusions for a runtime workspace capture.
type CaptureWorkspaceOptions struct {
	// IgnoredRootEntries are exact immediate children of the root to omit.
	IgnoredRootEntries []string
}

// CaptureWorkspaceSnapshot captures one workspace without resolving links or
// depending on host path separators. Entries are sorted by relative path.
func CaptureWorkspaceSnapshot(root string, options CaptureWorkspaceOptions) ([]WorkspaceSnapshotEntry, error) {
	ignored := map[string]bool{}
	for _, name := range options.IgnoredRootEntries {
		ignored[name] = true
	}
	return visitWorkspace(root, nil, ignored)
}

// visitWorkspace walks one directory in byte order.
func visitWorkspace(directory string, segments []string, ignored map[string]bool) ([]WorkspaceSnapshotEntry, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(entries, func(left, right int) bool {
		return entries[left].Name() < entries[right].Name()
	})
	captured := make([]WorkspaceSnapshotEntry, 0, len(entries))
	for _, entry := range entries {
		if len(segments) == 0 && ignored[entry.Name()] {
			continue
		}
		childSegments := append(append([]string{}, segments...), entry.Name())
		relative := strings.Join(childSegments, "/")
		absolute := filepath.Join(directory, entry.Name())
		switch {
		case entry.IsDir():
			children, err := visitWorkspace(absolute, childSegments, ignored)
			if err != nil {
				return nil, err
			}
			if len(children) == 0 {
				captured = append(captured, WorkspaceSnapshotEntry{Path: relative, Kind: WorkspaceKindEmptyDirectory})
			} else {
				captured = append(captured, children...)
			}
		case entry.Type()&os.ModeSymlink != 0:
			target, err := os.Readlink(absolute)
			if err != nil {
				return nil, err
			}
			captured = append(captured, WorkspaceSnapshotEntry{Path: relative, Kind: WorkspaceKindSymlink, Target: target})
		default:
			bytes, err := os.ReadFile(absolute)
			if err != nil {
				return nil, err
			}
			if text, ok := textContent(bytes); ok {
				captured = append(captured, WorkspaceSnapshotEntry{Path: relative, Kind: WorkspaceKindText, Content: text})
			} else {
				captured = append(captured, WorkspaceSnapshotEntry{Path: relative, Kind: WorkspaceKindBinary, Base64: base64.StdEncoding.EncodeToString(bytes)})
			}
		}
	}
	return captured, nil
}

// textContent reports the UTF-8 form of bytes that contain no NUL and
// round-trip exactly.
func textContent(bytes []byte) (string, bool) {
	for _, byteValue := range bytes {
		if byteValue == 0 {
			return "", false
		}
	}
	if !utf8.Valid(bytes) {
		return "", false
	}
	text := string(bytes)
	if len([]byte(text)) != len(bytes) {
		return "", false
	}
	return text, true
}

// CaptureExpectedWorkspaceSnapshot captures a committed `workspace.expected/`
// tree, interpreting nested `.empty` files as empty directories.
func CaptureExpectedWorkspaceSnapshot(root string) ([]WorkspaceSnapshotEntry, error) {
	entries, err := CaptureWorkspaceSnapshot(root, CaptureWorkspaceOptions{
		IgnoredRootEntries: []string{EmptyWorkspaceMarker},
	})
	if err != nil {
		return nil, err
	}
	out := make([]WorkspaceSnapshotEntry, 0, len(entries))
	for _, entry := range entries {
		suffix := "/" + EmptyWorkspaceMarker
		if strings.HasSuffix(entry.Path, suffix) {
			out = append(out, WorkspaceSnapshotEntry{
				Path: strings.TrimSuffix(entry.Path, suffix), Kind: WorkspaceKindEmptyDirectory,
			})
			continue
		}
		out = append(out, entry)
	}
	return out, nil
}

// WorkspaceDifference is one path present in only one snapshot or differing
// in content.
type WorkspaceDifference struct {
	Path     string
	Expected *WorkspaceSnapshotEntry
	Actual   *WorkspaceSnapshotEntry
}

// DiffWorkspaceSnapshots compares an expected tree with a captured one and
// returns the differences sorted by path (nil means equal).
func DiffWorkspaceSnapshots(expected, actual []WorkspaceSnapshotEntry) []WorkspaceDifference {
	byPath := func(entries []WorkspaceSnapshotEntry) map[string]WorkspaceSnapshotEntry {
		out := make(map[string]WorkspaceSnapshotEntry, len(entries))
		for _, entry := range entries {
			out[path.Clean(entry.Path)] = entry
		}
		return out
	}
	expectedByPath, actualByPath := byPath(expected), byPath(actual)
	paths := make([]string, 0, len(expectedByPath)+len(actualByPath))
	seen := map[string]bool{}
	for relative := range expectedByPath {
		if !seen[relative] {
			seen[relative] = true
			paths = append(paths, relative)
		}
	}
	for relative := range actualByPath {
		if !seen[relative] {
			seen[relative] = true
			paths = append(paths, relative)
		}
	}
	sort.Strings(paths)
	differences := make([]WorkspaceDifference, 0)
	for _, relative := range paths {
		expectedEntry, hasExpected := expectedByPath[relative]
		actualEntry, hasActual := actualByPath[relative]
		if hasExpected && hasActual && workspaceEntriesEqual(expectedEntry, actualEntry) {
			continue
		}
		difference := WorkspaceDifference{Path: relative}
		if hasExpected {
			difference.Expected = &expectedEntry
		}
		if hasActual {
			difference.Actual = &actualEntry
		}
		differences = append(differences, difference)
	}
	if len(differences) == 0 {
		return nil
	}
	return differences
}

// workspaceEntriesEqual compares two entries field by field.
func workspaceEntriesEqual(left, right WorkspaceSnapshotEntry) bool {
	return left.Path == right.Path && left.Kind == right.Kind &&
		left.Content == right.Content && left.Base64 == right.Base64 && left.Target == right.Target
}
