//go:build unix

package subagent

import "golang.org/x/sys/unix"

// searchable is DSH's accessSync(path, constants.X_OK): the caller's real
// uid/gid may search the directory.
func searchable(path string) bool { return unix.Access(path, unix.X_OK) == nil }
