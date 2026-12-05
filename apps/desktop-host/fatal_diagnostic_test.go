// Port of DSH apps/desktop-host/tests/fatal-diagnostic.spec.ts.
//
// The reference spec boots a real plugin failure to prove the report keeps the
// Loader evidence after disposal; Go's boot path has its own startup-diag
// tests (packages/boot/app-boot/app_boot_test.go), so these cases pin the
// formatting contract: the selected metadata is present, arbitrary plugin
// config is absent, every bound holds, and truncation keeps Unicode valid.

package desktophost

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	cordis "github.com/zeokeel/zeokeel-kernel"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
)

// startupFailure builds a StartupError with one failed and one pending entry,
// the same shape DSH's boot audit produces.
func startupFailure(message string) *appboot.StartupError {
	return &appboot.StartupError{
		Message: message,
		Entries: []appboot.StartupEntryDiagnostic{
			{ID: "agent-loop", Module: "@deepseek-ai/dsh-agent-loop", Required: true,
				FiberState: cordis.Loading,
				Outcome:    appboot.Outcome{Err: errors.New("qualification-initialize-failure"), Phase: "activate"}},
			{ID: "waiting-entry", Module: "./waiting.mjs", Required: true,
				FiberState: cordis.Pending,
				Outcome:    appboot.Outcome{Pending: true, Missing: []string{"agents", "sessions"}}},
		},
		ConfigurationPath: "/profile/cordis.yml",
		Composition: &appboot.StartupCompositionDiagnostic{
			Services:       []appboot.StartupServiceState{{Consumer: "agent-loop", Service: "agents"}},
			OmittedPlugins: 0, OmittedServices: 0,
			Plugins: []appboot.StartupPluginState{
				{ID: "agent-loop", Module: "@deepseek-ai/dsh-agent-loop", Version: "1.0.0", State: "failed",
					Source: "/profile/cordis.yml"},
			},
		},
	}
}

func TestFatalDiagnosticKeepsStartupEvidence(t *testing.T) {
	failure := startupFailure("required plugin did not activate")
	report := FormatFatalDiagnostic(fmt.Errorf("Host startup failed: %w", failure))
	for _, want := range []string{
		"Host startup failed",
		"qualification-initialize-failure",
		"Configuration file: /profile/cordis.yml",
		"--- startup entries ---",
		"@deepseek-ai/dsh-agent-loop",
		`"missing":["agents","sessions"]`,
		`"required":true`,
		"--- startup composition ---",
		`"consumer":"agent-loop","service":"agents","providers":[]`,
		`"version":"1.0.0"`,
		"Omitted plugin rows: 0; omitted missing-service observations: 0.",
	} {
		if !strings.Contains(report, want) {
			t.Fatalf("report is missing %q:\n%s", want, report)
		}
	}
}

func TestFatalDiagnosticMarksCompositionUnavailable(t *testing.T) {
	failure := startupFailure("startup audit failed")
	failure.Composition = nil
	report := FormatFatalDiagnostic(failure)
	if !strings.Contains(report, "Startup composition diagnostic unavailable.") {
		t.Fatalf("report did not announce the missing composition:\n%s", report)
	}
}

func TestFatalDiagnosticMarksTruncationWithinTheCompleteBudget(t *testing.T) {
	report := FormatFatalDiagnostic(errors.New(strings.Repeat("😀", MaxFatalDiagnosticChars)))
	if len(report) > MaxFatalDiagnosticChars {
		t.Fatalf("report length = %d; want <= %d", len(report), MaxFatalDiagnosticChars)
	}
	if !strings.Contains(report, "Host diagnostic truncated at 65536 characters") {
		t.Fatalf("report is missing the truncation notice:\n%s", tail(report, 200))
	}
	if !utf8.ValidString(report) {
		t.Fatal("truncation split a rune")
	}
}

