// Port of DSH apps/desktop/src/file-drag.ts (shell half) and
// apps/desktop-host/src/file-drag.ts (the Host half lives in
// apps/desktop-host/file_drag.go).
//
// In DSH the renderer receives real `File` objects from Chromium's drop event
// and asks Main for the Host-local path of one session-scoped resource. Wails'
// WebView delivers dropped files to the page as OS drop targets and reports
// the paths to the Go side; the shell validates them here and forwards them to
// the page as a Wails event, and the Host authorizes a session-scoped address
// through apps/desktop-host before any path reaches the renderer.

package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// DroppedFile is one validated native drop.
//
// The JSON shape is the page contract: the injected bridge
// (assets/zeokeel-file-drop.js) reads `path` and `name` off each entry, so the
// tags are part of the event the shell emits, not a style choice.
type DroppedFile struct {
	// Path is the absolute OS path as the drop reported it.
	Path string `json:"path"`
	// Name is the base name the page shows.
	Name string `json:"name"`
}

// ErrUnsupportedDrop reports a drop the shell cannot turn into a file.
var ErrUnsupportedDrop = errors.New("desktop: unsupported file drop")

// NormalizeDropPaths validates a native drop.
//
// Every entry must be an absolute OS path; URLs, relative paths, empty
// entries, and duplicates are rejected or dropped, so the page never receives
// a path the shell did not see as a filesystem location. The order of first
// appearance is preserved.
func NormalizeDropPaths(paths []string) ([]DroppedFile, error) {
	out := make([]DroppedFile, 0, len(paths))
	seen := map[string]bool{}
	var invalid []string
	for _, raw := range paths {
		path := strings.TrimSpace(raw)
		if path == "" {
			continue
		}
		if strings.Contains(path, "://") || !filepath.IsAbs(path) {
			invalid = append(invalid, path)
			continue
		}
		clean := filepath.Clean(path)
		if seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, DroppedFile{Path: clean, Name: filepath.Base(clean)})
	}
	if len(out) == 0 {
		if len(invalid) > 0 {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedDrop, strings.Join(invalid, ", "))
		}
		return nil, ErrUnsupportedDrop
	}
	return out, nil
}

// DropEventName is the Wails event the shell emits for a native drop
// (`zeokeel:file-drop`), carrying []DroppedFile.
//
// The page half is the bridge the brand overlay injects
// (assets/zeokeel-file-drop.js, served at FileDropScriptPath): it listens for
// this application event and re-dispatches it as a DOM CustomEvent of the same
// name on `window`, with `detail.files: [{path, name}]`. The DSH frontend
// package cannot listen for a Wails event, and it stays byte-identical
// (HANDOFF D15).
const DropEventName = "zeokeel:file-drop"
