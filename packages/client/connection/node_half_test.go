// Port of DSH packages/client/connection/tests/node-half.host.spec.ts
// ("connection node half" and "connection node half over a real HTTP
// server"). DSH composes a structural WebServer fake and the real
// authentication-token plugin; here the real WebServer serves every request
// and a cookie fixture provider stands in for authentication-token, whose
// own package tests the token exchange (see PARITY.md).

package connection

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

const fixtureCookie = "dsh-fixture=ok"

// cookieAuth registers a provider accepting fixtureCookie as one token Peer.
func cookieAuth(t *testing.T, ctx cordis.Context, connection *HostConnectionService) PeerScope {
	t.Helper()
	peer := ok[PeerScope](t)(connection.CreatePeer(ctx, PeerOptions{Principal: OwnerPrincipal()}))
	ok[func()](t)(connection.Authentication().Register(ctx, AuthenticationProviderFunc(func(request *ConnectionTrustRequest) PeerScope {
		for _, cookie := range request.Headers.Values("Cookie") {
			if strings.Contains(cookie, fixtureCookie) {
				return peer
			}
		}
		return nil
	})))
	return peer
}

func hostHeader(host string, extra ...string) http.Header {
	header := http.Header{"Host": {host}}
	for i := 0; i+1 < len(extra); i += 2 {
		header.Set(extra[i], extra[i+1])
	}
	return header
}

