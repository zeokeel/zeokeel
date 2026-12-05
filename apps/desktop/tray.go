// Port of the tray half of DSH apps/desktop/src/tray.ts (DesktopTray) for the
// sessions Linux cannot always host a tray icon in.
//
// DSH builds an Electron `Tray` object. Electron's Linux backend falls back to a
// StatusNotifier/AppIndicator item and, when the desktop has no status-notifier
// host (a bare X server, a minimal window manager, a rack session, an xvfb test
// run), the icon simply never appears: the window is then the only surface and
// the tray's actions become unreachable. Wails behaves the same way, so the Go
// shell makes the degradation explicit instead of silent:
//
//   - before the window exists, TrayProbe classifies the session from the
//     environment (display, D-Bus session bus, explicit override) so the shell
//     knows up front whether to build a tray at all;
//   - the toolkit's own registration failure (Wails reports it through
//     application.Options.ErrorHandler: "systray error: failed to register")
//     flips the shell to degraded mode at run time, even when the environment
//     looked usable;
//   - in degraded mode the tray's user-visible actions (Open, Quit) are appended
//     to the application menu, so the window stays the only surface but nothing
//     becomes unreachable (TrayFallbackMenu);
//   - every decision is recorded in <shell data>/diagnostics/tray.json and on
//     stderr, with the exact environment facts, so a user can report why their
//     tray is missing.
//
// Platform difference: DSH has no equivalent. Electron either shows the tray or
// silently drops it; there is no supported "degraded" mode and no diagnostics
// file. This is a Go/Wails necessity (the same StatusNotifier requirement, no
// toolkit hook to ask "is the host there?"), documented in PARITY.md.

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// TraySupport is the probe's verdict for one session.
type TraySupport string

// Probe verdicts.
const (
	// TraySupported reports a session a tray icon can be registered in (the
	// toolkit may still fail at run time; that is what the error hook is for).
	TraySupported TraySupport = "supported"
	// TrayUnsupported reports a session with no tray host at all.
	TrayUnsupported TraySupport = "unsupported"
)

// Tray degradation reasons (stable machine codes written to the diagnostics
// file; the human sentence lives in Detail).
const (
	// TrayReasonNoDisplay: no X11 or Wayland display.
	TrayReasonNoDisplay = "no-display"
	// TrayReasonNoSessionBus: no D-Bus session bus to register on.
	TrayReasonNoSessionBus = "no-session-bus"
	// TrayReasonUnsupportedPlatform: a platform the shell has no tray on.
	TrayReasonUnsupportedPlatform = "unsupported-platform"
	// TrayReasonDisabled: ZEOKEEL_DESKTOP_TRAY=off.
	TrayReasonDisabled = "disabled-by-user"
	// TrayReasonStatusNotifier: the toolkit could not reach
	// org.kde.StatusNotifierWatcher when the tray started.
	TrayReasonStatusNotifier = "status-notifier-unavailable"
)

// TrayStateDegraded is the effective state a diagnostics record describes: the
// shell runs with a window and an application menu, without a tray.
const TrayStateDegraded = "degraded"

// TrayOverrideEnv turns tray probing into a decision: `on` builds the tray
// regardless of the probe (for manual verification), `off` degrades the shell
// on purpose. Any other value keeps the probe.
const TrayOverrideEnv = "ZEOKEEL_DESKTOP_TRAY"

// TrayEnvironment are the facts the probe reads. It is a struct of seams so the
// classification is testable on any machine.
type TrayEnvironment struct {
	// GOOS selects the platform rules; empty means the runtime.
	GOOS string
	// Getenv reads one variable; nil uses os.Getenv.
	Getenv func(string) string
	// FileExists reports a readable socket; nil uses os.Stat.
	FileExists func(string) bool
	// UID is the user whose session bus path is checked.
	UID int
}

// TrayProbe is the classification of one session.
type TrayProbe struct {
	// Support is the verdict.
	Support TraySupport
	// Reason is the machine code, empty when supported.
	Reason string
	// Detail is the human sentence (environment facts included).
	Detail string
}

// Supported reports whether the shell should build a tray.
func (p TrayProbe) Supported() bool { return p.Support == TraySupported }

