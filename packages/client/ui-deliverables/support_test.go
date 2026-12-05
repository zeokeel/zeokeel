// Shared fixtures for the ported Host specs of this package (DSH composes
// structural fakes with `ctx.provide` and `vi.spyOn`; the Go composition
// provides the same fakes as typed services under the DSH service names).
// Go-only test support: there is no DSH file for it.

package uideliverables

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/api/session-controller"
	"github.com/zeokeel/zeokeel/packages/api/workspace-files"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/deliverables/workspace-changes"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	nativecommand "github.com/zeokeel/zeokeel/packages/util/native-command"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// newRoot starts one kernel root that the test disposes.
func newRoot(t *testing.T) cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	return root
}

// mount activates one plugin on ctx.
func mount(t *testing.T, ctx cordis.Context, p cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(p, config)
	if err == nil && fiber.State() != cordis.Active {
		if failure := fiber.Error(); failure != nil {
			err = failure
		} else {
			err = fmt.Errorf("still %v", fiber.State())
		}
	}
	if err != nil {
		t.Fatalf("%s: %v", p.Name(), err)
	}
	return fiber
}

// ok fails the test when err is set.
func ok[T any](t *testing.T) func(T, error) T {
	return func(value T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
}

// provide registers one fake service under a DSH service name.
func provide[T any](t *testing.T, ctx cordis.Context, name string, value T) {
	t.Helper()
	ok[*cordis.Disposer](t)(ctx.Provide(cordis.NewServiceKey[T](name), value))
}

// writeFile creates one file with its parents and exact contents.
func writeFile(t *testing.T, path string, contents []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, contents, 0o644); err != nil {
		t.Fatal(err)
	}
}

// realpath is Node's `realpath` (the expectations of both specs).
func realpath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

