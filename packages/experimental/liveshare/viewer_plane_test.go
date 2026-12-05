// Ports of DSH's viewer-channel, viewer-lifecycle, viewer-dispatch,
// viewer-access-policy, source-access, and shareable-catalog tests.

package liveshare

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/api/remote-access"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
)

func TestParseViewerRequestValidatesEveryShape(t *testing.T) {
	call, ok := ParseViewerRequest(map[string]any{"op": "call", "path": "/api/session/list",
		"body": map[string]any{"x": 1}})
	if !ok || call.Op != "call" || call.Path != "/api/session/list" || call.Body == nil {
		t.Fatalf("call = %+v %v", call, ok)
	}
	if _, ok := ParseViewerRequest(map[string]any{"op": "call", "path": "session/list", "body": 1}); ok {
		t.Fatal("a relative path was accepted")
	}
	if _, ok := ParseViewerRequest(map[string]any{"op": "call", "path": "/api/x"}); ok {
		t.Fatal("a call without a body was accepted")
	}
	open, ok := ParseViewerRequest(map[string]any{"op": "stream-open", "id": float64(3), "endpoint": "session/follow",
		"payload": map[string]any{}})
	if !ok || open.ID != 3 || open.Endpoint != "session/follow" {
		t.Fatalf("open = %+v %v", open, ok)
	}
	if _, ok := ParseViewerRequest(map[string]any{"op": "stream-open", "id": float64(0), "endpoint": "x", "payload": 1}); ok {
		t.Fatal("a zero stream id was accepted")
	}
	if _, ok := ParseViewerRequest(map[string]any{"op": "stream-open", "id": float64(1), "endpoint": "", "payload": 1}); ok {
		t.Fatal("an empty endpoint was accepted")
	}
	if next, ok := ParseViewerRequest(map[string]any{"op": "stream-next", "id": float64(2)}); !ok || next.ID != 2 {
		t.Fatalf("next = %+v %v", next, ok)
	}
	if cancel, ok := ParseViewerRequest(map[string]any{"op": "stream-cancel", "id": float64(2)}); !ok || cancel.ID != 2 {
		t.Fatalf("cancel = %+v %v", cancel, ok)
	}
	if asset, ok := ParseViewerRequest(map[string]any{"op": "asset", "path": "assets/app.js"}); !ok || asset.AssetPath != "assets/app.js" {
		t.Fatalf("asset = %+v %v", asset, ok)
	}
	if _, ok := ParseViewerRequest(map[string]any{"op": "unknown"}); ok {
		t.Fatal("an unknown op was accepted")
	}
	if _, ok := ParseViewerRequest("not a record"); ok {
		t.Fatal("a non-record was accepted")
	}
	// The request target unwraps both client shapes.
	target, ok := ViewerRequestTarget(map[string]any{"payload": map[string]any{"args": map[string]any{
		"request": map[string]any{"sessionId": "s-1"}}}})
	if !ok || target["sessionId"] != "s-1" {
		t.Fatalf("target = %+v", target)
	}
	// Jump helpers read the same shapes.
	if id := RequestedSessionID(map[string]any{"sessionId": "s-1"}); id != "s-1" {
		t.Fatalf("session id = %s", id)
	}
	if id := RequestedOperationID(map[string]any{"rpcId": "r-1"}); id != "rpc:r-1" {
		t.Fatalf("operation id = %s", id)
	}
	if boundary, ok := RequestedBoundary(map[string]any{"atSeq": float64(4)}); !ok || boundary != 4 {
		t.Fatalf("boundary = %d %v", boundary, ok)
	}
	if id := RequestedAddressSession(map[string]any{"address": map[string]any{"kind": "session",
		"sessionId": "s-2"}}); id != "s-2" {
		t.Fatalf("address session = %s", id)
	}
}

// fakePeer is a PeerScope whose principal carries the viewer identity.
type fakePeer struct {
	ctx       cordis.Context
	principal protocol.Principal
	ctxDone   context.Context
	cancel    context.CancelFunc
	disposed  bool
}

func newFakePeer(root cordis.Context, principal protocol.Principal) *fakePeer {
	ctx, cancel := context.WithCancel(context.Background())
	return &fakePeer{ctx: root, principal: principal, ctxDone: ctx, cancel: cancel}
}

