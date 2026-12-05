// Ports the macOS and remaining Linux cases of DSH
// packages/subprocess/subprocess-local/tests/process-inspector.spec.ts: the
// `ps`-backed inspector (foreground group, tree cycles, identity-fenced
// signalling), the stdin-wait claim rules, and the platform dispatch.

package subprocesslocal

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// macInternals serves one `ps` table and one tpgid answer.
func macInternals(table, tpgid string, execErr error) ProcessInspectorInternals {
	return ProcessInspectorInternals{
		Exec: func(_ string, args []string) (string, error) {
			if execErr != nil {
				return "", execErr
			}
			for _, arg := range args {
				if arg == "tpgid=" {
					return tpgid, nil
				}
			}
			return table, nil
		},
		Kill: func(int, subprocess.TerminalSignal) error { return nil },
	}
}

const macTable = ` 100 1 Mon Jul 21 10:00:00 2026
 101 100 Mon Jul 21 10:00:01 2026
 102 101 Mon Jul 21 10:00:02 2026
 103 104 Mon Jul 21 10:00:03 2026
 104 103 Mon Jul 21 10:00:04 2026
`

func TestMacInspectorReadsTheForegroundGroupAndRejectsUnresolvableValues(t *testing.T) {
	cases := []struct {
		tpgid string
		want  int
		ok    bool
	}{
		{"456\n", 456, true},
		{"0\n", 0, false},
		{"junk\n", 0, false},
		{"-2\n", 0, false},
	}
	for _, c := range cases {
		inspector := &macProcessInspector{posixInspector{internals: macInternals(macTable, c.tpgid, nil)}}
		pgid, ok := inspector.ForegroundPgid(100)
		if pgid != c.want || ok != c.ok {
			t.Fatalf("%q: %d %v", c.tpgid, pgid, ok)
		}
	}
	failing := &macProcessInspector{posixInspector{internals: macInternals("", "", errors.New("ps failed"))}}
	if _, ok := failing.ForegroundPgid(100); ok {
		t.Fatal("a failed ps run resolved a foreground group")
	}
}

func TestMacInspectorWalksTheTreeChildrenFirstAndContainsCycles(t *testing.T) {
	inspector := &macProcessInspector{posixInspector{internals: macInternals(macTable, "0", nil)}}
	snapshot, err := inspector.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if complete, ok := snapshot.Complete(); !complete || !ok {
		t.Fatalf("complete=%v ok=%v", complete, ok)
	}
	tree := snapshot.Tree(100)
	if len(tree) != 3 || tree[0].Pid != 102 || tree[1].Pid != 101 || tree[2].Pid != 100 {
		t.Fatalf("%+v", tree)
	}
	if tree[0].Started != "Mon Jul 21 10:00:02 2026" {
		t.Fatalf("%+v", tree[0])
	}
	// A parent cycle terminates instead of recursing forever.
	cycle := snapshot.Tree(103)
	if len(cycle) != 2 || cycle[0].Pid != 104 || cycle[1].Pid != 103 {
		t.Fatalf("%+v", cycle)
	}
	if absent := snapshot.Tree(999); len(absent) != 0 {
		t.Fatalf("%+v", absent)
	}
	if snapshot.Alive(ProcessIdentity{Pid: 999, Started: "x"}) {
		t.Fatal("an absent root is alive")
	}
}

func TestMacInspectorReportsAnIncompleteTableAndItsErrors(t *testing.T) {
	inspector := &macProcessInspector{posixInspector{internals: macInternals(" 100 1 stale row\n\nnot a ps row\n", "0", nil)}}
	snapshot, err := inspector.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if complete, ok := snapshot.Complete(); complete || !ok {
		t.Fatalf("complete=%v ok=%v", complete, ok)
	}
	failing := &macProcessInspector{posixInspector{internals: macInternals("", "", errors.New("ps failed"))}}
	if _, err := failing.Snapshot(); err == nil {
		t.Fatal("a failed ps run produced a snapshot")
	}
	if failing.IsAlive(ProcessIdentity{Pid: 100, Started: "x"}) {
		t.Fatal("an unreadable table reports a live identity")
	}
}

