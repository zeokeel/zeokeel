// Port of DSH apps/desktop/src/background-notice.ts and the notification half
// of main.ts.
//
// DSH's only shell-owned notification is the one-time Windows confirmation
// before closing the window hides the application in the tray: it is shown
// until explicitly acknowledged, and the acknowledgement is recorded in a
// marker file under the application's data directory. All other notifications
// are the renderer's own Web Notification API calls, which the WebView serves.

package main

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// BackgroundNotice requests a window hide, prompting until acknowledged and
// coalescing repeated requests.
type BackgroundNotice struct {
	// MarkerPath is the acknowledgement file (under the shell's data
	// directory); updates retain it.
	MarkerPath string
	// Ask shows the confirmation and reports whether it was acknowledged.
	Ask func(messages Messages) (bool, error)

	mu           sync.Mutex
	acknowledged bool
	pending      bool
	disposed     bool
}

// Close asks to hide the window.
//
// hide runs after acknowledgement, or immediately when the marker already
// exists. A dismissed prompt stays eligible, and a second request while the
// prompt is open only brings it forward (DSH `focus`).
func (n *BackgroundNotice) Close(messages Messages, hide func(), focus func()) {
	n.mu.Lock()
	if n.disposed || n.pending {
		n.mu.Unlock()
		if focus != nil {
			focus()
		}
		return
	}
	if n.acknowledged {
		n.mu.Unlock()
		hide()
		return
	}
	n.mu.Unlock()
	if _, err := os.Stat(n.MarkerPath); err == nil {
		n.mu.Lock()
		n.acknowledged = true
		n.mu.Unlock()
		hide()
		return
	}
	n.mu.Lock()
	n.pending = true
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		n.pending = false
		n.mu.Unlock()
	}()
	if n.Ask == nil {
		return
	}
	approved, err := n.Ask(messages)
	n.mu.Lock()
	if n.disposed || err != nil {
		n.mu.Unlock()
		return
	}
	n.mu.Unlock()
	if !approved {
		return
	}
	n.mu.Lock()
	n.acknowledged = true
	n.mu.Unlock()
	if err := writeMarker(n.MarkerPath); err != nil {
		// A marker that cannot be written only means asking again next run.
		_ = err
	}
	hide()
}

// Dispose ignores late dialog responses after shutdown begins.
func (n *BackgroundNotice) Dispose() {
	n.mu.Lock()
	n.disposed = true
	n.mu.Unlock()
}

// writeMarker records the acknowledgement.
func writeMarker(path string) error {
	if path == "" {
		return errors.New("desktop: no marker path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, nil, 0o600)
}
