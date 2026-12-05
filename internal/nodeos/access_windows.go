//go:build windows

package nodeos

import "os"

// AccessExecutable returns nil when path exists: on Windows libuv's X_OK check
// only tests existence, as Node's `accessSync(path, X_OK)` does.
func AccessExecutable(path string) error {
	_, err := os.Stat(path)
	return err
}
