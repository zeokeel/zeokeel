// Port of DSH packages/client/connection/tests/fetch-routes.host.spec.ts.

package connection

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// guestPrincipal is the test-only non-owner caller (DSH `test-guest`).
var guestPrincipal = Principal{Kind: "test-guest"}

func fetchMounted(t *testing.T) (cordis.Context, *HostConnectionService, *cordis.Fiber) {
	t.Helper()
	root := newRoot(t)
	fiber := plugin(t, root, funcPlugin{apply: func(owner cordis.Context) error {
		if _, err := NewConnectionAuthentication(owner); err != nil {
			return err
		}
		_, err := NewHostConnectionService(owner, nil)
		return err
	}}, nil)
	connection, _ := root.Get(Key)
	return root, connection, fiber
}

func fetchRequest(t *testing.T, method, target string, body string) *http.Request {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request, err := http.NewRequest(method, target, reader)
	if err != nil {
		t.Fatal(err)
	}
	return request
}

func readBody(t *testing.T, response *Response) string {
	t.Helper()
	if response.Body == nil {
		return ""
	}
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestFetchRoutesDispatchOwnedMethods(t *testing.T) {
	root, connection, _ := fetchMounted(t)
	var calls atomic.Int32
	dispose := ok[func()](t)(connection.RegisterFetch(root, ConnectionFetchRoute{
		Path: "/api/session.export", Methods: []string{"GET", "HEAD", "POST"}, RequestBody: BodyStreaming,
		Fetch: func(request *http.Request) (*Response, error) {
			calls.Add(1)
			return jsonResponse(map[string]any{"query": request.URL.Query().Get("sessionId")})
		},
	}))
	shared := connection.CreateSharedFetchHandler(APIPath)
	response := ok[*Response](t)(shared.Fetch(fetchRequest(t, "GET", "http://host/api/session.export?sessionId=session-1", ""), connection.BrowserPeer()))
	target, _ := url.Parse("http://host/api/session.export")
	if shared.RequestBodyMode("POST", target) != BodyStreaming || shared.RequestBodyMode("DELETE", target) != BodyBuffered {
		t.Fatal("request body modes")
	}
	if response.Status != 200 || readBody(t, response) != `{"query":"session-1"}` || calls.Load() != 1 {
		t.Fatalf("got %d", response.Status)
	}
	post := ok[*Response](t)(shared.Fetch(fetchRequest(t, "POST", "http://host/api/session.export", ""), connection.BrowserPeer()))
	if post.Status != 200 || calls.Load() != 2 {
		t.Fatalf("post %d", post.Status)
	}
	dispose()
	withdrawn := ok[*Response](t)(shared.Fetch(fetchRequest(t, "GET", "http://host/api/session.export", ""), connection.BrowserPeer()))
	if withdrawn.Status != 404 {
		t.Fatalf("withdrawn %d", withdrawn.Status)
	}
}

func TestFetchRoutesRejectInvalidAndDuplicateRegistrations(t *testing.T) {
	root, connection, _ := fetchMounted(t)
	fetch := func(*http.Request) (*Response, error) { return &Response{Status: 200}, nil }
	register := func(path string, methods ...string) (func(), error) {
		return connection.RegisterFetch(root, ConnectionFetchRoute{Path: path, Methods: methods, RequestBody: BodyBuffered, Fetch: fetch})
	}
	expectError := func(err error, text string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), text) {
			t.Fatalf("want %q, got %v", text, err)
		}
	}
	_, err := register("/outside", "GET")
	expectError(err, "invalid exact Fetch route")
	_, err = register("/api/session.export")
	expectError(err, "declares no methods")
	_, err = register("/api/session.export", "GET", "GET")
	expectError(err, "repeats a method")
	dispose := ok[func()](t)(register("/api/session.export", "GET"))
	_, err = register("/api/session.export", "HEAD")
	expectError(err, "already registered")
	dispose()
	ok[func()](t)(register("/api/session.export", "HEAD"))
}

