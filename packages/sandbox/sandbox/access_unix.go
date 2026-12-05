//go:build !windows

package sandbox

import "golang.org/x/sys/unix"

// accessExecute is `accessSync(path, X_OK)`.
func accessExecute(path string) bool { return unix.Access(path, unix.X_OK) == nil }
