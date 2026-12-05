//go:build !windows

// Platform half of runner.go (DSH runner.ts): POSIX termination.

package nativecommand

import (
	"os/exec"
	"syscall"
)

// configureWindow is a no-op off Windows (Node ignores windowsHide there).
func configureWindow(*exec.Cmd, Window) {}

// terminate sends SIGTERM, Node execFile's default killSignal.
func terminate(cmd *exec.Cmd) error {
	return cmd.Process.Signal(syscall.SIGTERM)
}

// exitSignal names the signal that killed the child, if any.
func exitSignal(err *exec.ExitError) string {
	if status, ok := err.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return signalName(status.Signal())
	}
	return ""
}

func signalName(signal syscall.Signal) string {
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
	case syscall.SIGPIPE:
		return "SIGPIPE"
	}
	return signal.String()
}
