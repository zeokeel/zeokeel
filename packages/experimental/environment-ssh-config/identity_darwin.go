//go:build darwin

package environmentsshconfig

import (
	"fmt"
	"os"
	"syscall"
)

// identityOf renders the device, inode and creation time of one directory.
func identityOf(info os.FileInfo, path string) string {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%d:%d:%d", uint64(stat.Dev), uint64(stat.Ino), stat.Ctimespec.Nano())
	}
	return "0:0:0"
}