func TestFetchRoutesRefuseNonOwnerPeers(t *testing.T) {
	root, connection, _ := fetchMounted(t)
	var routeCalls atomic.Int32
	ok[func()](t)(connection.RegisterFetch(root, ConnectionFetchRoute{
		Path: "/api/session.export", Methods: []string{"GET"}, RequestBody: BodyBuffered,
		Fetch: func(*http.Request) (*Response, error) {
			routeCalls.Add(1)
			return textResponse(200, "route"), nil
		},
	}))
	var peers []PeerScope
	ok[func()](t)(connection.InterceptRPC(root, APIPath, func(string) bool { return true },
		func(_ string, _ json.RawMessage, _ context.Context, peer PeerScope) (ConnectionRpcHandlerResult, error) {
			peers = append(peers, peer)
			return Success(JSONNull), nil
		}))
	guest := ok[PeerScope](t)(connection.CreatePeer(root, PeerOptions{Principal: guestPrincipal}))
	shared := connection.CreateSharedFetchHandler(APIPath)
	refused := ok[*Response](t)(shared.Fetch(fetchRequest(t, "GET", "http://host/api/session.export", ""), guest))
	if refused.Status != 403 || routeCalls.Load() != 0 {
		t.Fatalf("refused %d", refused.Status)
	}
	if owner := ok[*Response](t)(shared.Fetch(fetchRequest(t, "GET", "http://host/api/session.export", ""), connection.BrowserPeer())); owner.Status != 200 {
		t.Fatalf("owner %d", owner.Status)
	}
	request := fetchRequest(t, "POST", "http://host/api/goals/get", `{"type":"client-request","rpcId":"rpc-1","method":"goals/get","payload":{"args":{}}}`)
	request.Header.Set("Content-Type", "application/json")
	rpc := ok[*Response](t)(shared.Fetch(request, guest))
	if rpc.Status != 200 || len(peers) != 1 || peers[0] != guest {
		t.Fatalf("rpc %d peers %v", rpc.Status, peers)
	}
}

func TestPeersKeepPrincipalAndLeaveWithReadingContext(t *testing.T) {
	root, connection, _ := fetchMounted(t)
	first := ok[PeerScope](t)(connection.CreatePeer(root, PeerOptions{Principal: guestPrincipal}))
	second := ok[PeerScope](t)(connection.CreatePeer(root, PeerOptions{Principal: guestPrincipal}))
	owner := ok[PeerScope](t)(connection.CreatePeer(root, PeerOptions{Principal: OwnerPrincipal()}))
	ids := map[PeerID]bool{first.ID(): true, second.ID(): true, owner.ID(): true, connection.BrowserPeer().ID(): true}
	if len(ids) != 4 || first.Principal() != guestPrincipal || owner.Principal() != OwnerPrincipal() {
		t.Fatalf("ids %v", ids)
	}
	var released atomic.Int32
	ok[*cordis.Disposer](t)(first.Ctx().EffectLabeled("first Peer registration", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() { released.Add(1) })}
	}))
	_ = first.Dispose()
	if released.Load() != 1 {
		t.Fatalf("released %d", released.Load())
	}
	if _, err := first.Ctx().Effect(func() cordis.Effect { return nil }); err == nil {
		t.Fatal("disposed Peer scope accepted an effect")
	}
	disposer := ok[*cordis.Disposer](t)(second.Ctx().Effect(func() cordis.Effect { return nil }))
	disposer.Dispose()
}

func TestPeerLeavesWithConsumerPlugin(t *testing.T) {
	root, _, _ := fetchMounted(t)
	var created PeerScope
	consumer := plugin(t, root, funcPlugin{name: "consumer", inject: []string{ServiceName}, apply: func(ctx cordis.Context) error {
		connection, _ := ctx.Get(Key)
		peer, err := connection.CreatePeer(ctx, PeerOptions{Principal: guestPrincipal})
		created = peer
		return err
	}}, nil)
	var lingering atomic.Int32
	ok[*cordis.Disposer](t)(created.Ctx().EffectLabeled("consumer Peer registration", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() { lingering.Add(1) })}
	}))
	_ = consumer.Dispose()
	if lingering.Load() != 1 {
		t.Fatalf("lingering %d", lingering.Load())
	}
	if _, err := created.Ctx().Effect(func() cordis.Effect { return nil }); err == nil {
		t.Fatal("disposed Peer scope accepted an effect")
	}
}
