//go:build windows

package subprocesslocal

import "os"

// canExecute: Node's access(X_OK) on Windows only checks existence.
func canExecute(string, os.FileInfo) bool { return true }