func envelope(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func clientRequest(rpcID, method string, payload any) map[string]any {
	return map[string]any{"type": "client-request", "rpcId": rpcID, "method": method, "payload": payload}
}

func TestNodeHalfReportsProviderFailuresOnCustomRoutes(t *testing.T) {
	m := mount(t, nil)
	called := false
	ok[func()](t)(m.connection.Authentication().Register(m.root, AuthenticationProviderFunc(func(*ConnectionTrustRequest) PeerScope {
		panic(errors.New("provider unavailable"))
	})))
	ok[func()](t)(m.connection.HandleRPC(m.root, "/custom", func(string, json.RawMessage, context.Context, PeerScope) (ConnectionRpcHandlerResult, error) {
		called = true
		return Success(JSONNull), nil
	}))
	res := do(t, http.MethodGet, m.origin+"/custom/read", hostHeader("localhost"), nil)
	if res.status != 503 || string(res.body) != "authentication unavailable" || called {
		t.Fatalf("got %d %q called=%v", res.status, res.body, called)
	}
}

func TestNodeHalfRunsRequestAdmissionAfterAuthentication(t *testing.T) {
	m := mount(t, nil)
	cookieAuth(t, m.root, m.connection)
	var admitted atomic.Int32
	guard := plugin(t, m.root, funcPlugin{name: "guard", apply: func(owner cordis.Context) error {
		_, err := OnRequest(owner, func(w http.ResponseWriter, _ *http.Request, _ func() error) error {
			admitted.Add(1)
			w.WriteHeader(503)
			return nil
		})
		return err
	}}, nil)
	if res := do(t, http.MethodGet, m.origin+"/api/session.list", hostHeader("localhost"), nil); res.status != 401 || admitted.Load() != 0 {
		t.Fatalf("unauthorized %d admitted %d", res.status, admitted.Load())
	}
	headers := hostHeader("localhost", "Cookie", fixtureCookie)
	if res := do(t, http.MethodGet, m.origin+"/api/session.list", headers, nil); res.status != 503 || admitted.Load() != 1 {
		t.Fatalf("refused %d admitted %d", res.status, admitted.Load())
	}
	_ = guard.Dispose()
	if res := do(t, http.MethodGet, m.origin+"/api/session.list", headers, nil); res.status != 404 || admitted.Load() != 1 {
		t.Fatalf("allowed %d admitted %d", res.status, admitted.Load())
	}
}

func TestNodeHalfAwaitsDelegatedResponseTransfer(t *testing.T) {
	m := mount(t, nil)
	cookieAuth(t, m.root, m.connection)
	entered := make(chan struct{})
	reader, writer := io.Pipe()
	ok[func()](t)(m.connection.RegisterFetch(m.root, ConnectionFetchRoute{
		Path: "/api/held", Methods: []string{http.MethodGet}, RequestBody: BodyBuffered,
		Fetch: func(*http.Request) (*Response, error) {
			close(entered)
			return &Response{Status: 200, Body: reader}, nil
		},
	}))
	var completed atomic.Bool
	ok[*cordis.Disposer](t)(OnRequest(m.root, func(_ http.ResponseWriter, _ *http.Request, next func() error) error {
		err := next()
		completed.Store(true)
		return err
	}))
	done := make(chan httpResult, 1)
	go func() {
		done <- do(t, http.MethodGet, m.origin+"/api/held", hostHeader("localhost", "Cookie", fixtureCookie), nil)
	}()
	<-entered
	time.Sleep(20 * time.Millisecond)
	if completed.Load() {
		t.Fatal("listener released before the transfer finished")
	}
	_ = writer.Close()
	if res := <-done; res.status != 200 || !completed.Load() {
		t.Fatalf("status %d completed %v", res.status, completed.Load())
	}
}

func TestNodeHalfCarrierNeutralServiceWithoutWebServer(t *testing.T) {
	root := newRoot(t)
	plugin(t, root, Plugin{}, nil)
	connection, found := root.Get(Key)
	if !found {
		t.Fatal("connection missing")
	}
	peer := cookieAuth(t, root, connection)
	admitted := connection.Admit(&ConnectionTrustRequest{Headers: hostHeader("localhost", "Cookie", fixtureCookie)})
	if admitted.Peer != peer || admitted.Peer.Principal().Kind != PrincipalOwner || admitted.Peer == connection.BrowserPeer() {
		t.Fatalf("got %+v", admitted)
	}
}

// DSH "uses the TLS default port for markerless exact-authority grants"
// mounts a fake `https:` listener; the Go carrier reads the protocol from
// WebServer, so the fence is exercised directly with the protocol it passes.
func TestNodeHalfTLSDefaultPortForExactGrants(t *testing.T) {
	hosts := []string{"tls.example:443", "plain.example:80"}
	check := func(host string, want bool) {
		t.Helper()
		if got := IsTrustedAPIRequest(&ConnectionTrustRequest{Headers: hostHeader(host)}, hosts, "127.0.0.1", "https:"); got != want {
			t.Errorf("%s: got %v", host, got)
		}
	}
	check("tls.example", true)
	check("plain.example", false)
	check("tls.example:444", false)
}

func TestNodeHalfRecoveryTimingIsResolvedFromConfig(t *testing.T) {
	config := ok[ConnectionConfig](t)(ParseConfig(map[string]any{"recovery": map[string]any{"generationReadyTimeoutMs": 25_000}}))
	got := ok[ResolvedRecoveryConfig](t)(ResolveConnectionConfig(config.Recovery))
	want := ResolvedRecoveryConfig{BackoffBaseMs: 500, BackoffFactor: 2, BackoffMaxMs: 10_000, GenerationReadyWarnMs: 3_000, GenerationReadyTimeoutMs: 25_000}
	if got != want {
		t.Fatalf("got %+v", got)
	}
}

// DSH "declares browser recovery timing as a synced field and injects nothing
// into served pages": the timing resolves from the single volatile schema
// field, and the Connection row installs no `webserver/index-inject` row.
func TestNodeHalfDeclaresRecoveryTimingWithoutInjectingIndexRows(t *testing.T) {
	m := mount(t, map[string]any{"recovery": map[string]any{"generationReadyTimeoutMs": 25_000}})
	config := ok[ConnectionConfig](t)(ParseConfig(map[string]any{"recovery": map[string]any{"generationReadyTimeoutMs": 25_000}}))
	got := ok[ResolvedRecoveryConfig](t)(ResolveConnectionConfig(config.Recovery))
	want := ResolvedRecoveryConfig{BackoffBaseMs: 500, BackoffFactor: 2, BackoffMaxMs: 10_000, GenerationReadyWarnMs: 3_000, GenerationReadyTimeoutMs: 25_000}
	if got != want {
		t.Fatalf("got %+v", got)
	}
	if rows := m.server.CollectIndexInjections(m.connection.BrowserPeer()); len(rows) != 0 {
		t.Fatalf("index injections %+v", rows)
	}
}

func TestNodeHalfRejectsInvalidRecoveryBeforeAcquiringResources(t *testing.T) {
	for _, c := range []struct {
		recovery ConnectionRecoveryConfig
		pattern  string
	}{
		{ConnectionRecoveryConfig{BackoffBaseMs: f(0)}, `backoffBaseMs`},
		{ConnectionRecoveryConfig{BackoffFactor: f(nan())}, `backoffFactor.*finite`},
	} {
		root := newRoot(t)
		recovery := c.recovery
		err := Apply(root, ConnectionConfig{Recovery: &recovery})
		if err == nil || !regexp.MustCompile(c.pattern).MatchString(err.Error()) {
			t.Errorf("%s: %v", c.pattern, err)
		}
		if _, found := root.GetNamed(ServiceName); found {
			t.Error("connection provided")
		}
	}
}

func TestNodeHalfAllowsRemoteAuthorities(t *testing.T) {
	for _, c := range []struct {
		hosts []string
		want  bool
	}{
		{[]string{"127.0.0.1", "localhost", "[::1]"}, false},
		{[]string{"harness.example"}, true},
		{[]string{"127.0.0.1", "harness.example"}, true},
	} {
		hosts := make([]any, len(c.hosts))
		for i, host := range c.hosts {
			hosts[i] = host
		}
		m := mount(t, map[string]any{"trustedHosts": hosts})
		if m.connection.AllowsRemoteAuthorities() != c.want {
			t.Errorf("%v: got %v", c.hosts, !c.want)
		}
	}
}

func TestNodeHalfDefaultCarrierCapacity(t *testing.T) {
	if DefaultMaxRequestBodyBytes != 300*1024*1024 || DefaultMaxRequestBodyBytes <= (200*1024*1024*4+2)/3+1024*1024 {
		t.Fatal(DefaultMaxRequestBodyBytes)
	}
}

func TestNodeHalfFailsLoadOnBadTrustedHost(t *testing.T) {
	root := newRoot(t)
	plugin(t, root, funcPlugin{name: "web", apply: func(ctx cordis.Context) error { return nil }}, nil)
	fiber, err := root.Plugin(Plugin{}, map[string]any{"trustedHosts": []any{"harness.internal/path"}})
	if err == nil {
		err = fiber.Error()
	}
	if err == nil || !strings.Contains(err.Error(), "not a bare host[:port] authority") {
		t.Fatalf("got %v", err)
	}
	if _, found := root.GetNamed(ServiceName); found {
		t.Fatal("connection provided")
	}
}

func TestNodeHalfRegistersAPIRouteAndRemovesItWithFiber(t *testing.T) {
	m := mount(t, nil)
	cookieAuth(t, m.root, m.connection)
	headers := hostHeader("localhost", "Cookie", fixtureCookie)
	if res := do(t, http.MethodGet, m.origin+"/api/session.list", headers, nil); res.status != 404 || string(res.body) != "not found" {
		t.Fatalf("mounted %d %q", res.status, res.body)
	}
	_ = m.fiber.Dispose()
	// The /api route and the admission listener left with the fiber.
	if res := do(t, http.MethodGet, m.origin+"/api/session.list", headers, nil); res.status != 404 || string(res.body) == "not found" {
		t.Fatalf("after dispose %d %q %v", res.status, res.body, res.header)
	}
}

func TestNodeHalfRefusesUntrustedHostBeforeBridge(t *testing.T) {
	m := mount(t, nil)
	res := do(t, http.MethodGet, m.origin+"/api/session.list", hostHeader("harness.example", "Origin", "http://harness.example", "Sec-Fetch-Site", "same-origin"), nil)
	if res.status != 403 || string(res.body) != "forbidden" {
		t.Fatalf("got %d %q", res.status, res.body)
	}
}

func TestNodeHalfRequiresSessionForEveryMethodOnEveryTrustedAuthority(t *testing.T) {
	m := mount(t, map[string]any{"trustedHosts": []any{"harness.example"}})
	cookieAuth(t, m.root, m.connection)
	methods := []string{"settings/openSettingsDocument", "session/openWorkspacePath", "llm/discoverModels", "skills/list", "agentPresets/list", "llm/listProviders", "session/modelCatalog"}
	for _, method := range methods {
		for _, host := range []string{"localhost", "harness.example"} {
			if res := do(t, http.MethodGet, m.origin+"/api/"+method, hostHeader(host), nil); res.status != 401 || string(res.body) != "unauthorized" {
				t.Errorf("%s %s: %d %q", host, method, res.status, res.body)
			}
		}
		if res := do(t, http.MethodGet, m.origin+"/api/"+method, hostHeader("harness.example", "Cookie", fixtureCookie), nil); res.status != 404 {
			t.Errorf("%s: %d", method, res.status)
		}
	}
	if res := do(t, http.MethodGet, m.origin+"/api/settings/openSettingsDocument", hostHeader("other.example"), nil); res.status != 403 {
		t.Errorf("other: %d", res.status)
	}
	if res := do(t, http.MethodGet, m.origin+"/api/settings/openSettingsDocument", hostHeader(strings.TrimPrefix(m.origin, "http://"), "Cookie", fixtureCookie), nil); res.status != 404 {
		t.Errorf("loopback authority: %d", res.status)
	}
}

func TestNodeHalfPassesLoopbackAndDeclaredAuthorities(t *testing.T) {
	m := mount(t, map[string]any{"trustedHosts": []any{"harness.example:3080", "192.168.1.5"}})
	cookieAuth(t, m.root, m.connection)
	for _, headers := range []http.Header{
		hostHeader("127.0.0.1:3080", "Cookie", fixtureCookie),
		hostHeader("192.168.1.5:3080", "Cookie", fixtureCookie),
		hostHeader("harness.example:3080", "Origin", "http://harness.example:3080", "Sec-Fetch-Site", "same-origin", "Cookie", fixtureCookie),
	} {
		if res := do(t, http.MethodGet, m.origin+"/api/session.list", headers, nil); res.status != 404 {
			t.Errorf("%v: %d", headers, res.status)
		}
	}
}

// DSH "accepts the bind address of a web carrier attached after Connection":
// the `/api` route is an `inject`, so a carrier that appears after the plugin
// mounts it and the bind address is read from that carrier at request time.
func TestNodeHalfAcceptsACarrierAttachedAfterConnection(t *testing.T) {
	root := newRoot(t)
	_ = plugin(t, root, Plugin{}, map[string]any{"trustedHosts": []any{"harness.example"}})
	connection, found := root.Get(Key)
	if !found {
		t.Fatal("the carrier-neutral service was not provided without a Web server")
	}
	cookieAuth(t, root, connection)
	_ = plugin(t, root, webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0})
	carrier, _ := root.Get(webserver.Key)
	port, _ := carrier.Port()
	origin := "http://127.0.0.1:" + strconv.Itoa(port)
	// The bind address is trusted port-lessly, and the route reached the bridge
	// (404: no endpoint claims `session.list`).
	headers := hostHeader("127.0.0.1:"+strconv.Itoa(port), "Cookie", fixtureCookie)
	if res := do(t, http.MethodGet, origin+"/api/session.list", headers, nil); res.status != 404 {
		t.Fatalf("late carrier %d %q", res.status, res.body)
	}
}

