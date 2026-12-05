//go:build !windows

// Process-group control for the login-shell probe.
//
// The probe runs the user's interactive login shell, whose rc files may start
// background children that outlive the shell process: killing only the direct
// child leaves those children holding stdout open. DSH therefore spawns the
// probe detached and kills the whole group on timeout or cancellation.

package main

import (
	"os/exec"
	"syscall"
)

// setProcessGroup puts the probe in its own process group.
func setProcessGroup(command *exec.Cmd) {
	if command.SysProcAttr == nil {
		command.SysProcAttr = &syscall.SysProcAttr{}
	}
	command.SysProcAttr.Setpgid = true
}

// killProcessGroup kills the probe's whole process group.
func killProcessGroup(command *exec.Cmd) {
	if command.Process == nil {
		return
	}
	_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
}
