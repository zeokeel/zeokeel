// Port of DSH apps/desktop/tests/crash-report.spec.ts for the report files,
// the retention sweep and the bounded renderer console tail.

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testTime() time.Time {
	return time.Date(2026, 12, 3, 13, 45, 1, 234_000_000, time.UTC)
}

func TestCrashReportFileNameSortsByTimeThenSource(t *testing.T) {
	if got, want := CrashReportFileName(testTime(), CrashSourceMain), "crash-2026-12-03T13-45-01-234Z-main.log"; got != want {
		t.Fatalf("CrashReportFileName = %q; want %q", got, want)
	}
	earlier := CrashReportFileName(testTime().Add(-time.Second), CrashSourceHost)
	later := CrashReportFileName(testTime(), CrashSourceHost)
	if !(earlier < later) {
		t.Fatalf("file names do not sort by time: %q !< %q", earlier, later)
	}
}

func TestRenderCrashReportKeepsDSHsSections(t *testing.T) {
	input := CrashReportInput{
		Source:          CrashSourceHost,
		Phase:           CrashPhaseStartup,
		Diagnostic:      "boom",
		RendererConsole: []string{"a.js:1 first", "b.js:2 second"},
		PID:             4242,
		App: CrashReportApp{
			Name: "ZeoKeel", Version: "0.1.0", Platform: "linux", Arch: "amd64",
			Runtime: "go 1.27 (wails v3)", Locale: "en",
		},
		Time: testTime(),
	}
	report := RenderCrashReport(input)
	for _, want := range []string{
		"time: 2026-12-03T13:45:01.234Z",
		"source: host",
		"phase: startup",
		"app: ZeoKeel 0.1.0",
		"platform: linux amd64",
		"runtime: go 1.27 (wails v3)",
		"locale: en",
		"shell pid: 4242",
		"--- error ---",
		"boom",
		"--- renderer console (error level, oldest first) ---",
		"a.js:1 first\nb.js:2 second",
	} {
		if !strings.Contains(report, want) {
			t.Fatalf("report is missing %q:\n%s", want, report)
		}
	}
	if strings.Contains(report, "host diagnostic") {
		t.Fatal("a report without a Host diagnostic must not print that section")
	}
	input.HostDiagnostic = "host said no"
	withHost := RenderCrashReport(input)
	if !strings.Contains(withHost, "--- host diagnostic (as reported by the Host) ---\nhost said no") {
		t.Fatalf("the Host diagnostic section is missing:\n%s", withHost)
	}
	if !strings.Contains(CrashReportInput{}.Diagnostic+RenderCrashReport(CrashReportInput{}),
		"no error-level renderer console output was captured") {
		t.Fatal("an empty console must be stated explicitly")
	}
}

func TestBoundedErrorSectionCutsOnRuneBoundaries(t *testing.T) {
	exact := strings.Repeat("x", ErrorSectionMaxChars)
	if got := BoundedErrorSection(exact); got != exact {
		t.Fatal("a section exactly at the budget must not be marked as cut")
	}
	long := strings.Repeat("错", ErrorSectionMaxChars+5)
	bounded := BoundedErrorSection(long)
	if !strings.Contains(bounded, "… (error section cut at 262144 characters)") {
		t.Fatalf("the cut notice is missing: %q", bounded[len(bounded)-80:])
	}
	if strings.ContainsRune(bounded, '\uFFFD') {
		t.Fatal("the cut split a multi-byte character")
	}
	if strings.Count(bounded, "错") != ErrorSectionMaxChars {
		t.Fatalf("kept %d characters; want %d", strings.Count(bounded, "错"), ErrorSectionMaxChars)
	}
}

func TestWriteCrashReportCreatesTheFileOnce(t *testing.T) {
	directory := t.TempDir()
	input := CrashReportInput{Source: CrashSourceMain, Diagnostic: "boom", Time: testTime()}
	path, err := WriteCrashReport(directory, input)
	if err != nil {
		t.Fatalf("WriteCrashReport: %v", err)
	}
	if filepath.Dir(path) != directory || filepath.Base(path) != CrashReportFileName(testTime(), CrashSourceMain) {
		t.Fatalf("report path = %q; want it inside %q", path, directory)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("report mode = %v; want 0600", info.Mode().Perm())
	}
	if _, err := WriteCrashReport(directory, input); err == nil {
		t.Fatal("a second report with the same name must not replace the first")
	}
}

