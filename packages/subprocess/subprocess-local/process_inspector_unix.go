//go:build unix

// Default OS bindings of DSH process-inspector.ts (DEFAULT_INTERNALS).

package subprocesslocal

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

func defaultInspectorInternals() ProcessInspectorInternals {
	return ProcessInspectorInternals{
		ReadFile: func(path string) (string, error) {
			data, err := os.ReadFile(path)
			return string(data), err
		},
		ReadDir: func(path string) ([]string, error) {
			directory, err := os.Open(path)
			if err != nil {
				return nil, err
			}
			defer directory.Close()
			return directory.Readdirnames(-1)
		},
		ReadLink: os.Readlink,
		Stat: func(path string) (FileStatus, error) {
			info, err := os.Stat(path)
			if err != nil {
				return FileStatus{}, err
			}
			status := FileStatus{CharacterFile: info.Mode()&os.ModeCharDevice != 0}
			if raw, ok := info.Sys().(*syscall.Stat_t); ok {
				status.Rdev = uint64(raw.Rdev)
			}
			return status, nil
		},
		ReadMemory: func(pid int, address uint64, length int) ([]byte, error) {
			file, err := os.Open(fmt.Sprintf("/proc/%d/mem", pid))
			if err != nil {
				return nil, err
			}
			defer file.Close()
			buffer := make([]byte, length)
			count, err := file.ReadAt(buffer, int64(address))
			if count == 0 && err != nil {
				return nil, err
			}
			return buffer[:count], nil
		},
		Exec: func(file string, args []string) (string, error) {
			out, err := exec.Command(file, args...).Output()
			return string(out), err
		},
		Kill: func(pid int, signal subprocess.TerminalSignal) error {
			return syscall.Kill(pid, unixSignal(signal))
		},
	}
}

// unixSignal maps a seam signal name to its number.
func unixSignal(signal subprocess.TerminalSignal) syscall.Signal {
	switch signal {
	case subprocess.SIGINT:
		return syscall.SIGINT
	case subprocess.SIGKILL:
		return syscall.SIGKILL
	case subprocess.SIGTSTP:
		return syscall.SIGTSTP
	case subprocess.SIGHUP:
		return syscall.SIGHUP
	}
	return syscall.SIGTERM
}
