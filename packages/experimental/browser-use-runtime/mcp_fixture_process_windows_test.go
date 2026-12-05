//go:build windows

package browseruseruntime

// fixtureProcessLivenessAvailable reports false on Windows: the fixture's exit
// observation needs `kill(pid, 0)` and /proc, and there is no equivalent probe
// here, so the cases that need it skip with an environment reason instead of
// asserting something they cannot see (HANDOFF D24: Windows evidence comes from
// the windows-parity workflow for the packages it lists).
func fixtureProcessLivenessAvailable() bool { return false }

// processAlive is unreachable on Windows (the caller skips first).
func processAlive(int) bool { return false }
