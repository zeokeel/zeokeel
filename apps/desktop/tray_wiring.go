// Tray wiring for the running shell (the decisions live in tray.go).
//
// DSH has no equivalent: Electron's Tray either shows an item or silently drops
// it, with no supported degraded mode and no diagnostics. The Wails shell keeps
// the tray's actions reachable and records why the platform took them away (see
// tray.go for the platform difference this covers).

package main

import (
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// trayUnavailable reports that the shell runs without a tray.
func (s *shellState) trayUnavailable() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.trayDegraded
}

// degradeTray switches the shell to "window + application menu" and records
// why. Safe to call before the application exists (probe verdict) and at run
// time (toolkit failure); the record and the flag are idempotent.
func (s *shellState) degradeTray(probe TrayProbe) {
	s.mu.Lock()
	if s.trayDegraded {
		s.mu.Unlock()
		return
	}
	s.trayDegraded = true
	tray := s.tray
	s.tray = nil
	s.mu.Unlock()

	diagnostics := NewTrayDiagnostics(TrayEnvironment{GOOS: runtime.GOOS}, probe, time.Now())
	path := TrayDiagnosticsPath(s.dataDir)
	reason := probe.Reason
	if reason == "" {
		reason = TrayReasonStatusNotifier
	}
	fmt.Fprintf(os.Stderr, "%s: system tray unavailable (%s): %s\n", ProductName, reason, probe.Detail)
	if err := WriteTrayDiagnostics(nil, path, diagnostics); err != nil {
		// Diagnostics are a courtesy; the shell still runs without them.
		fmt.Fprintf(os.Stderr, "%s: %v\n", ProductName, err)
	} else {
		fmt.Fprintf(os.Stderr, "%s: tray diagnostics written to %s\n", ProductName, path)
	}
	if tray != nil || s.app != nil {
		// Tear down the icon that failed to register so no dead menu remains
		// behind the application, then rebuild the menu with the fallback
		// entries. Both are main-thread work: the tray failure arrives through
		// ErrorHandler from wherever the toolkit noticed it, so dispatch instead
		// of touching GTK/WebView2 state from that goroutine.
		application.InvokeAsync(func() {
			if tray != nil {
				tray.Destroy()
			}
			if s.app != nil {
				s.installMenu()
			}
		})
	}
}

// handleToolkitError classifies one toolkit error. It reports whether the error
// was the tray registration failure, which the shell answers by degrading.
func (s *shellState) handleToolkitError(err error) bool {
	reason, ok := ClassifyTrayError(err)
	if !ok {
		return false
	}
	if s.trayUnavailable() {
		return true
	}
	s.degradeTray(TrayProbe{Reason: reason, Detail: err.Error()})
	return true
}

// withTrayFallback appends the tray's actions to the application menu of one
// menu template, so degrading never removes the way back to the window or the
// way to quit.
func withTrayFallback(template []MenuItem, messages Messages) []MenuItem {
	fallback := TrayFallbackMenu(messages)
	if len(template) == 0 {
		return fallback
	}
	// The application menu is the first top-level item on every platform the
	// shell builds one for (menu.go); a platform without a menu (Windows) simply
	// gets the fallback entries at the top level.
	first := template[0]
	if len(first.Submenu) == 0 {
		return append(template, fallback...)
	}
	submenu := make([]MenuItem, 0, len(first.Submenu)+len(fallback)+1)
	submenu = append(submenu, first.Submenu...)
	submenu = append(submenu, MenuItem{Separator: true})
	submenu = append(submenu, fallback...)
	first.Submenu = submenu
	result := make([]MenuItem, len(template))
	copy(result, template)
	result[0] = first
	return result
}
