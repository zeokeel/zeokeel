//go:build unix

package browseruseruntime

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
)

// fixtureProcessLivenessAvailable reports whether the POSIX probe below works
// here. DSH's fixture reads the child's pid from its own lifecycle records, so
// the observation needs `kill(pid, 0)` (Windows has no equivalent).
func fixtureProcessLivenessAvailable() bool { return true }

// processAlive probes one pid: a reaped or zombie fixture counts as gone
// (`kill(pid, 0)` still succeeds for a zombie waiting to be reaped).
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		fields := strings.Fields(string(raw))
		if len(fields) > 2 && fields[2] == "Z" {
			return false
		}
		return true
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
