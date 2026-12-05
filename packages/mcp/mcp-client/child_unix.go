//go:build !windows

// Child-process lifecycle for Unix: own process group so a server's own
// helpers die with it, and SIGTERM before SIGKILL.

package mcpclient

import (
	"os/exec"
	"syscall"
)

// configureChild puts the child in its own process group.
func configureChild(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// killChild terminates the child's whole process group.
func killChild(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	_ = syscall.Kill(-pid, syscall.SIGKILL)
}
