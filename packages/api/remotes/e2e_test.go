// End-to-end composition test (Go-only): webserver + credentials-local +
// client-connection + authentication-token + api-gateway + api-remotes on one
// kernel root, logged in with the launch token cookie and driven over real
// HTTP and the real /api/remote.mux WebSocket (coder/websocket).

package remotes

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	credentialslocal "github.com/zeokeel/zeokeel/packages/credentials/credentials-local"
	authenticationtoken "github.com/zeokeel/zeokeel/packages/host/authentication-token"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

type e2eEchoArgs struct {
	Text string `remote:"text"`
}

type e2eCountArgs struct {
	N int `remote:"n"`
}

type e2eNoArgs struct{}

type e2eRemotes struct{ cancelled atomic.Int32 }

func (*e2eRemotes) Name() string { return "e2e-remotes" }
func (r *e2eRemotes) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := gateway.Register(ctx,
		gateway.Unary("e2e", "echo", func(inv *gateway.Invocation, args e2eEchoArgs) (map[string]any, error) {
			return map[string]any{"text": args.Text, "principal": inv.Peer.Principal().Kind}, nil
		}),
		gateway.Stream("e2e", "count", func(_ *gateway.Invocation, args e2eCountArgs, yield func(int) error) error {
			for i := 1; i <= args.N; i++ {
				if err := yield(i); err != nil {
					return err
				}
			}
			return nil
		}),
		gateway.Stream("e2e", "forever", func(inv *gateway.Invocation, _ e2eNoArgs, yield func(string) error) error {
			defer r.cancelled.Add(1)
			for {
				if err := yield("tick"); err != nil {
					return err
				}
				select {
				case <-inv.Signal.Done():
					return context.Cause(inv.Signal)
				case <-time.After(5 * time.Millisecond):
				}
			}
		}),
	)
	return err
}

type e2eAgent struct {
	id  string
	ctx cordis.Context
}

func (a *e2eAgent) ID() string          { return a.id }
func (a *e2eAgent) Ctx() cordis.Context { return a.ctx }

type e2eComposition struct {
	root    cordis.Context
	home    string
	info    webserver.LaunchInfo
	remotes *e2eRemotes
	cookie  string
}

func composeE2E(t *testing.T) *e2eComposition {
	t.Helper()
	home := t.TempDir()
	previous := userHomeDir
	userHomeDir = func() (string, error) { return home, nil }
	t.Cleanup(func() { userHomeDir = previous })
	c := &e2eComposition{root: cordis.Root(), home: home, remotes: &e2eRemotes{}}
	t.Cleanup(func() { _ = c.root.DisposeAll() })
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0}},
		{credentialslocal.Plugin{}, map[string]any{"path": filepath.Join(home, ".credentials.yaml"), "watch": false}},
		{connection.Plugin{}, nil},
		{authenticationtoken.Plugin{}, nil},
		{gateway.Plugin{}, nil},
		{Plugin{}, nil},
		{c.remotes, nil},
	} {
		fiber, err := c.root.Plugin(step.plugin, step.config)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatalf("%s: %v", step.plugin.Name(), err)
		}
	}
	info, err := webserver.Launch(c.root)
	if err != nil {
		t.Fatal(err)
	}
	c.info = info
	// Log in with the launch token: 303 to ./ with the session cookie.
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
	c.cookie = strings.SplitN(setCookie, ";", 2)[0]
	return c
}