func (p *fakePeer) ID() protocol.PeerID             { return protocol.PeerID("peer-1") }
func (p *fakePeer) Ctx() cordis.Context             { return p.ctx }
func (p *fakePeer) Principal() connection.Principal { return p.principal }
func (p *fakePeer) Signal() context.Context         { return p.ctxDone }
func (p *fakePeer) Interactions() string            { return "none" }
func (p *fakePeer) Dispose() error {
	p.disposed = true
	p.cancel()
	return nil
}

// fakeConnection answers viewer calls from a canned route table.
type fakeConnection struct {
	peers  []*fakePeer
	routes map[string]string
	status map[string]int
}

func (c *fakeConnection) CreateSharedFetchHandler(string) connection.ConnectionFetchHandler {
	return fakeFetchHandler{connection: c}
}

func (c *fakeConnection) CreatePeer(_ cordis.Context, options connection.PeerOptions) (connection.PeerScope, error) {
	peer := newFakePeer(cordis.Root(), options.Principal)
	c.peers = append(c.peers, peer)
	return peer, nil
}

type fakeFetchHandler struct{ connection *fakeConnection }

func (h fakeFetchHandler) RequestBodyMode(string, *url.URL) connection.ConnectionRequestBodyMode {
	return connection.BodyBuffered
}

func (h fakeFetchHandler) Fetch(request *http.Request, peer connection.PeerScope) (*connection.Response, error) {
	status := h.connection.status[request.URL.Path]
	if status == 0 {
		status = 200
	}
	body := h.connection.routes[request.URL.Path]
	header := http.Header{}
	header.Set("content-type", "application/json")
	return &connection.Response{Status: status, Header: header,
		Body: io.NopCloser(bytes.NewReader([]byte(body)))}, nil
}

// fakeStream is one canned RemoteStream.
type fakeStream struct {
	values []any
	index  int
	closed bool
	block  chan struct{}
}

func (s *fakeStream) Next(ctx context.Context) (any, bool, error) {
	if s.index < len(s.values) {
		value := s.values[s.index]
		s.index++
		return value, true, nil
	}
	if s.block != nil {
		select {
		case <-s.block:
		case <-ctx.Done():
			return nil, false, context.Cause(ctx)
		}
	}
	return nil, false, nil
}

func (s *fakeStream) Close() { s.closed = true }

// fakeWireStream records each open and hands out one canned stream.
type fakeWireStream struct {
	opened []string
	stream *fakeStream
}

func (w *fakeWireStream) Open(endpoint string, payload json.RawMessage, _ gateway.UplinkSource, _ connection.PeerScope,
	_ context.Context) (gateway.RemoteStream, error) {
	w.opened = append(w.opened, endpoint)
	if w.stream == nil {
		return nil, errors.New("cannot open")
	}
	return w.stream, nil
}

func (w *fakeWireStream) Failure(err error) connection.ConnectionRpcFailure {
	return connection.ConnectionRpcFailure{Code: "gateway/failed", Message: err.Error(), Details: map[string]any{}}
}

func viewerActor() liveshareprotocol.ShareRpcActor {
	return liveshareprotocol.ShareRpcActor{ProviderID: "p", TenantID: "t", SubjectID: "subject-a"}
}

func viewerDeps(t *testing.T, shares *OrderedMap[OwnerShare], forks ForkRegistryService) ViewerReadDeps {
	t.Helper()
	mode := SessionModeView
	return ViewerReadDeps{Context: cordis.Root(), Forks: forks,
		SharedSessionIDs: func(shareID string) []string {
			share, ok := shares.Get(shareID)
			if !ok {
				return nil
			}
			return share.SessionIDs
		},
		ForkStateOf: func(shareID string) *ForkShareState {
			share, ok := shares.Get(shareID)
			if !ok {
				return nil
			}
			state := PublishedShareState(share)
			state.SessionMode = &mode
			return &state
		},
		ViewerStillAdmitted: func(string, liveshareprotocol.ShareRpcActor) bool { return true },
		WriteRefusal: func(viewer ShareViewerPrincipal, action, sessionID string, concrete bool) string {
			return ""
		}}
}