func TestNodeHalfSharesTrustAndAuthenticationWithSiblings(t *testing.T) {
	m := mount(t, map[string]any{"trustedHosts": []any{"harness.example"}})
	cookieAuth(t, m.root, m.connection)
	expectAdmission(t, m.connection.Admit(&ConnectionTrustRequest{Headers: hostHeader("127.0.0.1:3080")}), nil, 401)
	expectAdmission(t, m.connection.Admit(&ConnectionTrustRequest{Headers: hostHeader("harness.example")}), nil, 401)
	if m.connection.Admit(&ConnectionTrustRequest{Headers: hostHeader("harness.example", "Cookie", fixtureCookie)}).Peer == nil {
		t.Fatal("cookie refused")
	}
}

func TestNodeHalfDedicatedRPCChannel(t *testing.T) {
	m := mount(t, nil)
	cookieAuth(t, m.root, m.connection)
	var mu sync.Mutex
	var calls []string
	remove := ok[func()](t)(m.connection.HandleRPC(m.root, "/rpc", func(endpoint string, payload json.RawMessage, _ context.Context, _ PeerScope) (ConnectionRpcHandlerResult, error) {
		mu.Lock()
		calls = append(calls, endpoint+" "+string(payload))
		mu.Unlock()
		return Success(map[string]any{"accepted": true}), nil
	}))
	headers := hostHeader("127.0.0.1:3080", "Cookie", fixtureCookie, "Content-Type", "application/json")
	body := envelope(t, clientRequest("rpc-dedicated", "goals/create", map[string]any{"args": map[string]any{"agentId": "agent-1"}}))
	res := do(t, http.MethodPost, m.origin+"/rpc/goals/create", headers, body)
	if res.status != 200 || string(res.body) != `{"type":"server-response","rpcId":"rpc-dedicated","result":{"ok":true,"value":{"accepted":true}}}` {
		t.Fatalf("got %d %s", res.status, res.body)
	}
	if len(calls) != 1 || calls[0] != `goals/create {"args":{"agentId":"agent-1"}}` {
		t.Fatalf("calls %v", calls)
	}
	if _, err := m.connection.HandleRPC(m.root, "/rpc", func(string, json.RawMessage, context.Context, PeerScope) (ConnectionRpcHandlerResult, error) {
		return Success(JSONNull), nil
	}); err == nil {
		t.Fatal("duplicate channel accepted")
	}
	remove()
	if res := do(t, http.MethodPost, m.origin+"/rpc/goals/create", headers, body); res.status == 200 {
		t.Fatal("withdrawn channel still answers")
	}
}

