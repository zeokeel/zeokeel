//go:build windows

// Child-process lifecycle for Windows: terminate the child and the process
// tree it spawned (the Windows analogue of a process group).

package mcpclient

import (
	"os/exec"
	"strconv"
)

// configureChild leaves the default creation flags (no console window would
// need CREATE_NO_WINDOW, which the desktop shell owns elsewhere).
func configureChild(*exec.Cmd) {}

// killChild terminates the child process tree.
func killChild(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
	_ = cmd.Process.Kill()
}
