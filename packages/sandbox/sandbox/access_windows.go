//go:build windows

package sandbox

// accessExecute is `accessSync(path, X_OK)` on Windows, where libuv checks
// only existence for X_OK (the caller already stat'ed the directory).
func accessExecute(string) bool { return true }
