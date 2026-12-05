//go:build windows

package sdkclient

// installTerminationTrap is a no-op on Windows: the ladder skips the graceful
// tier because every signal maps to TerminateProcess.
func installTerminationTrap() {}
