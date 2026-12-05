// Port of DSH packages/client/ui-deliverables/tests/present-open.host.spec.ts
// ("Native delivery actions resolve the viewed Session's current workspace
// files"): every case of that spec, driven through the real Connection shared
// Fetch handler with the real composed filesystem, the real `workspaceFiles`
// service, the real `sessions` store and `sandboxPolicy`, and fixture services
// for `sessionQuery` and `sessionController` (DSH provides the same structural
// fakes).

package uideliverables

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/session-controller"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/core/session"
	toolpresent "github.com/zeokeel/zeokeel/packages/deliverables/tool-present"
	"github.com/zeokeel/zeokeel/packages/deliverables/workspace-changes"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/packages/session/session-projection"
	nativecommand "github.com/zeokeel/zeokeel/packages/util/native-command"
)

// presentOpenFixture is the spec's `fixture()`.
type presentOpenFixture struct {
	t          *testing.T
	workspace  string
	cwd        string
	fork       string
	file       string
	ctx        cordis.Context
	store      *session.SessionStore
	query      *fakeSessionQuery
	controller *fakeController
	filesystem *mappingFS
	browser    browser
	fiber      *cordis.Fiber
	ownerEvent func() *sessionquery.SessionEventWindow
	// defaultReadEvent is the fixture's successful `readEvent`; a test that
	// overrides one fails on its next call (DSH `mockResolvedValueOnce`).
	defaultReadEvent func(context.Context, sessionquery.SessionEventReadRequest) (*sessionquery.SessionEventWindow, error)
}

func newPresentOpenFixture(t *testing.T) *presentOpenFixture {
	t.Helper()
	f := &presentOpenFixture{t: t, file: "日记模板.docx"}
	f.workspace = t.TempDir()
	f.cwd = filepath.Join(f.workspace, "workspace")
	if err := os.MkdirAll(f.cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.cwd, f.file), []byte{80, 75, 0, 255})
	f.fork = filepath.Join(f.workspace, "fork")
	if err := os.MkdirAll(f.fork, 0o755); err != nil {
		t.Fatal(err)
	}
	root := newRoot(t)
	f.ctx = root
	f.filesystem = composeWorkspaceFiles(t, root, f.cwd)
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sessionprojection.Plugin{}, nil)
	mount(t, root, &sandboxpolicy.Plugin{}, map[string]any{"workspaceRoot": f.cwd})
	f.store = ok[*session.SessionStore](t)(cordis.Require(root, session.Key))
	for id, cwd := range map[string]string{"owner": f.cwd, "fork": f.fork, "child": f.cwd, "no-cwd": ""} {
		options := &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{}}
		if cwd != "" {
			options.Meta.Cwd = cwd
		}
		ok[*session.Session](t)(f.store.Create(root, session.SessionID(id), options))
	}
	provide[workspacechanges.WorkspaceChanges](t, root, workspacechanges.ServiceName, &fakeWorkspaceChanges{})
	f.query = &fakeSessionQuery{}
	provide[*fakeSessionQuery](t, root, sessionquery.ServiceName, f.query)
	f.ownerEvent = func() *sessionquery.SessionEventWindow {
		return f.deliver(1, "present-call", sf.NewObject("path", f.file))
	}
	f.defaultReadEvent = func(_ context.Context, request sessionquery.SessionEventReadRequest) (*sessionquery.SessionEventWindow, error) {
		if request.SessionID != "owner" {
			return nil, sessionquery.NewSessionQueryError("missing", sessionquery.CodeSessionNotFound, nil)
		}
		if request.Seq != 7 {
			return nil, sessionquery.NewSessionQueryError("missing", sessionquery.CodeEventNotFound, nil)
		}
		return f.ownerEvent(), nil
	}
	f.query.readEvent = f.defaultReadEvent
	finder := "finder"
	f.controller = &fakeController{
		desktop:      sessioncontroller.WorkspaceDesktop{Name: "desktop", Available: true, FileManager: &finder},
		applications: []nativecommand.NativeFileApplication{{ID: "player", Name: "Player", Default: true, Icon: nil}},
	}
	provide[*fakeController](t, root, sessioncontroller.ServiceName, f.controller)
	f.browser = composeConnection(t, root)
	f.fiber = mount(t, root, Plugin{}, nil)
	return f
}

