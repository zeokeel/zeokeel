// End-to-end test (Go-only): the `productAnalytics` Remote methods through
// the real Gateway over HTTP and the /api/remote.mux WebSocket.

package productanalytics

import (
	"context"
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
)

func TestE2ERemoteMethods(t *testing.T) {
	home := t.TempDir()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	telemetry := &fakeTelemetry{}
	collector := &fakeCollector{value: fixtureEnvironment}
	if _, err := root.Provide(accountKey, DeviceIdentityProvider(&fakeAccount{base: func() (map[string]any, error) { return nil, nil }})); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Provide(telemetryKey, ProductTelemetryEmitter(telemetry)); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0}},
		{credentialslocal.Plugin{}, map[string]any{"path": filepath.Join(home, ".credentials.yaml"), "watch": false}},
		{connection.Plugin{}, nil},
		{authenticationtoken.Plugin{}, nil},
		{gateway.Plugin{}, nil},
		{&Plugin{collect: collector.collect}, map[string]any{"enabled": true}},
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
	base := strings.TrimSuffix(info.BaseURL, "/")
	post := func(endpoint, args string) string {
		t.Helper()
		body := `{"type":"client-request","rpcId":"r","method":"` + endpoint + `","payload":{"args":` + args + `}}`
		request, _ := http.NewRequest(http.MethodPost, base+"/api/"+endpoint, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Cookie", cookie)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, _ := io.ReadAll(response.Body)
		return string(data)
	}

	if got := post("productAnalytics/enabled", `{}`); got != `{"type":"server-response","rpcId":"r","result":{"ok":true,"value":true}}` {
		t.Fatalf("enabled: %s", got)
	}
	if got := post("productAnalytics/report", `{"event":{"eventName":"auth_page_click","attributes":{"button_name":"sign_in"},"timestamp":5}}`); got != `{"type":"server-response","rpcId":"r","result":{"ok":true}}` {
		t.Fatalf("report: %s", got)
	}
	records := telemetry.list()
	if len(records) != 1 || records[0]["eventName"] != "auth_page_click" || records[0]["attributes"].(map[string]any)["button_name"] != "sign_in" {
		t.Fatalf("records %v", records)
	}
	if got := post("productAnalytics/report", `{"event":{"eventName":"auth_page_click","attributes":{"button_name":"nope"},"timestamp":5}}`); !strings.Contains(got, `"code":"gateway/input-invalid"`) {
		t.Fatalf("invalid report: %s", got)
	}
	if len(telemetry.list()) != 1 {
		t.Fatal("an invalid event was emitted")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws := "ws" + strings.TrimPrefix(base, "http") + gateway.RemoteStreamMuxPath
	conn, _, err := websocket.Dial(ctx, ws, &websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {cookie}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"open","streamId":"p","endpoint":"productAnalytics/watchPolicy","payload":{"args":{}}}`)); err != nil {
		t.Fatal(err)
	}
	_, data, err := conn.Read(ctx)
	if err != nil || string(data) != `{"type":"item","streamId":"p","value":true}` {
		t.Fatalf("watchPolicy: %s %v", data, err)
	}
}