func TestNodeHalfDispatchesClaimedAPIEndpoints(t *testing.T) {
	m := mount(t, map[string]any{"trustedHosts": []any{"harness.example"}})
	cookieAuth(t, m.root, m.connection)
	var calls atomic.Int32
	var payloads []string
	remove := ok[func()](t)(m.connection.InterceptRPC(m.root, APIPath, func(endpoint string) bool { return endpoint == "goals/create" },
		func(endpoint string, payload json.RawMessage, _ context.Context, _ PeerScope) (ConnectionRpcHandlerResult, error) {
			calls.Add(1)
			payloads = append(payloads, endpoint+" "+string(payload))
			return Success(map[string]any{"accepted": true}), nil
		}))
	noop := func(string, json.RawMessage, context.Context, PeerScope) (ConnectionRpcHandlerResult, error) {
		return Success(JSONNull), nil
	}
	if _, err := m.connection.InterceptRPC(m.root, APIPath, func(string) bool { return true }, noop); err == nil || !strings.Contains(err.Error(), "already has an interceptor") {
		t.Fatalf("duplicate: %v", err)
	}
	if _, err := m.connection.InterceptRPC(m.root, "/rpc", func(string) bool { return true }, noop); err == nil || !strings.Contains(err.Error(), "invalid shared RPC channel") {
		t.Fatalf("channel: %v", err)
	}
	body := envelope(t, clientRequest("rpc-shared", "goals/create", map[string]any{"args": map[string]any{"agentId": "agent-1"}}))
	loopback := hostHeader("127.0.0.1:3080", "Cookie", fixtureCookie, "Content-Type", "application/json")
	res := do(t, http.MethodPost, m.origin+"/api/goals/create", loopback, body)
	if string(res.body) != `{"type":"server-response","rpcId":"rpc-shared","result":{"ok":true,"value":{"accepted":true}}}` || payloads[0] != `goals/create {"args":{"agentId":"agent-1"}}` {
		t.Fatalf("claimed %s %v", res.body, payloads)
	}
	if res := do(t, http.MethodPost, m.origin+"/api/goals/create", hostHeader("other.example", "Content-Type", "application/json"), body); res.status != 403 || string(res.body) != "forbidden" || calls.Load() != 1 {
		t.Fatalf("denied %d %q", res.status, res.body)
	}
	if res := do(t, http.MethodGet, m.origin+"/api/session.list", loopback, nil); res.status != 404 {
		t.Fatalf("unclaimed %d", res.status)
	}
	remove()
	if res := do(t, http.MethodPost, m.origin+"/api/goals/create", loopback, body); res.status != 404 || calls.Load() != 1 {
		t.Fatalf("withdrawn %d", res.status)
	}
	ok[func()](t)(m.connection.InterceptRPC(m.root, APIPath, func(endpoint string) bool { return endpoint == "goals/create" }, noop))
	if res := do(t, http.MethodPost, m.origin+"/api/goals/create", hostHeader("harness.example", "Cookie", fixtureCookie, "Content-Type", "application/json"), body); res.status != 200 {
		t.Fatalf("declared %d", res.status)
	}
}