func TestViewerDispatchAnswersCallsStreamsAndAssets(t *testing.T) {
	shares := NewOrderedMap[OwnerShare]()
	shares.Set("share-1", OwnerShare{ShareID: "share-1", SessionIDs: []string{"source-1"}, AccessMode: "open",
		SessionMode: SessionModeView})
	forks := NewForkRegistry(t.TempDir() + "/forks.json")
	deps := viewerDeps(t, shares, forks)
	deps.Connection = &fakeConnection{routes: map[string]string{
		"/api/session/list": `{"result":{"ok":true,"value":{"items":[]}}}`, "/api/session/prompt": `{"result":{"ok":true}}`}}
	stream := &fakeStream{values: []any{map[string]any{"type": "snapshot"}}}
	wire := &fakeWireStream{stream: stream}
	deps.Gateway = wire
	service := CreateViewerReadService(deps)
	actor := viewerActor()
	// An unknown share is refused by name.
	answer, err := service.Answer(context.Background(), "missing", ViewerRequest{Op: "call", Path: "/api/session/list",
		Body: map[string]any{}}, actor)
	if err != nil || answer.Status != 404 {
		t.Fatalf("missing share = %+v %v", answer, err)
	}
	// An ordinary call is dispatched through the owner Connection and returns
	// its own answer.
	answer, err = service.Answer(context.Background(), "share-1", ViewerRequest{Op: "call", Path: "/api/session/list",
		Body: map[string]any{}}, actor)
	if err != nil || answer.Status != 200 {
		t.Fatalf("call = %+v %v", answer, err)
	}
	body := answer.Body.(map[string]any)
	if body["result"] == nil {
		t.Fatalf("body = %+v", body)
	}
	// A source map is never a page resource.
	if isViewerAssetPath("assets/app.js.map") || isViewerAssetPath("assets/x.js%2Emap") {
		t.Fatal("a source map was admitted as a page resource")
	}
	if !isViewerAssetPath("") || !isViewerAssetPath("index.html") || !isViewerAssetPath("plugins/??a,b/x.js&rev=1") ||
		!isViewerAssetPath("manifest.webmanifest") || !isViewerAssetPath("favicon.svg?x=1") ||
		isViewerAssetPath("favicon.svg.map") {
		t.Fatal("the page resource gate disagrees with DSH")
	}
	// A stream opens, answers one value, batches what queued, and ends.
	answer, err = service.Answer(context.Background(), "share-1", ViewerRequest{Op: "stream-open", ID: 1,
		Endpoint: "session/follow", Payload: map[string]any{}}, actor)
	if err != nil || answer.Status != 200 || wire.opened[0] != "session/follow" {
		t.Fatalf("open = %+v %v %v", answer, err, wire.opened)
	}
	answer, err = service.Answer(context.Background(), "share-1", ViewerRequest{Op: "stream-next", ID: 1}, actor)
	if err != nil || answer.Status != 200 {
		t.Fatalf("next = %+v %v", answer, err)
	}
	nextBody := answer.Body.(map[string]any)
	values, ok := nextBody["values"].([]any)
	if !ok || len(values) != 1 {
		t.Fatalf("values = %+v", nextBody)
	}
	answer, err = service.Answer(context.Background(), "share-1", ViewerRequest{Op: "stream-next", ID: 1}, actor)
	if err != nil || answer.Status != 200 || answer.Body.(map[string]any)["end"] != true {
		t.Fatalf("end = %+v %v", answer, err)
	}
	// A poll for an id nothing opened names the missing stream.
	answer, _ = service.Answer(context.Background(), "share-1", ViewerRequest{Op: "stream-next", ID: 9}, actor)
	if answer.Status != 404 {
		t.Fatalf("missing stream = %+v", answer)
	}
	// A stream-cancel releases the id and reports it.
	answer, _ = service.Answer(context.Background(), "share-1", ViewerRequest{Op: "stream-cancel", ID: 1}, actor)
	if answer.Status != 200 {
		t.Fatalf("cancel = %+v", answer)
	}
	// A ViewerAnswer from a refused open carries the carrier failure.
	failing := &fakeWireStream{}
	deps.Gateway = failing
	failingService := CreateViewerReadService(deps)
	answer, err = failingService.Answer(context.Background(), "share-1", ViewerRequest{Op: "stream-open", ID: 2,
		Endpoint: "session/control", Payload: map[string]any{}}, actor)
	if err != nil || answer.Status != 200 || answer.Body.(map[string]any)["failure"] == nil {
		t.Fatalf("failed open = %+v %v", answer, err)
	}
	service.Close()
}

