// Go-only test support: a raw MCP client over a linked pair of pipes (the
// role @modelcontextprotocol/client's `Client` + `InMemoryTransport` play in
// the DSH specs, and the raw JSON-RPC probe of the CLI e2e).

package cuamcp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// rpcError is a JSON-RPC error a request was answered with.
type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("MCP error %d: %s", e.Code, e.Message) }

type frame struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

type clientReply struct {
	result json.RawMessage
	err    error
}

// testClient talks to a server through its stdio transport.
type testClient struct {
	t      *testing.T
	writer *io.PipeWriter

	mu        sync.Mutex
	writeMu   sync.Mutex
	nextID    int
	pending   map[int]chan clientReply
	lines     []string
	onRequest func(method string, params json.RawMessage) (any, *rpcError)
	closed    chan struct{}
	stopped   bool
}

// linkedPair returns a client and the server-side transport connected to it.
func linkedPair(t *testing.T) (*testClient, *StdioServerTransport) {
	t.Helper()
	serverIn, clientOut := io.Pipe()
	clientIn, serverOut := io.Pipe()
	client := newTestClient(t, clientOut, clientIn)
	t.Cleanup(func() { _ = serverOut.Close() })
	return client, NewStdioServerTransport(serverIn, serverOut)
}

// newTestClient starts a client writing requests to out and reading the
// server's messages from in.
func newTestClient(t *testing.T, out *io.PipeWriter, in io.Reader) *testClient {
	client := &testClient{t: t, writer: out, pending: map[int]chan clientReply{}, closed: make(chan struct{})}
	go client.read(in)
	t.Cleanup(func() { _ = out.Close() })
	return client
}

func (c *testClient) read(in io.Reader) {
	defer close(c.closed)
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 1<<20), 1<<26)
	for scanner.Scan() {
		line := scanner.Text()
		c.mu.Lock()
		c.lines = append(c.lines, line)
		c.mu.Unlock()
		var message frame
		if err := json.Unmarshal([]byte(line), &message); err != nil {
			c.fail(fmt.Errorf("server wrote a non-protocol line: %s", line))
			return
		}
		switch {
		case message.Method != "" && message.ID != nil:
			go c.answer(message)
		case message.Method != "":
			// A notification from the server.
		default:
			var id int
			if err := json.Unmarshal(message.ID, &id); err != nil {
				c.fail(fmt.Errorf("server replied with a foreign id: %s", line))
				return
			}
			c.mu.Lock()
			reply := c.pending[id]
			delete(c.pending, id)
			c.mu.Unlock()
			if reply == nil {
				continue
			}
			if message.Error != nil {
				reply <- clientReply{err: message.Error}
			} else {
				reply <- clientReply{result: message.Result}
			}
		}
	}
	c.fail(errors.New("connection closed"))
}

func (c *testClient) fail(err error) {
	c.mu.Lock()
	pending := c.pending
	c.pending = map[int]chan clientReply{}
	c.stopped = true
	c.mu.Unlock()
	for _, reply := range pending {
		reply <- clientReply{err: err}
	}
}

func (c *testClient) answer(request frame) {
	c.mu.Lock()
	handler := c.onRequest
	c.mu.Unlock()
	if handler == nil {
		c.write(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": rpcError{Code: CodeMethodNotFound, Message: "Method not found"}})
		return
	}
	result, failure := handler(request.Method, request.Params)
	if failure != nil {
		c.write(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": failure})
		return
	}
	c.write(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
}

func (c *testClient) write(message any) {
	encoded, err := json.Marshal(message)
	if err != nil {
		c.t.Errorf("encode: %v", err)
		return
	}
	c.writeRaw(string(encoded))
}

func (c *testClient) writeRaw(line string) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, _ = c.writer.Write([]byte(line + "\n"))
}

// send writes a request and returns its id and reply channel.
func (c *testClient) send(method string, params any) (int, chan clientReply) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	reply := make(chan clientReply, 1)
	if c.stopped {
		reply <- clientReply{err: errors.New("connection closed")}
		c.mu.Unlock()
		return id, reply
	}
	c.pending[id] = reply
	c.mu.Unlock()
	message := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		message["params"] = params
	}
	c.write(message)
	return id, reply
}

func await(t *testing.T, reply chan clientReply) (json.RawMessage, error) {
	t.Helper()
	select {
	case answer := <-reply:
		return answer.result, answer.err
	case <-time.After(20 * time.Second):
		t.Fatal("the server did not reply")
		return nil, nil
	}
}

// request sends one request and waits for its reply.
func (c *testClient) request(method string, params any) (json.RawMessage, error) {
	c.t.Helper()
	_, reply := c.send(method, params)
	return await(c.t, reply)
}

func (c *testClient) notify(method string, params any) {
	message := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		message["params"] = params
	}
	c.write(message)
}

// connect initializes the connection, declaring elicitation when asked.
func (c *testClient) connect(elicitation bool) json.RawMessage {
	c.t.Helper()
	capabilities := map[string]any{}
	if elicitation {
		capabilities["elicitation"] = map[string]any{}
	}
	result, err := c.request("initialize", map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": capabilities, "clientInfo": map[string]any{"name": "server-spec", "version": "1"},
	})
	if err != nil {
		c.t.Fatalf("initialize: %v", err)
	}
	c.notify("notifications/initialized", nil)
	return result
}

// close ends the client's output, so the server reads end of input, and
// rejects the requests still pending, as the SDK client's close does.
func (c *testClient) close() {
	_ = c.writer.Close()
	c.fail(errors.New("connection closed"))
}

// callResult is a decoded `tools/call` result.
type callResult struct {
	Content []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Data     string `json:"data"`
		MimeType string `json:"mimeType"`
	} `json:"content"`
	IsError *bool `json:"isError"`
}

func (r callResult) failed() bool { return r.IsError != nil && *r.IsError }

func (r callResult) texts() []string {
	texts := []string{}
	for _, block := range r.Content {
		if block.Type == "text" {
			texts = append(texts, block.Text)
		}
	}
	return texts
}

func decodeCall(t *testing.T, raw json.RawMessage, err error) callResult {
	t.Helper()
	if err != nil {
		t.Fatalf("tools/call: %v", err)
	}
	var result callResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return result
}

func (c *testClient) callTool(name string, args any) callResult {
	c.t.Helper()
	raw, err := c.request("tools/call", map[string]any{"name": name, "arguments": args})
	return decodeCall(c.t, raw, err)
}

func (c *testClient) listToolNames() []string {
	c.t.Helper()
	raw, err := c.request("tools/list", nil)
	if err != nil {
		c.t.Fatalf("tools/list: %v", err)
	}
	var listed struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &listed); err != nil {
		c.t.Fatal(err)
	}
	names := []string{}
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func joined(values []string) string { return strings.Join(values, "") }

// waitFor polls condition until it holds.
func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}