// deliver builds one `deliverables/presented` window.
func (f *presentOpenFixture) deliver(turn int, callID string, files ...sf.Value) *sessionquery.SessionEventWindow {
	return &sessionquery.SessionEventWindow{
		Target: session.SessionEvent{
			Type: toolpresent.EventPresented,
			Data: sf.NewObject("turn", turn, "callId", callID, "files", sf.Arr(files...)),
		},
	}
}

// open is the spec's `open(query)`.
func (f *presentOpenFixture) open(query string) *connection.Response {
	f.t.Helper()
	return required(f.t, f.browser.handler, f.browser.peer, "POST", PresentOpenPath+query)
}

// host reads the desktop metadata route.
func (f *presentOpenFixture) host() *connection.Response {
	f.t.Helper()
	return required(f.t, f.browser.handler, f.browser.peer, "GET", PresentHostPath)
}

func TestPresentedNativeOpenOpensTheSourceItselfWithCurrentBytes(t *testing.T) {
	f := newPresentOpenFixture(t)
	source := realpath(t, filepath.Join(f.cwd, f.file))
	if got := PresentedFileURL("owner", 7, 0); got != "api/present.open?sessionId=owner&seq=7&index=0" {
		t.Fatalf("presented url %q", got)
	}
	status(t, required(t, f.browser.handler, f.browser.peer, "GET", PresentOpenPath), 400)
	status(t, required(t, f.browser.handler, f.browser.peer, "GET", "/api/present.download?sessionId=owner&seq=7&index=0"), 404)
	for _, contents := range []string{"current source", "edited source"} {
		writeFile(t, source, []byte(contents))
		response := f.open("?sessionId=owner&seq=7&index=0")
		status(t, response, 204)
		if got := response.Header.Get("Content-Disposition"); got != "" {
			t.Fatalf("content-disposition %q", got)
		}
		if got := response.Header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("cache-control %q", got)
		}
		opened := f.controller.opened[len(f.controller.opened)-1].Path
		if opened != source {
			t.Fatalf("opened %q, want %q", opened, source)
		}
		data, err := os.ReadFile(opened)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != contents {
			t.Fatalf("source holds %q", data)
		}
	}
	if _, found := f.ctx.GetNamed("attachments"); found {
		t.Fatal("the route staged an attachment")
	}
	if err := f.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "edited source" {
		t.Fatalf("source holds %q at disposal", data)
	}
	status(t, f.open("?sessionId=owner&seq=7&index=0"), 404)
}

func TestPresentedNativeOpenResolvesInheritedDeclarationsInTheViewedForkWorkspace(t *testing.T) {
	f := newPresentOpenFixture(t)
	writeFile(t, filepath.Join(f.fork, f.file), []byte("child source"))
	f.query.readEvent = func(_ context.Context, request sessionquery.SessionEventReadRequest) (*sessionquery.SessionEventWindow, error) {
		if request.SessionID != "fork" || request.Seq != 7 {
			return nil, sessionquery.NewSessionQueryError("missing", sessionquery.CodeSessionNotFound, nil)
		}
		return f.deliver(1, "inherited", sf.NewObject("path", f.file)), nil
	}
	status(t, f.open("?sessionId=fork&seq=7&index=0"), 204)
	if got := f.controller.opened[len(f.controller.opened)-1].Path; got != realpath(t, filepath.Join(f.fork, f.file)) {
		t.Fatalf("opened %q", got)
	}
}

