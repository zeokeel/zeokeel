//go:build windows

package cuawindows

import "os"

// accessExecutable is Node's `fs.access(path, X_OK)`; on Windows libuv checks
// only that the path exists.
func accessExecutable(path string) error {
	_, err := os.Stat(path)
	return nodeFSError("access", path, err)
}
