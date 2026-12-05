//go:build windows

package cuamacos

import "os"

// fileOwner is the UNIX owner of one directory entry.
type fileOwner struct{ uid int }

// statOwner reports no UNIX owner on Windows.
func statOwner(os.FileInfo) (fileOwner, bool) { return fileOwner{}, false }

// accessExecutable is Node's `access(path, constants.X_OK)`, which on
// Windows only checks that the file exists.
func accessExecutable(path string) error {
	_, err := os.Stat(path)
	return err
}
