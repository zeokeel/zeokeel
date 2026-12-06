// Port of DSH apps/cli/src/startup-diagnostics.ts: save original startup
// diagnostics while keeping the terminal report concise.
//
// The report is a private, uniquely named file under `$ZEOKEEL_HOME/logs`
// holding a configuration-free snapshot of the failed startup; the terminal
// only sees the concise startup message and the file's path.
//
// Go deviation (PARITY.md): DSH renders the report body with Node's
// `util.inspect` (depth: null, showHidden: true), which prints JavaScript
// object internals and stack frames. Go errors carry neither, so the body
// keeps DSH's envelope — the warning line, the inspected object's key order
// and names, the file name and mode — and renders the diagnosis with a
// deterministic Go rendering instead.

package cli

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/zeokeel/zeokeel/packages/util/fsmode"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
)

// startupDiagnosticWarning opens every report; the values a failed plugin
// error may carry are not filtered.
const startupDiagnosticWarning = "WARNING: Raw diagnostics may contain configuration or credential values " +
	"from plugin errors. Review before sharing.\n\n"

// startupDiagnosticContext is the launcher-owned context: no environment
// values and no plugin configurations are collected.
type startupDiagnosticContext struct {
	// Home is the resolved Harness home.
	Home string
	// Version is the application version.
	Version string
	// Profile is the selected profile.
	Profile string
}

// reportStartupFailure prints the startup summary and saves the report. A
// failed write prints the full report instead of claiming a saved path.
//
// The returned error is non-nil only when the terminal write itself failed,
// which the caller reports as the launcher's failure (DSH lets the rejected
// stderr write propagate).
func reportStartupFailure(
	failure *appboot.StartupError,
	context startupDiagnosticContext,
	write func(text string) error,
	now time.Time,
) error {
	if failure == nil {
		return nil
	}
	if write == nil {
		write = func(string) error { return nil }
	}
	// Node's `toISOString()`: UTC with milliseconds and a trailing Z.
	timestamp := now.UTC().Format("2006-01-02T15:04:05.000") + "Z"
	report := startupDiagnosticWarning + renderStartupDiagnostic(timestamp, context, failure) + "\n"
	if err := write(failure.Message + "\n"); err != nil {
		return err
	}
	logDir := filepath.Join(context.Home, "logs")
	logPath := filepath.Join(logDir, "startup-"+strings.ReplaceAll(timestamp, ":", "-")+"-"+randomUUID()+".log")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return writeUnwritableReport(write, err, report)
	}
	// POSIX-mode call: on Windows it cannot express "owner-only", and a
	// diagnostic log that cannot be chmod'ed is still the log the operator
	// needs — failing here would hide the very problem it reports.
	if err := fsmode.Restrict(logDir, 0o700); err != nil {
		return writeUnwritableReport(write, err, report)
	}
	// O_EXCL is Node's `wx` flag: an existing name is an error, never an overwrite.
	file, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return writeUnwritableReport(write, err, report)
	}
	if _, err := file.WriteString(report); err != nil {
		file.Close()
		return writeUnwritableReport(write, err, report)
	}
	if err := file.Close(); err != nil {
		return writeUnwritableReport(write, err, report)
	}
	return write("\nFull diagnostics: " + logPath + "\n")
}

// writeUnwritableReport reports a save failure and prints the whole report,
// as DSH does.
func writeUnwritableReport(write func(string) error, cause error, report string) error {
	return write("\n" + Name + ": warning: could not write startup diagnostics: " + cause.Error() +
		"\nFull diagnostics:\n" + report)
}

// randomUUID renders a random version-4 UUID (Node `randomUUID`).
func randomUUID() string {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		// A missing UUID only needs to be unique enough for a file name.
		now := time.Now().UnixNano()
		for index := range bytes {
			bytes[index] = byte(now >> (8 * (index % 8)))
		}
	}
	bytes[6] = bytes[6]&0x0f | 0x40
	bytes[8] = bytes[8]&0x3f | 0x80
	encoded := hex.EncodeToString(bytes[:])
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32]
}

// renderStartupDiagnostic renders the inspected object: the launcher context
// plus the original error, with no configuration values.
func renderStartupDiagnostic(timestamp string, context startupDiagnosticContext, failure *appboot.StartupError) string {
	var b strings.Builder
	b.WriteString("{\n")
	writeInspected(&b, 1, "timestamp", quoteJS(timestamp))
	writeInspected(&b, 1, "dshVersion", quoteJS(context.Version))
	writeInspected(&b, 1, "nodeVersion", quoteJS(runtime.Version()))
	writeInspected(&b, 1, "platform", quoteJS(nodePlatformName()))
	writeInspected(&b, 1, "arch", quoteJS(nodeArchName()))
	writeInspected(&b, 1, "profile", quoteJS(context.Profile))
	b.WriteString("  error: StartupError ")
	b.WriteString(renderStartupError(failure, 1))
	b.WriteString("\n}")
	return b.String()
}