func TestPresentedNativeOpenRejectsInvalidCoordinatesBeforeReading(t *testing.T) {
	for _, query := range []string{"", "?seq=7&index=0", "?sessionId=owner&index=0", "?sessionId=owner&seq=7",
		"?sessionId=owner&seq=-1&index=0", "?sessionId=owner&seq=7&index=0.1",
		"?sessionId=owner&seq=9007199254740992&index=0", "?sessionId=owner&seq=7&index=9007199254740992",
	} {
		t.Run(query, func(t *testing.T) {
			f := newPresentOpenFixture(t)
			status(t, f.open(query), 400)
			if f.query.calls != 0 {
				t.Fatalf("readEvent calls %d", f.query.calls)
			}
		})
	}
}

func TestPresentedNativeOpenRefusesUnrelatedSessionsAbsentEventsAndUndeclaredFiles(t *testing.T) {
	f := newPresentOpenFixture(t)
	status(t, f.open("?sessionId=other&seq=7&index=0"), 404)
	status(t, f.open("?sessionId=owner&seq=8&index=0"), 404)
	status(t, f.open("?sessionId=owner&seq=7&index=1"), 404)
	f.query.readEvent = func(context.Context, sessionquery.SessionEventReadRequest) (*sessionquery.SessionEventWindow, error) {
		return &sessionquery.SessionEventWindow{Target: session.SessionEvent{Type: "turn/start"}}, nil
	}
	status(t, f.open("?sessionId=owner&seq=7&index=0"), 404)
	if len(f.controller.opened) != 0 {
		t.Fatalf("opened %+v", f.controller.opened)
	}
}

func TestPresentedNativeOpenRefusesMalformedRecordedDeliveryData(t *testing.T) {
	for _, data := range []string{`null`, `[]`, `"invalid"`, `{}`, `{"turn":1,"callId":"call","files":null}`,
		`{"turn":1,"callId":"call","files":[null]}`, `{"turn":1,"callId":"call","files":[{"path":""}]}`,
		`{"turn":1,"callId":"call","files":[{"path":"a","description":1}]}`,
	} {
		t.Run(data, func(t *testing.T) {
			f := newPresentOpenFixture(t)
			malformed := jsonValue(t, data)
			f.query.readEvent = func(context.Context, sessionquery.SessionEventReadRequest) (*sessionquery.SessionEventWindow, error) {
				return &sessionquery.SessionEventWindow{Target: session.SessionEvent{Type: toolpresent.EventPresented, Data: malformed}}, nil
			}
			status(t, f.open("?sessionId=owner&seq=7&index=0"), 404)
			if len(f.controller.opened) != 0 {
				t.Fatalf("opened %+v", f.controller.opened)
			}
		})
	}
}

func TestPresentedNativeOpenReportsRemovedFilesAndDirectoriesWithoutLaunching(t *testing.T) {
	f := newPresentOpenFixture(t)
	if err := os.Remove(filepath.Join(f.cwd, f.file)); err != nil {
		t.Fatal(err)
	}
	status(t, f.open("?sessionId=owner&seq=7&index=0"), 404)
	f.file = "."
	status(t, f.open("?sessionId=owner&seq=7&index=0"), 404)
	if len(f.controller.opened) != 0 {
		t.Fatalf("opened %+v", f.controller.opened)
	}
}

func TestPresentedNativeOpenOpensExternalRegularFilesAndRefusesFinalSymlinks(t *testing.T) {
	f := newPresentOpenFixture(t)
	outside := filepath.Join(f.workspace, "outside.txt")
	writeFile(t, outside, []byte("outside"))
	source := filepath.Join(f.cwd, f.file)
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, source); err != nil {
		t.Fatal(err)
	}
	status(t, f.open("?sessionId=owner&seq=7&index=0"), 404)
	if len(f.controller.opened) != 0 {
		t.Fatalf("opened %+v", f.controller.opened)
	}
	for _, path := range []string{"../outside.txt", outside} {
		f.file = path
		status(t, f.open("?sessionId=owner&seq=7&index=0"), 204)
		if got := f.controller.opened[len(f.controller.opened)-1].Path; got != realpath(t, outside) {
			t.Fatalf("opened %q", got)
		}
	}
}

