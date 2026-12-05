//go:build unix

// POSIX half of daemon `exec` process management (DSH daemon.ts `signalTree`,
// where the child leads its own process group).

package environment

import (
	"os/exec"
	"syscall"
)

// configureProcessGroup starts the child as the leader of its own group so a
// signal reaches the whole tree.
func configureProcessGroup(command *exec.Cmd) {
	if command.SysProcAttr == nil {
		command.SysProcAttr = &syscall.SysProcAttr{}
	}
	command.SysProcAttr.Setpgid = true
}

// signalTree signals the child's process group.
func signalTree(command *exec.Cmd, signal string) {
	if command.Process == nil {
		return
	}
	numeric := signalNumber(signal)
	if numeric == 0 {
		return
	}
	// ESRCH (the whole group already exited) is the outcome the signal asks
	// for.
	_ = syscall.Kill(-command.Process.Pid, numeric)
}

// signalNumber maps Node's signal names to the values this platform uses.
func signalNumber(signal string) syscall.Signal {
	switch signal {
	case "SIGTERM":
		return syscall.SIGTERM
	case "SIGKILL":
		return syscall.SIGKILL
	case "SIGINT":
		return syscall.SIGINT
	case "SIGHUP":
		return syscall.SIGHUP
	default:
		return 0
	}
}

// exitFacts reports a POSIX exit as Node's `close` event does: an exit code,
// or nil and the terminating signal.
func exitFacts(command *exec.Cmd, waitErr error) (*int, *string) {
	state := command.ProcessState
	if state == nil {
		return nil, nil
	}
	if status, ok := state.Sys().(syscall.WaitStatus); ok {
		if status.Signaled() {
			name := nodeSignalName(status.Signal())
			return nil, &name
		}
		code := status.ExitStatus()
		return &code, nil
	}
	code := state.ExitCode()
	if waitErr != nil && code < 0 {
		return nil, nil
	}
	return &code, nil
}

// nodeSignalName renders a signal as Node names it.
func nodeSignalName(signal syscall.Signal) string {
	switch signal {
	case syscall.SIGTERM:
		return "SIGTERM"
	case syscall.SIGKILL:
		return "SIGKILL"
	case syscall.SIGINT:
		return "SIGINT"
	case syscall.SIGHUP:
		return "SIGHUP"
	case syscall.SIGQUIT:
		return "SIGQUIT"
	case syscall.SIGABRT:
		return "SIGABRT"
	case syscall.SIGSEGV:
		return "SIGSEGV"
	case syscall.SIGPIPE:
		return "SIGPIPE"
	case syscall.SIGALRM:
		return "SIGALRM"
	default:
		return "SIG" + itoa(int(signal))
	}
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := ""
	for value > 0 {
		digits = string(rune('0'+value%10)) + digits
		value /= 10
	}
	return digits
}
