// Go-only glue: execa kills a child with SIGTERM; Windows has no such signal.

//go:build !windows

package forgegithub

import (
	"os/exec"
	"syscall"
)

// terminate asks the command's process to end, as execa's default signal does.
func terminate(cmd *exec.Cmd) error { return cmd.Process.Signal(syscall.SIGTERM) }