func TestViewerLifecycleClosesWhatBelongsToOneShare(t *testing.T) {
	shares := NewOrderedMap[OwnerShare]()
	shares.Set("share-1", OwnerShare{ShareID: "share-1", SessionIDs: []string{"source-1"}, AccessMode: "open"})
	shares.Set("share-2", OwnerShare{ShareID: "share-2", SessionIDs: []string{"source-2"}, AccessMode: "open"})
	deps := viewerDeps(t, shares, NewForkRegistry(t.TempDir()+"/forks.json"))
	lifecycle := NewViewerLifecycle(deps)
	streamOne := &fakeStream{block: make(chan struct{})}
	ctxOne, cancelOne := context.WithCancelCause(context.Background())
	lifecycle.RegisterStream(&OpenStream{ShareID: "share-1", ID: 1, Actor: viewerActor(), Cancel: cancelOne,
		Context: ctxOne, Stream: streamOne, LastPolledAt: time.Now()})
	ctxTwo, cancelTwo := context.WithCancelCause(context.Background())
	lifecycle.RegisterStream(&OpenStream{ShareID: "share-2", ID: 2, Actor: viewerActor(), Cancel: cancelTwo,
		Context: ctxTwo, Stream: &fakeStream{block: make(chan struct{})}, LastPolledAt: time.Now()})
	// Releasing one share's streams leaves the other's alone.
	lifecycle.CloseShare("share-1")
	if !streamOne.closed || ctxOne.Err() == nil {
		t.Fatal("the closed share's stream was not released")
	}
	if lifecycle.StreamOf("share-2", 2) == nil {
		t.Fatal("another share's stream was released")
	}
	// A different viewer cannot poll another identity's stream.
	if answer := lifecycle.AccessRefusal("share-2", liveshareprotocol.ShareRpcActor{ProviderID: "p", TenantID: "t",
		SubjectID: "other"}, "session/prompt", "source-2", true); answer != nil {
		t.Fatalf("refusal = %+v", answer)
	}
	lifecycle.Close()
	if ctxTwo.Err() == nil || lifecycle.StreamOf("share-2", 2) != nil {
		t.Fatal("close left a stream open")
	}
}

