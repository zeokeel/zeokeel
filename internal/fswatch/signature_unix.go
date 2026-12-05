//go:build unix

package fswatch

import (
	"io/fs"
	"syscall"
)

func signatureOf(info fs.FileInfo) signature {
	sig := signature{dir: info.IsDir(), mode: info.Mode(), size: info.Size(), mtime: info.ModTime().UnixNano()}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		sig.ino = uint64(stat.Ino)
		sig.dev = uint64(stat.Dev)
		sig.ctime = ctimeOf(stat)
	}
	return sig
}