func TestFatalDiagnosticKeepsMissingServiceEvidenceAheadOfTruncation(t *testing.T) {
	failure := startupFailure(strings.Repeat("failure ", 2000))
	failure.Composition = &appboot.StartupCompositionDiagnostic{
		Services:        []appboot.StartupServiceState{{Consumer: "agent-loop", Service: "agents"}},
		OmittedPlugins:  3,
		OmittedServices: 2,
		Plugins:         make([]appboot.StartupPluginState, 0, 256),
	}
	for index := 0; index < 256; index++ {
		failure.Composition.Plugins = append(failure.Composition.Plugins, appboot.StartupPluginState{
			ID: fmt.Sprintf("plugin-%d", index), Module: strings.Repeat("long-package-name", 30),
			Version: "1.0.0", State: "disabled", Source: "/profile/cordis.yml",
		})
	}
	report := FormatFatalDiagnostic(failure)
	for _, want := range []string{
		"original error truncated at 8192 characters",
		"Configuration file: /profile/cordis.yml",
		"waiting-entry",
		`"consumer":"agent-loop","service":"agents","providers":[]`,
		"Omitted plugin rows: 3; omitted missing-service observations: 2.",
		`"source":"/profile/cordis.yml"`,
	} {
		if !strings.Contains(report, want) {
			t.Fatalf("report is missing %q", want)
		}
	}
	if len(report) > MaxFatalDiagnosticChars {
		t.Fatalf("report length = %d; want <= %d", len(report), MaxFatalDiagnosticChars)
	}
}

func TestFatalDiagnosticRetainsCompositionAfterManyEntries(t *testing.T) {
	entries := make([]appboot.StartupEntryDiagnostic, 0, 256)
	for index := 0; index < 256; index++ {
		entries = append(entries, appboot.StartupEntryDiagnostic{
			ID: fmt.Sprintf("pending-%d", index), Module: strings.Repeat("module", 60), Required: true,
			FiberState: cordis.Pending, Outcome: appboot.Outcome{Pending: true, Missing: []string{"agents"}},
		})
	}
	failure := &appboot.StartupError{
		Message: "startup failed", Entries: entries, ConfigurationPath: "/profile/cordis.yml",
		Composition: &appboot.StartupCompositionDiagnostic{
			Services: []appboot.StartupServiceState{{Consumer: "consumer", Service: "agents"}},
			Plugins: []appboot.StartupPluginState{
				{ID: "provider", Module: "example", Version: "1.0.0", State: "active", Source: "/profile/cordis.yml"},
			},
		},
	}
	report := FormatFatalDiagnostic(failure)
	for _, want := range []string{
		"Configuration file: /profile/cordis.yml",
		"startup entries truncated",
		`"consumer":"consumer","service":"agents","providers":[]`,
		`"version":"1.0.0"`,
	} {
		if !strings.Contains(report, want) {
			t.Fatalf("report is missing %q", want)
		}
	}
	if len(report) > MaxFatalDiagnosticChars {
		t.Fatalf("report length = %d; want <= %d", len(report), MaxFatalDiagnosticChars)
	}
}

// cyclicError references itself as its cause, the Go analogue of the spec's
// AggregateError that contains itself.
type cyclicError struct {
	message string
	cause   error
}

func (e *cyclicError) Error() string { return e.message }
func (e *cyclicError) Unwrap() error { return e.cause }

func TestFatalDiagnosticTerminatesCyclicCauses(t *testing.T) {
	cycle := &cyclicError{message: "cycle"}
	cycle.cause = cycle
	report := FormatFatalDiagnostic(cycle)
	if !strings.Contains(report, "cycle") {
		t.Fatalf("report = %q; want the cycle message", report)
	}
}

func TestFatalDiagnosticRendersNil(t *testing.T) {
	if got := FormatFatalDiagnostic(nil); got != "Error: <nil>" {
		t.Fatalf("FormatFatalDiagnostic(nil) = %q", got)
	}
}

// tail returns the last n bytes for failure messages.
func tail(text string, n int) string {
	if len(text) <= n {
		return text
	}
	return text[len(text)-n:]
}