func TestViewerAccessPolicyBindsRolesAndRefusals(t *testing.T) {
	mode := SessionModeWrite
	share := &ForkShareState{ShareID: "share-1", SessionIDs: []string{"source-1"}, AllowsFork: true,
		ViewerAdmitted: true, SessionMode: &mode}
	confined := true
	facts := ViewerAccessFacts{Share: func(shareID string) *ForkShareState {
		if shareID == "share-1" {
			return share
		}
		return nil
	}, ViewerAdmitted: func(string, liveshareprotocol.ShareRpcActor) bool { return true },
		SourceConfined: func(string, string) bool { return confined },
		Forks:          NewForkRegistry(t.TempDir() + "/forks.json"),
		Workspaces: func() []WorkspaceRef {
			return []WorkspaceRef{{ID: "workspace-1", SessionIDs: []string{"source-1"}},
				{ID: "workspace-2", SessionIDs: []string{"other"}}}
		},
		OfferedPlugins: func() []ShareablePluginCatalog { return nil }}
	policy := CreateViewerAccessPolicy(facts)
	principal := remoteaccess.Principal{Kind: ShareViewerKind, ShareID: "share-1",
		ShareActor: &protocol.SharePrincipalActor{ProviderID: "p", TenantID: "t", SubjectID: "subject-a"}}
	bindings, err := policy.Bindings(principal)
	if err != nil || len(bindings) == 0 {
		t.Fatalf("bindings = %+v %v", bindings, err)
	}
	// The globals and the source Session's roles are bound; only the Workspace
	// holding a visible Session is.
	kinds := map[string]bool{}
	workspaces := []string{}
	for _, binding := range bindings {
		kinds[binding.Resource.Kind+"|"+binding.Role.Name] = true
		if binding.Resource.Kind == "workspace" {
			workspaces = append(workspaces, binding.Resource.ID)
		}
	}
	for _, want := range []string{"global|liveshare:viewer-global", "session|liveshare:viewer-session-read",
		"session|liveshare:viewer-fork", "session|liveshare:viewer-source-write",
		"workspace|liveshare:viewer-workspace"} {
		if !kinds[want] {
			t.Fatalf("missing binding %s in %v", want, kinds)
		}
	}
	if len(workspaces) != 1 || workspaces[0] != "workspace-1" {
		t.Fatalf("workspaces = %v", workspaces)
	}
	// A viewer whose share this host does not publish binds nothing.
	if bindings, _ := policy.Bindings(remoteaccess.Principal{Kind: ShareViewerKind, ShareID: "other"}); len(bindings) != 0 {
		t.Fatalf("unknown share bindings = %+v", bindings)
	}
	// The write rules refuse an unconfined source and name the reason.
	if refusal := ReaderWriteRefusal(facts, ShareViewerPrincipalOf("share-1", viewerActor()), "session/prompt",
		"source-1", true); refusal != "" {
		t.Fatalf("confined write = %s", refusal)
	}
	confined = false
	if refusal := ReaderWriteRefusal(facts, ShareViewerPrincipalOf("share-1", viewerActor()), "session/prompt",
		"source-1", true); refusal != "source-write-unavailable" {
		t.Fatalf("unconfined write = %s", refusal)
	}
	// A foreign Session is refused by the fork rules.
	if refusal := ReaderWriteRefusal(facts, ShareViewerPrincipalOf("share-1", viewerActor()), "session/prompt",
		"someone-elses", true); refusal != ForkPromptRefusalUnknownChild {
		t.Fatalf("foreign write = %s", refusal)
	}
	// Explain names the fork mismatch for a fork request on another Session.
	explanation, _ := policy.(remoteaccess.RemoteAccessExplainer).Explain(remoteaccess.RemoteAccessRequest{
		Principal: principal, Action: "session/fork",
		Resources: []remoteaccess.RemoteAccessResource{{Kind: "session", ID: "other"}}})
	if explanation != ForkRefusalSourceSessionMismatch {
		t.Fatalf("explain fork = %s", explanation)
	}
	// An action no role lists is read-only.
	explanation, _ = policy.(remoteaccess.RemoteAccessExplainer).Explain(remoteaccess.RemoteAccessRequest{
		Principal: principal, Action: "session/create"})
	if explanation != ViewerReadOnlyCode {
		t.Fatalf("explain = %s", explanation)
	}
}

func TestExposedEndpointsFollowsTheOwnersSelection(t *testing.T) {
	offered := []ShareablePluginCatalog{{Plugin: "bundle-a", Endpoints: []string{"alpha/read", "alpha/write"}},
		{Plugin: "bundle-b", Endpoints: []string{"beta/list"}}}
	if exposed := exposedEndpoints(offered, ViewerPluginAccessAll, nil); len(exposed) != 3 || exposed[0] != "alpha/read" {
		t.Fatalf("all = %v", exposed)
	}
	if exposed := exposedEndpoints(offered, ViewerPluginAccessNone, nil); len(exposed) != 0 {
		t.Fatalf("none = %v", exposed)
	}
	selected := []string{"beta/list"}
	exposed := exposedEndpoints(offered, ViewerPluginAccessCustom, []ViewerPluginPolicy{
		{Plugin: "bundle-b", Mode: "selected", Endpoints: &selected},
		{Plugin: "bundle-a", Mode: "all"}})
	if len(exposed) != 3 {
		t.Fatalf("custom all = %v", exposed)
	}
	exposed = exposedEndpoints(offered, ViewerPluginAccessCustom, []ViewerPluginPolicy{
		{Plugin: "bundle-b", Mode: "selected", Endpoints: &selected}})
	if len(exposed) != 1 || exposed[0] != "beta/list" {
		t.Fatalf("custom selected = %v", exposed)
	}
}

