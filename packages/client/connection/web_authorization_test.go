// Port of DSH packages/client/connection/tests/web-authorization.host.spec.ts.

package connection

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

func TestWebAuthorizationChecksAnonymousSourcesWithoutAuthenticating(t *testing.T) {
	m := mount(t, nil)
	var authenticated atomic.Int32
	ok[func()](t)(m.connection.Authentication().Register(m.root, AuthenticationProviderFunc(func(*ConnectionTrustRequest) PeerScope {
		authenticated.Add(1)
		return m.connection.BrowserPeer()
	})))
	var mu sync.Mutex
	var calls []PeerScope
	ok[func()](t)(m.server.Register(webserver.WebRoute{Kind: webserver.RouteExact, Path: "/public", Auth: webserver.AuthAnonymous,
		Handler: func(w http.ResponseWriter, _ *http.Request, peer webserver.PeerScope) error {
			mu.Lock()
			calls = append(calls, peer)
			mu.Unlock()
			_, err := w.Write([]byte("public"))
			return err
		}}))
	host := m.origin[len("http://"):]
	for _, headers := range []http.Header{
		hostHeader("untrusted.example"),
		hostHeader(host, "Origin", "http://untrusted.example"),
		hostHeader(host, "Sec-Fetch-Site", "cross-site"),
	} {
		if res := do(t, http.MethodGet, m.origin+"/public", headers, nil); res.status != 403 {
			t.Errorf("%v: %d", headers, res.status)
		}
	}
	if len(calls) != 0 {
		t.Fatal("handler ran for refused sources")
	}
	res := do(t, http.MethodGet, m.origin+"/public", http.Header{"Cookie": {"irrelevant=value"}}, nil)
	if res.status != 200 || string(res.body) != "public" || authenticated.Load() != 0 || len(calls) != 1 || calls[0] != nil {
		t.Fatalf("got %d %q authenticated %d calls %v", res.status, res.body, authenticated.Load(), calls)
	}
}

func TestWebAuthorizationAuthenticatesOncePerRequest(t *testing.T) {
	m := mount(t, nil)
	peer := ok[PeerScope](t)(m.connection.CreatePeer(m.root, PeerOptions{Principal: OwnerPrincipal()}))
	var authenticated atomic.Int32
	ok[func()](t)(m.connection.Authentication().Register(m.root, AuthenticationProviderFunc(func(*ConnectionTrustRequest) PeerScope {
		authenticated.Add(1)
		return peer
	})))
	var mu sync.Mutex
	var callers []PeerScope
	handler := func(_ string, _ json.RawMessage, _ context.Context, caller PeerScope) (ConnectionRpcHandlerResult, error) {
		mu.Lock()
		callers = append(callers, caller)
		mu.Unlock()
		return Success(string(caller.ID())), nil
	}
	ok[func()](t)(m.connection.InterceptRPC(m.root, APIPath, func(string) bool { return true }, handler))
	ok[func()](t)(m.connection.HandleRPC(m.root, "/custom", handler))
	for _, channel := range []string{"/api", "/custom"} {
		body := envelope(t, clientRequest("one", "fixture/read", map[string]any{}))
		res := do(t, http.MethodPost, m.origin+channel+"/fixture/read", jsonHeader(), body)
		want := `{"type":"server-response","rpcId":"one","result":{"ok":true,"value":"` + string(peer.ID()) + `"}}`
		if res.status != 200 || string(res.body) != want {
			t.Fatalf("%s: %d %s", channel, res.status, res.body)
		}
	}
	if authenticated.Load() != 2 || len(callers) != 2 || callers[0] != peer || callers[1] != peer {
		t.Fatalf("authenticated %d callers %v", authenticated.Load(), callers)
	}
}

func TestWebAuthorizationWithdrawsWithConnection(t *testing.T) {
	m := mount(t, nil)
	called := false
	ok[func()](t)(m.server.Register(webserver.WebRoute{Kind: webserver.RouteExact, Path: "/private",
		Handler: func(w http.ResponseWriter, _ *http.Request, _ webserver.PeerScope) error {
			called = true
			_, err := w.Write([]byte("private"))
			return err
		}}))
	if res := do(t, http.MethodGet, m.origin+"/private", nil, nil); res.status != 401 {
		t.Fatalf("got %d", res.status)
	}
	_ = m.fiber.Dispose()
	if res := do(t, http.MethodGet, m.origin+"/private", nil, nil); res.status != 503 {
		t.Fatalf("after dispose %d", res.status)
	}
	if called {
		t.Fatal("handler ran")
	}
}
