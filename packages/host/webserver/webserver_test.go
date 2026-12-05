// Port of DSH packages/host/webserver/tests/webserver.spec.ts (and the
// listener-filtering half of tests/event-isolation.host.spec.ts). The DSH
// suite boots the row through the vendored Loader; here the plugin activates
// on a kernel root with the same YAML-shaped config.

package webserver

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// testPeer is a PeerScope fixture.
type testPeer struct {
	id     PeerID
	ctx    cordis.Context
	signal context.Context
	cancel context.CancelFunc
}

func newTestPeer(ctx cordis.Context, id string) *testPeer {
	signal, cancel := context.WithCancel(context.Background())
	return &testPeer{id: PeerID(id), ctx: ctx, signal: signal, cancel: cancel}
}

func (p *testPeer) ID() PeerID              { return p.id }
func (p *testPeer) Ctx() cordis.Context     { return p.ctx }
func (p *testPeer) Principal() Principal    { return OwnerPrincipal() }
func (p *testPeer) Signal() context.Context { return p.signal }
func (p *testPeer) Interactions() string    { return "none" }
func (p *testPeer) Dispose() error          { p.cancel(); return nil }

type composition struct {
	root   cordis.Context
	fiber  *cordis.Fiber
	server *WebServer
}

func loadComposition(t *testing.T, config map[string]any) *composition {
	t.Helper()
	if config == nil {
		config = map[string]any{"host": "127.0.0.1", "port": 0}
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	fiber, err := root.Plugin(Plugin{}, config)
	if err != nil {
		t.Fatal(err)
	}
	server, ok := root.Get(Key)
	if !ok {
		t.Fatalf("webServer not provided (fiber %v: %v)", fiber.State(), fiber.Error())
	}
	return &composition{root: root, fiber: fiber, server: server}
}

func (c *composition) url(path string) string {
	port, _ := c.server.Port()
	return "http://127.0.0.1:" + strconv.Itoa(port) + path
}

type result struct {
	status int
	body   string
	header http.Header
}

var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (c *composition) request(t *testing.T, method, path string, header http.Header) result {
	t.Helper()
	req, err := http.NewRequest(method, c.url(path), nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	res, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return result{status: res.StatusCode, body: string(body), header: res.Header}
}

func (c *composition) get(t *testing.T, path string) result {
	t.Helper()
	return c.request(t, http.MethodGet, path, nil)
}

// rawExchange writes one raw request and collects the response until the
// server closes.
func (c *composition) rawExchange(t *testing.T, text string) string {
	t.Helper()
	port, _ := c.server.Port()
	conn, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(conn, text); err != nil {
		t.Fatal(err)
	}
	received, _ := io.ReadAll(conn)
	return string(received)
}

func upgradeText(path string) string {
	return "GET " + path + " HTTP/1.1\r\nHost: localhost\r\nConnection: Upgrade\r\nUpgrade: dsh-test\r\n\r\n"
}

func switching(r *http.Request, socket *UpgradeSocket) error {
	conn, _, err := socket.Hijack()
	if err != nil {
		return err
	}
	_, err = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: dsh-test\r\n\r\n")
	return err
}

func must(dispose func(), err error) func() {
	if err != nil {
		panic(err)
	}
	return dispose
}

func onAuthorize(t *testing.T, ctx cordis.Context, listener AuthorizeListener) func() {
	t.Helper()
	disposer, err := OnAuthorize(ctx, listener)
	if err != nil {
		t.Fatal(err)
	}
	return disposer.Dispose
}

func deny(status int) AuthorizeListener {
	return func(*WebAuthRequest, WebAuthPolicy) (*WebAdmission, error) {
		admission := Deny(status)
		return &admission, nil
	}
}

func allow(peer PeerScope) AuthorizeListener {
	return func(*WebAuthRequest, WebAuthPolicy) (*WebAdmission, error) {
		admission := Allow(peer)
		return &admission, nil
	}
}

func TestMarksHTTPAndUpgradeAdmissionRefusalsAsNonCacheable(t *testing.T) {
	for _, status := range []int{401, 403, 503} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			c := loadComposition(t, nil)
			reached := false
			handler := func(http.ResponseWriter, *http.Request, PeerScope) error { reached = true; return nil }
			must(c.server.Register(WebRoute{Kind: RouteExact, Path: "/private", Handler: handler}))
			must(c.server.RegisterUpgrade(WebUpgradeRoute{Path: "/private", Handler: func(*http.Request, *UpgradeSocket, PeerScope) error {
				reached = true
				return nil
			}}))
			onAuthorize(t, c.root, deny(status))
			res := c.get(t, "/private")
			if res.status != status || res.header.Get("Cache-Control") != "no-store" {
				t.Fatalf("got %d %q", res.status, res.header.Get("Cache-Control"))
			}
			upgraded := c.rawExchange(t, upgradeText("/private"))
			if !strings.HasPrefix(upgraded, fmt.Sprintf("HTTP/1.1 %d ", status)) || !strings.Contains(upgraded, "\r\nCache-Control: no-store\r\n") {
				t.Fatalf("upgrade refusal %q", upgraded)
			}
			if reached {
				t.Fatal("handler reached")
			}
		})
	}
}