func TestPresentedNativeOpenReportsQueryAndLauncherFailuresWithoutLeakingHostPaths(t *testing.T) {
	f := newPresentOpenFixture(t)
	f.query.readEvent = func(context.Context, sessionquery.SessionEventReadRequest) (*sessionquery.SessionEventWindow, error) {
		return nil, sessionquery.NewSessionQueryError("corrupt", sessionquery.CodeCorruptSession, nil)
	}
	status(t, f.open("?sessionId=owner&seq=7&index=0"), 500)
	f.query.readEvent = f.defaultReadEvent
	f.controller.openErr = errors.New("/private/host/path")
	failed := f.open("?sessionId=owner&seq=7&index=0")
	status(t, failed, 500)
	if body := responseText(t, failed); strings.Contains(body, "/private/host/path") {
		t.Fatalf("leaked the Host path: %q", body)
	}
	status(t, f.open("?sessionId=owner&seq=7&index=0"), 204)
}

func TestPresentedNativeOpenHonorsCancellationBeforeLookup(t *testing.T) {
	f := newPresentOpenFixture(t)
	signal, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("cancelled"))
	request, err := http.NewRequest("POST", "http://localhost"+PresentOpenPath+"?sessionId=owner&seq=7&index=0", nil)
	if err != nil {
		t.Fatal(err)
	}
	request = request.WithContext(signal)
	if _, err := f.browser.handler.Fetch(request, f.browser.peer); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("error %v", err)
	}
	if f.query.calls != 0 {
		t.Fatalf("readEvent calls %d", f.query.calls)
	}
}

func TestPresentedNativeOpenDisposalAbortsAndAwaitsAPendingNativeLaunch(t *testing.T) {
	f := newPresentOpenFixture(t)
	entered := make(chan struct{})
	aborted := make(chan struct{})
	release := make(chan struct{})
	f.controller.openHook = func(signal context.Context, _ sessioncontroller.SessionOpenWorkspacePathRequest) error {
		close(entered)
		<-signal.Done()
		close(aborted)
		<-release
		return context.Cause(signal)
	}
	request, err := http.NewRequest("POST", "http://localhost"+PresentOpenPath+"?sessionId=owner&seq=7&index=0", nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := f.browser.handler.Fetch(request, f.browser.peer)
		done <- err
	}()
	<-entered
	disposed := make(chan bool, 1)
	disposal := make(chan struct{})
	go func() {
		_ = f.fiber.Dispose()
		disposed <- true
		close(disposal)
	}()
	<-aborted
	if len(disposed) != 0 {
		t.Fatal("disposal finished before the launch settled")
	}
	close(release)
	<-disposal
	<-done
}

func TestPresentedNativeOpenReportsTheServingDesktopAndRevealsOnlyAnAuthorizedSource(t *testing.T) {
	f := newPresentOpenFixture(t)
	sameJSON(t, f.host(), map[string]any{"name": "desktop", "available": true, "fileManager": "finder"})
	status(t, f.open("?sessionId=owner&seq=7&index=0&action=reveal"), 204)
	opened := f.controller.opened[len(f.controller.opened)-1]
	if opened.Path != realpath(t, filepath.Join(f.cwd, f.file)) || opened.Action != "reveal" {
		t.Fatalf("opened %+v", opened)
	}
	status(t, f.open("?sessionId=owner&seq=7&index=0&action=delete"), 400)
	f.file = ".."
	status(t, f.open("?sessionId=owner&seq=7&index=0&action=reveal"), 404)
	if len(f.controller.opened) != 1 {
		t.Fatalf("opened %+v", f.controller.opened)
	}
}

func TestPresentedNativeOpenRefusesActionsWhenTheConfiguredDesktopIsUnavailable(t *testing.T) {
	f := newPresentOpenFixture(t)
	finder := "finder"
	f.controller.desktop = sessioncontroller.WorkspaceDesktop{Name: "desktop", Available: false, FileManager: &finder}
	var host map[string]any
	responseJSON(t, f.host(), &host)
	if host["available"] != false {
		t.Fatalf("host %v", host)
	}
	for _, action := range []string{"open", "reveal"} {
		status(t, f.open("?sessionId=owner&seq=7&index=0&action="+action), 409)
	}
	if len(f.controller.opened) != 0 {
		t.Fatalf("opened %+v", f.controller.opened)
	}
}

