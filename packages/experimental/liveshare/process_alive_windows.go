// Process liveness for the owner state claim, Windows half: Node's
// process.kill(pid, 0) succeeds for any process the caller may open and throws
// EPERM for one it may not.

//go:build windows

package liveshare

import "golang.org/x/sys/windows"

// processAlive reports whether one pid still runs.
func processAlive(pid int) bool {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return err == windows.ERROR_ACCESS_DENIED
	}
	_ = windows.CloseHandle(handle)
	return true
}
