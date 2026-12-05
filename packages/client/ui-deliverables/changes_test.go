// Port of DSH packages/client/ui-deliverables/tests/changes-open.host.spec.ts
// ("The change summary route and the changed-file and common-folder native
// opens over the Host-served summaries"): every case of that spec, driven
// through the real Connection shared Fetch handler with the real composed
// filesystem, the real `workspaceFiles` service, and fixture services for
// `sessionQuery`, `sessionController`, and `workspaceChanges` (DSH provides
// the same structural fakes).

package uideliverables

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/api/session-controller"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/deliverables/workspace-changes"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	nativecommand "github.com/zeokeel/zeokeel/packages/util/native-command"
)

// changedFile is the fixture's `changed(path, display = path)`.
func changedFile(path string, display ...string) workspacechanges.WorkspaceChangedFile {
	name := path
	if len(display) > 0 {
		name = display[0]
	}
	return workspacechanges.WorkspaceChangedFile{Path: path, Display: name, Added: 1, Deleted: 0}
}

// changesFixture is the spec's `fixture()`.
type changesFixture struct {
	t          *testing.T
	workspace  string
	cwd        string
	outside    string
	data       *workspacechanges.WorkspaceChangesSummary
	comparison *workspacechanges.WorkspaceFileDiff
	changes    *fakeWorkspaceChanges
	controller *fakeController
	query      *fakeSessionQuery
	filesystem *mappingFS
	browser    browser
}

func newChangesFixture(t *testing.T) *changesFixture {
	t.Helper()
	f := &changesFixture{t: t}
	f.workspace = t.TempDir()
	f.cwd = filepath.Join(f.workspace, "workspace")
	writeFile(t, filepath.Join(f.cwd, "src", "lib", "a.ts"), []byte("a"))
	writeFile(t, filepath.Join(f.cwd, "src", "b.ts"), []byte("b"))
	f.outside = filepath.Join(f.workspace, "outside.txt")
	writeFile(t, f.outside, []byte("outside"))
	f.data = &workspacechanges.WorkspaceChangesSummary{
		Turn: 1, Cwd: f.cwd, Total: 3, Added: 3, Deleted: 0,
		Snapshot: &workspacechanges.SnapshotTrees{Before: strings.Repeat("a", 40), After: strings.Repeat("b", 40)},
		Files: []workspacechanges.WorkspaceChangedFile{
			changedFile("src/lib/a.ts"), changedFile("src/b.ts"), changedFile(f.outside, "~/outside.txt"),
		},
	}
	f.comparison = &workspacechanges.WorkspaceFileDiff{
		Kind: workspacechanges.DiffText, Path: "src/lib/a.ts", Display: "src/lib/a.ts",
		Before: true, After: true, Coarse: false,
		Hunks: []workspacechanges.WorkspaceDiffHunk{{OldStart: 1, OldLines: 1, NewStart: 1, NewLines: 1, Lines: []string{"-a", "+b"}}},
	}
	ctx := newRoot(t)
	f.filesystem = composeWorkspaceFiles(t, ctx, f.cwd)
	provide[any](t, ctx, "sandboxPolicy", map[string]any{"workspaceRoot": f.cwd})
	f.query = &fakeSessionQuery{}
	provide[*fakeSessionQuery](t, ctx, sessionquery.ServiceName, f.query)
	f.changes = &fakeWorkspaceChanges{
		summaryFn: func(id session.SessionID, seq session.SessionSeq) *workspacechanges.WorkspaceChangesSummary {
			if id == "owner" && seq == 9 {
				return f.data
			}
			return nil
		},
	}
	f.changes.diffFn = func(_ context.Context, id session.SessionID, seq session.SessionSeq, index int) (*workspacechanges.WorkspaceFileDiff, error) {
		if id == "owner" && seq == 9 && index == 0 {
			return f.comparison, nil
		}
		return nil, nil
	}
	provide[workspacechanges.WorkspaceChanges](t, ctx, workspacechanges.ServiceName, f.changes)
	finder := "finder"
	f.controller = &fakeController{
		desktop:      sessioncontroller.WorkspaceDesktop{Name: "desktop", Available: true, FileManager: &finder},
		applications: []nativecommand.NativeFileApplication{{ID: "player", Name: "Player", Default: true, Icon: nil}},
	}
	provide[*fakeController](t, ctx, sessioncontroller.ServiceName, f.controller)
	f.browser = composeConnection(t, ctx)
	mount(t, ctx, Plugin{}, nil)
	return f
}

// open is the spec's `open(query)` (a POST to the changed-file route).
func (f *changesFixture) open(query string) *connection.Response {
	f.t.Helper()
	return required(f.t, f.browser.handler, f.browser.peer, "POST", ChangesOpenPath+query)
}