func TestPresentedNativeOpenRefusesOpeningWithoutAMatchingHostMapping(t *testing.T) {
	f := newPresentOpenFixture(t)
	f.filesystem.mapping = func(string) (string, bool) { return "", false }
	status(t, f.open("?sessionId=owner&seq=7&index=0"), 422)
	f.filesystem.mapping = func(string) (string, bool) { return "/another-filesystem/file", true }
	status(t, f.open("?sessionId=owner&seq=7&index=0"), 422)
	if len(f.controller.opened) != 0 {
		t.Fatalf("opened %+v", f.controller.opened)
	}
}

func TestPresentedNativeOpenOpensAViewedChildSession(t *testing.T) {
	f := newPresentOpenFixture(t)
	f.query.readEvent = func(_ context.Context, request sessionquery.SessionEventReadRequest) (*sessionquery.SessionEventWindow, error) {
		if request.SessionID != "child" {
			return nil, sessionquery.NewSessionQueryError("missing", sessionquery.CodeSessionNotFound, nil)
		}
		return f.deliver(1, "child", sf.NewObject("path", f.file)), nil
	}
	status(t, f.open("?sessionId=child&seq=7&index=0"), 204)
	if len(f.controller.opened) != 1 {
		t.Fatalf("opened %+v", f.controller.opened)
	}
}

func TestPresentedNativeOpenRefusesASessionThatIsNeitherLiveNorStored(t *testing.T) {
	f := newPresentOpenFixture(t)
	f.query.readEvent = func(context.Context, sessionquery.SessionEventReadRequest) (*sessionquery.SessionEventWindow, error) {
		return f.deliver(1, "gone", sf.NewObject("path", f.file)), nil
	}
	status(t, f.open("?sessionId=gone&seq=7&index=0"), 404)
	if len(f.controller.opened) != 0 {
		t.Fatalf("opened %+v", f.controller.opened)
	}
}

func TestPresentedNativeOpenUsesTheDeploymentWorkspaceRootWithoutASessionDirectory(t *testing.T) {
	f := newPresentOpenFixture(t)
	f.query.readEvent = func(_ context.Context, request sessionquery.SessionEventReadRequest) (*sessionquery.SessionEventWindow, error) {
		if request.SessionID != "no-cwd" {
			return nil, sessionquery.NewSessionQueryError("missing", sessionquery.CodeSessionNotFound, nil)
		}
		return f.deliver(1, "no-cwd", sf.NewObject("path", f.file)), nil
	}
	status(t, f.open("?sessionId=no-cwd&seq=7&index=0"), 204)
	if got := f.controller.opened[len(f.controller.opened)-1].Path; got != realpath(t, filepath.Join(f.cwd, f.file)) {
		t.Fatalf("opened %q", got)
	}
}

func TestPresentedNativeOpenQueriesHandlersOnlyAfterFileAuthorization(t *testing.T) {
	f := newPresentOpenFixture(t)
	target := PresentOpenPath + "?sessionId=owner&seq=7&index=0"
	response := required(t, f.browser.handler, f.browser.peer, "GET", target)
	status(t, response, 200)
	sameJSON(t, response, f.controller.applications)
	if len(f.controller.opened) != 0 {
		t.Fatalf("opened %+v", f.controller.opened)
	}
	status(t, f.open("?sessionId=owner&seq=7&index=0&application=player"), 204)
	if got := f.controller.opened[len(f.controller.opened)-1].Application; got != "player" {
		t.Fatalf("application %q", got)
	}
	status(t, required(t, f.browser.handler, f.browser.peer, "GET", PresentOpenPath+"?sessionId=owner&seq=7&index=999"), 404)
	f.filesystem.mapping = func(string) (string, bool) { return "", false }
	status(t, required(t, f.browser.handler, f.browser.peer, "GET", target), 422)
	if f.controller.applicationCalls != 1 {
		t.Fatalf("application calls %d", f.controller.applicationCalls)
	}
}
