//go:build !windows

package subprocesslocal

// defaultWindowsProcessInternals has no Win32 bindings off Windows; every
// question reports absence.
func defaultWindowsProcessInternals() WindowsProcessInspectorInternals {
	return WindowsProcessInspectorInternals{
		Snapshot:     func() []ProcessEntry { return nil },
		ProcessState: func(int) (WindowsProcessState, bool) { return WindowsProcessState{}, false },
		Taskkill:     func(int, bool) {},
	}
}
