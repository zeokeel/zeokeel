// Port of DSH apps/desktop/src/crash-report.ts and the report half of
// src/fatal-recovery.ts.
//
// DSH writes one crash-report file per fatal Desktop failure before it shows
// the recovery dialog, so the dialog can name the file: the dialog shows only
// the tail of the error while the file holds the whole diagnostic. Reports are
// plain text under the application's logs directory, named by time and source,
// and only the newest ten are kept; pruning touches nothing else in that
// directory.
//
// Go deviation (PARITY.md): the file keeps DSH's section layout and budgets,
// but the "electron"/"node" header lines name the Go runtime and toolkit
// instead ("runtime"), and the error section is the Go error rendering
// (type: message, then the cause chain) rather than `util.inspect`.

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// CrashReportSource says where a fatal failure surfaced.
type CrashReportSource string

// Crash report sources (DSH `CrashReportSource`).
const (
	CrashSourceHost     CrashReportSource = "host"
	CrashSourceWebBoot  CrashReportSource = "web-boot"
	CrashSourceRenderer CrashReportSource = "renderer"
	CrashSourceMain     CrashReportSource = "main"
)

// CrashReportPhase says whether the Host had reached ready.
type CrashReportPhase string

// Crash report phases (DSH `CrashReportPhase`).
const (
	CrashPhaseStartup CrashReportPhase = "startup"
	CrashPhaseRunning CrashReportPhase = "running"
)

// Crash report budgets (DSH crash-report.ts constants).
const (
	// CrashReportPrefix is the file name prefix every report shares.
	CrashReportPrefix = "crash-"
	// CrashReportsRetained is how many reports survive pruning.
	CrashReportsRetained = 10
	// RendererConsoleMaxBytes caps the retained renderer console output.
	RendererConsoleMaxBytes = 64 * 1024
	// ErrorSectionMaxChars caps the rendered error section.
	ErrorSectionMaxChars = 256 * 1024
)

// crashReportName matches the generated names exactly, so pruning only ever
// removes files this package wrote.
var crashReportName = regexp.MustCompile(`^crash-\d{4}-\d{2}-\d{2}T\d{2}-\d{2}-\d{2}-\d{3}Z-(?:host|web-boot|renderer|main)\.log$`)

// CrashReportApp is the fact header of one report.
type CrashReportApp struct {
	// Name is the product name.
	Name string
	// Version is the shell version.
	Version string
	// Platform is the operating system (runtime.GOOS).
	Platform string
	// Arch is the machine architecture (runtime.GOARCH).
	Arch string
	// Runtime names the language runtime and window toolkit; DSH reports the
	// Electron and Node versions here instead.
	Runtime string
	// Locale is the shell's locale identifier; empty when the shell renders
	// one fixed catalog (see messages.go).
	Locale string
}

// CrashReportInput is one fatal failure and its context.
type CrashReportInput struct {
	// Source is where the failure surfaced.
	Source CrashReportSource
	// Phase is whether the Host was ready.
	Phase CrashReportPhase
	// Diagnostic is the rendered error (see BoundedErrorSection).
	Diagnostic string
	// HostDiagnostic is the Host's own inspected error, when it reported one
	// before exiting.
	HostDiagnostic string
	// RendererConsole is the captured error-level renderer output, oldest
	// first.
	RendererConsole []string
	// PID is the shell process id.
	PID int
	// App is the fact header.
	App CrashReportApp
	// Time is the failure time.
	Time time.Time
}

// CrashReportFileName is the file name of one report: sortable by time, then
// the source (DSH `crashReportFileName`).
func CrashReportFileName(at time.Time, source CrashReportSource) string {
	stamp := at.UTC().Format("2006-01-02T15:04:05.000Z")
	stamp = strings.NewReplacer(":", "-", ".", "-").Replace(stamp)
	return CrashReportPrefix + stamp + "-" + string(source) + ".log"
}

// BoundedErrorSection caps one rendered error at ErrorSectionMaxChars and
// marks the cut, matching DSH's bounded `util.inspect` section.
func BoundedErrorSection(rendered string) string {
	if utf8.RuneCountInString(rendered) <= ErrorSectionMaxChars {
		return rendered
	}
	return fmt.Sprintf("%s\n… (error section cut at %d characters)",
		truncateRunes(rendered, ErrorSectionMaxChars), ErrorSectionMaxChars)
}

