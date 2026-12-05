// Tests for the startup-diagnostics report (DSH apps/cli/src/startup-diagnostics.ts):
// the terminal keeps the concise startup message, and a private report lands
// under the Harness home's `logs` directory (0700) with mode 0600 and DSH's
// warning line, envelope fields, and file name.

package cli

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
)

// failedStartup is a StartupError with one failed and one pending entry plus a
// captured composition.
func failedStartup() *appboot.StartupError {
	return &appboot.StartupError{
		Message: "zeokeel: startup failed: 1 required plugin did not activate",
		Entries: []appboot.StartupEntryDiagnostic{
			{
				ID: "session", Module: "@deepseek-ai/dsh-session", Required: true, FiberState: cordis.Failed,
				Outcome: appboot.Outcome{Err: errors.New("no persistence service"), Phase: "activate"},
			},
			{
				ID: "hmr", Module: "@deepseek-ai/dsh-hmr", FiberState: cordis.Pending,
				Outcome: appboot.Outcome{Pending: true, Missing: []string{"loader", "profileContext"}},
			},
		},
		Composition: &appboot.StartupCompositionDiagnostic{
			Plugins: []appboot.StartupPluginState{
				{ID: "session", Module: "@deepseek-ai/dsh-session", Version: "unknown", State: "failed",
					Source: "embedded:dist/bundles"},
			},
			Services: []appboot.StartupServiceState{
				{Consumer: "hmr", Service: "loader"},
			},
			OmittedPlugins: 2, OmittedServices: 3,
		},
		ConfigurationPath: "/tmp/home/profiles/web/cordis.yml",
	}
}

func TestStartupFailureSavesAPrivateReport(t *testing.T) {
	home := t.TempDir()
	var output strings.Builder
	now := time.Date(2026, 12, 3, 13, 45, 0, 250_000_000, time.UTC)
	write := func(text string) error { output.WriteString(text); return nil }
	if err := reportStartupFailure(failedStartup(), startupDiagnosticContext{
		Home: home, Version: "0.2.3-alpha.3", Profile: "web",
	}, write, now); err != nil {
		t.Fatal(err)
	}
	text := output.String()
	if !strings.HasPrefix(text, "zeokeel: startup failed: 1 required plugin did not activate\n") {
		t.Fatalf("the concise message does not lead:\n%s", text)
	}
	logDir := filepath.Join(home, "logs")
	info, err := os.Stat(logDir)
	if err != nil {
		t.Fatalf("no logs directory: %v", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("logs mode %v, want 0700", info.Mode().Perm())
	}
	dirEntries, err := os.ReadDir(logDir)
	if err != nil || len(dirEntries) != 1 {
		t.Fatalf("%d log files (err %v)", len(dirEntries), err)
	}
	name := dirEntries[0].Name()
	pattern := regexp.MustCompile(`^startup-2026-12-03T13-45-00\.250Z-[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}\.log$`)
	if !pattern.MatchString(name) {
		t.Fatalf("report name %q does not match DSH's `startup-<timestamp>-<uuid>.log`", name)
	}
	if !strings.Contains(text, "\nFull diagnostics: "+filepath.Join(logDir, name)+"\n") {
		t.Fatalf("the printed path is missing:\n%s", text)
	}
	fileInfo, err := os.Stat(filepath.Join(logDir, name))
	if err != nil {
		t.Fatal(err)
	}
	if fileInfo.Mode().Perm() != 0o600 {
		t.Fatalf("report mode %v, want 0600", fileInfo.Mode().Perm())
	}
	reportBytes, err := os.ReadFile(filepath.Join(logDir, name))
	if err != nil {
		t.Fatal(err)
	}
	report := string(reportBytes)
	if !strings.HasPrefix(report, "WARNING: Raw diagnostics may contain configuration or credential values "+
		"from plugin errors. Review before sharing.\n\n{\n") {
		t.Fatalf("the report does not open with DSH's warning line and object:\n%.300s", report)
	}
	for _, line := range []string{
		"  timestamp: '2026-12-03T13:45:00.250Z',",
		"  dshVersion: '0.2.3-alpha.3',",
		"  platform: '" + nodePlatformName() + "',",
		"  arch: '" + nodeArchName() + "',",
		"  profile: 'web',",
		"  error: StartupError {",
		"    message: 'zeokeel: startup failed: 1 required plugin did not activate',",
		"      id: 'session',",
		"      module: '@deepseek-ai/dsh-session',",
		"      required: true,",
		"        kind: 'failed',",
		"        error: 'no persistence service',",
		"        kind: 'pending',",
		"        missing: [ 'loader', 'profileContext' ],",
		"  composition: {",
		"    omittedPlugins: 2,",
		"    omittedServices: 3,",
		"  configurationPath: '/tmp/home/profiles/web/cordis.yml',",
	} {
		if !strings.Contains(report, line+"\n") {
			t.Fatalf("the report lost %q:\n%s", line, report)
		}
	}
	// Nothing credential-like: the context carries no environment values.
	if strings.Contains(report, "TOKEN") || strings.Contains(report, "PASSWORD") {
		t.Fatalf("the report carries an environment value:\n%s", report)
	}
	if !strings.Contains(report, "nodeVersion: 'go") {
		t.Fatalf("the report does not name the runtime:\n%.200s", report)
	}
}

func TestStartupFailurePrintsTheReportWhenItCannotBeSaved(t *testing.T) {
	home := t.TempDir()
	// A file where the logs directory belongs makes the save fail.
	if err := os.WriteFile(filepath.Join(home, "logs"), []byte("not a directory\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	write := func(text string) error { output.WriteString(text); return nil }
	if err := reportStartupFailure(failedStartup(), startupDiagnosticContext{
		Home: home, Version: "1.0.0", Profile: "web",
	}, write, time.Now()); err != nil {
		t.Fatal(err)
	}
	text := output.String()
	if strings.Contains(text, "Full diagnostics: "+filepath.Join(home, "logs")) {
		t.Fatalf("a failed save still claimed a path:\n%s", text)
	}
	if !strings.Contains(text, "\nzeokeel: warning: could not write startup diagnostics: ") ||
		!strings.Contains(text, "\nFull diagnostics:\nWARNING: Raw diagnostics") {
		t.Fatalf("the failure path did not print the whole report:\n%.400s", text)
	}
}
