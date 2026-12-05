// Port of DSH packages/client/ui-deliverables/src/present-open.ts: serve
// change summaries and comparisons, and open declared or changed workspace
// files verified by the viewed Session's filesystem.

package uideliverables

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/api/session-controller"
	"github.com/zeokeel/zeokeel/packages/api/workspace-files"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/core/session"
	toolpresent "github.com/zeokeel/zeokeel/packages/deliverables/tool-present"
	"github.com/zeokeel/zeokeel/packages/deliverables/workspace-changes"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	nativecommand "github.com/zeokeel/zeokeel/packages/util/native-command"
)

// errAborted is the rejection a request observes once the plugin was disposed
// (DSH: a fresh `AbortError`).
var errAborted = errors.New("This operation was aborted")

// SessionQuery is the `sessionQuery` member this package reads: one full event
// with its Session header. DSH types it structurally; the Go service key is a
// concrete engine, so the consumer side names the members it calls.
type SessionQuery interface {
	ReadEvent(signal context.Context, request sessionquery.SessionEventReadRequest) (*sessionquery.SessionEventWindow, error)
}

// SessionController is the `sessionController` member this package reads: the
// serving desktop, its file associations, and the native open of one verified
// path.
type SessionController interface {
	WorkspaceDesktop() sessioncontroller.WorkspaceDesktop
	WorkspacePathApplications(inv *gateway.Invocation, request sessioncontroller.WorkspacePathApplicationsRequest) ([]nativecommand.NativeFileApplication, error)
	OpenWorkspacePath(inv *gateway.Invocation, request sessioncontroller.SessionOpenWorkspacePathRequest) (sessioncontroller.SessionOpenWorkspacePathValue, error)
}

// WorkspaceFileService is the `workspaceFiles` member this package reads: the
// viewed Session's scope and one regular file's stat.
type WorkspaceFileService interface {
	ScopeOf(signal context.Context, sessionID string) (*workspacefiles.WorkspaceFileScope, error)
	Stat(signal context.Context, scope *workspacefiles.WorkspaceFileScope, path string) (workspacefiles.WorkspaceFileStat, error)
}

// The ported services must keep implementing the members this package reads;
// the inject list is what DSH declares, these assertions are what Go needs.
var (
	_ SessionQuery         = (*sessionquery.SessionQueryEngine)(nil)
	_ SessionController    = (*sessioncontroller.SessionController)(nil)
	_ WorkspaceFileService = (*workspacefiles.WorkspaceFiles)(nil)
)

// services are the resolved seams of one activation.
type services struct {
	connection *connection.HostConnectionService
	fs         dshfs.FileSystem
	sessions   SessionQuery
	controller SessionController
	files      WorkspaceFileService
	changes    workspacechanges.WorkspaceChanges
}

// resolveServices reads the injected services, refusing one that does not
// expose the members this package calls.
func resolveServices(ctx cordis.Context) (*services, error) {
	conn, err := cordis.Require(ctx, connection.Key)
	if err != nil {
		return nil, err
	}
	filesystem, err := cordis.Require(ctx, dshfs.Key)
	if err != nil {
		return nil, err
	}
	changes, err := cordis.Require(ctx, workspacechanges.Key)
	if err != nil {
		return nil, err
	}
	raw, ok := ctx.GetNamed(sessionquery.ServiceName)
	if !ok {
		return nil, fmt.Errorf("ui-deliverables: %s service is unavailable", sessionquery.ServiceName)
	}
	sessions, ok := raw.(SessionQuery)
	if !ok {
		return nil, fmt.Errorf("ui-deliverables: %s does not expose readEvent", sessionquery.ServiceName)
	}
	raw, ok = ctx.GetNamed(sessioncontroller.ServiceName)
	if !ok {
		return nil, fmt.Errorf("ui-deliverables: %s service is unavailable", sessioncontroller.ServiceName)
	}
	controller, ok := raw.(SessionController)
	if !ok {
		return nil, fmt.Errorf("ui-deliverables: %s does not expose the desktop members", sessioncontroller.ServiceName)
	}
	raw, ok = ctx.GetNamed(workspacefiles.ServiceName)
	if !ok {
		return nil, fmt.Errorf("ui-deliverables: %s service is unavailable", workspacefiles.ServiceName)
	}
	workspaceFiles, ok := raw.(WorkspaceFileService)
	if !ok {
		return nil, fmt.Errorf("ui-deliverables: %s does not expose scopeOf/stat", workspacefiles.ServiceName)
	}
	return &services{
		connection: conn, fs: filesystem, sessions: sessions, controller: controller,
		files: workspaceFiles, changes: changes,
	}, nil
}