// jsonValue parses one JSON document into the lossless value model.
func jsonValue(t *testing.T, text string) sf.Value {
	t.Helper()
	value, err := sf.ParseJSON([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// responseText drains one route response body.
func responseText(t *testing.T, response *connection.Response) string {
	t.Helper()
	if response == nil || response.Body == nil {
		return ""
	}
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// responseJSON decodes one route response body.
func responseJSON(t *testing.T, response *connection.Response, target any) {
	t.Helper()
	data := []byte(responseText(t, response))
	if err := json.Unmarshal(data, target); err != nil {
		t.Fatalf("%v: %s", err, data)
	}
}

// fetch calls one route through the shared Fetch handler as the browser Peer.
func fetch(t *testing.T, handler connection.ConnectionFetchHandler, peer connection.PeerScope, method, target string) (*connection.Response, error) {
	t.Helper()
	request, err := http.NewRequest(method, "http://localhost"+target, nil)
	if err != nil {
		t.Fatal(err)
	}
	return handler.Fetch(request, peer)
}

// required calls one route and refuses a transport failure.
func required(t *testing.T, handler connection.ConnectionFetchHandler, peer connection.PeerScope, method, target string) *connection.Response {
	t.Helper()
	response, err := fetch(t, handler, peer, method, target)
	if err != nil {
		t.Fatal(err)
	}
	if response == nil {
		t.Fatal("no response")
	}
	return response
}

// fakeSessionQuery is `ctx.sessionQuery`: the readEvent spy of both fixtures.
type fakeSessionQuery struct {
	readEvent func(context.Context, sessionquery.SessionEventReadRequest) (*sessionquery.SessionEventWindow, error)
	calls     int
}

// ReadEvent implements SessionQuery.
func (f *fakeSessionQuery) ReadEvent(signal context.Context, request sessionquery.SessionEventReadRequest) (*sessionquery.SessionEventWindow, error) {
	f.calls++
	if f.readEvent == nil {
		return nil, sessionquery.NewSessionQueryError("missing", sessionquery.CodeEventNotFound, nil)
	}
	return f.readEvent(signal, request)
}

// fakeController is `ctx.sessionController`: the desktop, file-association,
// and native-open spies of both fixtures.
type fakeController struct {
	desktop          sessioncontroller.WorkspaceDesktop
	applications     []nativecommand.NativeFileApplication
	applicationCalls int
	opened           []sessioncontroller.SessionOpenWorkspacePathRequest
	openErr          error
	// openHook replaces the native open when set (a blocking launch).
	openHook func(context.Context, sessioncontroller.SessionOpenWorkspacePathRequest) error
}

// WorkspaceDesktop implements SessionController.
func (f *fakeController) WorkspaceDesktop() sessioncontroller.WorkspaceDesktop { return f.desktop }

// WorkspacePathApplications implements SessionController.
func (f *fakeController) WorkspacePathApplications(_ *gateway.Invocation, _ sessioncontroller.WorkspacePathApplicationsRequest) ([]nativecommand.NativeFileApplication, error) {
	f.applicationCalls++
	return f.applications, nil
}

// OpenWorkspacePath implements SessionController; openErr fails the next call
// once.
func (f *fakeController) OpenWorkspacePath(invocation *gateway.Invocation, request sessioncontroller.SessionOpenWorkspacePathRequest) (sessioncontroller.SessionOpenWorkspacePathValue, error) {
	if f.openHook != nil {
		return sessioncontroller.SessionOpenWorkspacePathValue{Opened: true}, f.openHook(invocation.Signal, request)
	}
	if f.openErr != nil {
		err := f.openErr
		f.openErr = nil
		return sessioncontroller.SessionOpenWorkspacePathValue{}, err
	}
	f.opened = append(f.opened, request)
	return sessioncontroller.SessionOpenWorkspacePathValue{Opened: true}, nil
}

// fakeWorkspaceChanges is `ctx.workspaceChanges`: the summary and comparison
// spies of the changes fixture.
type fakeWorkspaceChanges struct {
	summaryFn    func(session.SessionID, session.SessionSeq) *workspacechanges.WorkspaceChangesSummary
	diffFn       func(context.Context, session.SessionID, session.SessionSeq, int) (*workspacechanges.WorkspaceFileDiff, error)
	summaryCalls int
	diffCalls    int
	lastDiffID   session.SessionID
	lastDiffSeq  session.SessionSeq
	lastDiffAt   int
}

// Summary implements workspacechanges.WorkspaceChanges.
func (f *fakeWorkspaceChanges) Summary(id session.SessionID, seq session.SessionSeq) *workspacechanges.WorkspaceChangesSummary {
	f.summaryCalls++
	if f.summaryFn == nil {
		return nil
	}
	return f.summaryFn(id, seq)
}

// Diff implements workspacechanges.WorkspaceChanges.
func (f *fakeWorkspaceChanges) Diff(signal context.Context, id session.SessionID, seq session.SessionSeq, index int) (*workspacechanges.WorkspaceFileDiff, error) {
	f.diffCalls++
	f.lastDiffID, f.lastDiffSeq, f.lastDiffAt = id, seq, index
	if f.diffFn == nil {
		return nil, nil
	}
	return f.diffFn(signal, id, seq, index)
}

// mappingFS overrides `processPathFromHostPath` (DSH's
// `vi.spyOn(ctx.fs, 'processPathFromHostPath')`); nil mapping forwards to the
// backend.
type mappingFS struct {
	dshfs.FileSystem
	mapping func(string) (string, bool)
}

// ProcessPathFromHostPath implements dshfs.FileSystem.
func (f *mappingFS) ProcessPathFromHostPath(hostPath string) (string, bool) {
	if f.mapping == nil {
		return f.FileSystem.ProcessPathFromHostPath(hostPath)
	}
	return f.mapping(hostPath)
}

// workspaceFilesConfig is the fixture configuration of both specs.
var workspaceFilesConfig = map[string]any{
	"maxBytes": 1024, "maxFileBytes": 1024, "maxLines": 100, "maxEntries": 100,
	"search": map[string]any{"maxResults": 100, "maxEntries": 1000, "graceMs": 3000, "timeoutMs": 30000, "stderrMaxBytes": 65536},
}

// composeWorkspaceFiles provides the real fs-local backend in cwd and the real
// `workspaceFiles` service over it. The backend is wrapped so a test can
// replace `processPathFromHostPath`, which DSH does with
// `vi.spyOn(ctx.fs, 'processPathFromHostPath')` on the one shared service.
func composeWorkspaceFiles(t *testing.T, ctx cordis.Context, cwd string) *mappingFS {
	t.Helper()
	backend := ok[*fslocal.LocalFileSystem](t)(fslocal.NewLocalFileSystem(ctx, fslocal.Config{
		Cwd: cwd, DiffBasisMaxBytes: fslocal.DefaultDiffBasisMaxBytes,
	}))
	wrapped := &mappingFS{FileSystem: backend}
	ok[*cordis.Disposer](t)(ctx.Provide(dshfs.Key, dshfs.FileSystem(wrapped)))
	config := ok[workspacefiles.Config](t)(schemastery.Parse[workspacefiles.Config](workspacefiles.ConfigSchema, workspaceFilesConfig))
	service := ok[*workspacefiles.WorkspaceFiles](t)(workspacefiles.New(ctx, wrapped, config))
	ok[*cordis.Disposer](t)(ctx.Provide(workspacefiles.Key, service))
	return wrapped
}

// browser is the shared Fetch handler plus its Peer.
type browser struct {
	handler connection.ConnectionFetchHandler
	peer    connection.PeerScope
}

// composeConnection mounts Connection and returns its shared `/api` handler.
func composeConnection(t *testing.T, ctx cordis.Context) browser {
	t.Helper()
	mount(t, ctx, connection.Plugin{}, nil)
	service := ok[*connection.HostConnectionService](t)(cordis.Require(ctx, connection.Key))
	return browser{handler: service.CreateSharedFetchHandler("/api"), peer: service.BrowserPeer()}
}
