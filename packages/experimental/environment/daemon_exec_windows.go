//go:build windows

// Windows half of daemon `exec` process management: the child has no process
// group of its own, so signals reach the child itself.

package environment

import (
	"os/exec"
)

// configureProcessGroup does nothing on Windows (DSH passes
// `detached: false` there).
func configureProcessGroup(*exec.Cmd) {}

// signalTree terminates the child; Windows has no signals, so both SIGTERM and
// SIGKILL end the process.
func signalTree(command *exec.Cmd, _ string) {
	if command.Process == nil {
		return
	}
	_ = command.Process.Kill()
}

// exitFacts reports a Windows exit code and no signal.
func exitFacts(command *exec.Cmd, _ error) (*int, *string) {
	state := command.ProcessState
	if state == nil {
		return nil, nil
	}
	code := state.ExitCode()
	return &code, nil
}
