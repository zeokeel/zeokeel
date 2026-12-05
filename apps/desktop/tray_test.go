// Tray degradation (tray.go / tray_wiring.go): the probe is pure, the runtime
// classification is a pure function of the toolkit error, and the diagnostics
// record is written through the file-system seam.

package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// envMap builds a TrayEnvironment from a map.
func envMap(goos string, values map[string]string, bus pathSet) TrayEnvironment {
	return TrayEnvironment{
		GOOS: goos,
		Getenv: func(name string) string {
			return values[name]
		},
		FileExists: func(path string) bool {
			return bus[path]
		},
		UID: 1000,
	}
}

// pathSet is the set of existing paths.
type pathSet map[string]bool

func TestProbeTrayWithoutADisplayDegrades(t *testing.T) {
	probe := ProbeTray(envMap("linux", map[string]string{}, nil))
	if probe.Supported() || probe.Reason != TrayReasonNoDisplay {
		t.Fatalf("probe = %+v; want an unsupported session with %s", probe, TrayReasonNoDisplay)
	}
	if !strings.Contains(probe.Detail, "DISPLAY") {
		t.Fatalf("detail = %q; want the missing display named", probe.Detail)
	}
}

func TestProbeTrayWithoutASessionBusDegrades(t *testing.T) {
	probe := ProbeTray(envMap("linux", map[string]string{"DISPLAY": ":99"}, nil))
	if probe.Supported() || probe.Reason != TrayReasonNoSessionBus {
		t.Fatalf("probe = %+v; want an unsupported session with %s", probe, TrayReasonNoSessionBus)
	}
	if !strings.Contains(probe.Detail, "/run/user/1000/bus") {
		t.Fatalf("detail = %q; want the checked bus path", probe.Detail)
	}
}

func TestProbeTrayAcceptsASessionBusSocket(t *testing.T) {
	probe := ProbeTray(envMap("linux", map[string]string{"WAYLAND_DISPLAY": "wayland-0"}, pathSet{"/run/user/1000/bus": true}))
	if !probe.Supported() {
		t.Fatalf("probe = %+v; want a supported session", probe)
	}
	if !strings.Contains(probe.Detail, "wayland-0") || !strings.Contains(probe.Detail, "unix:path=/run/user/1000/bus") {
		t.Fatalf("detail = %q; want the display and bus facts", probe.Detail)
	}
	// DBUS_SESSION_BUS_ADDRESS wins over the socket check.
	probe = ProbeTray(envMap("linux", map[string]string{
		"DISPLAY":                  ":0",
		"DBUS_SESSION_BUS_ADDRESS": "unix:path=/tmp/bus",
	}, nil))
	if !probe.Supported() || !strings.Contains(probe.Detail, "unix:path=/tmp/bus") {
		t.Fatalf("probe = %+v; want the configured bus", probe)
	}
}

func TestProbeTrayHonoursTheOverride(t *testing.T) {
	off := ProbeTray(envMap("linux", map[string]string{TrayOverrideEnv: "off", "DISPLAY": ":0"}, pathSet{"/run/user/1000/bus": true}))
	if off.Supported() || off.Reason != TrayReasonDisabled {
		t.Fatalf("off probe = %+v; want a deliberate degradation", off)
	}
	on := ProbeTray(envMap("linux", map[string]string{TrayOverrideEnv: "on"}, nil))
	if !on.Supported() {
		t.Fatalf("on probe = %+v; want the override to force a tray", on)
	}
}

func TestProbeTrayPlatforms(t *testing.T) {
	for _, goos := range []string{"darwin", "windows"} {
		if probe := ProbeTray(envMap(goos, nil, nil)); !probe.Supported() {
			t.Fatalf("%s probe = %+v; want a native tray", goos, probe)
		}
	}
	if probe := ProbeTray(envMap("plan9", nil, nil)); probe.Supported() || probe.Reason != TrayReasonUnsupportedPlatform {
		t.Fatalf("plan9 probe = %+v; want an unsupported platform", probe)
	}
}