// read is the spec's `read(query)`.
func (f *changesFixture) read(query string) *connection.Response {
	f.t.Helper()
	return required(f.t, f.browser.handler, f.browser.peer, "GET", ChangedFilesPath+query)
}

// compare is the spec's `compare(query)`.
func (f *changesFixture) compare(query string) *connection.Response {
	f.t.Helper()
	return required(f.t, f.browser.handler, f.browser.peer, "GET", ChangesDiffPath+query)
}

// status fails the test unless the response carries status.
func status(t *testing.T, response *connection.Response, want int) {
	t.Helper()
	if response.Status != want {
		t.Fatalf("status %d, want %d (%s)", response.Status, want, responseText(t, response))
	}
}

// sameJSON compares one response body with the JSON encoding of want.
func sameJSON(t *testing.T, response *connection.Response, want any) {
	t.Helper()
	sameJSONBytes(t, []byte(responseText(t, response)), want)
}

// sameJSONBytes compares one decoded body with the JSON encoding of want.
func sameJSONBytes(t *testing.T, body []byte, want any) {
	t.Helper()
	var actual, expected any
	if err := json.Unmarshal(body, &actual); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &expected); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("body %v, want %v", actual, expected)
	}
}

func TestChangeSummaryRouteServesTheHostHeldSummaryWithTheDirectoryItsPathsAreRelativeTo(t *testing.T) {
	f := newChangesFixture(t)
	if got := ChangesSummaryURL("owner", 9); got != "api/changes.summary?sessionId=owner&seq=9" {
		t.Fatalf("summary url %q", got)
	}
	response := f.read("?sessionId=owner&seq=9")
	status(t, response, 200)
	if got := response.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("cache-control %q", got)
	}
	body := []byte(responseText(t, response))
	var members map[string]json.RawMessage
	if err := json.Unmarshal(body, &members); err != nil {
		t.Fatal(err)
	}
	// The snapshot ids stay on the Host.
	for _, member := range []string{"turn", "cwd", "files", "total", "added", "deleted"} {
		if _, present := members[member]; !present {
			t.Fatalf("missing member %q in %v", member, members)
		}
	}
	if len(members) != 6 {
		t.Fatalf("members %v", members)
	}
	sameJSONBytes(t, body, map[string]any{
		"turn": 1, "cwd": f.cwd, "total": 3, "added": 3, "deleted": 0, "files": f.data.Files,
	})
	status(t, f.read("?sessionId=owner&seq=8"), 404)
	status(t, f.read("?sessionId=other&seq=9"), 404)
	for _, bad := range []string{"", "?seq=9", "?sessionId=owner", "?sessionId=owner&seq=x", "?sessionId=owner&seq=1.5"} {
		status(t, f.read(bad), 400)
	}
	if f.changes.summaryCalls != 3 {
		t.Fatalf("summary calls %d", f.changes.summaryCalls)
	}
}

func TestChangeComparisonRouteServesTheHostComputedComparison(t *testing.T) {
	f := newChangesFixture(t)
	if got := ChangesDiffURL("owner", 9, 0); got != "api/changes.diff?sessionId=owner&seq=9&index=0" {
		t.Fatalf("comparison url %q", got)
	}
	response := f.compare("?sessionId=owner&seq=9&index=0")
	status(t, response, 200)
	if got := response.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("cache-control %q", got)
	}
	sameJSON(t, response, f.comparison)
	if f.changes.lastDiffID != "owner" || f.changes.lastDiffSeq != 9 || f.changes.lastDiffAt != 0 {
		t.Fatalf("diff coordinates %v %v %v", f.changes.lastDiffID, f.changes.lastDiffSeq, f.changes.lastDiffAt)
	}
	status(t, f.compare("?sessionId=owner&seq=9&index=1"), 404)
	status(t, f.compare("?sessionId=owner&seq=8&index=0"), 404)
	status(t, f.compare("?sessionId=other&seq=9&index=0"), 404)
	for _, bad := range []string{"", "?seq=9&index=0", "?sessionId=owner&seq=9", "?sessionId=owner&seq=9&index=-1", "?sessionId=owner&seq=x&index=0"} {
		status(t, f.compare(bad), 400)
	}
	f.changes.diffFn = func(context.Context, session.SessionID, session.SessionSeq, int) (*workspacechanges.WorkspaceFileDiff, error) {
		return nil, errors.New("/private/objects")
	}
	failed := f.compare("?sessionId=owner&seq=9&index=0")
	status(t, failed, 500)
	if body := responseText(t, failed); strings.Contains(body, "/private/objects") {
		t.Fatalf("leaked the Host path: %q", body)
	}
}

