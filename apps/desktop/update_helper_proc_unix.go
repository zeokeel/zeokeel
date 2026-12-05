//go:build !windows

package main

import "syscall"

// detachedAttributes puts the helper in its own session, so the shell's exit
// does not signal it and no terminal hangs off it.
func detachedAttributes() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}