func TestNodeHalfHandsEachCallItsAdmittedPeer(t *testing.T) {
	m := mount(t, map[string]any{"trustedHosts": []any{"harness.example"}})
	tokenPeer := cookieAuth(t, m.root, m.connection)
	var mu sync.Mutex
	var peers []PeerScope
	ok[func()](t)(m.connection.InterceptRPC(m.root, APIPath, func(string) bool { return true },
		func(_ string, _ json.RawMessage, _ context.Context, peer PeerScope) (ConnectionRpcHandlerResult, error) {
			mu.Lock()
			peers = append(peers, peer)
			mu.Unlock()
			return Success(JSONNull), nil
		}))
	expectAdmission(t, m.connection.Admit(&ConnectionTrustRequest{Headers: hostHeader("other.example")}), nil, 403)
	expectAdmission(t, m.connection.Admit(&ConnectionTrustRequest{Headers: hostHeader("127.0.0.1:3080")}), nil, 401)
	expectAdmission(t, m.connection.Admit(&ConnectionTrustRequest{Headers: hostHeader("127.0.0.1:3080", "Cookie", fixtureCookie)}), tokenPeer, 0)
	body := envelope(t, clientRequest("rpc-peer", "goals/create", map[string]any{"args": map[string]any{}}))
	res := do(t, http.MethodPost, m.origin+"/api/goals/create", hostHeader("127.0.0.1:3080", "Cookie", fixtureCookie, "Content-Type", "application/json"), body)
	if string(res.body) != `{"type":"server-response","rpcId":"rpc-peer","result":{"ok":true,"value":null}}` {
		t.Fatalf("answered %s", res.body)
	}
	request, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1:3080/api/goals/create", strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	direct, err := m.connection.CreateSharedFetchHandler(APIPath).Fetch(request, m.connection.BrowserPeer())
	if err != nil || direct.Status != 200 {
		t.Fatalf("direct %+v %v", direct, err)
	}
	if len(peers) != 2 || peers[0] != tokenPeer || peers[1] != m.connection.BrowserPeer() || m.connection.BrowserPeer().Principal().Kind != PrincipalOwner {
		t.Fatalf("peers %v", peers)
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() { _ = m.connection.BrowserPeer().Dispose() })
	}
	wg.Wait()
}

