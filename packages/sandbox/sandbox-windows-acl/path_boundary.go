// Port of DSH packages/sandbox/sandbox-windows-acl/src/path-boundary.ts.
//
// Canonical directory-boundary checks for the Windows ACL workspace and
// private-temp capabilities.

package sandboxwindowsacl

import (
	"fmt"
	"path/filepath"
	"strings"
)

// containsDirectory reports whether root is the same canonical directory as
// candidate or contains it (DSH: path.relative over realpathSync.native; Go's
// filepath.Rel compares Windows path elements case-insensitively like
// path.win32.relative, and a cross-volume pair — Node's absolute relation —
// is an error here, i.e. not contained).
func containsDirectory(root, candidate string) (bool, error) {
	canonicalRoot, err := realpathNative(root)
	if err != nil {
		return false, err
	}
	canonicalCandidate, err := realpathNative(candidate)
	if err != nil {
		return false, err
	}
	return relationContained(canonicalRoot, canonicalCandidate), nil
}

// relationContained is the pure half of containsDirectory over canonical paths.
func relationContained(root, candidate string) bool {
	relation, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	if relation == "." {
		return true
	}
	sep := string(filepath.Separator)
	return !filepath.IsAbs(relation) && relation != ".." && !strings.HasPrefix(relation, ".."+sep)
}

// IsTempRootInsideWorkspace reports whether a temp parent is inside the
// workspace, where every child created below it would inherit the standing
// workspace capability. It fails with the filesystem error when either
// directory cannot be resolved.
func IsTempRootInsideWorkspace(workspaceRoot, tempRoot string) (bool, error) {
	return containsDirectory(workspaceRoot, tempRoot)
}

// AssertTempRootOutsideWorkspace rejects a temp parent that is inside the
// workspace (see IsTempRootInsideWorkspace).
func AssertTempRootOutsideWorkspace(workspaceRoot, tempRoot string) error {
	inside, err := IsTempRootInsideWorkspace(workspaceRoot, tempRoot)
	if err != nil {
		return err
	}
	if inside {
		return fmt.Errorf("Windows ACL temp root must be outside the workspace: workspace=%s; temp=%s", workspaceRoot, tempRoot)
	}
	return nil
}

// assertPrivateTempDisjoint rejects overlap between an actual private temp
// directory and any writable directory: either inheritance direction would
// merge the two capabilities.
func assertPrivateTempDisjoint(writableDirs []string, tempDir string) error {
	for _, writableDir := range writableDirs {
		writableContainsTemp, err := containsDirectory(writableDir, tempDir)
		if err != nil {
			return err
		}
		tempContainsWritable := false
		if !writableContainsTemp {
			if tempContainsWritable, err = containsDirectory(tempDir, writableDir); err != nil {
				return err
			}
		}
		if writableContainsTemp || tempContainsWritable {
			return fmt.Errorf("AclSandbox private temp directory must be disjoint from writable directories: writable=%s; temp=%s", writableDir, tempDir)
		}
	}
	return nil
}