func TestChangeComparisonRouteValidatesServedComparisons(t *testing.T) {
	text := `{"kind":"text","path":"a","display":"a","before":true,"after":false,"coarse":true,"hunks":[]}`
	cases := []struct {
		document string
		valid    bool
	}{
		{text, true},
		{`{"kind":"text","path":"a","display":"a","before":true,"after":false,"coarse":true,"hunks":[{"oldStart":1,"oldLines":1,"newStart":1,"newLines":0,"lines":["-x"," y","+z"]}]}`, true},
		{`{"kind":"binary","path":"a","display":"a"}`, true},
		{`{"kind":"oversized","path":"a","display":"a"}`, true},
		{`{"kind":"other","path":"a","display":"a"}`, false},
		{`{"kind":"binary","path":"","display":"a"}`, false},
		{`{"kind":"text","path":"a","display":"a","before":"yes","after":false,"coarse":true,"hunks":[]}`, false},
		{`{"kind":"text","path":"a","display":"a","before":true,"after":false,"coarse":true,"hunks":[{"oldStart":-1,"oldLines":1,"newStart":1,"newLines":0,"lines":[]}]}`, false},
		{`{"kind":"text","path":"a","display":"a","before":true,"after":false,"coarse":true,"hunks":[{"oldStart":1,"oldLines":1,"newStart":1,"newLines":0,"lines":["x"]}]}`, false},
		{`{"kind":"text","path":"a","display":"a","before":true,"after":false,"coarse":true,"hunks":[null]}`, false},
		{`null`, false},
	}
	for _, c := range cases {
		if got := IsChangesDiff(jsonValue(t, c.document)); got != c.valid {
			t.Fatalf("isChangesDiff(%s) = %v", c.document, got)
		}
	}
}

func TestChangedFilesNativeOpenRouteOpensAListedFileInsideOrOutsideTheWorkspace(t *testing.T) {
	f := newChangesFixture(t)
	if got := ChangedFileURL("owner", 9, 0); got != "api/changes.open?sessionId=owner&seq=9&index=0" {
		t.Fatalf("changed file url %q", got)
	}
	response := f.open("?sessionId=owner&seq=9&index=0")
	status(t, response, 204)
	if got := response.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("cache-control %q", got)
	}
	if len(f.controller.opened) != 1 || f.controller.opened[0].Path != realpath(t, filepath.Join(f.cwd, "src", "lib", "a.ts")) {
		t.Fatalf("opened %+v", f.controller.opened)
	}
	status(t, f.open("?sessionId=owner&seq=9&index=2"), 204)
	if got := f.controller.opened[len(f.controller.opened)-1].Path; got != realpath(t, f.outside) {
		t.Fatalf("outside open %q", got)
	}
}

func TestChangedFilesNativeOpenRouteRejectsInvalidCoordinatesBeforeReading(t *testing.T) {
	for _, query := range []string{"", "?seq=9", "?sessionId=owner", "?sessionId=owner&seq=9",
		"?sessionId=owner&seq=9&index=-1", "?sessionId=owner&seq=9&index=1.5", "?sessionId=owner&seq=x"} {
		t.Run(query, func(t *testing.T) {
			f := newChangesFixture(t)
			status(t, f.open(query), 400)
			if f.query.calls != 0 {
				t.Fatalf("readEvent calls %d", f.query.calls)
			}
		})
	}
}

func TestChangedFilesNativeOpenRouteRefusesUnrelatedSessionsForgottenSummariesAndMissingFiles(t *testing.T) {
	f := newChangesFixture(t)
	status(t, f.open("?sessionId=other&seq=9&index=0"), 404)
	status(t, f.open("?sessionId=owner&seq=8&index=0"), 404)
	status(t, f.open("?sessionId=owner&seq=9&index=5"), 404)
	if f.query.calls != 0 {
		t.Fatalf("readEvent calls %d", f.query.calls)
	}
	if err := os.Remove(filepath.Join(f.cwd, "src", "lib", "a.ts")); err != nil {
		t.Fatal(err)
	}
	status(t, f.open("?sessionId=owner&seq=9&index=0"), 404)
	if len(f.controller.opened) != 0 {
		t.Fatalf("opened %+v", f.controller.opened)
	}
}

func TestChangedFilesNativeOpenRouteRefusesOpeningWithoutADesktopOrAVerifiedMapping(t *testing.T) {
	f := newChangesFixture(t)
	desktop := f.controller.desktop
	f.controller.desktop = sessioncontroller.WorkspaceDesktop{Name: "desktop", Available: false, FileManager: nil}
	status(t, f.open("?sessionId=owner&seq=9&index=0"), 409)
	f.controller.desktop = desktop
	f.filesystem.mapping = func(string) (string, bool) { return "", false }
	status(t, f.open("?sessionId=owner&seq=9&index=0"), 422)
	f.filesystem.mapping = nil
	f.controller.openErr = errors.New("/private/host/path")
	failed := f.open("?sessionId=owner&seq=9&index=0")
	status(t, failed, 500)
	if body := responseText(t, failed); strings.Contains(body, "/private/host/path") {
		t.Fatalf("leaked the Host path: %q", body)
	}
	status(t, f.open("?sessionId=owner&seq=9&index=0"), 204)
}

