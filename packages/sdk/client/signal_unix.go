//go:build !windows

package sdkclient

import (
	"os"
	"syscall"
)

// syscallSIGTERM is the catchable graceful signal on POSIX.
func syscallSIGTERM() os.Signal { return syscall.SIGTERM }
