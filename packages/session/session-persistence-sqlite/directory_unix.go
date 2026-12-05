//go:build !windows

// Port of the POSIX half of DSH session-persistence-sqlite's
// ensureDurableDirectory: mkdir(2) plus a parent directory fsync.

package sessionpersistencesqlite

import (
	"os"
	"path/filepath"
	"sync"
)

// directorySyncSeams is a Go-only seam standing in for the vitest
// `node:fs/promises` open/sync spies of directory-durability.spec.ts: it wraps
// one directory synchronization so a case can record the path, the order
// against database creation, and inject a failure. Nil in production.
var directorySyncSeams struct {
	mu   sync.RWMutex
	hook func(dir string, inner func() error) error
}

// setDirectorySyncSeam installs or clears the synchronization observer.
func setDirectorySyncSeam(hook func(dir string, inner func() error) error) {
	directorySyncSeams.mu.Lock()
	defer directorySyncSeams.mu.Unlock()
	directorySyncSeams.hook = hook
}

func syncDirectoryObserved(dir string) error {
	directorySyncSeams.mu.RLock()
	hook := directorySyncSeams.hook
	directorySyncSeams.mu.RUnlock()
	if hook != nil {
		return hook(dir, func() error { return syncDirectory(dir) })
	}
	return syncDirectory(dir)
}

// ensureDirectory persists newly created directory entries, retaining
// unfinished synchronization for initialization retries.
func (s *SqliteStore) ensureDirectory(target string) error {
	abs, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	// Record every missing ancestor whose entry must be synced into its parent.
	var created []string
	for current := abs; ; current = filepath.Dir(current) {
		if _, err := os.Stat(current); err == nil {
			break
		}
		created = append(created, current)
		if filepath.Dir(current) == current {
			break
		}
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return err
	}
	if len(created) == 0 && len(s.directorySyncs) == 0 {
		return nil
	}
	s.mu.Lock()
	for _, dir := range created {
		s.directorySyncs[filepath.Dir(dir)] = true
	}
	pending := make([]string, 0, len(s.directorySyncs))
	for dir := range s.directorySyncs {
		pending = append(pending, dir)
	}
	s.mu.Unlock()
	for _, dir := range pending {
		if err := syncDirectoryObserved(dir); err != nil {
			return err
		}
		s.mu.Lock()
		delete(s.directorySyncs, dir)
		s.mu.Unlock()
	}
	return nil
}
