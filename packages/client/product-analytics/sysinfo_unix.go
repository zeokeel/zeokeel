//go:build unix

// Go-only: Node `os.release()` on Unix (uname release) and console hiding.

package productanalytics

import (
	"os/exec"

	"golang.org/x/sys/unix"
)

func osRelease() (string, error) {
	var name unix.Utsname
	if err := unix.Uname(&name); err != nil {
		return "", err
	}
	return unix.ByteSliceToString(name.Release[:]), nil
}

func hideWindow(*exec.Cmd) {}
