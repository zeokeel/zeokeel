//go:build !windows

package officekit

import "io/fs"

// isExecutableMode reports the POSIX execute bits of one Kit command.
func isExecutableMode(mode fs.FileMode) bool { return mode.Perm()&0o111 != 0 }
