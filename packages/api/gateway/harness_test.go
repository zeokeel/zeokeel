// Test composition (Go-only): webserver + client-connection + api-gateway on
// one kernel root, with a header-selected test authentication provider and
// a fixture Remote service. Mirrors the Gateway fixtures of DSH
// packages/api/gateway/tests (peer.ts, operator-connect-fixture.ts).

package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

const testPrincipalHeader = "X-Test-Principal"

// testAuth admits requests carrying X-Test-Principal as one Peer per
// principal kind.
type testAuth struct {
	mu    sync.Mutex
	peers map[string]connection.PeerScope
	none  bool
}

func (a *testAuth) Name() string     { return "gateway-test-auth" }
func (a *testAuth) Inject() []string { return []string{connection.ServiceName} }
func (a *testAuth) Activate(ctx cordis.Context, _ cordis.Value) error {
	service, err := ctx.Require(connection.Key)
	if err != nil {
		return err
	}
	_, err = service.Authentication().Register(ctx, connection.AuthenticationProviderFunc(func(request *connection.ConnectionTrustRequest) connection.PeerScope {
		kind := request.Headers.Get(testPrincipalHeader)
		if kind == "" {
			return nil
		}
		return a.peer(ctx, service, kind)
	}))
	return err
}

func (a *testAuth) peer(ctx cordis.Context, service *connection.HostConnectionService, kind string) connection.PeerScope {
	a.mu.Lock()
	defer a.mu.Unlock()
	if peer := a.peers[kind]; peer != nil && peer.Signal().Err() == nil {
		return peer
	}
	interactions := connection.InteractionsAnswer
	if a.none {
		interactions = connection.InteractionsNone
	}
	peer, err := service.CreatePeer(ctx, connection.PeerOptions{Principal: connection.Principal{Kind: kind}, Interactions: interactions})
	if err != nil {
		return nil
	}
	if a.peers == nil {
		a.peers = map[string]connection.PeerScope{}
	}
	a.peers[kind] = peer
	return peer
}

type gatewayHarness struct {
	root    cordis.Context
	base    string
	ws      string
	auth    *testAuth
	gateway *TypertGatewayService
	// fiber is the mounted Gateway plugin (the fixture disposes it to test
	// withdrawal of readiness-dependent registrations).
	fiber *cordis.Fiber
}

type composeOptions struct {
	config   cordis.Value
	register func(ctx cordis.Context) error
	access   RemoteAccess
	// ready is provided as `appReady` on the root before the tree mounts, as a
	// launcher does (DSH `provision` before any row applies).
	ready cmdline.AppReady
}

type accessPlugin struct{ policy RemoteAccess }

func (accessPlugin) Name() string { return "remote-access-fixture" }
func (p accessPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(RemoteAccessKey, p.policy)
	return err
}

type funcPlugin struct {
	name string
	body func(ctx cordis.Context) error
}

func (p funcPlugin) Name() string                                      { return p.name }
func (p funcPlugin) Activate(ctx cordis.Context, _ cordis.Value) error { return p.body(ctx) }

func composeGateway(t *testing.T, options composeOptions) *gatewayHarness {
	t.Helper()
	h := &gatewayHarness{root: cordis.Root(), auth: &testAuth{}}
	t.Cleanup(func() { _ = h.root.DisposeAll() })
	if options.ready != nil {
		if _, err := h.root.Provide(cmdline.AppReadyKey, options.ready); err != nil {
			t.Fatal(err)
		}
	}
	steps := []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0}},
		{connection.Plugin{}, nil},
		{h.auth, nil},
		{Plugin{}, options.config},
	}
	if options.access != nil {
		steps = append(steps, struct {
			plugin cordis.Plugin
			config cordis.Value
		}{accessPlugin{options.access}, nil})
	}
	if options.register != nil {
		steps = append(steps, struct {
			plugin cordis.Plugin
			config cordis.Value
		}{funcPlugin{"gateway-test-remotes", options.register}, nil})
	}
	for _, step := range steps {
		fiber, err := h.root.Plugin(step.plugin, step.config)
		if _, isGateway := step.plugin.(Plugin); isGateway {
			h.fiber = fiber
		}
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatalf("%s: %v", step.plugin.Name(), err)
		}
	}
	service, err := h.root.Require(Key)
	if err != nil {
		t.Fatal(err)
	}
	h.gateway = service
	info, err := webserver.Launch(h.root)
	if err != nil {
		t.Fatal(err)
	}
	h.base = strings.TrimSuffix(info.BaseURL, "/")
	h.ws = "ws" + strings.TrimPrefix(h.base, "http") + RemoteStreamMuxPath
	return h
}

type httpResult struct {
	status int
	header http.Header
	body   string
}

func (h *gatewayHarness) post(t *testing.T, principal, path, contentType, body string) httpResult {
	t.Helper()
	request, _ := http.NewRequest(http.MethodPost, h.base+path, strings.NewReader(body))
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	if principal != "" {
		request.Header.Set(testPrincipalHeader, principal)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(response.Body)
	return httpResult{response.StatusCode, response.Header, string(data)}
}

// call posts one client-request envelope for endpoint with args (raw JSON).
func (h *gatewayHarness) call(t *testing.T, principal, endpoint, args string) httpResult {
	t.Helper()
	body := `{"type":"client-request","rpcId":"rpc-1","method":"` + endpoint + `","payload":{"args":` + args + `}}`
	return h.post(t, principal, "/api/"+endpoint, "application/json", body)
}

// muxClient is one /api/remote.mux socket.
type muxClient struct {
	t    *testing.T
	conn *websocket.Conn
}

func (h *gatewayHarness) dial(t *testing.T, principal string) *muxClient {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	header := http.Header{}
	if principal != "" {
		header.Set(testPrincipalHeader, principal)
	}
	conn, _, err := websocket.Dial(ctx, h.ws, &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatal(err)
	}
	conn.SetReadLimit(-1)
	t.Cleanup(func() { _ = conn.CloseNow() })
	return &muxClient{t: t, conn: conn}
}

func (m *muxClient) send(frame string) {
	m.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.conn.Write(ctx, websocket.MessageText, []byte(frame)); err != nil {
		m.t.Fatal(err)
	}
}

func (m *muxClient) open(streamID, endpoint, args string) {
	m.send(`{"type":"open","streamId":"` + streamID + `","endpoint":"` + endpoint + `","payload":{"args":` + args + `}}`)
}

// read returns the next text frame.
func (m *muxClient) read() string {
	m.t.Helper()
	text, err := m.readErr(5 * time.Second)
	if err != nil {
		m.t.Fatal(err)
	}
	return text
}

func (m *muxClient) readErr(timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	kind, data, err := m.conn.Read(ctx)
	if err != nil {
		return "", err
	}
	if kind != websocket.MessageText {
		return "", errors.New("binary frame")
	}
	return string(data), nil
}

// frame decodes one server frame into a generic map.
func frame(t *testing.T, text string) map[string]any {
	t.Helper()
	var value map[string]any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		t.Fatalf("frame %q: %v", text, err)
	}
	return value
}

func compactJSON(t *testing.T, text string) string {
	t.Helper()
	var buffer bytes.Buffer
	if err := json.Compact(&buffer, []byte(text)); err != nil {
		t.Fatalf("%q: %v", text, err)
	}
	return buffer.String()
}

func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
