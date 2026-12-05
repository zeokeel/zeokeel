//go:build !unix

package subagent

import "os"

// searchable is DSH's accessSync(path, constants.X_OK). Node on Windows
// checks existence only for X_OK, so an openable directory qualifies.
func searchable(path string) bool {
	handle, err := os.Open(path)
	if err != nil {
		return false
	}
	return handle.Close() == nil
}
