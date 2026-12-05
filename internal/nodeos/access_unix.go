//go:build !windows

package nodeos

import "golang.org/x/sys/unix"

// AccessExecutable returns nil when path is executable by this process
// (`access(2)` with X_OK), and the access error otherwise.
func AccessExecutable(path string) error { return unix.Access(path, unix.X_OK) }
