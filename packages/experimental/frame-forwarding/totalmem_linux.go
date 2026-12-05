//go:build linux

// Go-only: Node `os.totalmem()` on Linux.

package frameforwarding

import "golang.org/x/sys/unix"

func totalMemory() int64 {
	var info unix.Sysinfo_t
	if err := unix.Sysinfo(&info); err != nil {
		return 0
	}
	return int64(uint64(info.Totalram) * uint64(info.Unit))
}
