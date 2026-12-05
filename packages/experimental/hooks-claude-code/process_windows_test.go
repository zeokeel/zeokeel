//go:build windows

package hooksclaudecode

// processAlive is the Windows placeholder: the process-liveness assertions of
// this suite run on POSIX runners, where `kill(pid, 0)` exists. The hook-abort
// cases still assert drain quiescence and the absence of a failure warning.
func processAlive(int) bool { return false }
