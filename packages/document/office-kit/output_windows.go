//go:build windows

package officekit

import "os"

// openNoFollow: Node defines O_NOFOLLOW as 0 on Windows; the preceding lstat
// check refuses links.
func openNoFollow(path string) (*os.File, error) { return os.Open(path) }