// DSH "dispatches already admitted Peers without checking credentials again":
// a Peer handed to the shared Fetch handler reaches the route as is and the
// credential verifiers are not consulted, unlike the network path.
func TestNodeHalfDispatchesAdmittedPeersWithoutCheckingCredentials(t *testing.T) {
	m := mount(t, map[string]any{"trustedHosts": []any{"harness.example"}})
	var verified atomic.Int32
	ok[func()](t)(m.connection.Authentication().Register(m.root, AuthenticationProviderFunc(func(*ConnectionTrustRequest) PeerScope {
		verified.Add(1)
		return nil
	})))
	admitted := ok[PeerScope](t)(m.connection.CreatePeer(m.root, PeerOptions{Principal: OwnerPrincipal()}))
	var calls atomic.Int32
	ok[func()](t)(m.connection.RegisterFetch(m.root, ConnectionFetchRoute{
		Path: APIPath + "/read", Methods: []string{http.MethodGet}, RequestBody: BodyBuffered,
		Fetch: func(*http.Request) (*Response, error) {
			calls.Add(1)
			return &Response{Status: http.StatusOK, Body: io.NopCloser(strings.NewReader("read"))}, nil
		},
	}))
	handler := m.connection.CreateSharedFetchHandler(APIPath)
	request, err := http.NewRequest(http.MethodGet, "http://harness.example"+APIPath+"/read", nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		response, err := handler.Fetch(request, admitted)
		if err != nil || response.Status != http.StatusOK {
			t.Fatalf("admitted dispatch %+v %v", response, err)
		}
	}
	// The Peer, not a credential, decides: a non-owner Peer is refused here too,
	// and neither dispatch consults a verifier.
	viewer := ok[PeerScope](t)(m.connection.CreatePeer(m.root, PeerOptions{Principal: webserver.Principal{Kind: "user"}}))
	if response, err := handler.Fetch(request, viewer); err != nil || response.Status != http.StatusForbidden {
		t.Fatalf("non-owner dispatch %+v %v", response, err)
	}
	if verified.Load() != 0 || calls.Load() != 2 {
		t.Fatalf("verified %d handler calls %d", verified.Load(), calls.Load())
	}
	// The network path does verify: the same route without a cookie is refused
	// before the handler runs.
	if res := do(t, http.MethodGet, m.origin+APIPath+"/read", hostHeader("harness.example"), nil); res.status != 401 || calls.Load() != 2 {
		t.Fatalf("network %d handler calls %d", res.status, calls.Load())
	}
	if verified.Load() != 1 {
		t.Fatalf("network verified %d", verified.Load())
	}
}

