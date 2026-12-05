// Ports cases of DSH packages/subprocess/subprocess-local/tests/
// process-inspector.spec.ts and spawn-runner.spec.ts (resolveWindowsExecutable).

package subprocesslocal

import (
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func procStat(pid, pgrp, session, tpgid int, started string, parentPid int, state string) string {
	rest := []string{state, strconv.Itoa(parentPid), strconv.Itoa(pgrp), strconv.Itoa(session), "99", strconv.Itoa(tpgid)}
	for len(rest) < 19 {
		rest = append(rest, "0")
	}
	rest = append(rest, started)
	return strconv.Itoa(pid) + " (command with space) " + strings.Join(rest, " ")
}

func TestParseProcStat(t *testing.T) {
	for _, bad := range []string{"bad", "1 () ", "1 () S", procStat(10, 20, 30, 40, "500", 1, "SS")} {
		if ParseProcStat(bad) != nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	got := ParseProcStat(procStat(10, 20, 30, 40, "500", 1, "S"))
	want := &ProcStat{Pid: 10, ParentPid: 1, Pgrp: 20, Session: 30, State: "S", TtyDevice: 99, Tpgid: 40, Started: "500"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}

func TestLinuxProcessGroupLiveMemberSkipsZombies(t *testing.T) {
	files := map[string]string{
		"/proc/10/stat": procStat(10, 20, 10, -1, "1", 1, "Z"),
		"/proc/11/stat": procStat(11, 20, 10, -1, "2", 10, "S"),
		"/proc/12/stat": procStat(12, 21, 10, -1, "3", 10, "S"),
	}
	internals := ProcessInspectorInternals{
		ReadFile: func(path string) (string, error) {
			if text, ok := files[path]; ok {
				return text, nil
			}
			return "", errors.New("ENOENT")
		},
		ReadDir: func(string) ([]string, error) { return []string{"self", "10", "11", "12"}, nil },
	}
	if member, found := LinuxProcessGroupLiveMember(20, 10, internals); !found || member != 11 {
		t.Fatal(member, found)
	}
	if _, found := LinuxProcessGroupLiveMember(22, 0, internals); found {
		t.Fatal("found member of empty group")
	}
}

func TestResolveWindowsExecutableSearchSemantics(t *testing.T) {
	var probed []string
	exists := func(candidate string) bool {
		probed = append(probed, candidate)
		return candidate == `C:\tools\git\bin\bash.exe`
	}
	got, ok := ResolveWindowsExecutable("bash", `C:\target`, map[string]string{
		"Path": `relative;"C:\semi;colon";"C:\tools\git\bin";C:\later`,
	}, exists, map[string]string{})
	if !ok || got != `C:\tools\git\bin\bash.exe` {
		t.Fatal(got)
	}
	want := []string{
		`C:\target\bash.com`, `C:\target\bash.exe`,
		`C:\target\relative\bash.com`, `C:\target\relative\bash.exe`,
		`C:\semi;colon\bash.com`, `C:\semi;colon\bash.exe`,
		`C:\tools\git\bin\bash.com`, `C:\tools\git\bin\bash.exe`,
	}
	if !reflect.DeepEqual(probed, want) {
		t.Fatalf("%q", probed)
	}
	if got, _ := ResolveWindowsExecutable("local.exe", `C:\target`, map[string]string{}, func(c string) bool { return c == `C:\target\local.exe` }, map[string]string{}); got != `C:\target\local.exe` {
		t.Fatal(got)
	}
	if got, _ := ResolveWindowsExecutable("tool", `C:\target`, map[string]string{"PATH": `C:\bin`}, func(c string) bool { return c == `C:\bin\tool.com` }, map[string]string{"NoDefaultCurrentDirectoryInExePath": "1"}); got != `C:\bin\tool.com` {
		t.Fatal(got)
	}
	if got, _ := ResolveWindowsExecutable("tool", `C:\target`, map[string]string{"PATH": `D:relative`}, func(c string) bool { return c == `D:relative\tool.exe` }, map[string]string{}); got != `D:relative\tool.exe` {
		t.Fatal(got)
	}
}