func TestAuthenticatesMatchedHTTPRoutesOnceAndForwardsTheAdmittedPeer(t *testing.T) {
	c := loadComposition(t, nil)
	peer := newTestPeer(c.root, "route-auth")
	var mu sync.Mutex
	var reached []PeerScope
	handler := func(w http.ResponseWriter, _ *http.Request, admitted PeerScope) error {
		mu.Lock()
		reached = append(reached, admitted)
		mu.Unlock()
		_, _ = io.WriteString(w, "allowed")
		return nil
	}
	must(c.server.Register(WebRoute{Kind: RouteExact, Path: "/private", Handler: handler}))
	must(c.server.Register(WebRoute{Kind: RoutePrefix, Path: "/public", Auth: AuthAnonymous, Handler: handler}))
	must(c.server.Register(WebRoute{Kind: RouteExact, Path: "/public/secret", Auth: AuthDeny, Handler: handler}))
	if res := c.get(t, "/private"); res.status != 503 || res.body != "authentication unavailable" {
		t.Fatalf("got %+v", res)
	}
	if res := c.get(t, "/public"); res.status != 200 {
		t.Fatalf("got %+v", res)
	}
	if len(reached) != 1 || reached[0] != nil {
		t.Fatalf("reached %v", reached)
	}
	var seen []*WebAuthRequest
	listener, err := c.root.Plugin(listenerPlugin(func(scope cordis.Context) error {
		_, err := OnAuthorize(scope, func(request *WebAuthRequest, policy WebAuthPolicy) (*WebAdmission, error) {
			seen = append(seen, request)
			if policy == AuthAnonymous {
				a := Allow(nil)
				return &a, nil
			}
			if request.Headers.Get("Authorization") != "Bearer valid" {
				a := Deny(401)
				return &a, nil
			}
			a := Allow(peer)
			return &a, nil
		})
		return err
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	laterCalled := false
	removeLater := onAuthorize(t, c.root, func(*WebAuthRequest, WebAuthPolicy) (*WebAdmission, error) {
		laterCalled = true
		a := Deny(403)
		return &a, nil
	})
	if res := c.get(t, "/missing"); res.status != 404 {
		t.Fatalf("got %d", res.status)
	}
	if res := c.get(t, "/public/secret"); res.status != 403 || res.body != "forbidden" {
		t.Fatalf("got %+v", res)
	}
	if len(seen) != 0 {
		t.Fatal("deny consulted the authorize event")
	}
	if res := c.get(t, "/private"); res.status != 401 {
		t.Fatalf("got %d", res.status)
	}
	if res := c.request(t, "GET", "/private", http.Header{"Authorization": {"Bearer valid"}}); res.status != 200 {
		t.Fatalf("got %d", res.status)
	}
	if reached[len(reached)-1] != PeerScope(peer) {
		t.Fatal("peer not forwarded")
	}
	last := seen[len(seen)-1]
	if last.Method != "GET" || last.Transport != "http" || last.URL.Path != "/private" {
		t.Fatalf("seen %+v", last)
	}
	if laterCalled {
		t.Fatal("later listener consulted after a decision")
	}
	_ = peer.Dispose()
	if res := c.request(t, "GET", "/private", http.Header{"Authorization": {"Bearer valid"}}); res.status != 401 {
		t.Fatalf("disposed peer: got %d", res.status)
	}
	_ = listener.Dispose()
	removeLater()
	if res := c.get(t, "/private"); res.status != 503 || res.body != "authentication unavailable" {
		t.Fatalf("got %+v", res)
	}
}

type listenerPlugin func(cordis.Context) error

func (listenerPlugin) Name() string                                        { return "listener" }
func (p listenerPlugin) Activate(ctx cordis.Context, _ cordis.Value) error { return p(ctx) }

func textResponse(text string) *Response {
	return &Response{Status: 200, Header: http.Header{}, Body: strings.NewReader(text)}
}

func TestResolvesSelectorsForResourcesAndFallbackWhileTrustingExplicitInProcessPeers(t *testing.T) {
	c := loadComposition(t, nil)
	peer := newTestPeer(c.root, "resource-auth")
	resourceCalls := 0
	resource := func(_ *http.Request, admitted PeerScope) (*Response, error) {
		if admitted != PeerScope(peer) {
			t.Error("resource received another peer")
		}
		resourceCalls++
		return textResponse("resource"), nil
	}
	must(c.server.Register(WebRoute{Kind: RouteExact, Path: "/resource", Resource: resource, AuthSelector: func(r *WebAuthRequest) (WebAuthPolicy, error) {
		if r.URL.Query().Has("deny") {
			return AuthDeny, nil
		}
		return AuthRequired, nil
	}}))
	authorizeCalls := 0
	onAuthorize(t, c.root, func(*WebAuthRequest, WebAuthPolicy) (*WebAdmission, error) {
		authorizeCalls++
		a := Allow(peer)
		return &a, nil
	})
	if res := c.request(t, "HEAD", "/resource", nil); res.status != 200 || res.body != "" {
		t.Fatalf("got %+v", res)
	}
	if authorizeCalls != 1 || resourceCalls != 1 {
		t.Fatalf("calls %d %d", authorizeCalls, resourceCalls)
	}
	direct, err := c.server.ReadResource(mustRequest(t, "GET", "http://reader.invalid/resource"), peer)
	if err != nil || readBody(direct) != "resource" || authorizeCalls != 1 {
		t.Fatalf("direct %v %d", err, authorizeCalls)
	}
	denied, _ := c.server.ReadResource(mustRequest(t, "GET", "http://reader.invalid/resource?deny"), peer)
	if denied.Status != 403 {
		t.Fatalf("got %d", denied.Status)
	}
	if res := c.request(t, "HEAD", "/resource?deny", nil); res.status != 403 {
		t.Fatalf("got %d", res.status)
	}
	if resourceCalls != 2 || authorizeCalls != 1 {
		t.Fatalf("calls %d %d", resourceCalls, authorizeCalls)
	}
	release := must(c.server.RegisterFallback(WebFallback{Resource: resource, AuthSelector: func(r *WebAuthRequest) (WebAuthPolicy, error) {
		if r.URL.Path == "/blocked" {
			return AuthDeny, nil
		}
		return AuthRequired, nil
	}}))
	if res := c.get(t, "/fallback"); res.body != "resource" {
		t.Fatalf("got %+v", res)
	}
	if res := c.get(t, "/blocked"); res.status != 403 {
		t.Fatalf("got %d", res.status)
	}
	release()
}

func mustRequest(t *testing.T, method, target string) *http.Request {
	t.Helper()
	r, err := http.NewRequest(method, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func readBody(r *Response) string {
	if r == nil || r.Body == nil {
		return ""
	}
	b, _ := io.ReadAll(r.Body)
	return string(b)
}

func TestRequiresAdmissionForBareFallbackHandlersAndRejectsAnAllowWithoutARequiredPeer(t *testing.T) {
	c := loadComposition(t, nil)
	reached := false
	must(c.server.RegisterFallbackHandler(func(w http.ResponseWriter, _ *http.Request, _ PeerScope) error {
		reached = true
		_, _ = io.WriteString(w, "unexpected")
		return nil
	}))
	if res := c.get(t, "/fallback"); res.status != 503 {
		t.Fatalf("got %d", res.status)
	}
	stop := onAuthorize(t, c.root, allow(nil))
	if res := c.get(t, "/fallback"); res.status != 503 {
		t.Fatalf("got %d", res.status)
	}
	stop()
	onAuthorize(t, c.root, func(*WebAuthRequest, WebAuthPolicy) (*WebAdmission, error) {
		return nil, errors.New("authorization failed")
	})
	if res := c.get(t, "/fallback"); res.status != 400 {
		t.Fatalf("got %d", res.status)
	}
	if reached {
		t.Fatal("fallback reached")
	}
}

func TestAuthorizesUpgradeRoutesBeforeDispatchAndForwardsTheirPeer(t *testing.T) {
	c := loadComposition(t, nil)
	peer := newTestPeer(c.root, "upgrade-auth")
	stages := &stageLog{}
	middleware, err := OnUpgrade(c.root, func(r *http.Request, socket *UpgradeSocket, incoming PeerScope, next func() error) error {
		if incoming != PeerScope(peer) {
			t.Error("middleware received another peer")
		}
		stages.add("before")
		err := next()
		stages.add("after")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var admitted PeerScope
	must(c.server.RegisterUpgrade(WebUpgradeRoute{Path: "/private", Handler: func(r *http.Request, socket *UpgradeSocket, incoming PeerScope) error {
		admitted = incoming
		stages.add("handler")
		return switching(r, socket)
	}}))
	must(c.server.RegisterUpgrade(WebUpgradeRoute{Path: "/denied", Auth: AuthDeny, Handler: func(*http.Request, *UpgradeSocket, PeerScope) error {
		return errors.New("must not dispatch")
	}}))
	if got := c.rawExchange(t, upgradeText("/private")); !strings.Contains(got, "503 Service Unavailable") {
		t.Fatalf("got %q", got)
	}
	if got := c.rawExchange(t, upgradeText("/denied")); !strings.Contains(got, "403 Forbidden") {
		t.Fatalf("got %q", got)
	}
	if got := c.rawExchange(t, upgradeText("/missing")); got != "" {
		t.Fatalf("got %q", got)
	}
	reject := onAuthorize(t, c.root, deny(401))
	if got := c.rawExchange(t, upgradeText("/private")); !strings.Contains(got, "401 Unauthorized") {
		t.Fatalf("got %q", got)
	}
	if got := stages.snapshot(); len(got) != 0 {
		t.Fatalf("stages %v", got)
	}
	reject()
	var incoming *WebAuthRequest
	allowAll := onAuthorize(t, c.root, func(request *WebAuthRequest, _ WebAuthPolicy) (*WebAdmission, error) {
		incoming = request
		a := Allow(peer)
		return &a, nil
	})
	if got := c.rawExchange(t, upgradeText("/private?x=1")); !strings.Contains(got, "101 Switching Protocols") {
		t.Fatalf("got %q", got)
	}
	if got := stages.waitFor(3); admitted != PeerScope(peer) || strings.Join(got, ",") != "before,handler,after" {
		t.Fatalf("admitted %v stages %v", admitted, got)
	}
	middleware.Dispose()
	veto, _ := OnUpgrade(c.root, func(_ *http.Request, socket *UpgradeSocket, _ PeerScope, _ func() error) error {
		socket.End("HTTP/1.1 409 Conflict\r\n\r\n")
		return nil
	})
	if got := c.rawExchange(t, upgradeText("/private?x=1")); !strings.Contains(got, "409 Conflict") {
		t.Fatalf("got %q", got)
	}
	veto.Dispose()
	if incoming.URL.RawQuery != "x=1" || incoming.Transport != "upgrade" {
		t.Fatalf("incoming %+v", incoming)
	}
	if incoming.Signal.Err() == nil {
		t.Fatal("upgrade signal not aborted after close")
	}
	allowAll()
	onAuthorize(t, c.root, func(*WebAuthRequest, WebAuthPolicy) (*WebAdmission, error) {
		return nil, errors.New("upgrade authorization failed")
	})
	if got := c.rawExchange(t, upgradeText("/private")); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestDispatchesAnonymousUpgradesWithoutAProviderAndContainsSelectorAndHandlerFailures(t *testing.T) {
	c := loadComposition(t, nil)
	must(c.server.RegisterUpgrade(WebUpgradeRoute{Path: "/public", Auth: AuthAnonymous, Handler: func(r *http.Request, socket *UpgradeSocket, peer PeerScope) error {
		if peer != nil {
			t.Error("anonymous upgrade received a peer")
		}
		return switching(r, socket)
	}}))
	if got := c.rawExchange(t, upgradeText("/public")); !strings.Contains(got, "101 Switching Protocols") {
		t.Fatalf("got %q", got)
	}
	must(c.server.RegisterUpgrade(WebUpgradeRoute{Path: "/selector", AuthSelector: func(*WebAuthRequest) (WebAuthPolicy, error) {
		return "", errors.New("upgrade selector failed")
	}, Handler: func(*http.Request, *UpgradeSocket, PeerScope) error { return nil }}))
	must(c.server.RegisterUpgrade(WebUpgradeRoute{Path: "/sync", Auth: AuthAnonymous, Handler: func(*http.Request, *UpgradeSocket, PeerScope) error {
		panic("sync upgrade failed")
	}}))
	must(c.server.RegisterUpgrade(WebUpgradeRoute{Path: "/async", Auth: AuthAnonymous, Handler: func(*http.Request, *UpgradeSocket, PeerScope) error {
		return errors.New("async upgrade failed")
	}}))
	for _, path := range []string{"/selector", "/sync", "/async"} {
		if got := c.rawExchange(t, upgradeText(path)); got != "" {
			t.Fatalf("%s: got %q", path, got)
		}
	}
}

func TestContainsSelectorFailures(t *testing.T) {
	c := loadComposition(t, nil)
	reached := false
	must(c.server.Register(WebRoute{Kind: RouteExact, Path: "/throws", AuthSelector: func(*WebAuthRequest) (WebAuthPolicy, error) {
		return "", errors.New("selector failed")
	}, Handler: func(http.ResponseWriter, *http.Request, PeerScope) error { reached = true; return nil }}))
	if res := c.get(t, "/throws"); res.status != 400 || reached {
		t.Fatalf("got %d reached=%v", res.status, reached)
	}
}

func TestRunsHTTPMiddlewareBeforeDispatchAndDelegatesOnlyThroughNext(t *testing.T) {
	c := loadComposition(t, nil)
	var calls []string
	must(c.server.Register(WebRoute{Kind: RouteExact, Path: "/resource", Auth: AuthAnonymous, Resource: func(*http.Request, PeerScope) (*Response, error) {
		calls = append(calls, "resource")
		return textResponse("resource"), nil
	}}))
	middleware, err := c.root.Plugin(listenerPlugin(func(scope cordis.Context) error {
		_, err := OnRequest(scope, func(w http.ResponseWriter, r *http.Request, next func() error) error {
			calls = append(calls, "before")
			if r.URL.Path == "/exchange" {
				w.Header().Set("Location", "./")
				w.Header().Set("Set-Cookie", "fixture=valid")
				w.WriteHeader(303)
				return nil
			}
			if err := next(); err != nil {
				return err
			}
			calls = append(calls, "after")
			return nil
		})
		return err
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	if res := c.get(t, "/resource"); res.body != "resource" || strings.Join(calls, ",") != "before,resource,after" {
		t.Fatalf("got %+v %v", res, calls)
	}
	calls = nil
	res := c.get(t, "/exchange")
	if res.status != 303 || res.header.Get("Set-Cookie") != "fixture=valid" || strings.Join(calls, ",") != "before" {
		t.Fatalf("got %+v %v", res, calls)
	}
	calls = nil
	read, _ := c.server.ReadResource(mustRequest(t, "GET", "http://reader.invalid/resource"), newTestPeer(c.root, "p"))
	if readBody(read) != "resource" || strings.Join(calls, ",") != "resource" {
		t.Fatalf("calls %v", calls)
	}
	_ = middleware.Dispose()
	calls = nil
	if res := c.get(t, "/resource"); res.body != "resource" || strings.Join(calls, ",") != "resource" {
		t.Fatalf("got %+v %v", res, calls)
	}
}

func TestContainsSynchronousMiddlewareFailuresBeforeReachingTheRoute(t *testing.T) {
	c := loadComposition(t, nil)
	reached := false
	must(c.server.Register(WebRoute{Kind: RouteExact, Path: "/guarded", Auth: AuthAnonymous, Handler: func(http.ResponseWriter, *http.Request, PeerScope) error {
		reached = true
		return nil
	}}))
	if _, err := OnRequest(c.root, func(http.ResponseWriter, *http.Request, func() error) error {
		panic("middleware failed")
	}); err != nil {
		t.Fatal(err)
	}
	if res := c.get(t, "/guarded"); res.status != 400 || reached {
		t.Fatalf("got %d reached=%v", res.status, reached)
	}
}

func TestAcceptsOneConcreteIPLiteralKeepingAnIPv6ZoneForListen(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "10.1.2.3", "0.1.2.3", "::1", "fd00::1", "::ffff:10.1.2.3", "::ffff:0.1.2.3", "0:0:0:0:0:0:0:1", "fe80::1%lo", "::0.0.0.1", "::0.0.0.1%lo", "::127.0.0.1"} {
		config, err := ParseConfig(map[string]any{"host": host, "port": 0})
		if err != nil || config.Host != host {
			t.Fatalf("%s: %v %q", host, err, config.Host)
		}
	}
}

func TestRejectsEveryWildcardSpellingByAddressValueNotByText(t *testing.T) {
	wildcard := regexp.MustCompile(`is an unspecified \(wildcard\) address, which is not supported`)
	for _, host := range []string{
		"0.0.0.0", "::", "::0", "0000::", "0::", "0:0:0:0:0:0:0:0", "::0.0.0.0", "::0.0.0.0%lo", "::%lo",
		"::ffff:0.0.0.0", "::ffff:0:0", "::ffff:0000:0000", "0:0:0:0:0:ffff:0:0",
		"0:0:0:0:0:ffff:0.0.0.0", "::ffff:0.0.0.0%eth0",
	} {
		if _, err := ParseConfig(map[string]any{"host": host, "port": 0}); err == nil || !wildcard.MatchString(err.Error()) {
			t.Fatalf("%s: %v", host, err)
		}
	}
	literal := regexp.MustCompile(`is not a concrete IPv4 or IPv6 address literal`)
	for _, host := range []string{"localhost", "example.com", "*", "[::]", "[fd00::1]", "10.1.2.3/8"} {
		if _, err := ParseConfig(map[string]any{"host": host, "port": 0}); err == nil || !literal.MatchString(err.Error()) {
			t.Fatalf("%s: %v", host, err)
		}
	}
}

func TestDeniesTheIPv4MappedWildcardThroughTheRealPluginLoad(t *testing.T) {
	root := cordis.Root()
	defer root.DisposeAll()
	err := activationError(root.Plugin(Plugin{}, map[string]any{"host": "::ffff:0.0.0.0", "port": 0}))
	if err == nil || !strings.Contains(err.Error(), "is an unspecified (wildcard) address") {
		t.Fatalf("got %v", err)
	}
}

func TestClassifiesLoopbackBindAddressesFromTheParsedValue(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "127.8.9.10", "127.5.5.5", "::1", "0:0:0:0:0:0:0:1", "::ffff:127.0.0.1", "::ffff:7f00:1", "::1%lo", "::0.0.0.1", "::0.0.0.1%lo"} {
		if !IsLoopbackHost(host) {
			t.Fatalf("%s should be loopback", host)
		}
	}
	for _, host := range []string{"10.1.2.3", "::ffff:10.1.2.3", "fd00::1", "fe80::1%lo", "::2", "localhost", "::127.0.0.1", "::127.0.0.1%lo", "::0.0.0.2"} {
		if IsLoopbackHost(host) {
			t.Fatalf("%s should not be loopback", host)
		}
	}
}

func TestReadsADottedQuadIPv6TailAsTheAddressItNames(t *testing.T) {
	for _, row := range [][2]string{
		{"::0.0.0.1", "::1"}, {"::0.0.0.1%lo", "::1"}, {"::127.0.0.1", "::7f00:1"}, {"::1", "::1"},
		{"10.1.2.3", "10.1.2.3"}, {"::ffff:127.0.0.1", "127.0.0.1"}, {"::ffff:7f00:1", "127.0.0.1"}, {"::ffff:10.1.2.3", "10.1.2.3"},
	} {
		if got, err := NormalizeBindAddress(row[0]); err != nil || got != row[1] {
			t.Fatalf("%s: %q %v", row[0], got, err)
		}
	}
	if _, err := NormalizeBindAddress("localhost"); err == nil || !strings.Contains(err.Error(), "is not a concrete IPv4 or IPv6 address literal") {
		t.Fatal(err)
	}
}

func TestWritesBindAddressesInTheirURLHostForm(t *testing.T) {
	for _, row := range [][2]string{
		{"127.0.0.1", "127.0.0.1"}, {"::ffff:127.0.0.1%lo", "127.0.0.1"}, {"::1", "[::1]"}, {"::0.0.0.1%lo", "[::1]"},
		{"10.1.2.3", "10.1.2.3"}, {"fd00::1", "[fd00::1]"}, {"fe80::1%eth0", ""}, {"::127.0.0.1%lo", ""},
	} {
		if got := BindURLHost(row[0]); got != row[1] {
			t.Fatalf("%s: %q want %q", row[0], got, row[1])
		}
	}
}

func TestReportsNoOriginBeforeBindingOrForABindAddressThatNoURLCanExpress(t *testing.T) {
	if _, err := NewWebServer(cordis.Root(), DefaultConfig("127.0.0.1", 0)).GetOrigin(); err == nil || err.Error() != "webserver: origin read before the listener bound a port" {
		t.Fatal(err)
	}
	if _, err := NewWebServer(cordis.Root(), DefaultConfig("fe80::1%eth0", 0)).GetOrigin(); err == nil || err.Error() != `webserver: bind address "fe80::1%eth0" carries an interface zone id, which no URL can express` {
		t.Fatal(err)
	}
}

func TestAppliesGzipOnlyToEligibleSocketBackedHTTPResponses(t *testing.T) {
	config, err := ParseConfig(map[string]any{"host": "127.0.0.1", "port": 0})
	if err != nil || config.Compression != "none" || config.CompressionLevel != 1 || config.CompressionThresholdBytes != 1024 {
		t.Fatalf("defaults %+v %v", config, err)
	}
	c := loadComposition(t, map[string]any{"host": "127.0.0.1", "port": 0, "compression": "gzip", "compressionLevel": 1, "compressionThresholdBytes": 16})
	long := strings.Repeat("compressible text ", 20)
	serve := func(path string, header http.Header, body string) {
		must(c.server.Register(WebRoute{Kind: RouteExact, Path: path, Auth: AuthAnonymous, Handler: func(w http.ResponseWriter, _ *http.Request, _ PeerScope) error {
			for k, v := range header {
				w.Header()[k] = v
			}
			_, _ = io.WriteString(w, body)
			return nil
		}}))
	}
	serve("/text", http.Header{"Content-Type": {"text/plain"}}, long)
	serve("/short", http.Header{"Content-Type": {"text/plain"}, "Content-Length": {"5"}}, "short")
	serve("/png", http.Header{"Content-Type": {"image/png"}}, long)
	serve("/sse", http.Header{"Content-Type": {"text/event-stream"}}, long)
	serve("/notransform", http.Header{"Content-Type": {"text/plain"}, "Cache-Control": {"no-transform"}}, long)
	serve("/form", http.Header{"Content-Type": {"multipart/form-data; boundary=x"}}, long)
	transport := &http.Transport{DisableCompression: true}
	client := &http.Client{Transport: transport}
	fetch := func(path, accept string) (*http.Response, string) {
		req, _ := http.NewRequest("GET", c.url(path), nil)
		if accept != "" {
			req.Header.Set("Accept-Encoding", accept)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		if res.Header.Get("Content-Encoding") == "gzip" {
			reader, err := gzip.NewReader(bytes.NewReader(raw))
			if err != nil {
				t.Fatal(err)
			}
			raw, _ = io.ReadAll(reader)
		}
		return res, string(raw)
	}
	for _, row := range []struct {
		path, accept string
		gzip         bool
	}{
		{"/text", "gzip", true}, {"/text", "", false}, {"/text", "gzip;q=0", false}, {"/short", "gzip", false},
		{"/png", "gzip", false}, {"/sse", "gzip", false}, {"/notransform", "gzip", false}, {"/form", "gzip", true},
	} {
		res, body := fetch(row.path, row.accept)
		if (res.Header.Get("Content-Encoding") == "gzip") != row.gzip {
			t.Fatalf("%s %q: encoding %q", row.path, row.accept, res.Header.Get("Content-Encoding"))
		}
		if row.path != "/short" && body != long {
			t.Fatalf("%s: body mismatch", row.path)
		}
	}
}

func TestServesRegisteredRoutesIndexTapsAndTheFallbackSeatSemantics(t *testing.T) {
	c := loadComposition(t, nil)
	port, ok := c.server.Port()
	if !ok || port <= 0 {
		t.Fatalf("port %d", port)
	}
	text := func(body string) WebHandler {
		return func(w http.ResponseWriter, _ *http.Request, _ PeerScope) error {
			w.WriteHeader(200)
			_, _ = io.WriteString(w, body)
			return nil
		}
	}
	must(c.server.Register(WebRoute{Kind: RouteExact, Path: "/probe", Auth: AuthAnonymous, Handler: text("EXACT")}))
	must(c.server.Register(WebRoute{Kind: RoutePrefix, Path: "/api", Auth: AuthAnonymous, Handler: text("API")}))
	must(c.server.Register(WebRoute{Kind: RoutePrefix, Path: "/api/deep", Auth: AuthAnonymous, Handler: text("DEEP")}))
	for path, want := range map[string]string{"/probe": "EXACT", "/api/anything": "API", "/api/deep/leaf": "DEEP", "/api": "API"} {
		if res := c.get(t, path); res.status != 200 || res.body != want {
			t.Fatalf("%s: %+v", path, res)
		}
	}
	if res := c.request(t, "POST", "/api/anything", nil); res.body != "API" {
		t.Fatalf("POST: %+v", res)
	}
	if res := c.get(t, "/no/such/route"); res.status != 404 {
		t.Fatalf("got %d", res.status)
	}
	untap := c.server.TapIndex(func(html string) string {
		return strings.Replace(html, "<head>", "<head><script>window.__T__=1</script>", 1)
	})
	if !strings.Contains(c.server.ApplyIndexTaps("<head></head>"), "__T__") {
		t.Fatal("tap not applied")
	}
	releaseFallback := must(c.server.RegisterFallback(WebFallback{Auth: AuthAnonymous, Handler: func(w http.ResponseWriter, _ *http.Request, _ PeerScope) error {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(200)
		_, _ = io.WriteString(w, c.server.ApplyIndexTaps("<head></head><body>shell</body>"))
		return nil
	}}))
	if _, err := c.server.RegisterFallbackHandler(text("")); err == nil || !strings.Contains(err.Error(), "fallback already registered") {
		t.Fatal(err)
	}
	if res := c.get(t, "/no/such/route"); !strings.Contains(res.body, "__T__") {
		t.Fatalf("got %+v", res)
	}
	untap()
	if res := c.get(t, "/no/such/route"); strings.Contains(res.body, "__T__") || !strings.Contains(res.body, "shell") {
		t.Fatalf("got %+v", res)
	}
	if got := c.rawExchange(t, "GET /%zz HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n"); !strings.HasPrefix(got, "HTTP/1.1 400") {
		t.Fatalf("got %q", got)
	}
	if res := c.get(t, "/probe"); res.body != "EXACT" {
		t.Fatalf("got %+v", res)
	}
	if _, err := c.server.Register(WebRoute{Kind: RouteExact, Path: "/probe", Auth: AuthAnonymous, Handler: text("")}); err == nil || !strings.Contains(err.Error(), "duplicate exact route") {
		t.Fatal(err)
	}
	disposeOnce := must(c.server.Register(WebRoute{Kind: RouteExact, Path: "/once", Auth: AuthAnonymous, Handler: text("ONCE")}))
	if res := c.get(t, "/once"); res.body != "ONCE" {
		t.Fatalf("got %+v", res)
	}
	disposeOnce()
	if res := c.get(t, "/once"); !strings.Contains(res.body, "shell") {
		t.Fatalf("got %+v", res)
	}
	must(c.server.Register(WebRoute{Kind: RouteExact, Path: "/once", Auth: AuthAnonymous, Handler: text("")}))
	releaseFallback()
	if res := c.get(t, "/no/such/route"); res.status != 404 {
		t.Fatalf("got %d", res.status)
	}
	must(c.server.RegisterFallbackHandler(text("")))

	upgradedClosed := make(chan struct{})
	disposeUpgrade := must(c.server.RegisterUpgrade(WebUpgradeRoute{Path: "/events", Auth: AuthAnonymous, Handler: func(r *http.Request, socket *UpgradeSocket, _ PeerScope) error {
		if err := switching(r, socket); err != nil {
			return err
		}
		<-socket.Closed()
		close(upgradedClosed)
		return nil
	}}))
	if _, err := c.server.RegisterUpgrade(WebUpgradeRoute{Path: "/events", Handler: nil}); err == nil || !strings.Contains(err.Error(), "duplicate upgrade route") {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = io.WriteString(conn, "GET /events?stream=mux HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: Upgrade\r\nUpgrade: dsh-test\r\n\r\n")
	line, _ := bufio.NewReader(conn).ReadString('\n')
	if !strings.Contains(line, "101 Switching Protocols") {
		t.Fatalf("got %q", line)
	}
	disposeUpgrade()
	must(c.server.RegisterUpgrade(WebUpgradeRoute{Path: "/events", Auth: AuthAnonymous, Handler: func(*http.Request, *UpgradeSocket, PeerScope) error { return nil }}))

	// Teardown closes both ordinary and upgraded sockets before it returns.
	if err := c.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-upgradedClosed:
	case <-time.After(5 * time.Second):
		t.Fatal("upgraded socket survived disposal")
	}
	if _, err := http.Get(c.url("/probe")); err == nil {
		t.Fatal("server still answering after disposal")
	}
}

func TestAnswersResourceRoutesOverHTTPWithTheirResponse(t *testing.T) {
	c := loadComposition(t, nil)
	cancelled := make(chan struct{})
	must(c.server.Register(WebRoute{Kind: RouteExact, Path: "/resource", Auth: AuthAnonymous, Resource: func(r *http.Request, _ PeerScope) (*Response, error) {
		header := http.Header{"Content-Type": {"text/plain"}, "X-Host": {r.Header.Get("Host")}}
		header.Add("Set-Cookie", "a=1")
		header.Add("Set-Cookie", "b=2")
		return &Response{Status: 201, Header: header, Body: strings.NewReader("body:" + r.URL.String())}, nil
	}}))
	must(c.server.Register(WebRoute{Kind: RouteExact, Path: "/stream", Auth: AuthAnonymous, Resource: func(r *http.Request, _ PeerScope) (*Response, error) {
		reader, writer := io.Pipe()
		go func() {
			_, _ = io.WriteString(writer, "ready")
			<-r.Context().Done()
			_ = writer.CloseWithError(r.Context().Err())
			close(cancelled)
		}()
		return &Response{Status: 200, Header: http.Header{}, Body: reader}, nil
	}}))
	res := c.get(t, "/resource?q=1")
	port, _ := c.server.Port()
	if res.status != 201 || res.body != "body:http://x/resource?q=1" || res.header.Get("X-Host") != "127.0.0.1:"+strconv.Itoa(port) || len(res.header.Values("Set-Cookie")) != 2 {
		t.Fatalf("got %+v", res)
	}
	if res := c.request(t, "HEAD", "/resource", nil); res.status != 201 || res.body != "" {
		t.Fatalf("got %+v", res)
	}
	if res := c.request(t, "POST", "/resource", nil); res.status != 405 || res.header.Get("Allow") != "GET, HEAD" {
		t.Fatalf("got %+v", res)
	}
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", c.url("/stream"), nil)
	stream, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(stream.Body, buf); err != nil || string(buf) != "ready" {
		t.Fatalf("read %q %v", buf, err)
	}
	cancel()
	_ = stream.Body.Close()
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("resource not cancelled with the client")
	}
}

func TestReadsResourcesInProcessByTheHTTPMatchOrderForTheGivenPeer(t *testing.T) {
	c := loadComposition(t, nil)
	peer := newTestPeer(c.root, "reader")
	named := func(name string) WebResource {
		return func(r *http.Request, admitted PeerScope) (*Response, error) {
			if admitted != PeerScope(peer) {
				t.Error("wrong peer")
			}
			return textResponse(name + ":" + r.URL.Path), nil
		}
	}
	must(c.server.Register(WebRoute{Kind: RouteExact, Path: "/exact", Resource: named("exact")}))
	must(c.server.Register(WebRoute{Kind: RoutePrefix, Path: "/prefix", Resource: named("prefix")}))
	must(c.server.Register(WebRoute{Kind: RoutePrefix, Path: "/prefix/longer", Resource: named("longer")}))
	must(c.server.Register(WebRoute{Kind: RouteExact, Path: "/handler", Handler: func(http.ResponseWriter, *http.Request, PeerScope) error { return nil }}))
	read := func(method, path string) *Response {
		res, err := c.server.ReadResource(mustRequest(t, method, "http://reader.invalid"+path), peer)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := read("GET", "/missing"); res.Status != 404 {
		t.Fatalf("got %d", res.Status)
	}
	release := must(c.server.RegisterFallback(WebFallback{Resource: named("fallback")}))
	for path, want := range map[string]string{"/exact": "exact:/exact", "/prefix/x": "prefix:/prefix/x", "/prefix/longer/y": "longer:/prefix/longer/y", "/other": "fallback:/other"} {
		if got := readBody(read("GET", path)); got != want {
			t.Fatalf("%s: %q", path, got)
		}
	}
	if res := read("HEAD", "/exact"); res.Status != 200 || res.Body != nil {
		t.Fatalf("got %+v", res)
	}
	if res := read("POST", "/exact"); res.Status != 405 || res.Header.Get("Allow") != "GET, HEAD" {
		t.Fatalf("got %+v", res)
	}
	if res := read("GET", "/handler"); res.Status != 404 {
		t.Fatalf("got %d", res.Status)
	}
	release()
	must(c.server.RegisterFallbackHandler(func(http.ResponseWriter, *http.Request, PeerScope) error { return nil }))
	if res := read("GET", "/other"); res.Status != 404 {
		t.Fatalf("got %d", res.Status)
	}
}

func TestCollectsInjectionRowsFreshPerRenderForTheRenderedPeerAndLayersTapsOverTheRenderedRows(t *testing.T) {
	c := loadComposition(t, nil)
	flag := "dark"
	peer := newTestPeer(c.root, "page")
	var renderedFor []PeerScope
	if _, err := OnIndexInject(c.root, func(table *IndexInjectionTable, renderingFor PeerScope) {
		renderedFor = append(renderedFor, renderingFor)
		table.Push(
			ScriptRow(PlacementHead, "window.__Q__=1"),
			ScriptSrcRow(PlacementHead, `/plugins/a.js?rev="1"&x=<y>`),
			ScriptPreloadRow(`/plugins/b.js?rev="2"&x=<z>`),
			GlobalRow("__DSH_BOOT__", map[string]any{"rev": "</script><b>"}),
			StyleRow("body{margin:0}"),
			HTMLRow(PlacementHead, `<meta name="probe">`),
			ScriptRow(PlacementBody, fmt.Sprintf("window.__P__=%q", flag)),
		)
	}); err != nil {
		t.Fatal(err)
	}
	html, err := c.server.RenderIndex("<html><head></head><body>shell</body></html>", peer)
	if err != nil {
		t.Fatal(err)
	}
	parts := []string{
		"<head>",
		"<script>window.__Q__=1</script>",
		`<script src="/plugins/a.js?rev=&quot;1&quot;&amp;x=&lt;y&gt;"></script>`,
		`<link rel="preload" as="script" href="/plugins/b.js?rev=&quot;2&quot;&amp;x=&lt;z&gt;">`,
		`globalThis["__DSH_BOOT__"] = {"rev":"</script><b>"}`,
		"<style>body{margin:0}</style>",
		`<meta name="probe">`,
		"<body>",
		`<script>window.__P__="dark"</script>`,
		"shell",
	}
	order := make([]int, len(parts))
	for i, part := range parts {
		order[i] = strings.Index(html, part)
		if order[i] == -1 {
			t.Fatalf("missing %q in %s", part, html)
		}
	}
	if !sort.IntsAreSorted(order) {
		t.Fatalf("order %v in %s", order, html)
	}
	flag = "light"
	if html, _ := c.server.RenderIndex("<head></head><body></body>", peer); !strings.Contains(html, `window.__P__="light"`) {
		t.Fatal(html)
	}
	untap := c.server.TapIndex(func(h string) string { return strings.Replace(h, "window.__Q__=1", "window.__Q__=2", 1) })
	if html, _ := c.server.RenderIndex("<head></head><body></body>", peer); !strings.Contains(html, "window.__Q__=2") {
		t.Fatal(html)
	}
	untap()
	if len(renderedFor) != 3 || renderedFor[0] != PeerScope(peer) || renderedFor[2] != PeerScope(peer) {
		t.Fatalf("renderedFor %v", renderedFor)
	}
	got, _ := RenderIndexInjections("<main>x</main>", []IndexInjection{ScriptRow(PlacementHead, "H"), ScriptRow(PlacementBody, "B")})
	want := "<script>H</script><main>x</main><script>B</script>" + "<script>(globalThis.__DSH_BOOT_READY__ ??= Promise.withResolvers()).resolve()</script>"
	if got != want {
		t.Fatalf("got %q", got)
	}
}

func TestIndexInjectionRowsKeepTheirJSONShape(t *testing.T) {
	rows := []IndexInjection{GlobalRow("a", Undefined), ScriptPreloadRow("x.js"), HTMLRow(PlacementBody, "<i>")}
	encoded, err := jsonMarshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	if encoded != `[{"kind":"global","name":"a"},{"kind":"script-preload","src":"x.js"},{"html":"<i>","kind":"html","placement":"body"}]` {
		t.Fatalf("got %s", encoded)
	}
	html, _ := RenderIndexInjections("<head></head>", rows[:1])
	if !strings.Contains(html, `<script>globalThis["a"] = undefined</script>`) {
		t.Fatal(html)
	}
}

func jsonMarshal(value any) (string, error) {
	var buf bytes.Buffer
	encoder := jsonEncoder(&buf)
	if err := encoder.Encode(value); err != nil {
		return "", err
	}
	return strings.TrimSpace(buf.String()), nil
}

// tlsFixture generates one self-signed localhost certificate (DSH
// tests/tls-fixture.ts).
func tlsFixture(t *testing.T) (certFile, keyFile string, pool *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(key)
	dir := t.TempDir()
	certFile, keyFile = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	_ = os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	_ = os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600)
	cert, _ := x509.ParseCertificate(der)
	pool = x509.NewCertPool()
	pool.AddCert(cert)
	return certFile, keyFile, pool
}

func TestServesHTTPSToAVerifyingClientAndReportsTheHTTPSProtocol(t *testing.T) {
	certFile, keyFile, pool := tlsFixture(t)
	c := loadComposition(t, map[string]any{"host": "127.0.0.1", "port": 0, "tls": map[string]any{"certFile": certFile, "keyFile": keyFile}})
	if c.server.Protocol() != "https:" {
		t.Fatal(c.server.Protocol())
	}
	must(c.server.Register(WebRoute{Kind: RouteExact, Path: "/probe", Auth: AuthAnonymous, Handler: func(w http.ResponseWriter, _ *http.Request, _ PeerScope) error {
		_, _ = io.WriteString(w, "TLS")
		return nil
	}}))
	origin, _ := c.server.GetOrigin()
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	res, err := client.Get(origin + "/probe")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(body) != "TLS" || !strings.HasPrefix(origin, "https://127.0.0.1:") {
		t.Fatalf("got %q %s", body, origin)
	}
	if _, err := http.Get(strings.Replace(origin, "https:", "http:", 1) + "/probe"); err == nil {
		res, _ := http.Get(strings.Replace(origin, "https:", "http:", 1) + "/probe")
		if res != nil && res.StatusCode == 200 {
			t.Fatal("plain HTTP served on a TLS listener")
		}
	}
}

func TestTreatsAnExplicitNullTLSAsNoTLS(t *testing.T) {
	c := loadComposition(t, map[string]any{"host": "127.0.0.1", "port": 0, "tls": nil})
	if c.server.Protocol() != "http:" {
		t.Fatal(c.server.Protocol())
	}
}

func TestRejectsUnusableTLSMaterialAtActivationBeforeTheListenerBinds(t *testing.T) {
	certFile, keyFile, _ := tlsFixture(t)
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.pem")
	_ = os.WriteFile(empty, []byte("  \n"), 0o600)
	missing := filepath.Join(dir, "missing.pem")
	otherCert, otherKey, _ := tlsFixture(t)
	_ = otherCert
	for _, row := range []struct {
		cert, key string
		want      string
	}{
		{missing, keyFile, "webserver: cannot read tls.certFile " + missing + ": "},
		{certFile, empty, "webserver: tls.keyFile " + empty + " is empty"},
		{certFile, otherKey, "webserver: tls.certFile " + certFile + " and tls.keyFile " + otherKey + " are not a usable certificate and key pair: "},
	} {
		root := cordis.Root()
		err := activationError(root.Plugin(Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0, "tls": map[string]any{"certFile": row.cert, "keyFile": row.key}}))
		if err == nil || !strings.Contains(err.Error(), row.want) {
			t.Fatalf("want %q, got %v", row.want, err)
		}
		if _, ok := root.Get(Key); ok {
			t.Fatal("service provided after a TLS failure")
		}
		_ = root.DisposeAll()
	}
	root := cordis.Root()
	defer root.DisposeAll()
	if err := activationError(root.Plugin(Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0, "tls": map[string]any{"certFile": certFile}})); err == nil {
		t.Fatal("a partial tls row was accepted")
	}
}

func TestFailsTheFiberWhenThePortIsAlreadyTaken(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	port := taken.Addr().(*net.TCPAddr).Port
	root := cordis.Root()
	defer root.DisposeAll()
	if err := activationError(root.Plugin(Plugin{}, map[string]any{"host": "127.0.0.1", "port": port})); err == nil {
		t.Fatal("bind conflict accepted")
	}
}

// Port of tests/event-isolation.host.spec.ts: ordinary listeners follow the
// WebServer's isolation; explicitly global listeners receive every instance.
func TestFiltersIndexListenersByIsolationWhileRetainingGlobalListeners(t *testing.T) {
	root := cordis.Root()
	defer root.DisposeAll()
	isolated := root.Isolate(ServiceName)
	if _, err := isolated.Plugin(Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0}); err != nil {
		t.Fatal(err)
	}
	server, ok := isolated.Get(Key)
	if !ok {
		t.Fatal("isolated webServer missing")
	}
	var seen []string
	_, _ = OnIndexInject(root, func(*IndexInjectionTable, PeerScope) { seen = append(seen, "outer") })
	_, _ = OnIndexInject(isolated, func(*IndexInjectionTable, PeerScope) { seen = append(seen, "inner") })
	_, _ = root.OnWith(EventIndexInject, false, true, func([]cordis.Value) cordis.EventResult {
		seen = append(seen, "global")
		return cordis.Continue()
	})
	server.CollectIndexInjections(nil)
	if strings.Join(seen, ",") != "inner,global" {
		t.Fatalf("seen %v", seen)
	}
}

func jsonEncoder(w io.Writer) *json.Encoder {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	return encoder
}

// activationError is the FAILED fiber's error (DSH awaits the fiber).
func activationError(fiber *cordis.Fiber, err error) error {
	if err != nil {
		return err
	}
	if fiber.State() != cordis.Active {
		if failure := fiber.Error(); failure != nil {
			return failure
		}
		return fmt.Errorf("fiber state %v", fiber.State())
	}
	return nil
}

// stageLog 记录服务端 goroutine 里的阶段：中间件在响应写出之后才追加 "after"，
// 测试线程必须加锁读取并等它写齐。
type stageLog struct {
	mu     sync.Mutex
	stages []string
}

func (l *stageLog) add(stage string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stages = append(l.stages, stage)
}

func (l *stageLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.stages...)
}

func (l *stageLog) waitFor(n int) []string {
	deadline := time.Now().Add(2 * time.Second)
	for {
		got := l.snapshot()
		if len(got) >= n || time.Now().After(deadline) {
			return got
		}
		time.Sleep(time.Millisecond)
	}
}

// TestRowsWithAnOrderLandAfterTheListenerOrder pins IndexInjection.Order: rows
// without one keep the listener order they were pushed in, and an ordered row
// lands behind all of them (how the port reproduces DSH's row order for a
// plugin whose Go activation order differs).
func TestRowsWithAnOrderLandAfterTheListenerOrder(t *testing.T) {
	c := loadComposition(t, nil)
	peer := newTestPeer(c.root, "page")
	if _, err := OnIndexInject(c.root, func(table *IndexInjectionTable, _ PeerScope) {
		table.Push(
			ScriptRow(PlacementHead, "window.__A__=1"),
			OrderedGlobalRow("__LATE__", map[string]any{"type": "baseline"}, 1),
			ScriptRow(PlacementHead, "window.__B__=2"),
		)
	}); err != nil {
		t.Fatal(err)
	}
	rows := c.server.CollectIndexInjections(peer)
	index := func(match func(IndexInjection) bool) int {
		for at, row := range rows {
			if match(row) {
				return at
			}
		}
		return -1
	}
	first := index(func(row IndexInjection) bool { return row.Text == "window.__A__=1" })
	second := index(func(row IndexInjection) bool { return row.Text == "window.__B__=2" })
	late := index(func(row IndexInjection) bool { return row.Name == "__LATE__" })
	if first < 0 || second < 0 || late < 0 || first >= second || late <= second {
		t.Fatalf("rows %+v", rows)
	}
	// Rendering keeps the collected order, so the baseline lands after both.
	html, err := c.server.RenderIndex("<head></head><body></body>", peer)
	if err != nil {
		t.Fatal(err)
	}
	if at, last := strings.Index(html, `globalThis["__LATE__"]`), strings.Index(html, "window.__B__=2"); at <= last {
		t.Fatalf("late row at %d, plain row at %d in %s", at, last, html)
	}
}