// noStore is `{ headers: { 'cache-control': 'no-store' } }`.
func noStore() http.Header {
	return http.Header{"Cache-Control": {"no-store"}}
}

// textResponse is `new Response(text, { status })`: Node's Fetch sets a
// `text/plain;charset=UTF-8` content type for a string body.
func textResponse(status int, text string) *connection.Response {
	header := http.Header{"Content-Type": {"text/plain;charset=UTF-8"}}
	return &connection.Response{Status: status, Header: header, Body: bytes.NewBufferString(text)}
}

// jsonResponse is `Response.json(value, { headers: ... })`.
func jsonResponse(value any, header http.Header) (*connection.Response, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if header == nil {
		header = http.Header{}
	}
	header.Set("Content-Type", "application/json")
	return &connection.Response{Status: http.StatusOK, Header: header, Body: bytes.NewReader(encoded)}, nil
}

// noContent is `new Response(null, { status: 204, headers })`.
func noContent() *connection.Response {
	return &connection.Response{Status: http.StatusNoContent, Header: noStore()}
}

// coordinate is DSH `coordinate`: a query member that is a decimal safe
// integer.
func coordinate(value string) (int, bool) {
	if !numeric.MatchString(value) {
		return 0, false
	}
	number, err := strconv.ParseFloat(value, 64)
	if err != nil || !isSafeInteger(number) {
		return 0, false
	}
	return int(number), true
}

// throwIfAborted is `signal.throwIfAborted()`: the abort cause when the signal
// is settled, else nil.
func throwIfAborted(signal context.Context) error {
	return context.Cause(signal)
}

