//go:build !windows

// POSIX half of the cleanup.ts ownership and mode checks.

package spilllocal

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// isTrustedDirectory: another local OS user cannot replace its children.
func isTrustedDirectory(stats fs.FileInfo) bool {
	if !stats.IsDir() {
		return false
	}
	st, ok := stats.Sys().(*syscall.Stat_t)
	if !ok {
		return true
	}
	return int(st.Uid) == os.Geteuid() && stats.Mode().Perm()&0o022 == 0
}

// rootIdentity is the device/inode identity used to de-duplicate aliases.
func rootIdentity(path string, stats fs.FileInfo) string {
	if st, ok := stats.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%d:%d", st.Dev, st.Ino)
	}
	return path
}

// hasProtectedAncestors checks that no ancestor lets another local user
// replace the selected child; a sticky writable ancestor is safe when the
// child is owned by the current user.
func hasProtectedAncestors(path string) (bool, error) {
	currentUID := os.Geteuid()
	child := path
	childStats, err := os.Lstat(child)
	if err != nil {
		return false, err
	}
	for {
		parent := filepath.Dir(child)
		if parent == child {
			return true, nil
		}
		stats, err := os.Lstat(parent)
		if err != nil {
			return false, err
		}
		if !stats.IsDir() {
			return false, nil
		}
		writableByOthers := stats.Mode().Perm()&0o022 != 0
		sticky := stats.Mode()&fs.ModeSticky != 0
		if writableByOthers && !sticky {
			return false, nil
		}
		if writableByOthers {
			if st, ok := childStats.Sys().(*syscall.Stat_t); ok && int(st.Uid) != currentUID {
				return false, nil
			}
		}
		child, childStats = parent, stats
	}
}