func TestNodeHalfGenericChannelFenceAndEnvelopeChecks(t *testing.T) {
	m := mount(t, map[string]any{"trustedHosts": []any{"harness.example"}})
	cookieAuth(t, m.root, m.connection)
	ok[func()](t)(m.connection.HandleRPC(m.root, "/rpc", func(endpoint string, _ json.RawMessage, _ context.Context, _ PeerScope) (ConnectionRpcHandlerResult, error) {
		if endpoint == "fail" {
			return ConnectionRpcHandlerResult{}, errors.New("handler broke")
		}
		return Success(JSONNull), nil
	}))
	jsonH := func(extra ...string) http.Header {
		return hostHeader("harness.example", append([]string{"Cookie", fixtureCookie, "Content-Type", "application/json"}, extra...)...)
	}
	if res := do(t, http.MethodPost, m.origin+"/rpc/goals/create", hostHeader("other.example", "Content-Type", "application/json"), []byte("{}")); res.status != 403 || string(res.body) != "forbidden" {
		t.Fatalf("denied %d %q", res.status, res.body)
	}
	if res := do(t, http.MethodPost, m.origin+"/rpc/goals/create", hostHeader("harness.example", "Content-Type", "application/json"), []byte("{}")); res.status != 401 || string(res.body) != "unauthorized" {
		t.Fatalf("unauthenticated %d %q", res.status, res.body)
	}
	res := do(t, http.MethodPost, m.origin+"/rpc/goals/create", jsonH(), envelope(t, clientRequest("rpc-bad", "other", map[string]any{})))
	if string(res.body) != `{"type":"server-response","rpcId":"rpc-bad","result":{"ok":false,"error":{"code":"gateway/bad-request","message":"method \"other\" does not match endpoint \"goals/create\"","details":{"issues":[]}}}}` {
		t.Fatalf("mismatch %s", res.body)
	}
	for _, c := range []struct {
		method, path string
		header       http.Header
		body         string
		status       int
	}{
		{http.MethodGet, "/rpc/goals/create", jsonH(), "", 404},
		{http.MethodPost, "/rpc/goals//create", jsonH(), "{}", 404},
		{http.MethodPost, "/rpc/goals/create", hostHeader("harness.example", "Cookie", fixtureCookie), "{}", 415},
		{http.MethodPost, "/rpc/goals/create", hostHeader("harness.example", "Cookie", fixtureCookie, "Content-Type", "text/plain"), "{}", 415},
		{http.MethodPost, "/rpc/goals/create", jsonH("Content-Type", "application/json; charset=utf-8"), "{", 400},
	} {
		var body []byte
		if c.body != "" {
			body = []byte(c.body)
		}
		if res := do(t, c.method, m.origin+c.path, c.header, body); res.status != c.status {
			t.Errorf("%s %s %q: %d", c.method, c.path, c.body, res.status)
		}
	}
	for _, c := range []struct{ body, rpcID string }{
		{`{"rpcId":"retained-id"}`, "retained-id"},
		{`{"rpcId":42}`, "invalid-request"},
		{`null`, "invalid-request"},
	} {
		res := do(t, http.MethodPost, m.origin+"/rpc/goals/create", jsonH(), []byte(c.body))
		prefix := `{"type":"server-response","rpcId":"` + c.rpcID + `","result":{"ok":false,"error":{"code":"gateway/bad-request","message":"invalid client-request message"`
		if !strings.HasPrefix(string(res.body), prefix) {
			t.Errorf("%s: %s", c.body, res.body)
		}
	}
	res = do(t, http.MethodPost, m.origin+"/rpc/fail", jsonH(), envelope(t, clientRequest("rpc-fail", "fail", map[string]any{})))
	if res.status != 500 || string(res.body) != "handler failure: Error: handler broke" {
		t.Fatalf("failed %d %q", res.status, res.body)
	}
	noop := func(string, json.RawMessage, context.Context, PeerScope) (ConnectionRpcHandlerResult, error) {
		return Success(JSONNull), nil
	}
	for _, channel := range []string{"/api", "api3"} {
		if _, err := m.connection.HandleRPC(m.root, channel, noop); err == nil || !strings.Contains(err.Error(), "invalid or reserved RPC channel") {
			t.Errorf("%s: %v", channel, err)
		}
	}
}

// imageLimitStore is the `attachments` service as the load-time cap check reads
// it: only `imageLimits` matters (DSH provides a structural fake).
type imageLimitStore struct {
	attachment.Unsupported
	limits attachment.ImageAttachmentLimits
}

func (s imageLimitStore) ImageLimits() attachment.ImageAttachmentLimits    { return s.limits }
func (imageLimitStore) ValidateImage(attachment.SaveImageAttachment) error { return nil }
func (imageLimitStore) SaveImages([]attachment.SaveImageAttachment) ([]attachment.ImageAttachmentRef, error) {
	return nil, nil
}
func (imageLimitStore) SaveImage(attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
	return attachment.ImageAttachmentRef{}, nil
}
func (imageLimitStore) ReadImage(context.Context, attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	return attachment.StoredImageAttachment{}, nil
}

