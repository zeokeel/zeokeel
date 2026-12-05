//go:build windows

package openinapp

import (
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// Node `detached: true` on Windows: DETACHED_PROCESS + a new process group;
// windowsHide hides the adapter's own console window.
func configureDetached(cmd *exec.Cmd, windowsHide *bool) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
		HideWindow:    windowsHide != nil && *windowsHide,
	}
}

func signalName(*os.ProcessState) string { return "" }
