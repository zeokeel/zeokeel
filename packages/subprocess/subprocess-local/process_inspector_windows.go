//go:build windows

package subprocesslocal

import (
	"errors"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// defaultInspectorInternals: the POSIX inspectors are never selected on
// Windows (CreateProcessInspector picks the Win32 inspector); these bindings
// only fail.
func defaultInspectorInternals() ProcessInspectorInternals {
	unavailable := errors.New("subprocess-local: POSIX process inspection is unavailable on Windows")
	return ProcessInspectorInternals{
		ReadFile:   func(string) (string, error) { return "", unavailable },
		ReadDir:    func(string) ([]string, error) { return nil, unavailable },
		ReadLink:   func(string) (string, error) { return "", unavailable },
		Stat:       func(string) (FileStatus, error) { return FileStatus{}, unavailable },
		ReadMemory: func(int, uint64, int) ([]byte, error) { return nil, unavailable },
		Exec:       func(string, []string) (string, error) { return "", unavailable },
		Kill:       func(int, subprocess.TerminalSignal) error { return unavailable },
	}
}
