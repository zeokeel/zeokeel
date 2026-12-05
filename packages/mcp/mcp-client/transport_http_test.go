// Go-only Streamable HTTP e2e: an httptest server speaking the MCP transport
// (JSON and SSE answers, session ids, session rejection) driven through the
// real client and, once, through the plugin.

package mcpclient

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// httpFake is a minimal Streamable HTTP MCP server.
type httpFake struct {
	mu          sync.Mutex
	requests    []string
	session     string
	sse         bool
	rejectAfter int
	count       int
}

func (f *httpFake) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		case http.MethodDelete:
			w.WriteHeader(http.StatusOK)
			return
		}
		var message struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.requests = append(f.requests, message.Method)
		f.count++
		count := f.count
		session := f.session
		sse := f.sse
		rejectAfter := f.rejectAfter
		f.mu.Unlock()
		if rejectAfter > 0 && count > rejectAfter {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"session not found"}`))
			return
		}
		if message.Method == "initialize" {
			w.Header().Set("mcp-session-id", session)
		}
		if len(message.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any
		switch message.Method {
		case "initialize":
			result = map[string]any{
				"protocolVersion": LatestProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "http-fake", "version": "1.0.0"},
			}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{
				"name": "echo", "description": "Echo.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			}}}
		case "tools/call":
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "http echo"}}}
		default:
			result = map[string]any{}
		}
		body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(message.ID), "result": result})
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if sse {
			w.Header().Set("content-type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(": keep-alive\n\ndata: " + string(body) + "\n\n"))
			return
		}
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	})
}

// TestHTTPTransportJSON asserts one request/answer exchange over JSON bodies.
func TestHTTPTransportJSON(t *testing.T) {
	fake := &httpFake{session: "sess-1"}
	server := httptest.NewServer(fake.handler())
	defer server.Close()
	client := NewClient(ClientName, ClientVersion)
	transport := newHTTPTransport(server.URL, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := client.Connect(ctx, transport); err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = client.Close() }()
	if got := transport.SessionID(); got != "sess-1" {
		t.Fatalf("session = %q", got)
	}
	tools, err := client.ListTools(ctx)
	if err != nil || len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("tools = %+v err=%v", tools, err)
	}
	raw, err := client.CallTool(ctx, CallToolParams{Name: "echo", Arguments: json.RawMessage(`{}`)})
	if err != nil || !strings.Contains(string(raw), "http echo") {
		t.Fatalf("call = %s err=%v", raw, err)
	}
}

// TestHTTPTransportSSE asserts an event-stream answer is parsed.
func TestHTTPTransportSSE(t *testing.T) {
	fake := &httpFake{session: "sess-sse", sse: true}
	server := httptest.NewServer(fake.handler())
	defer server.Close()
	client := NewClient(ClientName, ClientVersion)
	transport := newHTTPTransport(server.URL, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := client.Connect(ctx, transport); err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = client.Close() }()
	tools, err := client.ListTools(ctx)
	if err != nil || len(tools) != 1 {
		t.Fatalf("tools = %+v err=%v", tools, err)
	}
}

// TestHTTPTransportSessionRejected asserts a 404 answer is classified as a
// session rejection.
func TestHTTPTransportSessionRejected(t *testing.T) {
	fake := &httpFake{session: "sess-2", rejectAfter: 2}
	server := httptest.NewServer(fake.handler())
	defer server.Close()
	client := NewClient(ClientName, ClientVersion)
	transport := newHTTPTransport(server.URL, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := client.Connect(ctx, transport); err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = client.Close() }()
	_, err := client.ListTools(ctx)
	if err == nil {
		t.Fatal("expected a failure")
	}
	var failure *HTTPError
	if !asHTTPError(err, &failure) || failure.Status != http.StatusNotFound {
		t.Fatalf("error = %v", err)
	}
	if !SessionRejected(err) {
		t.Fatalf("not classified as session rejection: %v", err)
	}
}

// asHTTPError unwraps the request failure into its HTTP classification.
func asHTTPError(err error, target **HTTPError) bool {
	for err != nil {
		if failure, ok := err.(*HTTPError); ok {
			*target = failure
			return true
		}
		unwrapped, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = unwrapped.Unwrap()
	}
	return false
}

// TestHTTPPluginMount asserts the plugin registers a Streamable HTTP server's
// tools and reads its instructions.
func TestHTTPPluginMount(t *testing.T) {
	fake := &httpFake{session: "sess-mount"}
	server := httptest.NewServer(fake.handler())
	defer server.Close()
	composition := boot(t)
	mount(t, composition.root, Plugin{}, map[string]any{
		"transport": "streamable-http", "serverName": "remote", "url": server.URL,
	})
	waitUntil(t, 15*time.Second, func() bool {
		for _, name := range composition.toolNames() {
			if name == "mcp__remote__echo" {
				return true
			}
		}
		return false
	}, "the remote tool registration")
	text, failed := composition.callTool("mcp__remote__echo", map[string]any{})
	if failed || !strings.Contains(text, "http echo") {
		t.Fatalf("call = %q failed=%v", text, failed)
	}
}

// streamFetch scripts the Streamable HTTP exchange at the transport's fetch
// seam so the server-to-client stream's resumption is deterministic.
type streamFetch struct {
	mu       sync.Mutex
	requests []*httpRequest
	// streams are the server-to-client GET answers, in reconnection order.
	streams []func() *httpResponse
	// streamed counts the GET answers consumed.
	streamed int
}

func (f *streamFetch) fetch(_ context.Context, request *httpRequest) (*httpResponse, error) {
	f.mu.Lock()
	f.requests = append(f.requests, request)
	f.mu.Unlock()
	switch request.Method {
	case http.MethodPost:
		var message struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(request.Body, &message)
		header := http.Header{}
		header.Set("mcp-session-id", "session-1")
		if message.Method == "notifications/initialized" {
			return &httpResponse{Status: http.StatusAccepted, Header: header, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		header.Set("content-type", "application/json")
		return &httpResponse{Status: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader(
			`{"jsonrpc":"2.0","id":` + string(message.ID) + `,"result":{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"stream","version":"1"}}}`))}, nil
	case http.MethodGet:
		f.mu.Lock()
		index := f.streamed
		f.streamed++
		f.mu.Unlock()
		if index >= len(f.streams) {
			header := http.Header{}
			return &httpResponse{Status: http.StatusMethodNotAllowed, Header: header, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		return f.streams[index](), nil
	}
	header := http.Header{}
	return &httpResponse{Status: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader(""))}, nil
}

func (f *streamFetch) gets() []*httpRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*httpRequest
	for _, request := range f.requests {
		if request.Method == http.MethodGet {
			out = append(out, request)
		}
	}
	return out
}

// TestHTTPEventStreamResumesWithTheLastEventID drives a broken
// server-to-client stream through one resumption: the reconnection carries the
// last event's id, the replayed events reach the dispatcher, and a refused
// stream stops the loop instead of retrying.
func TestHTTPEventStreamResumesWithTheLastEventID(t *testing.T) {
	previous := eventStreamTick
	eventStreamTick = time.Microsecond
	t.Cleanup(func() { eventStreamTick = previous })

	eventStream := func(body string) func() *httpResponse {
		return func() *httpResponse {
			header := http.Header{}
			header.Set("content-type", "text/event-stream")
			return &httpResponse{Status: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader(body))}
		}
	}
	fetch := &streamFetch{streams: []func() *httpResponse{
		// The first stream primes one id and breaks.
		eventStream(": keep-alive\n\nid: evt-1\n\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/tools/list_changed\"}\n\n"),
		// The resumed stream replays a second event and breaks again.
		eventStream("id: evt-2\n\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/tools/list_changed\"}\n\n"),
		// The third stream is refused, which ends the loop.
	}}
	transport := newHTTPTransport("http://127.0.0.1:1/mcp", nil, fetch.fetch)
	var received []string
	var mu sync.Mutex
	transport.OnMessage(func(frame []byte) {
		mu.Lock()
		received = append(received, string(frame))
		mu.Unlock()
	})
	if err := transport.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	initialized := []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if err := transport.Send(context.Background(), initialized); err != nil {
		t.Fatalf("Send initialized: %v", err)
	}
	waitUntil(t, 5*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(received) == 2
	}, "both replayed events")
	// The refused stream is the next request, and its refusal is what ends the
	// loop; wait for it to be issued instead of racing Close against it.
	waitUntil(t, 5*time.Second, func() bool { return len(fetch.gets()) >= 3 }, "the refused stream to be attempted")
	_ = transport.Close()

	gets := fetch.gets()
	if len(gets) < 3 {
		t.Fatalf("server-to-client GETs = %d, want at least 3", len(gets))
	}
	if got := gets[0].Headers.Get("last-event-id"); got != "" {
		t.Fatalf("initial stream carried last-event-id %q", got)
	}
	if got := gets[1].Headers.Get("last-event-id"); got != "evt-1" {
		t.Fatalf("first resumption carried last-event-id %q, want evt-1", got)
	}
	if got := gets[2].Headers.Get("last-event-id"); got != "evt-2" {
		t.Fatalf("second resumption carried last-event-id %q, want evt-2", got)
	}
	if gets[1].Headers.Get("mcp-session-id") != "session-1" {
		t.Fatalf("resumption session header = %q", gets[1].Headers.Get("mcp-session-id"))
	}
	mu.Lock()
	defer mu.Unlock()
	for _, frame := range received {
		if !strings.Contains(frame, "notifications/tools/list_changed") {
			t.Fatalf("dispatched frame = %q", frame)
		}
	}
}
