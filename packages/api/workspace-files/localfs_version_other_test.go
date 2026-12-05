//go:build !linux

package workspacefiles

import (
	"fmt"
	"io/fs"
)

// versionOf is the portable fallback of the test fixture's version string
// (size and mtime only) for platforms without Linux stat fields.
func versionOf(info fs.FileInfo) string {
	return fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
}
