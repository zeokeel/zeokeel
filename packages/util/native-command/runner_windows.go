//go:build windows

// Platform half of runner.go (DSH runner.ts): Windows startup visibility.

package nativecommand

import (
	"os/exec"
	"syscall"
)

// createNoWindow is CREATE_NO_WINDOW; libuv adds it with SW_HIDE for
// `windowsHide: true`.
const createNoWindow = 0x08000000

// configureWindow maps Node's windowsHide: `hidden` hides console and GUI
// windows, `visible` keeps the default show state.
func configureWindow(cmd *exec.Cmd, window Window) {
	if window == WindowHidden {
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	}
}

// terminate kills the child (Windows has no SIGTERM; Node also terminates).
func terminate(cmd *exec.Cmd) error {
	return cmd.Process.Kill()
}

// exitSignal: Windows children exit with a status, never a signal.
func exitSignal(*exec.ExitError) string { return "" }
