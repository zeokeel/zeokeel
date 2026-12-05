//go:build darwin

// Go-only: Node `os.totalmem()` on macOS.

package frameforwarding

import "golang.org/x/sys/unix"

func totalMemory() int64 {
	bytes, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return 0
	}
	return int64(bytes)
}