// renderStartupError renders the StartupError's inspected own fields.
func renderStartupError(failure *appboot.StartupError, depth int) string {
	var b strings.Builder
	indent := strings.Repeat("  ", depth)
	b.WriteString("{\n")
	writeInspected(&b, depth+1, "message", quoteJS(failure.Message))
	if len(failure.Entries) > 0 {
		b.WriteString(indent + "  entries: [\n")
		for _, entry := range failure.Entries {
			b.WriteString(indent + "    {\n")
			writeInspected(&b, depth+3, "id", quoteJS(entry.ID))
			writeInspected(&b, depth+3, "module", quoteJS(entry.Module))
			writeInspected(&b, depth+3, "required", strconv.FormatBool(entry.Required))
			writeInspected(&b, depth+3, "fiberState", strconv.Itoa(int(entry.FiberState)))
			b.WriteString(indent + "      outcome: {\n")
			writeInspected(&b, depth+4, "kind", quoteJS(outcomeKind(entry)))
			if len(entry.Outcome.Missing) > 0 {
				writeInspected(&b, depth+4, "missing", renderStringList(entry.Outcome.Missing))
			}
			if entry.Outcome.Err != nil {
				writeInspected(&b, depth+4, "error", quoteJS(entry.Outcome.Err.Error()))
			}
			b.WriteString(indent + "      }\n")
			b.WriteString(indent + "    },\n")
		}
		b.WriteString(indent + "  ],\n")
	} else {
		writeInspected(&b, depth+1, "entries", "[]")
	}
	if composition := failure.Composition; composition != nil {
		b.WriteString(indent + "  composition: {\n")
		b.WriteString(indent + "    plugins: [\n")
		for _, plugin := range composition.Plugins {
			b.WriteString(indent + "      {\n")
			writeInspected(&b, depth+3, "id", quoteJS(plugin.ID))
			writeInspected(&b, depth+3, "module", quoteJS(plugin.Module))
			writeInspected(&b, depth+3, "version", quoteJS(plugin.Version))
			writeInspected(&b, depth+3, "state", quoteJS(plugin.State))
			writeInspected(&b, depth+3, "source", quoteJS(plugin.Source))
			writeInspected(&b, depth+3, "missing", renderStringList(plugin.Missing))
			b.WriteString(indent + "      },\n")
		}
		b.WriteString(indent + "    ],\n")
		b.WriteString(indent + "    services: [\n")
		for _, service := range composition.Services {
			b.WriteString(indent + "      {\n")
			writeInspected(&b, depth+3, "consumer", quoteJS(service.Consumer))
			writeInspected(&b, depth+3, "service", quoteJS(service.Service))
			writeInspected(&b, depth+3, "providers", renderStringList(service.Providers))
			b.WriteString(indent + "      },\n")
		}
		b.WriteString(indent + "    ],\n")
		writeInspected(&b, depth+2, "omittedPlugins", strconv.Itoa(composition.OmittedPlugins))
		writeInspected(&b, depth+2, "omittedServices", strconv.Itoa(composition.OmittedServices))
		b.WriteString(indent + "  },\n")
	}
	writeInspected(&b, depth+1, "configurationPath", quoteJS(failure.ConfigurationPath))
	b.WriteString(indent + "}")
	return b.String()
}

// outcomeKind names an entry outcome the way DSH's diagnostic records it.
func outcomeKind(entry appboot.StartupEntryDiagnostic) string {
	if entry.Outcome.Err != nil {
		return "failed"
	}
	if entry.Outcome.Pending {
		return "pending"
	}
	if entry.Outcome.Missing != nil {
		return "pending"
	}
	return "inactive"
}

// writeInspected writes one `key: value,` line.
func writeInspected(b *strings.Builder, depth int, key, value string) {
	b.WriteString(strings.Repeat("  ", depth) + key + ": " + value + ",\n")
}

// renderStringList renders a JavaScript array of strings.
func renderStringList(values []string) string {
	if len(values) == 0 {
		return "[]"
	}
	quoted := make([]string, len(values))
	for index, value := range values {
		quoted[index] = quoteJS(value)
	}
	return "[ " + strings.Join(quoted, ", ") + " ]"
}

// quoteJS renders a string the way util.inspect renders one: single quotes,
// with the same escapes.
func quoteJS(value string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range value {
		switch r {
		case '\'':
			b.WriteString(`\'`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

// nodePlatformName is `process.platform`.
func nodePlatformName() string {
	switch runtime.GOOS {
	case "windows":
		return "win32"
	case "darwin":
		return "darwin"
	}
	return runtime.GOOS
}

// nodeArchName is `process.arch`.
func nodeArchName() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x64"
	}
	return runtime.GOARCH
}

// errStartupDiagnosticsUnavailable marks a report that could not be saved; the
// caller still exits with the startup failure.
var errStartupDiagnosticsUnavailable = errors.New("startup diagnostics unavailable")

var _ = fmt.Sprintf
