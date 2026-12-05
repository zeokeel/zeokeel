//go:build !windows

// Unix identity of a file for the systemd-run change detection.

package subprocesslocal

import (
	"fmt"
	"os"
	"syscall"
)

// fileIdentity renders DSH's `${dev}:${ino}:${size}:${mtimeMs}` launcher token.
func fileIdentity(path string, info os.FileInfo) string {
	if stats, ok := info.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%d:%d:%d:%d", stats.Dev, stats.Ino, info.Size(), info.ModTime().UnixMilli())
	}
	return fmt.Sprintf("%s:%d:%d", path, info.Size(), info.ModTime().UnixMilli())
}
