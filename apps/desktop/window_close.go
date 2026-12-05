// Port of the window-close half of DSH apps/desktop/src/main.ts
// (`createMainWindow`'s `close` handler).
//
// DSH never quits when the window closes: closing hides the window, the page
// and the Host keep running, and the tray, the application menu, or a second
// launch brings it back. Only a quit entry (menu, tray, or a shortcut the
// renderer asks for) ends the process, and that path runs the quit
// confirmation. The Bypass conditions DSH checks are an application-driven quit
// in progress, a shell installer that owns the quit, and an operating-system
// session end.
//
// Go deviation (PARITY.md): Wails exposes neither a session-end notification
// (Windows `session-end`, `powerMonitor` shutdown on macOS/Linux) nor an
// installer-owned quit mode, so the two flags stay false; a system shutdown
// reaches the shell as SIGTERM and is confirmed like any other quit, exactly
// as DSH treats a SIGTERM it did not classify as a session end.

package main

// WindowCloseHides reports whether one close request hides the window instead
// of closing it.
//
// quitting is true once the shell has decided to exit; every other close
// request hides, because closing a window is not quitting in DSH.
func WindowCloseHides(quitting bool) bool {
	return !quitting
}

// WindowCloseHidesWithoutTray is the same question on a session with no tray.
//
// Hiding only makes sense while something can bring the window back. DSH closes
// in exactly this situation — its `tray` is null on Linux, so the window's close
// button closes the window and the application keeps running until the last
// window is gone; there is no hidden-window-with-no-way-back state. The Go shell
// reached that state whenever the tray was unavailable (a headless session, a
// desktop without a StatusNotifier host, a toolkit that failed to register the
// icon): the close button hid the window and, with no tray and no dock icon on
// Linux, nothing could show it again — the window looked frozen and the process
// had to be killed.
//
// On macOS the dock icon survives a close, so hiding is still recoverable there.
func WindowCloseHidesWithoutTray(goos string, quitting bool) bool {
	if quitting {
		return false
	}
	return goos == "darwin"
}
