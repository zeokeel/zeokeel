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
