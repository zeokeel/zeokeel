//go:build !windows

package sandbox

import "path/filepath"

// realpathNative is realpathSync.native off Windows: the absolute path with
// every symlink resolved, component by component.
func realpathNative(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return filepath.Abs(resolved)
}
