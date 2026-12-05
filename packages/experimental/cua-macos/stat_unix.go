//go:build unix

package cuamacos

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// fileOwner is the UNIX owner of one directory entry.
type fileOwner struct{ uid int }

// statOwner reads the owner of one file info.
func statOwner(info os.FileInfo) (fileOwner, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fileOwner{}, false
	}
	return fileOwner{uid: int(stat.Uid)}, true
}

// accessExecutable is Node's `access(path, constants.X_OK)`.
func accessExecutable(path string) error {
	if err := unix.Access(path, unix.X_OK); err != nil {
		return &os.PathError{Op: "access", Path: path, Err: err}
	}
	return nil
}