func TestClassifyTrayErrorRecognisesTheToolkitFailure(t *testing.T) {
	err := errors.New("systray error: failed to register: org.freedesktop.DBus.Error.ServiceUnknown")
	reason, ok := ClassifyTrayError(err)
	if !ok || reason != TrayReasonStatusNotifier {
		t.Fatalf("classification = %q %v; want a status-notifier failure", reason, ok)
	}
	if _, ok := ClassifyTrayError(errors.New("webview failed to load")); ok {
		t.Fatal("an unrelated toolkit error must not mean a missing tray")
	}
	if _, ok := ClassifyTrayError(nil); ok {
		t.Fatal("a nil error is not a tray failure")
	}
}

func TestTrayFallbackMenuKeepsTheTrayActions(t *testing.T) {
	items := TrayFallbackMenu(DefaultMessages)
	if len(items) != 3 || items[0].Action != ActionFocusWindow || !items[1].Separator || items[2].Role != RoleQuit {
		t.Fatalf("fallback = %+v; want open, separator, quit", items)
	}
}

func TestWithTrayFallbackAppendsToTheApplicationMenu(t *testing.T) {
	template := BuildMenu("linux", DefaultMessages, MenuState{})
	merged := withTrayFallback(template, DefaultMessages)
	if len(merged[0].Submenu) != len(template[0].Submenu)+4 {
		t.Fatalf("application submenu grew from %d to %d; want a separator and three tray actions",
			len(template[0].Submenu), len(merged[0].Submenu))
	}
	tail := merged[0].Submenu[len(merged[0].Submenu)-3:]
	if tail[0].Action != ActionFocusWindow || tail[2].Role != RoleQuit {
		t.Fatalf("fallback tail = %+v; want the tray's open and quit", tail)
	}
	if len(template[0].Submenu) >= len(merged[0].Submenu) {
		t.Fatal("withTrayFallback mutated the template it was given")
	}
	// A platform without an application menu still gets the actions.
	windows := withTrayFallback(BuildMenu("windows", DefaultMessages, MenuState{}), DefaultMessages)
	if len(windows) != 2+3 {
		t.Fatalf("windows fallback = %+v; want the hidden devtools entries plus the tray actions", windows)
	}
	if empty := withTrayFallback(nil, DefaultMessages); len(empty) != 3 {
		t.Fatalf("empty template fallback = %+v", empty)
	}
}

func TestWriteTrayDiagnosticsRecordsTheEnvironment(t *testing.T) {
	dir := t.TempDir()
	env := envMap("linux", map[string]string{
		"DISPLAY":             ":99",
		"XDG_CURRENT_DESKTOP": "GNOME",
	}, nil)
	probe := TrayProbe{Reason: TrayReasonStatusNotifier, Detail: "systray error: failed to register"}
	path := TrayDiagnosticsPath(dir)
	record := NewTrayDiagnostics(env, probe, time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC))
	if err := WriteTrayDiagnostics(nil, path, record); err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(dir, "diagnostics", "tray.json") {
		t.Fatalf("path = %q; want diagnostics/tray.json under the shell data directory", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var decoded TrayDiagnostics
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("diagnostics are not JSON: %v\n%s", err, data)
	}
	if decoded.Platform != "linux" || decoded.Reason != TrayReasonStatusNotifier ||
		decoded.Display != ":99" || decoded.Desktop != "GNOME" ||
		!decoded.FallbackMenu || decoded.RecordedAt != "2026-12-03T12:00:00Z" {
		t.Fatalf("diagnostics = %+v; want the recorded environment", decoded)
	}
	if decoded.Support != TrayStateDegraded {
		t.Fatalf("support = %q; want %q", decoded.Support, TrayStateDegraded)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("diagnostics mode = %v; want 0600", info.Mode().Perm())
	}
}

func TestWriteTrayDiagnosticsReportsWriteFailures(t *testing.T) {
	fs := newFakeUpdateFS()
	fs.failWrite = func(string, []byte, os.FileMode) error { return errors.New("read-only home") }
	record := NewTrayDiagnostics(envMap("linux", nil, nil), TrayProbe{Reason: TrayReasonNoDisplay}, time.Now())
	err := WriteTrayDiagnostics(fs, "/data/ZeoKeel/diagnostics/tray.json", record)
	if err == nil || !strings.Contains(err.Error(), "read-only home") {
		t.Fatalf("error = %v; want the write failure", err)
	}
}