// ProbeTray classifies the session. It answers "does this desktop provide a
// status area the shell can register in", not "will registration succeed": the
// only authoritative answer is the toolkit's, and TrayProbe keeps the shell from
// even trying when the session cannot host an icon.
func ProbeTray(env TrayEnvironment) TrayProbe {
	goos := env.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	getenv := env.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	exists := env.FileExists
	if exists == nil {
		exists = pathExists
	}
	switch strings.ToLower(strings.TrimSpace(getenv(TrayOverrideEnv))) {
	case "on", "1", "true":
		return TrayProbe{Support: TraySupported, Detail: "tray enabled by " + TrayOverrideEnv}
	case "off", "0", "false":
		return TrayProbe{
			Support: TrayUnsupported,
			Reason:  TrayReasonDisabled,
			Detail:  TrayOverrideEnv + "=off; the tray is disabled and its actions moved to the application menu",
		}
	}
	switch goos {
	case "darwin", "windows":
		return TrayProbe{Support: TraySupported, Detail: "the platform hosts a tray natively"}
	case "linux":
		display := getenv("DISPLAY")
		wayland := getenv("WAYLAND_DISPLAY")
		if display == "" && wayland == "" {
			return TrayProbe{
				Support: TrayUnsupported,
				Reason:  TrayReasonNoDisplay,
				Detail:  "no DISPLAY or WAYLAND_DISPLAY; there is no desktop session to put an icon in",
			}
		}
		bus := strings.TrimSpace(getenv("DBUS_SESSION_BUS_ADDRESS"))
		busPath := ""
		if bus == "" {
			busPath = fmt.Sprintf("/run/user/%d/bus", env.UID)
			if !exists(busPath) {
				return TrayProbe{
					Support: TrayUnsupported,
					Reason:  TrayReasonNoSessionBus,
					Detail:  "no DBUS_SESSION_BUS_ADDRESS and no " + busPath + "; a tray icon needs a D-Bus session bus",
				}
			}
			bus = "unix:path=" + busPath
		}
		return TrayProbe{
			Support: TraySupported,
			Detail:  fmt.Sprintf("display=%s session-bus=%s; registration targets org.kde.StatusNotifierWatcher", firstNonEmpty(display, wayland), bus),
		}
	}
	return TrayProbe{
		Support: TrayUnsupported,
		Reason:  TrayReasonUnsupportedPlatform,
		Detail:  "the shell has no tray backend on " + goos,
	}
}

// firstNonEmpty returns the first non-empty value.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// pathExists reports one existing path.
func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// ClassifyTrayError reports whether a toolkit error means "no status area".
//
// Wails surfaces the Linux tray's D-Bus failure as
// `systray error: failed to register: …` through ErrorHandler; the same shape
// covers a bus that disappeared after the probe ran. Other toolkit errors are
// left to the shell's generic error path.
func ClassifyTrayError(err error) (reason string, ok bool) {
	if err == nil {
		return "", false
	}
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "systray error"):
		return TrayReasonStatusNotifier, true
	case strings.Contains(message, "statusnotifierwatcher"):
		return TrayReasonStatusNotifier, true
	case strings.Contains(message, "failed to register") && strings.Contains(message, "tray"):
		return TrayReasonStatusNotifier, true
	}
	return "", false
}

// TrayFallbackMenu is what the tray offered, as application-menu items, for
// sessions without a tray: bring the window up, then quit through the same
// confirmation as every other quit entry.
func TrayFallbackMenu(messages Messages) []MenuItem {
	return []MenuItem{
		{Label: messages.OpenApplication, Action: ActionFocusWindow},
		{Separator: true},
		{Label: messages.QuitApplicationTray, Role: RoleQuit},
	}
}

// TrayDiagnostics is the record written when the shell runs without a tray (or
// with one that failed to register). Field names are stable: users paste this
// file into reports.
type TrayDiagnostics struct {
	// Platform is the Go platform name.
	Platform string `json:"platform"`
	// Support is the effective state of the tray: TrayStateDegraded.
	Support string `json:"support"`
	// Reason is the machine code, empty when the tray works.
	Reason string `json:"reason,omitempty"`
	// Detail is the human sentence.
	Detail string `json:"detail,omitempty"`
	// Display and SessionBus are the environment facts the probe saw.
	Display    string `json:"display,omitempty"`
	SessionBus string `json:"session_bus,omitempty"`
	// Desktop is XDG_CURRENT_DESKTOP, when set.
	Desktop string `json:"desktop,omitempty"`
	// FallbackMenu reports that the tray actions moved into the application menu.
	FallbackMenu bool `json:"fallback_menu"`
	// RecordedAt is the UTC time of the record.
	RecordedAt string `json:"recorded_at"`
}

// NewTrayDiagnostics builds one record for a degraded decision.
func NewTrayDiagnostics(env TrayEnvironment, probe TrayProbe, now time.Time) TrayDiagnostics {
	goos := env.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	getenv := env.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	return TrayDiagnostics{
		Platform:     goos,
		Support:      TrayStateDegraded,
		Reason:       probe.Reason,
		Detail:       probe.Detail,
		Display:      firstNonEmpty(getenv("WAYLAND_DISPLAY"), getenv("DISPLAY")),
		SessionBus:   getenv("DBUS_SESSION_BUS_ADDRESS"),
		Desktop:      getenv("XDG_CURRENT_DESKTOP"),
		FallbackMenu: true,
		RecordedAt:   now.UTC().Format(time.RFC3339),
	}
}

// TrayDiagnosticsPath is where the shell records the tray state.
func TrayDiagnosticsPath(dataDir string) string {
	return filepath.Join(dataDir, "diagnostics", "tray.json")
}

// WriteTrayDiagnostics records one decision. The write is best-effort: a shell
// that cannot write its own diagnostics must still start.
func WriteTrayDiagnostics(fs ShellFileSystem, path string, diagnostics TrayDiagnostics) error {
	if fs == nil {
		fs = OSShellFileSystem{}
	}
	if err := fs.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("desktop tray: create diagnostics directory: %w", err)
	}
	encoded, err := json.MarshalIndent(diagnostics, "", "  ")
	if err != nil {
		return fmt.Errorf("desktop tray: encode diagnostics: %w", err)
	}
	encoded = append(encoded, '\n')
	if err := fs.WriteFile(path, encoded, 0o600); err != nil {
		return fmt.Errorf("desktop tray: write diagnostics: %w", err)
	}
	return nil
}
