//go:build !windows

// Port of the POSIX publication helpers DSH session-persistence-sqlite keeps
// in its own copy of win32.ts's counterpart: no-overwrite publication is
// link(2) followed by a directory fsync.

package sessionpersistencesqlite

import (
	"os"
	"path/filepath"
)

// publishNew links the synced staging file under a new name (EEXIST when the
// destination exists) and syncs the directory.
func publishNew(staging, destination string) error {
	if err := os.Link(staging, destination); err != nil {
		return err
	}
	if err := syncDirectory(filepath.Dir(destination)); err != nil {
		_ = os.Remove(destination)
		return err
	}
	return nil
}

func syncDirectory(directory string) error {
	dir, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
