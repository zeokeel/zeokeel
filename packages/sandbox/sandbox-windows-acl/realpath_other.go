//go:build !windows

package sandboxwindowsacl

import "path/filepath"

// realpathNative is realpathSync.native off Windows: the absolute path with
// every symlink resolved.
func realpathNative(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return filepath.Abs(resolved)
}
