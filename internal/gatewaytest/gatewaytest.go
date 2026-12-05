// Package gatewaytest is Go-only test glue (no DSH counterpart): it composes
// the real Host transport — webserver, credentials-local, client-connection,
// authentication-token, the typert registry and api-gateway — on one kernel root, logs in with the
// launch token, and drives Remote methods over real HTTP and the real
// /api/remote.mux WebSocket, so feature packages can test their Remote
// methods end to end.
package gatewaytest

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	credentialslocal "github.com/zeokeel/zeokeel/packages/credentials/credentials-local"
	authenticationtoken "github.com/zeokeel/zeokeel/packages/host/authentication-token"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	typertregistry "github.com/zeokeel/zeokeel/packages/typert/registry"
)

// Step is one plugin mounted after the transport, with its config.
type Step struct {
	Plugin cordis.Plugin
	Config cordis.Value
	// Pending accepts a step whose injects are not all available: the fiber
	// stays Pending instead of failing the composition. It is how a spec
	// composes the "controller waiting for a missing service" root DSH answers
	// `gateway/service-unavailable` for.
	Pending bool
}

// Host is one composed, logged-in Host.
type Host struct {
	Root   cordis.Context
	Home   string
	Info   webserver.LaunchInfo
	Cookie string
}

// Compose mounts the transport plus steps and logs in.
func Compose(t *testing.T, steps ...Step) *Host {
	t.Helper()
	home := t.TempDir()
	h := &Host{Root: cordis.Root(), Home: home}
	t.Cleanup(func() { _ = h.Root.DisposeAll() })
	all := append([]Step{
		{Plugin: webserver.Plugin{}, Config: map[string]any{"host": "127.0.0.1", "port": 0}},
		{Plugin: credentialslocal.Plugin{}, Config: map[string]any{"path": filepath.Join(home, ".credentials.yaml"), "watch": false}},
		{Plugin: connection.Plugin{}},
		{Plugin: authenticationtoken.Plugin{}},
		{Plugin: typertregistry.Plugin{}},
		{Plugin: gateway.Plugin{}},
	}, steps...)
	for _, step := range all {
		fiber, err := h.Root.Plugin(step.Plugin, step.Config)
		if err == nil && fiber.State() != cordis.Active {
			if step.Pending && fiber.State() == cordis.Pending {
				continue
			}
			err = fiber.Error()
			if err == nil {
				err = fmt.Errorf("fiber is %v, not active (missing inject?)", fiber.State())
			}
		}
		if err != nil {
			t.Fatalf("%s: %v", step.Plugin.Name(), err)
		}
	}
	info, err := webserver.Launch(h.Root)
	if err != nil {
		t.Fatal(err)
	}
	h.Info = info
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Get(info.LoginURL)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	setCookie := response.Header.Get("Set-Cookie")
	if response.StatusCode != 303 || !strings.HasPrefix(setCookie, "dsh-auth-") {
		t.Fatalf("login: %d %v", response.StatusCode, response.Header)
	}
	h.Cookie = strings.SplitN(setCookie, ";", 2)[0]
	return h
}

// Envelope is the unary client-request envelope with rpcId "rpc-e2e".
func Envelope(endpoint, args string) string {
	return `{"type":"client-request","rpcId":"rpc-e2e","method":"` + endpoint + `","payload":{"args":` + args + `}}`
}

// Call posts one unary call and returns the status and response body.
func (h *Host) Call(t *testing.T, endpoint, args string) (int, string) {
	t.Helper()
	request, _ := http.NewRequest(http.MethodPost, strings.TrimSuffix(h.Info.BaseURL, "/")+"/api/"+endpoint, strings.NewReader(Envelope(endpoint, args)))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Cookie", h.Cookie)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(data)
}

// Value wraps a unary success value as the full response envelope.
func Value(value string) string {
	return `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":true,"value":` + value + `}}`
}

// Mux is one authenticated /api/remote.mux connection.
type Mux struct {
	t    *testing.T
	ctx  context.Context
	conn *websocket.Conn
}

// Dial opens the stream mux.
func (h *Host) Dial(t *testing.T) *Mux {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws := "ws" + strings.TrimPrefix(strings.TrimSuffix(h.Info.BaseURL, "/"), "http") + gateway.RemoteStreamMuxPath
	conn, _, err := websocket.Dial(ctx, ws, &websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {h.Cookie}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.CloseNow() })
	return &Mux{t: t, ctx: ctx, conn: conn}
}

// Send writes one text frame.
func (m *Mux) Send(text string) {
	m.t.Helper()
	if err := m.conn.Write(m.ctx, websocket.MessageText, []byte(text)); err != nil {
		m.t.Fatal(err)
	}
}

// Open sends an open frame for endpoint with args.
func (m *Mux) Open(streamID, endpoint, args string) {
	m.Send(`{"type":"open","streamId":"` + streamID + `","endpoint":"` + endpoint + `","payload":{"args":` + args + `}}`)
}

// Read reads one text frame.
func (m *Mux) Read() string {
	m.t.Helper()
	kind, data, err := m.conn.Read(m.ctx)
	if err != nil || kind != websocket.MessageText {
		m.t.Fatalf("read: %v", err)
	}
	return string(data)
}
