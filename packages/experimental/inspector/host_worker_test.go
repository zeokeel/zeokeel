// End-to-end behaviour of the Host controller, the in-process Worker, the
// bounce-less source transport, and the real CDP endpoint: a live kernel tree is
// published, queried through the `inspector` service, discovered over HTTP, and
// inspected over a real WebSocket.

package inspector

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/coder/websocket"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

type testPlugin struct{ name string }

func (p *testPlugin) Name() string { return p.name }

// Activate is the inert body of the fixture rows the snapshot walks.
func (p *testPlugin) Activate(cordis.Context, cordis.Value) error { return nil }

func startTestInspector(t *testing.T) (*cordis.Context, *InspectorHandle) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, name := range []string{"alpha", "beta"} {
		if fiber, err := root.Plugin(&testPlugin{name: name}, nil); err != nil || fiber.State() != cordis.Active {
			t.Fatalf("%s: %v", name, err)
		}
	}
	disabled := false
	handle, err := StartInspector(&InspectorOptions{
		Port:         intPointer(0),
		CaptureFetch: &disabled,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = handle.Close() })
	return &root, handle
}

func waitForTree(t *testing.T, reader CordisRuntimeTreeReader, deadline time.Duration) CordisRuntimeTree {
	t.Helper()
	expiry := time.Now().Add(deadline)
	var lastErr error
	for time.Now().Before(expiry) {
		tree, err := reader.GetTree()
		if err == nil && tree.Host != nil && tree.Host.Revision >= 1 {
			return tree
		}
		lastErr = err
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("Cordis tree never arrived: %v", lastErr)
	return CordisRuntimeTree{}
}

func TestInspectorPublishesAndServesTheCordisTree(t *testing.T) {
	root, handle := startTestInspector(t)
	PublishCordisTree(*root, handle.Source, CordisTreeLimits{
		MaxNodes: 2_048,
		MaxBytes: MaxStatePayloadBytes(DefaultMaxSourceFrameBytes),
	})
	service := NewService(handle.Source.Connection())
	tree := waitForTree(t, service.Cordis(), 5*time.Second)
	if tree.Host == nil || tree.Host.Source.Kind != "host" || tree.Host.Source.Label != "Host" {
		t.Fatalf("host realm = %+v", tree.Host)
	}
	if tree.Host.Connection.State != "connected" || tree.Host.Truncated {
		t.Fatalf("host connection = %+v", tree.Host.Connection)
	}
	// The root Context owns the two plugin Fibers, each wrapping its Context.
	if len(tree.Host.Root.Children) < 2 {
		t.Fatalf("root children = %+v", tree.Host.Root.Children)
	}
	fiber := tree.Host.Root.Children[0]
	if fiber.Kind != "fiber" || fiber.Fiber.UID < 1 || fiber.Fiber.Context.Children == nil {
		t.Fatalf("first child = %+v", fiber)
	}
	if len(tree.Clients) != 0 {
		t.Fatalf("clients = %+v", tree.Clients)
	}
}

func TestEndpointAnswersDiscoveryAndCdpMethods(t *testing.T) {
	_, handle := startTestInspector(t)
	client := &http.Client{Timeout: 5 * time.Second}

	listResponse, err := client.Get(handle.Endpoint.HTTPURL + "json/list")
	if err != nil {
		t.Fatal(err)
	}
	defer listResponse.Body.Close()
	listBody, _ := io.ReadAll(listResponse.Body)
	if listResponse.StatusCode != 200 || !strings.Contains(string(listBody), `"type":"page"`) ||
		!strings.Contains(string(listBody), `"url":"dsh://host"`) {
		t.Fatalf("json/list = %d %s", listResponse.StatusCode, listBody)
	}
	versionResponse, err := client.Get(handle.Endpoint.HTTPURL + "json/version")
	if err != nil {
		t.Fatal(err)
	}
	defer versionResponse.Body.Close()
	versionBody, _ := io.ReadAll(versionResponse.Body)
	if !strings.Contains(string(versionBody), `"Browser":"dsh-experimental-inspector/0"`) ||
		!strings.Contains(string(versionBody), `"Protocol-Version":"1.3"`) {
		t.Fatalf("json/version = %s", versionBody)
	}
	missing, err := client.Get(handle.Endpoint.HTTPURL + "nope")
	if err != nil {
		t.Fatal(err)
	}
	defer missing.Body.Close()
	if missing.StatusCode != 404 {
		t.Fatalf("missing route = %d", missing.StatusCode)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	connection, _, err := websocket.Dial(ctx, handle.Endpoint.WebSocketDebuggerURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.CloseNow()

	send := func(id int, method string, params map[string]any) map[string]any {
		t.Helper()
		payload := map[string]any{"id": id, "method": method}
		if params != nil {
			payload["params"] = params
		}
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		if err := connection.Write(ctx, websocket.MessageText, data); err != nil {
			t.Fatal(err)
		}
		_, reply, err := connection.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		value, err := sessionformat.ParseJSON(reply)
		if err != nil {
			t.Fatal(err)
		}
		object, _ := plainObject(value)
		converted := map[string]any{}
		for _, key := range object.Keys() {
			item, _ := object.Get(key)
			converted[key] = item
		}
		return converted
	}

	if reply := send(1, "Page.enable", nil); reply["result"] == nil {
		t.Fatalf("Page.enable = %v", reply)
	}
	if reply := send(2, "DSHInspector.getSources", nil); reply["result"] == nil {
		t.Fatalf("DSHInspector.getSources = %v", reply)
	} else if sources, ok := reply["result"].(*sessionformat.Object); !ok || len(mustList(sources.At("sources"))) != 1 {
		t.Fatalf("sources = %v", reply["result"])
	}
	if reply := send(3, "Runtime.enable", nil); reply["error"] != nil {
		// Runtime.enable succeeds because the only active realm is the Host,
		// whose Runtime capability is unsupported and therefore skipped.
		t.Fatalf("Runtime.enable = %v", reply)
	}
	if reply := send(5, "Runtime.evaluate", map[string]any{"expression": "1+1"}); reply["error"] == nil {
		// The Host realm has no V8 in the Go build: routing a command to it
		// must answer with an explicit error instead of hanging the frontend.
		t.Fatalf("Runtime.evaluate must fail with a domain error: %v", reply)
	} else if !strings.Contains(sessionformat.Stringify(reply["error"]), "Runtime domain is not available in this build") {
		t.Fatalf("Runtime error = %v", reply["error"])
	}
	if reply := send(4, "Nope.method", nil); reply["error"] == nil ||
		!strings.Contains(sessionformat.Stringify(reply["error"]), "Method not found: Nope.method") {
		t.Fatalf("unknown method = %v", reply)
	}
}

func mustList(value sessionformat.Value) []sessionformat.Value {
	items, _ := value.([]any)
	return items
}

func TestEndpointReportsTheBoundPortInTheBootstrap(t *testing.T) {
	_, handle := startTestInspector(t)
	if !strings.HasPrefix(handle.Endpoint.WebSocketDebuggerURL, "ws://127.0.0.1:") {
		t.Fatalf("debugger URL = %s", handle.Endpoint.WebSocketDebuggerURL)
	}
	if !strings.HasSuffix(handle.Endpoint.Client.Endpoint, "/ingest") {
		t.Fatalf("client endpoint = %s", handle.Endpoint.Client.Endpoint)
	}
	if !strings.HasPrefix(handle.Endpoint.Client.Protocol, "dsh-inspector-v0-") {
		t.Fatalf("client protocol = %s", handle.Endpoint.Client.Protocol)
	}
	if _, err := ParseClientBootstrap(handle.Endpoint.Client.Object()); err != nil {
		t.Fatal(err)
	}
}
