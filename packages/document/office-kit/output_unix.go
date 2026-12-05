//go:build !windows

package officekit

import (
	"os"
	"syscall"
)

// openNoFollow is `open(path, O_RDONLY | O_NOFOLLOW)`.
func openNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
}
