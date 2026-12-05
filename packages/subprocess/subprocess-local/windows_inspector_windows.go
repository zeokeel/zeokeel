//go:build windows

// Win32 bindings of DSH windows-inspector.ts over golang.org/x/sys/windows.

package subprocesslocal

import (
	"fmt"
	"os/exec"
	"strconv"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func defaultWindowsProcessInternals() WindowsProcessInspectorInternals {
	return WindowsProcessInspectorInternals{
		Snapshot:     snapshotWindowsProcesses,
		ProcessState: windowsProcessState,
		Taskkill:     taskkillTree,
	}
}

func snapshotWindowsProcesses() []ProcessEntry {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snapshot)
	var entries []ProcessEntry
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		entries = append(entries, ProcessEntry{Pid: int(entry.ProcessID), ParentPid: int(entry.ParentProcessID)})
	}
	return entries
}

func windowsProcessState(pid int) (WindowsProcessState, bool) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return WindowsProcessState{}, false
	}
	defer windows.CloseHandle(handle)
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &creation, &exit, &kernel, &user); err != nil {
		return WindowsProcessState{}, false
	}
	wait, err := windows.WaitForSingleObject(handle, 0)
	if err != nil || (wait != windows.WAIT_OBJECT_0 && wait != uint32(windows.WAIT_TIMEOUT)) {
		return WindowsProcessState{}, false
	}
	return WindowsProcessState{
		Started: fmt.Sprintf("%d:%d", creation.HighDateTime, creation.LowDateTime),
		Active:  wait == uint32(windows.WAIT_TIMEOUT),
	}, true
}

// taskkillTree: outcome deliberately unchecked — an absent tree, exit races,
// and a missing taskkill binary are as tolerable as ESRCH on POSIX.
func taskkillTree(pid int, force bool) {
	if pid <= 0 {
		return
	}
	args := []string{"/PID", strconv.Itoa(pid), "/T"}
	if force {
		args = append(args, "/F")
	}
	cmd := exec.Command("taskkill", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Run()
}
