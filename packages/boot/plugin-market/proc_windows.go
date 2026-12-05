//go:build windows

// Go-only glue: execa's `killDescendants` for Git commands. Windows has no
// process groups to signal; the command itself is killed and WaitDelay
// bounds the wait for helpers that still hold its output.

package pluginmarket

import "os/exec"

// prepareProcessGroup leaves the command in the current job.
func prepareProcessGroup(*exec.Cmd) {}

// killProcessGroup kills the command.
func killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