func TestMacInspectorIdentityFencesSignalsAndNeverClaimsStdinWaits(t *testing.T) {
	var killed []int
	internals := macInternals(macTable, "0", nil)
	internals.Kill = func(pid int, _ subprocess.TerminalSignal) error {
		killed = append(killed, pid)
		return nil
	}
	inspector := &macProcessInspector{posixInspector{internals: internals}}
	if !inspector.IsAlive(ProcessIdentity{Pid: 101, Started: "Mon Jul 21 10:00:01 2026"}) {
		t.Fatal("a matching identity is not alive")
	}
	if inspector.IsAlive(ProcessIdentity{Pid: 101, Started: "Mon Jul 21 09:00:01 2026"}) {
		t.Fatal("a recycled identity is alive")
	}
	if err := inspector.SignalProcess(ProcessIdentity{Pid: 101, Started: "Mon Jul 21 10:00:01 2026"}, subprocess.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := inspector.SignalProcess(ProcessIdentity{Pid: 101, Started: "stale"}, subprocess.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if len(killed) != 1 || killed[0] != 101 {
		t.Fatalf("%v", killed)
	}
	// The macOS inspector answers presence and parentage only.
	if inspector.IsStdinWaiting(456, 100) {
		t.Fatal("macOS claimed a stdin wait")
	}
}

func TestLinuxInspectorMakesNoStdinWaitClaimWithoutTheProcessTable(t *testing.T) {
	unreadable := &linuxProcessInspector{posixInspector: posixInspector{internals: ProcessInspectorInternals{
		ReadFile: func(string) (string, error) { return "", errors.New("EACCES") },
		ReadDir:  func(string) ([]string, error) { return nil, errors.New("EACCES") },
	}}, arch: "x64"}
	if unreadable.IsStdinWaiting(10, 10) {
		t.Fatal("an unreadable /proc claimed a stdin wait")
	}
	// The shell row itself must be readable before any member is inspected.
	noShell := &linuxProcessInspector{posixInspector: posixInspector{internals: ProcessInspectorInternals{
		ReadFile: func(string) (string, error) { return "", errors.New("ENOENT") },
		ReadDir:  func(string) ([]string, error) { return []string{"10"}, nil },
	}}, arch: "x64"}
	if noShell.IsStdinWaiting(10, 10) {
		t.Fatal("an unreadable shell row claimed a stdin wait")
	}
}

func TestLinuxGroupLivenessRechecksTheKnownMemberBeforeEnumerating(t *testing.T) {
	known := 11
	internals := ProcessInspectorInternals{
		ReadFile: func(path string) (string, error) {
			if path == "/proc/11/stat" {
				return procStat(11, 20, 10, -1, "2", 10, "S"), nil
			}
			return "", errors.New("ENOENT")
		},
		ReadDir: func(string) ([]string, error) { return nil, errors.New("EACCES") },
	}
	if member, found := LinuxProcessGroupLiveMember(20, known, internals); !found || member != 11 {
		t.Fatalf("%d %v", member, found)
	}
	// Unobservable /proc fails closed: no member, no claim.
	if member, found := LinuxProcessGroupLiveMember(20, 0, internals); found || member != 0 {
		t.Fatalf("%d %v", member, found)
	}
	zombies := ProcessInspectorInternals{
		ReadFile: func(path string) (string, error) {
			if path == "/proc/11/stat" {
				return procStat(11, 20, 10, -1, "2", 10, "Z"), nil
			}
			return "", errors.New("ENOENT")
		},
		ReadDir: func(string) ([]string, error) { return []string{"11"}, nil },
	}
	// A zombie-only group is quiescent, and that is a definite answer.
	if member, found := LinuxProcessGroupLiveMember(20, 0, zombies); !found || member != 0 {
		t.Fatalf("%d %v", member, found)
	}
	// A known member that no longer matches the group is re-derived.
	if member, found := LinuxProcessGroupLiveMember(20, 12, zombies); !found || member != 0 {
		t.Fatalf("%d %v", member, found)
	}
}

func TestCreateProcessInspectorDispatchesByPlatform(t *testing.T) {
	internals := macInternals(macTable, "0", nil)
	darwin, err := CreateProcessInspector("darwin", "arm64", &internals)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := darwin.(*macProcessInspector); !ok {
		t.Fatalf("%T", darwin)
	}
	linux, err := CreateProcessInspector("linux", "x64", &internals)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := linux.(*linuxProcessInspector); !ok {
		t.Fatalf("%T", linux)
	}
	if _, err := CreateProcessInspector("freebsd", "x64", &internals); err == nil ||
		!strings.Contains(err.Error(), "terminal inspection is unsupported on platform freebsd") {
		t.Fatalf("%v", err)
	}
}

// TestMacForegroundInspectionReadsTheProcessTableOnce ports the
// `process-table read amplification` case of terminal.spec.ts: the macOS
// inspector answers every question by forking `/bin/ps`, so a readiness poll
// that asked once per descendant would scale its blocking cost with the
// command's process tree. DSH counts `snapshot()` captures; the Go equivalent
// counts `Exec` table reads, which the injected internals expose on any host.
func TestMacForegroundInspectionReadsTheProcessTableOnce(t *testing.T) {
	for _, descendants := range []int{0, 2, 10} {
		table := " 123 1 Mon Jul 21 10:00:00 2026\n"
		for index := 0; index < descendants; index++ {
			table += fmt.Sprintf(" %d %d Mon Jul 21 10:00:%02d 2026\n", 124+index, 123+index, index+1)
		}
		reads := 0
		internals := ProcessInspectorInternals{
			Exec: func(_ string, args []string) (string, error) {
				if strings.Contains(strings.Join(args, " "), "tpgid=") {
					return "456\n", nil
				}
				reads++
				return table, nil
			},
			Kill: func(int, subprocess.TerminalSignal) error { return nil },
		}
		inspector := &macProcessInspector{posixInspector{internals: internals}}
		pty := newFakePty(123)
		handle := newLocalTerminalHandle(pty, inspector, 10, "darwin", nil, nil, nil, nil, false, nil)
		t.Cleanup(func() {
			pty.finish(subprocess.Outcome{})
			pty.Close()
		})
		// The handle captures its root identity once when it is created; the
		// spec counts the reads of one poll, so the counter restarts here.
		reads = 0
		foreground, err := handle.InspectForeground()
		if err != nil {
			t.Fatal(err)
		}
		if foreground == nil || foreground.ProcessGroupID != 456 || foreground.InputWaiting {
			t.Fatalf("%d descendants: %+v", descendants, foreground)
		}
		if reads != 1 {
			t.Fatalf("%d descendants: %d process-table reads for one inspection", descendants, reads)
		}
	}
}
