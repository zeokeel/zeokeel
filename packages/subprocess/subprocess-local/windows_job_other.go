//go:build !windows

package subprocesslocal

import (
	"errors"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// probeWindowsJob: the Job runner exists only on Windows.
func probeWindowsJob() bool { return false }

func launchWindowsJob(subprocess.SpawnSpec, map[string]string) (ManagedProcessLaunch, error) {
	return ManagedProcessLaunch{}, errors.New("subprocess-local: the Win32 Job runner is unavailable on this platform")
}