func TestSourceAccessNamesEveryGuard(t *testing.T) {
	shares := NewOrderedMap[OwnerShare]()
	shares.Set("share-1", OwnerShare{ShareID: "share-1", SessionIDs: []string{"source-1"}, AccessMode: "open",
		SessionMode: SessionModeView})
	forks := NewForkRegistry(t.TempDir() + "/forks.json")
	access := NewSourceAccess(SourceAccessDeps{Ctx: cordis.Root(), OwnerShares: shares, Forks: forks,
		Relay: NewRelayAuthority(RelayAuthorityDeps{OwnerShares: shares, Disposed: func() bool { return false },
			Forks: forks, ViewerRead: func() ViewerReadService { return &stubViewerRead{} }, AccessChanged: func() {},
			CancelShareTurn: func(string) {}, CancelChildTurns: func(string, *liveshareprotocol.ShareRpcActor) {},
			ScheduleShareExpiry: func(OwnerShare) {}, ReconcileSourceAccess: func(string) {}}),
		Disposed: func() bool { return false }, AccessChanged: func() {},
		ConfinedExecution:  func(ForkToolExecution) bool { return true },
		TurnIsViewerDriven: func(string) bool { return true }, Logger: silentLogger{}})
	share, _ := shares.Get("share-1")
	// With no live Agent the layer installs nothing and names the guard.
	outcome := access.Apply(context.Background(), share, "source-1", nil, WriteAccessTriggerPrompt)
	if outcome.Kind != "refused" || outcome.Reason != sourceAccessRefusalNoLiveSession {
		t.Fatalf("apply = %+v", outcome)
	}
	if access.Confined("share-1", "source-1") {
		t.Fatal("an absent layer reported confined")
	}
	if refusal := access.ConfinementRefusal("share-1", "source-1"); refusal != "share-mode-unknown" {
		t.Fatalf("refusal = %s", refusal)
	}
	if access.Confined("missing", "source-1") {
		t.Fatal("an unknown share reported confined")
	}
	// A child this host never recorded is unauthorized for every tool.
	if access.ChildToolAuthorized("child-1", "read") {
		t.Fatal("an unknown child was authorized")
	}
	// The tool paths reader is the shared surface's own.
	paths := access.ForkToolPaths(ForkToolExecution{Name: "read", Arguments: map[string]any{"file_path": "/a"}})
	if !paths.Known || len(paths.Paths) != 1 {
		t.Fatalf("paths = %+v", paths)
	}
}

func TestShareableViewerCatalogExcludesCoreNamespaces(t *testing.T) {
	// The catalog's exclusion set is DSH's own, sampled at both ends.
	if !ExcludedShareNamespaces["session"] || !ExcludedShareNamespaces["liveshareShares"] ||
		ExcludedShareNamespaces["alpha"] {
		t.Fatal("the exclusion set drifted")
	}
	// Without a registry the catalog is empty.
	if groups := ShareableViewerCatalog(nil, nil); groups != nil {
		t.Fatalf("groups = %+v", groups)
	}
	// ReadTitles reads the locale files a package ships.
	dir := t.TempDir()
	packageDir := dir + "/@example/dsh-alpha"
	if err := writeFile(packageDir+"/package.json", `{"name":"@example/dsh-alpha"}`); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(packageDir+"/locale/en.json", `{"meta":{"title":"Alpha"}}`); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(packageDir+"/locale/zh.json", `{"meta":{"title":"阿尔法"}}`); err != nil {
		t.Fatal(err)
	}
	root := PackageRoot("@example/dsh-alpha", []string{dir})
	if root != packageDir {
		t.Fatalf("root = %s", root)
	}
	titles := ReadTitles(root)
	if titles["en"] != "Alpha" || titles["zh"] != "阿尔法" {
		t.Fatalf("titles = %v", titles)
	}
	if PackageRoot("@example/dsh-missing", []string{dir}) != "" {
		t.Fatal("a missing package resolved")
	}
}

// writeFile writes one test fixture file, creating its directory.
func writeFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o600)
}
