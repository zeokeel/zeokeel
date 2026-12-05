// Ports the injected-internals cases of DSH
// packages/subprocess/subprocess-local/tests/windows-inspector.spec.ts: the
// Windows process-table decision logic runs on every host through the
// injectable internals, so only the Toolhelp32/OpenProcess bindings (and the
// hidden taskkill window) need a Windows runner.

package subprocesslocal

import (
	"testing"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// scriptedWindowsInternals counts table reads and records terminations.
type scriptedWindowsInternals struct {
	entries      []ProcessEntry
	states       map[int]WindowsProcessState
	snapshots    int
	terminations []struct {
		pid   int
		force bool
	}
}

func (s *scriptedWindowsInternals) internals() *WindowsProcessInspectorInternals {
	return &WindowsProcessInspectorInternals{
		Snapshot: func() []ProcessEntry {
			s.snapshots++
			return s.entries
		},
		ProcessState: func(pid int) (WindowsProcessState, bool) {
			state, ok := s.states[pid]
			return state, ok
		},
		Taskkill: func(pid int, force bool) {
			s.terminations = append(s.terminations, struct {
				pid   int
				force bool
			}{pid, force})
		},
	}
}

func TestWindowsProcessTreeWalksChildrenFirstWithReadableIdentitiesOnly(t *testing.T) {
	entries := []ProcessEntry{{100, 1}, {101, 100}, {102, 101}, {103, 100}, {104, 999}}
	started := map[int]string{100: "a", 101: "b", 102: "c", 103: "d"}
	tree := WindowsProcessTree(entries, 100, func(pid int) (string, bool) {
		value, ok := started[pid]
		return value, ok
	})
	if len(tree) != 4 || tree[0].Pid != 102 || tree[1].Pid != 101 || tree[2].Pid != 103 || tree[3].Pid != 100 {
		t.Fatalf("%+v", tree)
	}
	// An unreadable row is skipped without dropping its parentage.
	if tree[0].Started != "c" {
		t.Fatalf("%+v", tree[0])
	}
	if absent := WindowsProcessTree(entries, 999, func(int) (string, bool) { return "", false }); len(absent) != 0 {
		t.Fatalf("%+v", absent)
	}
}

func TestWindowsProcessTreeTerminatesOnAParentCycle(t *testing.T) {
	entries := []ProcessEntry{{200, 201}, {201, 200}, {202, 200}}
	tree := WindowsProcessTree(entries, 200, func(pid int) (string, bool) { return "started", true })
	if len(tree) != 3 || tree[len(tree)-1].Pid != 200 {
		t.Fatalf("%+v", tree)
	}
	for _, identity := range tree[:2] {
		if identity.Pid != 201 && identity.Pid != 202 {
			t.Fatalf("%+v", tree)
		}
	}
}

func TestWindowsInspectorEnumeratesOnlyForQuestionsThatNeedTheTable(t *testing.T) {
	script := &scriptedWindowsInternals{
		entries: []ProcessEntry{{100, 1}, {101, 100}},
		states:  map[int]WindowsProcessState{100: {Started: "a", Active: true}, 101: {Started: "b", Active: true}},
	}
	inspector := CreateWindowsProcessInspector(script.internals())
	if pgid, ok := inspector.ForegroundPgid(100); !ok || pgid != 100 {
		t.Fatalf("%d %v", pgid, ok)
	}
	if !inspector.IsAlive(ProcessIdentity{Pid: 100, Started: "a"}) {
		t.Fatal("a live identity is not alive")
	}
	if inspector.IsStdinWaiting(100, 100) {
		t.Fatal("Windows claimed a stdin wait")
	}
	if script.snapshots != 0 {
		t.Fatalf("liveness enumerated the table %d times", script.snapshots)
	}
	snapshot, err := inspector.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if script.snapshots != 0 {
		t.Fatal("creating a snapshot enumerated the table")
	}
	if complete, ok := snapshot.Complete(); complete || ok {
		t.Fatalf("complete=%v ok=%v", complete, ok)
	}
	if tree := snapshot.Tree(100); len(tree) != 2 || script.snapshots != 1 {
		t.Fatalf("%+v (%d reads)", tree, script.snapshots)
	}
	// The enumeration is cached on the snapshot: a second walk reuses it.
	snapshot.Tree(101)
	if script.snapshots != 1 {
		t.Fatalf("a second walk re-enumerated the table (%d)", script.snapshots)
	}
	if session := snapshot.Session(100); len(session) != 0 {
		t.Fatalf("%+v", session)
	}
	if !snapshot.Alive(ProcessIdentity{Pid: 101, Started: "b"}) {
		t.Fatal("snapshot liveness disagrees with the inspector")
	}
}

func TestWindowsInspectorMapsSignalsToTheTaskkillForms(t *testing.T) {
	script := &scriptedWindowsInternals{states: map[int]WindowsProcessState{100: {Started: "a", Active: true}}}
	inspector := CreateWindowsProcessInspector(script.internals())
	if err := inspector.SignalGroup(100, subprocess.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if err := inspector.SignalGroup(100, subprocess.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if len(script.terminations) != 2 || !script.terminations[0].force || script.terminations[1].force {
		t.Fatalf("%+v", script.terminations)
	}
	script.terminations = nil
	// Exact-identity signalling: a recycled or absent pid is never killed.
	if err := inspector.SignalProcess(ProcessIdentity{Pid: 100, Started: "a"}, subprocess.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := inspector.SignalProcess(ProcessIdentity{Pid: 100, Started: "stale"}, subprocess.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := inspector.SignalProcess(ProcessIdentity{Pid: 101, Started: "b"}, subprocess.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if len(script.terminations) != 1 || script.terminations[0].pid != 100 {
		t.Fatalf("%+v", script.terminations)
	}
}