// RenderCrashReport renders one report as plain text: a header of facts, the
// error section, the Host's own diagnostic when there is one, and the renderer
// console tail.
func RenderCrashReport(input CrashReportInput) string {
	header := []string{
		fmt.Sprintf("time: %s", input.Time.UTC().Format("2006-01-02T15:04:05.000Z")),
		fmt.Sprintf("source: %s", input.Source),
		fmt.Sprintf("phase: %s", input.Phase),
		fmt.Sprintf("app: %s %s", input.App.Name, input.App.Version),
		fmt.Sprintf("platform: %s %s", input.App.Platform, input.App.Arch),
		fmt.Sprintf("runtime: %s", input.App.Runtime),
		fmt.Sprintf("locale: %s", input.App.Locale),
		fmt.Sprintf("shell pid: %d", input.PID),
	}
	console := "(no error-level renderer console output was captured)"
	if len(input.RendererConsole) > 0 {
		console = strings.Join(input.RendererConsole, "\n")
	}
	lines := []string{
		strings.Join(header, "\n"),
		"",
		"--- error ---",
		input.Diagnostic,
		"",
	}
	if input.HostDiagnostic != "" {
		lines = append(lines,
			"--- host diagnostic (as reported by the Host) ---",
			input.HostDiagnostic,
			"")
	}
	lines = append(lines,
		"--- renderer console (error level, oldest first) ---",
		console,
		"")
	return strings.Join(lines, "\n")
}

// WriteCrashReport writes one report into directory, creating it when absent.
//
// The write never replaces an existing file (`O_EXCL`): reports are only ever
// added. A failure is returned to the caller, which continues without a file
// rather than failing over a diagnostic aid.
func WriteCrashReport(directory string, input CrashReportInput) (string, error) {
	path := filepath.Join(directory, CrashReportFileName(input.Time, input.Source))
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return "", err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := file.WriteString(RenderCrashReport(input)); err != nil {
		_ = file.Close()
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	return path, nil
}

// PruneCrashReports deletes the oldest reports beyond retained, judged by file
// name order, and leaves every other file in the directory alone.
//
// A missing directory is not a failure, and each unlink failure is reported
// through warn so one stale file cannot stop the rest of the pruning.
func PruneCrashReports(directory string, retained int, warn func(error)) (removed int, err error) {
	entries, readErr := os.ReadDir(directory)
	if readErr != nil {
		if os.IsNotExist(readErr) {
			return 0, nil
		}
		return 0, readErr
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !crashReportName.MatchString(entry.Name()) {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	excess := len(names) - retained
	if excess <= 0 {
		return 0, nil
	}
	for _, name := range names[:excess] {
		if removeErr := os.Remove(filepath.Join(directory, name)); removeErr != nil {
			if warn != nil {
				warn(removeErr)
			}
			continue
		}
		removed++
	}
	return removed, nil
}

// RendererConsoleTail keeps a byte-bounded tail of error-level console lines.
//
// Lines are dropped from the head once the retained total exceeds the cap; one
// oversized line is kept whole so a long stack is never cut mid-line.
type RendererConsoleTail struct {
	maxBytes int
	lines    []string
	bytes    int
}

// NewRendererConsoleTail keeps up to maxBytes of console output; a
// non-positive cap means RendererConsoleMaxBytes.
func NewRendererConsoleTail(maxBytes int) *RendererConsoleTail {
	if maxBytes <= 0 {
		maxBytes = RendererConsoleMaxBytes
	}
	return &RendererConsoleTail{maxBytes: maxBytes}
}

// Push appends one console line.
func (t *RendererConsoleTail) Push(line string) {
	t.lines = append(t.lines, line)
	t.bytes += len(line)
	for len(t.lines) > 1 && t.bytes > t.maxBytes {
		t.bytes -= len(t.lines[0])
		t.lines = t.lines[1:]
	}
}

// Snapshot returns the retained lines, oldest first.
func (t *RendererConsoleTail) Snapshot() []string {
	return append([]string(nil), t.lines...)
}

// DefaultCrashReportApp is the fact header for the running shell.
func DefaultCrashReportApp(locale string) CrashReportApp {
	return CrashReportApp{
		Name:     ProductName,
		Version:  ProductVersion,
		Platform: runtime.GOOS,
		Arch:     runtime.GOARCH,
		Runtime:  fmt.Sprintf("go %s (wails v3)", strings.TrimPrefix(runtime.Version(), "go")),
		Locale:   locale,
	}
}

// CrashLogDir is the user-visible report directory: DSH writes crash reports
// into Electron's `app.getPath('logs')`, which is the platform-conventional
// logs location — `~/Library/Logs/<name>` on macOS, `<user data>/logs`
// elsewhere. Keeping the macOS path conventional matters because the recovery
// dialog shows the report path and the support flow asks the user to open it.
func CrashLogDir(shellDataDir, homeDir, goos string) string {
	if goos == "darwin" && homeDir != "" {
		return filepath.Join(homeDir, "Library", "Logs", ProductName)
	}
	return filepath.Join(shellDataDir, "logs")
}

// truncateRunes keeps the first n runes of s.
func truncateRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	count := 0
	for index := range s {
		if count == n {
			return s[:index]
		}
		count++
	}
	return s
}
