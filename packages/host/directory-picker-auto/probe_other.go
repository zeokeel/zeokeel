//go:build !unix

package directorypickerauto

import "os"

// Node's X_OK on Windows only checks existence.
func canExecute(candidate string) bool {
	_, err := os.Stat(candidate)
	return err == nil
}
