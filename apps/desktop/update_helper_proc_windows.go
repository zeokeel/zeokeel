//go:build windows

package main

import "syscall"

// detachedAttributes starts the helper in a new process group; CREATE_NO_WINDOW
// keeps a console from flashing while the installer runs.
func detachedAttributes() *syscall.SysProcAttr {
	const createNoWindow = 0x08000000
	return &syscall.SysProcAttr{CreationFlags: createNoWindow, HideWindow: true}
}
