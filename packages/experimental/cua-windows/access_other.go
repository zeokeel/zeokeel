//go:build !windows

package cuawindows

import "syscall"

// accessExecutable is Node's `fs.access(path, X_OK)`.
func accessExecutable(path string) error {
	return nodeFSError("access", path, syscall.Access(path, 1))
}
