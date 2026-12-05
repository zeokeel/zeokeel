// Go-only glue: Windows has no SIGTERM, so a cancelled child is killed.

//go:build windows

package forgegithub

import "os/exec"

// terminate ends the command's process.
func terminate(cmd *exec.Cmd) error { return cmd.Process.Kill() }
