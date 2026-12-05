//go:build windows

// Windows identity of a file for the systemd-run change detection (which never
// resolves a launcher here, but must compile for the Windows build).

package subprocesslocal

import (
	"fmt"
	"os"
)

// fileIdentity renders a stable change-detection token from the Windows facts.
func fileIdentity(path string, info os.FileInfo) string {
	return fmt.Sprintf("%s:%d:%d", path, info.Size(), info.ModTime().UnixMilli())
}