func TestNodeHalfFailsLoudWhenTheCarrierCapCannotHoldTheConfiguredImageBatch(t *testing.T) {
	root := newRoot(t)
	plugin(t, root, webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0})
	// DSH mounts the store before Connection applies, so the load-time check sees it.
	ok[*cordis.Disposer](t)(root.Provide(attachment.Key, attachment.AttachmentStore(imageLimitStore{limits: attachment.ImageAttachmentLimits{
		MaxMessageImageBytes: 20 * 1024 * 1024,
	}})))
	fiber, err := root.Plugin(Plugin{}, map[string]any{"maxRequestBodyBytes": 1024})
	if err == nil {
		err = fiber.Error()
	}
	if err == nil {
		t.Fatal("a carrier cap below the configured image batch loaded")
	}
	const want = "client-connection maxRequestBodyBytes (1024) must be at least 29010603 for the configured aggregate image limit"
	if !strings.HasSuffix(err.Error(), want) {
		t.Fatalf("got %q, want suffix %q", err.Error(), want)
	}
	// The failed load registers nothing: the /api route never appears.
	server, _ := root.Get(webserver.Key)
	port, _ := server.Port()
	res := do(t, http.MethodPost, "http://127.0.0.1:"+strconv.Itoa(port)+APIPath+"/x", hostHeader("localhost"), []byte("{}"))
	if res.status != http.StatusNotFound {
		t.Fatalf("the refused load left the /api route: %d %q", res.status, res.body)
	}
}

func TestNodeHalfAcceptsACarrierCapThatHoldsTheConfiguredImageBatch(t *testing.T) {
	h := mount(t, nil)
	// Without a store the check is a no-op (DSH `ctx.get('attachments')` is undefined).
	if err := AssertImageBodyCapacity(h.root, 1); err != nil {
		t.Fatalf("a context without attachments must not reject: %v", err)
	}
	// The shipped 200 MiB aggregate image limit needs 280668843 bytes, which the
	// default 300 MiB cap holds.
	store := imageLimitStore{limits: attachment.ImageAttachmentLimits{MaxMessageImageBytes: 200 * 1024 * 1024}}
	ok[*cordis.Disposer](t)(h.root.Provide(attachment.Key, attachment.AttachmentStore(store)))
	if err := AssertImageBodyCapacity(h.root, DefaultMaxRequestBodyBytes); err != nil {
		t.Fatal(err)
	}
	if err := AssertImageBodyCapacity(h.root, 280668842); err == nil {
		t.Fatal("a cap one byte under the requirement loaded")
	}
	if err := AssertImageBodyCapacity(h.root, 280668843); err != nil {
		t.Fatal(err)
	}
}

// countingLimitStore counts the `imageLimits` reads the load-time check makes.
type countingLimitStore struct {
	attachment.Unsupported
	limits attachment.ImageAttachmentLimits
	calls  atomic.Int32
}

func (s *countingLimitStore) ImageLimits() attachment.ImageAttachmentLimits {
	s.calls.Add(1)
	return s.limits
}
func (*countingLimitStore) ValidateImage(attachment.SaveImageAttachment) error { return nil }
func (*countingLimitStore) SaveImages([]attachment.SaveImageAttachment) ([]attachment.ImageAttachmentRef, error) {
	return nil, nil
}
func (*countingLimitStore) SaveImage(attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
	return attachment.ImageAttachmentRef{}, nil
}
func (*countingLimitStore) ReadImage(context.Context, attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	return attachment.StoredImageAttachment{}, nil
}

func TestNodeHalfRechecksTheCarrierCapWhenTheStoreMountsLater(t *testing.T) {
	// DSH's third call site: `ctx.inject(['attachments'], …)` covers a store that
	// applies after Connection, so the boundary is not skipped by load order.
	h := mount(t, nil)
	store := &countingLimitStore{limits: attachment.ImageAttachmentLimits{MaxMessageImageBytes: 20 * 1024 * 1024}}
	ok[*cordis.Disposer](t)(h.root.Provide(attachment.Key, attachment.AttachmentStore(store)))
	deadline := time.Now().Add(5 * time.Second)
	for store.calls.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the late-mounted attachments service was never checked")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