func TestPruneCrashReportsKeepsTheNewestAndNothingElse(t *testing.T) {
	directory := t.TempDir()
	base := testTime()
	for index := 0; index < 12; index++ {
		at := base.Add(time.Duration(index) * time.Second)
		if _, err := WriteCrashReport(directory, CrashReportInput{Source: CrashSourceMain, Diagnostic: "x", Time: at}); err != nil {
			t.Fatalf("write %d: %v", index, err)
		}
	}
	keep := filepath.Join(directory, "notes.txt")
	if err := os.WriteFile(keep, []byte("keep me"), 0o600); err != nil {
		t.Fatalf("write notes: %v", err)
	}
	removed, err := PruneCrashReports(directory, CrashReportsRetained, func(error) {})
	if err != nil {
		t.Fatalf("PruneCrashReports: %v", err)
	}
	if removed != 2 {
		t.Fatalf("removed %d reports; want 2", removed)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	remaining := 0
	for _, entry := range entries {
		if entry.Name() == "notes.txt" {
			continue
		}
		if !crashReportName.MatchString(entry.Name()) {
			t.Fatalf("unexpected file %q", entry.Name())
		}
		remaining++
	}
	if remaining != CrashReportsRetained {
		t.Fatalf("kept %d reports; want %d", remaining, CrashReportsRetained)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("pruning removed an unrelated file: %v", err)
	}
	// The oldest report is the one that went first.
	if _, err := os.Stat(filepath.Join(directory, CrashReportFileName(base, CrashSourceMain))); !os.IsNotExist(err) {
		t.Fatal("the oldest report survived pruning")
	}
}

func TestPruneCrashReportsToleratesAMissingDirectory(t *testing.T) {
	removed, err := PruneCrashReports(filepath.Join(t.TempDir(), "absent"), 10, nil)
	if err != nil || removed != 0 {
		t.Fatalf("PruneCrashReports = %d, %v; want 0, nil", removed, err)
	}
}

func TestRendererConsoleTailDropsTheOldestLines(t *testing.T) {
	tail := NewRendererConsoleTail(10)
	tail.Push("1234")
	tail.Push("5678")
	if got := tail.Snapshot(); len(got) != 2 {
		t.Fatalf("snapshot = %v; want both lines", got)
	}
	tail.Push("90ab")
	tail.Push("cdef")
	want := []string{"90ab", "cdef"}
	if got := tail.Snapshot(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("snapshot = %v; want %v", got, want)
	}
	// One oversized line is kept whole rather than cut.
	tail.Push(strings.Repeat("y", 64))
	if got := tail.Snapshot(); len(got) != 1 || len(got[0]) != 64 {
		t.Fatalf("snapshot = %v; want the oversized line alone", got)
	}
	// The next line evicts the oversized one: only the head may be dropped, so
	// the oversized line goes first when a newer line arrives (DSH: same loop).
	tail.Push("z")
	if got := tail.Snapshot(); len(got) != 1 || got[0] != "z" {
		t.Fatalf("snapshot = %v; want the newest line alone", got)
	}
}

// TestCrashLogDirFollowsThePlatformConvention pins the directory the recovery
// dialog names: DSH writes reports to Electron's `app.getPath('logs')`, which is
// ~/Library/Logs/<name> on macOS and <user data>/logs elsewhere.
func TestCrashLogDirFollowsThePlatformConvention(t *testing.T) {
	data := filepath.Join("home", ".config", ProductName)
	home := filepath.Join("Users", "example")
	cases := []struct {
		goos string
		home string
		want string
	}{
		{"linux", home, filepath.Join(data, "logs")},
		{"windows", home, filepath.Join(data, "logs")},
		{"darwin", home, filepath.Join(home, "Library", "Logs", ProductName)},
		// A host without a resolvable home keeps the data-directory layout
		// instead of inventing an absolute path.
		{"darwin", "", filepath.Join(data, "logs")},
	}
	for _, tc := range cases {
		if got := CrashLogDir(data, tc.home, tc.goos); got != tc.want {
			t.Fatalf("CrashLogDir(%q, %q, %s) = %q; want %q", data, tc.home, tc.goos, got, tc.want)
		}
	}
}
