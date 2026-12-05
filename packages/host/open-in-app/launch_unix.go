//go:build unix

package openinapp

import (
	"os"
	"os/exec"
	"syscall"
)

func configureDetached(cmd *exec.Cmd, _ *bool) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func signalName(state *os.ProcessState) string {
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return unixSignalName(status.Signal())
	}
	return ""
}

func unixSignalName(signal syscall.Signal) string {
	switch signal {
	case syscall.SIGTERM:
		return "SIGTERM"
	case syscall.SIGKILL:
		return "SIGKILL"
	case syscall.SIGINT:
		return "SIGINT"
	case syscall.SIGHUP:
		return "SIGHUP"
	case syscall.SIGABRT:
		return "SIGABRT"
	case syscall.SIGSEGV:
		return "SIGSEGV"
	}
	return signal.String()
}
