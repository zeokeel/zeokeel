//go:build !windows

// POSIX publication helpers of DSH session-persistence-jsonl (index.ts
// materializePosix / syncDirPosix, generation.ts publishCurrentExclusive):
// no-overwrite publication is link(2) followed by a directory fsync.

package sessionpersistencejsonl

import (
	"os"
	"path/filepath"
)

// publishNewFile links existing at replacement (EEXIST when present) and
// syncs the directory.
func publishNewFile(existing, replacement string) error {
	if err := os.Link(existing, replacement); err != nil {
		return err
	}
	return nil
}

func syncDir(dir string) error {
	file, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}

func materializeDirs(root, project, dir string) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	if err := syncDir(filepath.Dir(root)); err != nil {
		return err
	}
	if err := os.MkdirAll(project, 0o700); err != nil {
		return err
	}
	if err := syncDir(root); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return syncDir(project)
}