// failureStatus translates lookup and filesystem failures into the not-found
// or failure status the browser retries from (DSH `failureStatus`).
func failureStatus(err error) int {
	missing := false
	if remote := gateway.RemoteErrorOf(err); remote != nil {
		switch remote.Code {
		case session.RemoteErrorSessionNotFound, workspacefiles.CodeNotFound, workspacefiles.CodeNotRegularFile:
			missing = true
		}
	}
	if !missing {
		if code, ok := dsherror.CodeOf(err); ok {
			switch code {
			case sessionquery.CodeSessionNotFound, sessionquery.CodeEventNotFound, "ENOENT", "ENOTDIR",
				"FS_NOT_FOUND", "FS_NOT_DIRECTORY", "FS_NOT_REGULAR_FILE":
				missing = true
			}
		}
	}
	if missing {
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

// pendingRequests tracks the in-flight route handlers: disposal aborts them
// through the shared lifetime and waits until each settled.
type pendingRequests struct {
	mu       sync.Mutex
	lifetime context.Context
	abort    context.CancelCauseFunc
	closed   bool
	inflight sync.WaitGroup
}

// enter derives one request's signal from its carrier signal and the plugin
// lifetime, and registers the request as in flight.
func (p *pendingRequests) enter(request *http.Request) (context.Context, func(), error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, nil, errAborted
	}
	p.inflight.Add(1)
	p.mu.Unlock()
	signal, cancel := context.WithCancelCause(request.Context())
	stop := context.AfterFunc(p.lifetime, func() { cancel(errAborted) })
	leave := func() {
		stop()
		cancel(nil)
		p.inflight.Done()
	}
	return signal, leave, nil
}

// close aborts every request and waits for the in-flight handlers to settle.
func (p *pendingRequests) close() {
	p.mu.Lock()
	p.closed = true
	p.abort(errAborted)
	p.mu.Unlock()
	p.inflight.Wait()
}

// RegisterPresentOpen registers the deliverables routes inside Connection's
// authentication fence: desktop metadata, change summaries and comparisons,
// declared-file actions, and changed-file opening (DSH `registerPresentOpen`).
func RegisterPresentOpen(ctx cordis.Context) error {
	svc, err := resolveServices(ctx)
	if err != nil {
		return err
	}
	if _, err := svc.connection.RegisterFetch(ctx, connection.ConnectionFetchRoute{
		Path: PresentHostPath, Methods: []connection.ConnectionFetchMethod{http.MethodGet}, RequestBody: connection.BodyBuffered,
		Fetch: func(*http.Request) (*connection.Response, error) {
			return jsonResponse(svc.controller.WorkspaceDesktop(), noStore())
		},
	}); err != nil {
		return err
	}
	if _, err := svc.connection.RegisterFetch(ctx, connection.ConnectionFetchRoute{
		Path: ChangedFilesPath, Methods: []connection.ConnectionFetchMethod{http.MethodGet}, RequestBody: connection.BodyBuffered,
		Fetch: func(request *http.Request) (*connection.Response, error) {
			return handleChangesSummary(svc, request)
		},
	}); err != nil {
		return err
	}
	lifetime, abort := context.WithCancelCause(context.Background())
	pending := &pendingRequests{lifetime: lifetime, abort: abort}
	if _, err := ctx.EffectLabeled("ui-deliverables: pending native opens", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(pending.close)}
	}); err != nil {
		abort(errAborted)
		return err
	}
	for _, route := range []struct {
		path    string
		methods []connection.ConnectionFetchMethod
		handler func(*services, context.Context, *http.Request) (*connection.Response, error)
	}{
		{PresentOpenPath, []connection.ConnectionFetchMethod{http.MethodGet, http.MethodPost}, handlePresentOpen},
		{ChangesOpenPath, []connection.ConnectionFetchMethod{http.MethodGet, http.MethodPost}, handleChangesOpen},
		{ChangesDiffPath, []connection.ConnectionFetchMethod{http.MethodGet}, handleChangesDiff},
	} {
		handler := route.handler
		if _, err := svc.connection.RegisterFetch(ctx, connection.ConnectionFetchRoute{
			Path:        route.path,
			Methods:     route.methods,
			RequestBody: connection.BodyBuffered,
			Fetch: func(request *http.Request) (*connection.Response, error) {
				signal, leave, err := pending.enter(request)
				if err != nil {
					return nil, err
				}
				defer leave()
				return handler(svc, signal, request)
			},
		}); err != nil {
			return err
		}
	}
	return nil
}

// readTarget reads the addressed event once the Host desktop is known to be
// available (DSH `readTarget`).
func readTarget(svc *services, signal context.Context, id string, seq int) (*sessionquery.SessionEventWindow, *connection.Response, error) {
	if err := throwIfAborted(signal); err != nil {
		return nil, nil, err
	}
	if !svc.controller.WorkspaceDesktop().Available {
		return nil, textResponse(http.StatusConflict, "Host desktop unavailable."), nil
	}
	before, after := 0, 0
	window, err := svc.sessions.ReadEvent(signal, sessionquery.SessionEventReadRequest{
		SessionID: session.SessionID(id), Seq: session.SessionSeq(seq), Before: &before, After: &after,
	})
	if err != nil {
		return nil, nil, err
	}
	return window, nil, nil
}

