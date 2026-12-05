//go:build linux

package workspacefiles

import (
	"fmt"
	"io/fs"
	"syscall"
)

// versionOf mirrors dsh-fs-local's dev:ino:size:mtime:ctime version string.
func versionOf(info fs.FileInfo) string {
	st := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%d:%d:%d:%d:%d", st.Dev, st.Ino, st.Size, info.ModTime().UnixNano(), st.Ctim.Nano())
}
