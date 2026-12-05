//go:build linux

// Go-only: bytes waiting in a raw output pipe (see outputStream.quiesce).

package ptcruntimenode

import (
	"os"

	"golang.org/x/sys/unix"
)

func pipeAvailable(file *os.File) (int, bool) {
	if file == nil {
		return 0, false
	}
	conn, err := file.SyscallConn()
	if err != nil {
		return 0, false
	}
	available, known := 0, false
	_ = conn.Control(func(fd uintptr) {
		if n, err := unix.IoctlGetInt(int(fd), unix.TIOCINQ); err == nil {
			available, known = n, true
		}
	})
	return available, known
}
