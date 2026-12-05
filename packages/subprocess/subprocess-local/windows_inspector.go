// Port of DSH packages/subprocess/subprocess-local/src/windows-inspector.ts
// (decision logic; the Toolhelp32/OpenProcess bindings live in
// windows_inspector_windows.go).
//
// Windows process-table operations for terminal readiness, signalling, and
// teardown: Toolhelp32 enumeration with GetProcessTimes creation-time
// identity and process-handle wait-state liveness, the shell pid as a pseudo
// process group (Windows has no POSIX groups), and taskkill tree signalling.

package subprocesslocal

import "github.com/zeokeel/zeokeel/packages/subprocess/subprocess"

// ProcessEntry is one Toolhelp32 process-table row.
type ProcessEntry struct {
	Pid       int
	ParentPid int
}

// WindowsProcessState is a creation identity plus the process object's
// current wait state.
type WindowsProcessState struct {
	Started string
	Active  bool
}

// WindowsProcessInspectorInternals are the injectable Windows process operations.
type WindowsProcessInspectorInternals struct {
	Snapshot     func() []ProcessEntry
	ProcessState func(pid int) (WindowsProcessState, bool)
	Taskkill     func(pid int, force bool)
}

// WindowsProcessTree walks a process table from one root in children-first
// order, retaining only members whose start identity is readable.
func WindowsProcessTree(entries []ProcessEntry, rootPid int, started func(pid int) (string, bool)) []ProcessIdentity {
	tree := make([]treeEntry, len(entries))
	for index, entry := range entries {
		tree[index] = treeEntry{pid: entry.Pid, parentPid: entry.ParentPid}
	}
	return processTree(tree, rootPid, started)
}

// WindowsProcessInspector is the Windows ProcessInspector.
type WindowsProcessInspector struct {
	internals WindowsProcessInspectorInternals
}

// CreateWindowsProcessInspector builds the inspector; nil internals select
// the Win32 bindings (which exist only on Windows).
func CreateWindowsProcessInspector(internals *WindowsProcessInspectorInternals) *WindowsProcessInspector {
	if internals == nil {
		defaults := defaultWindowsProcessInternals()
		internals = &defaults
	}
	return &WindowsProcessInspector{internals: *internals}
}

// ForegroundPgid: the shell pid stands in as a pseudo group.
func (w *WindowsProcessInspector) ForegroundPgid(shellPid int) (int, bool) { return shellPid, true }

// IsStdinWaiting is unobservable on Windows.
func (w *WindowsProcessInspector) IsStdinWaiting(int, int) bool { return false }

// IsAlive reports whether the exact identity is running now.
func (w *WindowsProcessInspector) IsAlive(identity ProcessIdentity) bool {
	state, ok := w.internals.ProcessState(identity.Pid)
	return ok && state.Active && state.Started == identity.Started
}

// Snapshot enumerates the table on the first question that reads it;
// liveness never does.
func (w *WindowsProcessInspector) Snapshot() (ProcessSnapshot, error) {
	return &windowsSnapshot{inspector: w}, nil
}

// SignalGroup taskkills the pseudo group's tree.
func (w *WindowsProcessInspector) SignalGroup(pgid int, signal subprocess.TerminalSignal) error {
	w.internals.Taskkill(pgid, signal == subprocess.SIGKILL)
	return nil
}

// SignalProcess taskkills one exact identity's tree.
func (w *WindowsProcessInspector) SignalProcess(identity ProcessIdentity, signal subprocess.TerminalSignal) error {
	if w.IsAlive(identity) {
		w.internals.Taskkill(identity.Pid, signal == subprocess.SIGKILL)
	}
	return nil
}

type windowsSnapshot struct {
	inspector *WindowsProcessInspector
	entries   []ProcessEntry
	read      bool
}

func (s *windowsSnapshot) Complete() (bool, bool) { return false, false }

func (s *windowsSnapshot) Tree(rootPid int) []ProcessIdentity {
	if !s.read {
		s.entries, s.read = s.inspector.internals.Snapshot(), true
	}
	return WindowsProcessTree(s.entries, rootPid, func(pid int) (string, bool) {
		state, ok := s.inspector.internals.ProcessState(pid)
		return state.Started, ok
	})
}

// Session: Windows has no POSIX sessions.
func (s *windowsSnapshot) Session(int) []ProcessIdentity { return nil }

func (s *windowsSnapshot) Alive(identity ProcessIdentity) bool { return s.inspector.IsAlive(identity) }