// openVerified opens one verified Host path. A file is verified through the
// Session filesystem; a directory is verified by the Host filesystem mapping
// alone (DSH `openVerified`).
func (svc *services) openVerified(signal context.Context, request *http.Request, path string, action PresentedAction) (*connection.Response, error) {
	mapped, ok := svc.fs.ProcessPathFromHostPath(path)
	if !ok {
		return textResponse(http.StatusUnprocessableEntity, "Path has no verified Host path."), nil
	}
	target, err := svc.fs.Resolve(signal, mapped, dshfs.ResolveOptions{})
	if err != nil {
		return nil, err
	}
	if svc.fs.ProcessPath(target) != path {
		return textResponse(http.StatusUnprocessableEntity, "Path has no verified Host path."), nil
	}
	if err := throwIfAborted(signal); err != nil {
		return nil, err
	}
	invocation := &gateway.Invocation{Signal: signal}
	if request.Method == http.MethodGet {
		applications, err := svc.controller.WorkspacePathApplications(invocation,
			sessioncontroller.WorkspacePathApplicationsRequest{Path: path})
		if err != nil {
			return nil, err
		}
		return jsonResponse(applications, noStore())
	}
	open := sessioncontroller.SessionOpenWorkspacePathRequest{Path: path}
	if action == PresentedActionReveal {
		open.Action = action
	} else if application := request.URL.Query().Get("application"); application != "" {
		open.Application = application
	}
	if _, err := svc.controller.OpenWorkspacePath(invocation, open); err != nil {
		return nil, err
	}
	return noContent(), nil
}

// handlePresentOpen serves `/api/present.open` (DSH `handlePresentOpen`).
func handlePresentOpen(svc *services, signal context.Context, request *http.Request) (*connection.Response, error) {
	query := request.URL.Query()
	action := query.Get("action")
	if action == "" {
		action = PresentedActionOpen
	}
	if action != PresentedActionOpen && action != PresentedActionReveal {
		return textResponse(http.StatusBadRequest, "Invalid file action."), nil
	}
	id := query.Get("sessionId")
	seq, seqOK := coordinate(query.Get("seq"))
	index, indexOK := coordinate(query.Get("index"))
	if id == "" || !seqOK || !indexOK {
		return textResponse(http.StatusBadRequest, "Invalid Presented file coordinates."), nil
	}
	response, err := presentOpen(svc, signal, request, id, seq, index, action)
	if err != nil {
		if cause := throwIfAborted(signal); cause != nil {
			return nil, cause
		}
		return textResponse(failureStatus(err), "Presented file unavailable."), nil
	}
	return response, nil
}

// presentOpen resolves one presented declaration and opens it.
func presentOpen(svc *services, signal context.Context, request *http.Request, id string, seq, index int, action PresentedAction) (*connection.Response, error) {
	window, response, err := readTarget(svc, signal, id, seq)
	if err != nil || response != nil {
		return response, err
	}
	var declared sf.Value = sf.Undefined
	if window != nil && window.Target.Type == toolpresent.EventPresented {
		if data, ok := IsPresentedData(window.Target.Data); ok && index < len(data.Files) {
			declared = data.Files[index]
		}
	}
	file, ok := IsPresentedFile(declared)
	if !ok {
		return textResponse(http.StatusNotFound, "Presented file not found in this Session result."), nil
	}
	if err := throwIfAborted(signal); err != nil {
		return nil, err
	}
	scope, err := svc.files.ScopeOf(signal, id)
	if err != nil {
		return nil, err
	}
	if scope == nil {
		return textResponse(http.StatusNotFound, "Presented file Session not found."), nil
	}
	stat, err := svc.files.Stat(signal, scope, file.Path)
	if err != nil {
		return nil, err
	}
	return svc.openVerified(signal, request, stat.AbsolutePath, action)
}

