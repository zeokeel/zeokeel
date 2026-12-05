//go:build unix

package subprocesslocal

import (
	"os"

	"golang.org/x/sys/unix"
)

// canExecute is access(path, X_OK).
func canExecute(path string, _ os.FileInfo) bool { return unix.Access(path, unix.X_OK) == nil }
