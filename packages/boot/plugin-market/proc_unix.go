//go:build !windows

// Go-only glue: execa's `killDescendants` for Git commands, so a stopped
// fetch also ends the transport helpers and ssh processes Git started.

package pluginmarket

import (
	"os/exec"
	"syscall"
)

// prepareProcessGroup starts the command in its own process group.
func prepareProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup sends SIGKILL to the command's process group.
func killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Process.Kill()
}
