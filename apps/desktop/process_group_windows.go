//go:build windows

// Process control for the login-shell probe on Windows.
//
// Windows launches already inherit the registry environment, so
// ReadLoginShellEnvironment returns the inherited environment without running a
// probe; these helpers exist only to keep the shared file compiling.

package main

import "os/exec"

// setProcessGroup is a no-op: no probe runs on Windows.
func setProcessGroup(*exec.Cmd) {}

// killProcessGroup kills the direct child; no probe runs on Windows.
func killProcessGroup(command *exec.Cmd) {
	if command.Process == nil {
		return
	}
	_ = command.Process.Kill()
}