func TestChangeSummaryRouteValidatesServedSummariesAndLoggedAnnouncements(t *testing.T) {
	cases := []struct {
		document string
		valid    bool
	}{
		{`{"path":"a","display":"a","added":1,"deleted":2,"binary":true}`, true},
		{`{"path":"a","display":"a","added":1,"deleted":2,"binary":false}`, false},
		{`{"path":"a","display":"a","added":0,"deleted":0,"oversized":true}`, true},
		{`{"path":"a","display":"a","added":0,"deleted":0,"oversized":1}`, false},
		{`{"path":"","display":"a","added":1,"deleted":2}`, false},
		{`{"path":"a","display":"","added":1,"deleted":2}`, false},
		{`{"path":"a","display":"a","added":1.5,"deleted":2}`, false},
		{`[]`, false},
	}
	for _, c := range cases {
		if got := IsChangedFile(jsonValue(t, c.document)); got != c.valid {
			t.Fatalf("isChangedFile(%s) = %v", c.document, got)
		}
	}
	summaries := []struct {
		document string
		valid    bool
	}{
		{`{"turn":1,"cwd":"/w","total":0,"added":0,"deleted":0,"files":[]}`, true},
		{`{"turn":1,"cwd":"/w","total":1,"added":1,"deleted":0,"files":[{"path":"a","display":"a","added":1,"deleted":0}]}`, true},
		{`{"turn":"1","cwd":"/w","total":0,"added":0,"deleted":0,"files":[]}`, false},
		{`{"turn":0,"cwd":"/w","total":0,"added":0,"deleted":0,"files":[]}`, false},
		{`{"turn":1,"cwd":"/w","total":1.5,"added":0,"deleted":0,"files":[]}`, false},
		{`{"turn":1,"cwd":"/w","total":0,"files":[]}`, false},
		{`{"turn":1,"cwd":"/w","total":0,"added":0,"deleted":"x","files":[]}`, false},
		{`{"turn":1,"cwd":"/w","total":1,"added":1,"deleted":0,"files":[{"path":"a"}]}`, false},
		{`{"turn":1,"total":0,"added":0,"deleted":0,"files":[]}`, false},
		{`[]`, false},
	}
	for _, c := range summaries {
		if got := IsChangesSummary(jsonValue(t, c.document)); got != c.valid {
			t.Fatalf("isChangesSummary(%s) = %v", c.document, got)
		}
	}
	events := []struct {
		document string
		valid    bool
	}{
		{`{"turn":1}`, true},
		{`{"turn":1,"extra":true}`, true},
		{`{"turn":0}`, false},
		{`{"turn":"1"}`, false},
		{`null`, false},
	}
	for _, c := range events {
		if got := IsChangesEvent(jsonValue(t, c.document)); got != c.valid {
			t.Fatalf("isChangesEvent(%s) = %v", c.document, got)
		}
	}
}

func TestChangedFilesNativeOpenRouteQueriesHandlersOnlyAfterFileAuthorization(t *testing.T) {
	f := newChangesFixture(t)
	target := ChangesOpenPath + "?sessionId=owner&seq=9&index=0"
	response := required(t, f.browser.handler, f.browser.peer, "GET", target)
	status(t, response, 200)
	sameJSON(t, response, f.controller.applications)
	if len(f.controller.opened) != 0 {
		t.Fatalf("opened %+v", f.controller.opened)
	}
	status(t, f.open("?sessionId=owner&seq=9&index=0&application=player"), 204)
	if got := f.controller.opened[len(f.controller.opened)-1].Application; got != "player" {
		t.Fatalf("application %q", got)
	}
	status(t, required(t, f.browser.handler, f.browser.peer, "GET", ChangesOpenPath+"?sessionId=owner&seq=9&index=999"), 404)
	f.filesystem.mapping = func(string) (string, bool) { return "", false }
	status(t, required(t, f.browser.handler, f.browser.peer, "GET", target), 422)
	if f.controller.applicationCalls != 1 {
		t.Fatalf("application calls %d", f.controller.applicationCalls)
	}
}

func TestChangedFilesNativeOpenRouteRejectsAnUnsupportedAction(t *testing.T) {
	f := newChangesFixture(t)
	status(t, f.open("?sessionId=owner&seq=9&index=0&action=remove"), 400)
	if len(f.controller.opened) != 0 {
		t.Fatalf("opened %+v", f.controller.opened)
	}
}
