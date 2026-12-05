// End-to-end test (Go-only): webserver + credentials-local +
// client-connection + authentication-token + api-gateway on one kernel root,
// logged in with the launch token cookie, following `pluginEvents/follow`
// over the real /api/remote.mux WebSocket.

package hmr

import (
	"context"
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
)

func TestE2EFollowOverTheRemoteMux(t *testing.T) {
	home := t.TempDir()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	source := newFakeSource()
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0}},
		{credentialslocal.Plugin{}, map[string]any{"path": filepath.Join(home, ".credentials.yaml"), "watch": false}},
		{connection.Plugin{}, nil},
		{authenticationtoken.Plugin{}, nil},
		{gateway.Plugin{}, nil},
		{&pluginEventsPlugin{source: source}, nil},
	} {
		fiber, err := root.Plugin(step.plugin, step.config)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatalf("%s: %v", step.plugin.Name(), err)
		}
	}
	info, err := webserver.Launch(root)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Get(info.LoginURL)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	cookie := strings.SplitN(response.Header.Get("Set-Cookie"), ";", 2)[0]

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws := "ws" + strings.TrimPrefix(strings.TrimSuffix(info.BaseURL, "/"), "http") + gateway.RemoteStreamMuxPath
	conn, _, err := websocket.Dial(ctx, ws, &websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {cookie}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	read := func() string {
		t.Helper()
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"open","streamId":"pe","endpoint":"pluginEvents/follow","payload":{"args":{}}}`)); err != nil {
		t.Fatal(err)
	}
	if got, want := read(), `{"type":"item","streamId":"pe","value":{"type":"baseline","graph":{"rev":"g1","entries":[{"id":"a","url":"a.js","rev":"g1","config":{"value":"configured"}}],"batches":[]}}}`; got != want {
		t.Fatalf("baseline\n got %s\nwant %s", got, want)
	}
	// The baseline is read after the listeners attached, so this increment reaches the stream.
	source.rebuilt("a", "r2")
	if got, want := read(), `{"type":"item","streamId":"pe","value":{"type":"rebuilt","id":"a","rev":"r2"}}`; got != want {
		t.Fatalf("rebuilt\n got %s\nwant %s", got, want)
	}
	source.setGraph(graph("g2"))
	if got, want := read(), `{"type":"item","streamId":"pe","value":{"type":"graph","graph":{"rev":"g2","entries":[{"id":"a","url":"a.js","rev":"g2","config":{"value":"configured"}}],"batches":[]}}}`; got != want {
		t.Fatalf("graph\n got %s\nwant %s", got, want)
	}
}