// handleChangesSummary serves the summary one `workspace/changes` event
// announced, without its snapshot ids (DSH `handleChangesSummary`).
func handleChangesSummary(svc *services, request *http.Request) (*connection.Response, error) {
	query := request.URL.Query()
	id := query.Get("sessionId")
	seq, seqOK := coordinate(query.Get("seq"))
	if id == "" || !seqOK {
		return textResponse(http.StatusBadRequest, "Invalid change summary coordinates."), nil
	}
	summary := svc.changes.Summary(session.SessionID(id), session.SessionSeq(seq))
	if summary == nil {
		return textResponse(http.StatusNotFound, "Change summary unavailable."), nil
	}
	files := summary.Files
	if files == nil {
		files = []workspacechanges.WorkspaceChangedFile{}
	}
	return jsonResponse(ChangesSummary{
		Turn: summary.Turn, Cwd: summary.Cwd, Files: files,
		Total: summary.Total, Added: summary.Added, Deleted: summary.Deleted,
	}, noStore())
}

// changedFileCoordinates reads a changed file's coordinates from a route
// query, or the 400 to answer with (DSH `changedFileCoordinates`).
func changedFileCoordinates(request *http.Request) (string, int, int, *connection.Response) {
	query := request.URL.Query()
	id := query.Get("sessionId")
	seq, seqOK := coordinate(query.Get("seq"))
	index, indexOK := coordinate(query.Get("index"))
	if id == "" || !seqOK || !indexOK {
		return "", 0, 0, textResponse(http.StatusBadRequest, "Invalid changed file coordinates.")
	}
	return id, seq, index, nil
}

// handleChangesDiff serves one listed file's comparison; 404 once the Host no
// longer serves the summary or the index names no file (DSH
// `handleChangesDiff`).
func handleChangesDiff(svc *services, signal context.Context, request *http.Request) (*connection.Response, error) {
	id, seq, index, refusal := changedFileCoordinates(request)
	if refusal != nil {
		return refusal, nil
	}
	diff, err := svc.changes.Diff(signal, session.SessionID(id), session.SessionSeq(seq), index)
	if err != nil {
		if cause := throwIfAborted(signal); cause != nil {
			return nil, cause
		}
		return textResponse(failureStatus(err), "Change comparison unavailable."), nil
	}
	if diff == nil {
		return textResponse(http.StatusNotFound, "Change comparison unavailable."), nil
	}
	return jsonResponse(diff, noStore())
}

// handleChangesOpen opens one listed changed file (DSH `handleChangesOpen`).
func handleChangesOpen(svc *services, signal context.Context, request *http.Request) (*connection.Response, error) {
	action := request.URL.Query().Get("action")
	if action == "" {
		action = PresentedActionOpen
	}
	if action != PresentedActionOpen && action != PresentedActionReveal {
		return textResponse(http.StatusBadRequest, "Invalid file action."), nil
	}
	id, seq, index, refusal := changedFileCoordinates(request)
	if refusal != nil {
		return refusal, nil
	}
	response, err := changesOpen(svc, signal, request, id, seq, index, action)
	if err != nil {
		if cause := throwIfAborted(signal); cause != nil {
			return nil, cause
		}
		return textResponse(failureStatus(err), "Changed file unavailable."), nil
	}
	return response, nil
}

// changesOpen resolves one listed changed file and opens it.
func changesOpen(svc *services, signal context.Context, request *http.Request, id string, seq, index int, action PresentedAction) (*connection.Response, error) {
	if err := throwIfAborted(signal); err != nil {
		return nil, err
	}
	if !svc.controller.WorkspaceDesktop().Available {
		return textResponse(http.StatusConflict, "Host desktop unavailable."), nil
	}
	changes := svc.changes.Summary(session.SessionID(id), session.SessionSeq(seq))
	if changes == nil {
		return textResponse(http.StatusNotFound, "Change summary unavailable."), nil
	}
	if index >= len(changes.Files) {
		return textResponse(http.StatusNotFound, "Changed file not found in this summary."), nil
	}
	scope := &workspacefiles.WorkspaceFileScope{SessionID: id, WorkspaceRoot: changes.Cwd}
	stat, err := svc.files.Stat(signal, scope, changes.Files[index].Path)
	if err != nil {
		return nil, err
	}
	return svc.openVerified(signal, request, stat.AbsolutePath, action)
}
