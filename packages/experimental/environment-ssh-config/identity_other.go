//go:build !linux && !darwin

package environmentsshconfig

import (
	"fmt"
	"os"
)

// identityOf falls back to the modification time where the platform's Stat_t
// carries no device or inode through syscall.
func identityOf(info os.FileInfo, path string) string {
	return fmt.Sprintf("0:0:%d", info.ModTime().UnixNano())
}
