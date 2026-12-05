// Port of DSH packages/client/ui-deliverables/src/changes.ts: validate
// workspace-change records that cross the Host routes and address their
// summary, comparison, and native-open actions.

package uideliverables

import (
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/deliverables/workspace-changes"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	workspacepath "github.com/zeokeel/zeokeel/packages/util/workspace-path"
)

// ChangedFilesPath is DSH `CHANGED_FILES_PATH`: the authenticated GET route
// serving one announced change summary while its Session lives.
const ChangedFilesPath = "/api/changes.summary"

// ChangesDiffPath is DSH `CHANGES_DIFF_PATH`: the authenticated GET route
// serving one listed file's turn-start and turn-end comparison while its
// Session lives.
const ChangesDiffPath = "/api/changes.diff"

// ChangesOpenPath is DSH `CHANGES_OPEN_PATH`: the authenticated POST route for
// opening a changed file on the Host desktop.
const ChangesOpenPath = "/api/changes.open"

// ChangedFilesRoute is DSH `CHANGED_FILES_ROUTE` (`CHANGED_FILES_PATH.slice(1)`):
// the browser-relative form of ChangedFilesPath.
const ChangedFilesRoute = "api/changes.summary"

// ChangesDiffRoute is DSH `CHANGES_DIFF_ROUTE` (`CHANGES_DIFF_PATH.slice(1)`):
// the browser-relative form of ChangesDiffPath.
const ChangesDiffRoute = "api/changes.diff"

// ChangesOpenRoute is DSH `CHANGES_OPEN_ROUTE` (`CHANGES_OPEN_PATH.slice(1)`):
// the browser-relative form of ChangesOpenPath.
const ChangesOpenRoute = "api/changes.open"

// ChangesReviewAddressPrefix is DSH `CHANGES_REVIEW_ADDRESS`: the
// resource-address prefix of a turn's review tab in the right Sidebar.
const ChangesReviewAddressPrefix = "dsh-resource://changes-review/session/"

// ChangesSummary is DSH `ChangesSummary`: the summary fields the route serves;
// the Host keeps the snapshot ids to itself. Cwd is the directory the turn
// started in, which the listed paths are relative to.
type ChangesSummary struct {
	Turn    int                                     `json:"turn"`
	Cwd     string                                  `json:"cwd"`
	Files   []workspacechanges.WorkspaceChangedFile `json:"files"`
	Total   int                                     `json:"total"`
	Added   int                                     `json:"added"`
	Deleted int                                     `json:"deleted"`
}

// ChangesDiff is DSH `ChangesDiff`: the comparison the route serves, as the
// Host computed it.
type ChangesDiff = workspacechanges.WorkspaceFileDiff

// ChangesReviewCoordinates is DSH `ChangesReviewCoordinates`: the viewed
// Session, the announcing event, and the turn it summarized. Turn is carried
// for the tab title.
type ChangesReviewCoordinates struct {
	SessionID session.SessionID
	Seq       session.SessionSeq
	Turn      int
}

// numeric is DSH `NUMERIC` (`/^\d+$/`).
var numeric = regexp.MustCompile(`^\d+$`)

// isSafeInteger is JavaScript `Number.isSafeInteger`.
func isSafeInteger(value float64) bool {
	return !math.IsInf(value, 0) && !math.IsNaN(value) && value == math.Trunc(value) && math.Abs(value) <= 1<<53-1
}

// safeInteger reads one JSON number that is a safe integer.
func safeInteger(value sf.Value) (float64, bool) {
	number, ok := sf.AsNumber(value)
	if !ok || !isSafeInteger(number) {
		return 0, false
	}
	return number, true
}

// isRecord is DSH `isRecord` (`typeof value === 'object' && value !== null &&
// !Array.isArray(value)`).
func isRecord(value sf.Value) (*sf.Object, bool) {
	return sf.AsObject(value)
}

// IsChangedFile validates one changed-file record read from the summary route
// (DSH `isChangedFile`): a path, a display path, and line counts.
func IsChangedFile(value sf.Value) bool {
	record, ok := isRecord(value)
	if !ok {
		return false
	}
	path, pathOK := sf.AsString(record.At("path"))
	display, displayOK := sf.AsString(record.At("display"))
	if !pathOK || path == "" || !displayOK || display == "" {
		return false
	}
	if _, ok := safeInteger(record.At("added")); !ok {
		return false
	}
	if _, ok := safeInteger(record.At("deleted")); !ok {
		return false
	}
	if binary := record.At("binary"); !sf.IsUndefined(binary) && binary != true {
		return false
	}
	if oversized := record.At("oversized"); !sf.IsUndefined(oversized) && oversized != true {
		return false
	}
	return true
}

// IsChangesSummary validates a summary read from the summary route (DSH
// `isChangesSummary`): a turn, its directory, a complete file list, the total
// count, and the line totals.
func IsChangesSummary(value sf.Value) bool {
	record, ok := isRecord(value)
	if !ok {
		return false
	}
	turn, ok := safeInteger(record.At("turn"))
	if !ok || turn < 1 {
		return false
	}
	if _, ok := sf.AsString(record.At("cwd")); !ok {
		return false
	}
	for _, key := range []string{"total", "added", "deleted"} {
		if _, ok := safeInteger(record.At(key)); !ok {
			return false
		}
	}
	files, ok := sf.AsArray(record.At("files"))
	if !ok {
		return false
	}
	for _, file := range files {
		if !IsChangedFile(file) {
			return false
		}
	}
	return true
}