func (c *e2eComposition) post(t *testing.T, path, body string, header http.Header) (int, http.Header, string) {
	t.Helper()
	request, _ := http.NewRequest(http.MethodPost, strings.TrimSuffix(c.info.BaseURL, "/")+path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Cookie", c.cookie)
	for name, values := range header {
		if name == "Host" {
			request.Host = values[0]
			continue
		}
		request.Header[name] = values
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(response.Body)
	return response.StatusCode, response.Header, string(data)
}

func envelope(endpoint, args string) string {
	return `{"type":"client-request","rpcId":"rpc-e2e","method":"` + endpoint + `","payload":{"args":` + args + `}}`
}

func TestE2ELoginUnaryAndMux(t *testing.T) {
	c := composeE2E(t)

	// The browser-session secret was persisted to .credentials.yaml.
	document, err := os.ReadFile(filepath.Join(c.home, ".credentials.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?s)^version: 1\n.*client-connection/browser-session:\n\s+kind: grant\n\s+payload:\n\s+version: 1\n\s+secret: [A-Za-z0-9_-]{43}\n`).Match(document) {
		t.Fatalf("credentials document:\n%s", document)
	}

	// (a) A unary method over POST: exact envelope bytes.
	status, header, body := c.post(t, "/api/e2e/echo", envelope("e2e/echo", `{"text":"héllo <&>"}`), nil)
	want := `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":true,"value":{"principal":"owner","text":"héllo <&>"}}}`
	if status != 200 || header.Get("Content-Type") != "application/json" || body != want {
		t.Fatalf("unary: %d %q %s", status, header.Get("Content-Type"), body)
	}
	// The Host/Origin/Sec-Fetch-Site fence and authentication are real.
	for _, fenced := range []http.Header{
		{"Host": {"evil.example"}},
		{"Origin": {"http://evil.example"}},
		{"Sec-Fetch-Site": {"cross-site"}},
	} {
		if status, _, body := c.post(t, "/api/e2e/echo", envelope("e2e/echo", `{"text":"x"}`), fenced); status != 403 || body != "forbidden" {
			t.Fatalf("%v: %d %q", fenced, status, body)
		}
	}
	saved := c.cookie
	c.cookie = "dsh-auth-x=forged"
	if status, _, body := c.post(t, "/api/e2e/echo", envelope("e2e/echo", `{"text":"x"}`), nil); status != 401 || body != "unauthorized" {
		t.Fatalf("forged cookie: %d %q", status, body)
	}
	c.cookie = saved

	// (b) An unknown method: no Remote method claims it, so Connection answers
	// its 404 (the DSH Client folds it into gateway/internal), and the mux
	// reports gateway/invocation-unavailable below.
	status, header, body = c.post(t, "/api/e2e/missing", envelope("e2e/missing", `{}`), nil)
	if status != 404 || body != "not found" || header.Get("Content-Type") != "text/plain;charset=UTF-8" {
		t.Fatalf("unknown unary: %d %q %q", status, header.Get("Content-Type"), body)
	}

	// (c) The Remote stream mux.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws := "ws" + strings.TrimPrefix(strings.TrimSuffix(c.info.BaseURL, "/"), "http") + gateway.RemoteStreamMuxPath
	if _, response, err := websocket.Dial(ctx, ws, nil); err == nil || response == nil || response.StatusCode != 401 {
		t.Fatalf("unauthenticated mux: %v", err)
	}
	conn, _, err := websocket.Dial(ctx, ws, &websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {c.cookie}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	send := func(text string) {
		t.Helper()
		if err := conn.Write(ctx, websocket.MessageText, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	read := func() string {
		t.Helper()
		kind, data, err := conn.Read(ctx)
		if err != nil || kind != websocket.MessageText {
			t.Fatalf("read: %v", err)
		}
		return string(data)
	}

	send(`{"type":"open","streamId":"events","endpoint":"$events","payload":{"args":{}}}`)
	ready := read()
	match := regexp.MustCompile(`^\{"type":"item","streamId":"events","value":\{"type":"ready","clientId":"([0-9a-f-]{36})","host":\{"home":(".*")\}\}\}$`).FindStringSubmatch(ready)
	if match == nil {
		t.Fatalf("ready: %s", ready)
	}
	clientID := match[1]
	var home string
	if json.Unmarshal([]byte(match[2]), &home) != nil || home != c.home {
		t.Fatalf("ready home %s", match[2])
	}

	c.root.Emit("commands/change")
	if got := read(); got != `{"type":"item","streamId":"events","value":{"type":"emit","event":"commands/change","args":[]}}` {
		t.Fatalf("emit: %s", got)
	}
	c.root.Emit("api-session/status", "session-1", true)
	if got := read(); got != `{"type":"item","streamId":"events","value":{"type":"emit","event":"api-session/status","args":["session-1",true]}}` {
		t.Fatalf("emit: %s", got)
	}

	// A scoped waterfall answered through `$events/result`. The dispatch carries
	// its scope carrier first, exactly as the scoped-waterfall emit does.
	agent := &e2eAgent{id: "agent-1", ctx: c.root}
	answered := make(chan cordis.Value, 1)
	go func() {
		carrier := scope.ScopeTarget(agent, agent)
		answered <- c.root.WaterfallAsync(context.Background(), "approval/request", []cordis.Value{carrier, map[string]any{"agent": agent, "tool": "shell"}}, func(context.Context, []cordis.Value) cordis.Value {
			return "host fallback"
		})
	}()
	waterfall := read()
	match = regexp.MustCompile(`^\{"type":"item","streamId":"events","value":\{"type":"waterfall","event":"approval/request","eventId":"([0-9a-f-]{36})","agentId":"agent-1","request":\{"tool":"shell"\}\}\}$`).FindStringSubmatch(waterfall)
	if match == nil {
		t.Fatalf("waterfall: %s", waterfall)
	}
	result := `{"clientId":"` + clientID + `","eventId":"` + match[1] + `","outcome":{"kind":"result","value":{"approved":true}}}`
	status, _, body = c.post(t, "/api/$events/result", envelope("$events/result", result), nil)
	if status != 200 || body != `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":true}}` {
		t.Fatalf("$events/result: %d %s", status, body)
	}
	select {
	case value := <-answered:
		if raw, _ := value.(json.RawMessage); string(raw) != `{"approved":true}` {
			t.Fatalf("waterfall value %v", value)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the waterfall was not answered")
	}

	// A test stream method: items, then end.
	send(`{"type":"open","streamId":"count","endpoint":"e2e/count","payload":{"args":{"n":2}}}`)
	for _, want := range []string{
		`{"type":"item","streamId":"count","value":1}`,
		`{"type":"item","streamId":"count","value":2}`,
		`{"type":"end","streamId":"count"}`,
	} {
		if got := read(); got != want {
			t.Fatalf("count: got %s want %s", got, want)
		}
	}
	// The unknown method over the mux: DSH's invocation-unavailable failure.
	send(`{"type":"open","streamId":"missing","endpoint":"e2e/missing","payload":{"args":{}}}`)
	if got := read(); got != `{"type":"error","streamId":"missing","error":{"code":"gateway/invocation-unavailable","message":"typert gateway: e2e/missing: no active Remote method exports this endpoint","details":{"endpoint":"e2e/missing"}}}` {
		t.Fatalf("missing: %s", got)
	}
	// Cancel a running stream: the method observes it and returns; no
	// terminal frame follows.
	send(`{"type":"open","streamId":"forever","endpoint":"e2e/forever","payload":{"args":{}}}`)
	if got := read(); got != `{"type":"item","streamId":"forever","value":"tick"}` {
		t.Fatalf("forever: %s", got)
	}
	send(`{"type":"cancel","streamId":"forever"}`)
	deadline := time.Now().Add(5 * time.Second)
	for c.remotes.cancelled.Load() != 1 {
		if time.Now().After(deadline) {
			t.Fatal("the cancelled stream method did not return")
		}
		time.Sleep(5 * time.Millisecond)
	}
	send(`{"type":"open","streamId":"after","endpoint":"e2e/count","payload":{"args":{"n":1}}}`)
	for {
		got := read()
		if strings.Contains(got, `"streamId":"forever"`) {
			if !strings.HasPrefix(got, `{"type":"item"`) {
				t.Fatalf("cancelled stream sent %s", got)
			}
			continue
		}
		if got != `{"type":"item","streamId":"after","value":1}` {
			t.Fatalf("after: %s", got)
		}
		break
	}
	if got := read(); got != `{"type":"end","streamId":"after"}` {
		t.Fatalf("after: %s", got)
	}
}
