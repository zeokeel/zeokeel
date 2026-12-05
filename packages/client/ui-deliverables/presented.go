// Port of DSH packages/client/ui-deliverables/src/presented.ts: validate
// declared workspace paths and address their native-open actions.

package uideliverables

import (
	"strings"

	"github.com/zeokeel/zeokeel/packages/core/session"
	toolpresent "github.com/zeokeel/zeokeel/packages/deliverables/tool-present"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// PresentOpenPath is DSH `PRESENT_OPEN_PATH`: the authenticated POST route for
// opening a workspace file on the Host desktop.
const PresentOpenPath = "/api/present.open"

// PresentHostPath is DSH `PRESENT_HOST_PATH`: the authenticated desktop
// availability and destination metadata route.
const PresentHostPath = "/api/present.host"

// PresentOpenRoute is DSH `PRESENT_OPEN_ROUTE` (`PRESENT_OPEN_PATH.slice(1)`):
// the browser-relative form of PresentOpenPath.
const PresentOpenRoute = "api/present.open"

// PresentHostRoute is DSH `PRESENT_HOST_ROUTE` (`PRESENT_HOST_PATH.slice(1)`):
// the browser-relative form of PresentHostPath.
const PresentHostRoute = "api/present.host"

// PresentedAction is DSH `PresentedAction`: the native file action selected by
// an explicit user gesture.
type PresentedAction = string

// Presented native file actions.
const (
	PresentedActionOpen   PresentedAction = "open"
	PresentedActionReveal PresentedAction = "reveal"
)

// PresentedHost is DSH `PresentedHost`: serving Host information; file-manager
// names never derive from the browser's OS.
type PresentedHost struct {
	Name string `json:"name"`
	// Available reports a usable opener on this serving desktop.
	Available bool `json:"available"`
	// FileManager is `finder`, `explorer`, `directory`, or null.
	FileManager *string `json:"fileManager"`
}

// fileManagers are DSH's `PresentedHost['fileManager']` members other than
// null.
var fileManagers = map[string]bool{"finder": true, "explorer": true, "directory": true}

// IsPresentedHost validates desktop metadata received over HTTP (DSH
// `isPresentedHost`): all displayed and actionable fields are supported.
func IsPresentedHost(value sf.Value) bool {
	record, ok := isRecord(value)
	if !ok {
		return false
	}
	if _, ok := sf.AsString(record.At("name")); !ok {
		return false
	}
	if _, ok := sf.AsBool(record.At("available")); !ok {
		return false
	}
	manager := record.At("fileManager")
	if sf.IsUndefined(manager) {
		return false
	}
	if manager == nil {
		return true
	}
	name, ok := sf.AsString(manager)
	return ok && fileManagers[name]
}

// IsPresentedFile validates a file declaration read from a Session log (DSH
// `isPresentedFile`): a path and an optional description.
func IsPresentedFile(value sf.Value) (toolpresent.PresentedFile, bool) {
	record, ok := isRecord(value)
	if !ok {
		return toolpresent.PresentedFile{}, false
	}
	path, ok := sf.AsString(record.At("path"))
	if !ok || strings.TrimSpace(path) == "" {
		return toolpresent.PresentedFile{}, false
	}
	description := record.At("description")
	if sf.IsUndefined(description) {
		return toolpresent.PresentedFile{Path: path}, true
	}
	text, ok := sf.AsString(description)
	if !ok {
		return toolpresent.PresentedFile{}, false
	}
	return toolpresent.PresentedFile{Path: path, Description: &text}, true
}

// PresentedFileURL builds authenticated coordinates for a declared file (DSH
// `presentedFileUrl`).
func PresentedFileURL(sessionID session.SessionID, seq, index int) string {
	return PresentOpenRoute + "?" + queryCoordinate(string(sessionID), seq, &index)
}

// PresentedEventData is DSH `isPresentedData`'s narrowed payload: the turn,
// the call, and the declared files.
type PresentedEventData struct {
	Turn   int
	CallID string
	Files  []sf.Value
}

// IsPresentedData validates a delivery event before reading its turn or file
// declarations (DSH `isPresentedData`): a turn, a call, and a file list.
func IsPresentedData(value sf.Value) (PresentedEventData, bool) {
	record, ok := isRecord(value)
	if !ok {
		return PresentedEventData{}, false
	}
	turn, ok := safeInteger(record.At("turn"))
	if !ok || turn < 1 {
		return PresentedEventData{}, false
	}
	callID, ok := sf.AsString(record.At("callId"))
	if !ok || callID == "" {
		return PresentedEventData{}, false
	}
	files, ok := sf.AsArray(record.At("files"))
	if !ok {
		return PresentedEventData{}, false
	}
	return PresentedEventData{Turn: int(turn), CallID: callID, Files: files}, true
}

// Basename is DSH `basename`: the trailing path segment, the part that
// identifies the file at a glance.
func Basename(path string) string {
	at := strings.LastIndexAny(path, `/\`)
	if at == -1 {
		return path
	}
	return path[at+1:]
}