// isHunk validates one diff hunk (DSH `isHunk`): four non-negative line
// counts and prefixed lines.
func isHunk(value sf.Value) bool {
	record, ok := isRecord(value)
	if !ok {
		return false
	}
	for _, key := range []string{"oldStart", "oldLines", "newStart", "newLines"} {
		field, ok := safeInteger(record.At(key))
		if !ok || field < 0 {
			return false
		}
	}
	lines, ok := sf.AsArray(record.At("lines"))
	if !ok {
		return false
	}
	for _, line := range lines {
		text, ok := sf.AsString(line)
		if !ok || !hunkLinePrefix(text) {
			return false
		}
	}
	return true
}

// hunkLinePrefix is DSH `/^[+ -]/`: a `+`, space, or `-` first byte.
func hunkLinePrefix(line string) bool {
	if line == "" {
		return false
	}
	return line[0] == '+' || line[0] == ' ' || line[0] == '-'
}

// IsChangesDiff validates a comparison read from the comparison route (DSH
// `isChangesDiff`): a text comparison with well-formed hunks, or a binary or
// oversized refusal.
func IsChangesDiff(value sf.Value) bool {
	record, ok := isRecord(value)
	if !ok {
		return false
	}
	path, pathOK := sf.AsString(record.At("path"))
	display, displayOK := sf.AsString(record.At("display"))
	if !pathOK || path == "" || !displayOK || display == "" {
		return false
	}
	kind, _ := sf.AsString(record.At("kind"))
	if kind == workspacechanges.DiffBinary || kind == workspacechanges.DiffOversized {
		return true
	}
	if kind != workspacechanges.DiffText {
		return false
	}
	for _, key := range []string{"before", "after", "coarse"} {
		if _, ok := sf.AsBool(record.At(key)); !ok {
			return false
		}
	}
	hunks, ok := sf.AsArray(record.At("hunks"))
	if !ok {
		return false
	}
	for _, hunk := range hunks {
		if !isHunk(hunk) {
			return false
		}
	}
	return true
}

// IsChangesEvent validates the `workspace/changes` event data read from a
// Session log (DSH `isChangesEvent`): the event names a turn.
func IsChangesEvent(value sf.Value) bool {
	record, ok := isRecord(value)
	if !ok {
		return false
	}
	turn, ok := safeInteger(record.At("turn"))
	return ok && turn >= 1
}

// queryCoordinate renders `sessionId=<id>&seq=<seq>[&index=<index>]` in DSH's
// `URLSearchParams` order and escaping.
func queryCoordinate(sessionID string, seq int, index *int) string {
	var builder strings.Builder
	builder.WriteString("sessionId=")
	builder.WriteString(url.QueryEscape(sessionID))
	builder.WriteString("&seq=")
	builder.WriteString(strconv.Itoa(seq))
	if index != nil {
		builder.WriteString("&index=")
		builder.WriteString(strconv.Itoa(*index))
	}
	return builder.String()
}

// ChangesSummaryURL builds authenticated coordinates for the summary one
// `workspace/changes` event announced (DSH `changesSummaryUrl`).
func ChangesSummaryURL(sessionID session.SessionID, seq int) string {
	return ChangedFilesRoute + "?" + queryCoordinate(string(sessionID), seq, nil)
}

// ChangesDiffURL builds authenticated coordinates for one listed file's
// comparison (DSH `changesDiffUrl`).
func ChangesDiffURL(sessionID session.SessionID, seq, index int) string {
	return ChangesDiffRoute + "?" + queryCoordinate(string(sessionID), seq, &index)
}

// ChangedFileURL builds authenticated coordinates for a changed file's native
// open (DSH `changedFileUrl`).
func ChangedFileURL(sessionID session.SessionID, seq, index int) string {
	return ChangesOpenRoute + "?" + queryCoordinate(string(sessionID), seq, &index)
}

// ChangesReviewAddress is DSH `changesReviewAddress`: the right-Sidebar
// address of one turn's review. The Session and the event sequence identify
// the content; the turn rides along for the tab title.
func ChangesReviewAddress(coordinates ChangesReviewCoordinates) string {
	return ChangesReviewAddressPrefix + workspacepath.EncodeURIComponent(string(coordinates.SessionID)) +
		"/" + strconv.Itoa(int(coordinates.Seq)) + "/" + strconv.Itoa(coordinates.Turn)
}

// positiveTurn is DSH `/^[1-9]\d*$/`.
var positiveTurn = regexp.MustCompile(`^[1-9][0-9]*$`)

// ParseChangesReviewAddress reads the coordinates back out of a review address
// (DSH `parseChangesReviewAddress`); ok false for any other address.
func ParseChangesReviewAddress(address string) (ChangesReviewCoordinates, bool) {
	if !strings.HasPrefix(address, ChangesReviewAddressPrefix) {
		return ChangesReviewCoordinates{}, false
	}
	parts := strings.Split(address[len(ChangesReviewAddressPrefix):], "/")
	if len(parts) != 3 {
		return ChangesReviewCoordinates{}, false
	}
	sessionID, seq, turn := parts[0], parts[1], parts[2]
	if sessionID == "" || !numeric.MatchString(seq) || !positiveTurn.MatchString(turn) {
		return ChangesReviewCoordinates{}, false
	}
	decoded, err := workspacepath.DecodeURIComponent(sessionID)
	if err != nil {
		// A malformed percent sequence is not an address this package minted.
		return ChangesReviewCoordinates{}, false
	}
	seqNumber, err := strconv.ParseInt(seq, 10, 64)
	if err != nil {
		return ChangesReviewCoordinates{}, false
	}
	turnNumber, err := strconv.ParseInt(turn, 10, 64)
	if err != nil {
		return ChangesReviewCoordinates{}, false
	}
	return ChangesReviewCoordinates{SessionID: session.SessionID(decoded), Seq: session.SessionSeq(seqNumber), Turn: int(turnNumber)}, true
}
