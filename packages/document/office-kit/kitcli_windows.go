//go:build windows

package officekit

import "io/fs"

// isExecutableMode accepts any regular file: Windows has no execute bits and
// the CLI is a `.cmd` shim or `node` plus an entry script.
func isExecutableMode(fs.FileMode) bool { return true }
