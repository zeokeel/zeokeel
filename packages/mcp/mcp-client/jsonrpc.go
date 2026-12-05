// Go replacement for @modelcontextprotocol/client's JSON-RPC layer: message
// framing, request correlation, cancellation, deadline mapping, and the MCP
// `initialize` handshake with protocol-version negotiation.
//
// Transport bytes are the same as the SDK's: newline-delimited JSON objects on
// stdio, one JSON object per SSE event (or one bare object body) over
// Streamable HTTP.

package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

// SupportedProtocolVersions are the MCP revisions this client speaks, newest
// first; the first is offered by `initialize`.
var SupportedProtocolVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05", "2024-10-07"}

// LatestProtocolVersion is the revision the client offers.
var LatestProtocolVersion = SupportedProtocolVersions[0]

// ClientName and ClientVersion are the `initialize` clientInfo.
const (
	ClientName    = "dsh-mcp-client"
	ClientVersion = "0.0.1"
)

// ProbeClientName is the probe's `initialize` clientInfo.
const (
	ProbeClientName    = "dsh-mcp-probe"
	ProbeClientVersion = "0.0.1"
)

// rpcMessage is one JSON-RPC 2.0 message.
type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// rpcError is a JSON-RPC error object.
type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// JSON-RPC error codes the client produces itself.
const (
	rpcParseError     = -32700
	rpcInvalidRequest = -32600
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
	rpcInternalError  = -32603
)

// ServerCapabilities is the subset of `initialize` capabilities this client
// reads.
type ServerCapabilities struct {
	Tools     *json.RawMessage `json:"tools,omitempty"`
	Resources *json.RawMessage `json:"resources,omitempty"`
	Prompts   *json.RawMessage `json:"prompts,omitempty"`
	Logging   *json.RawMessage `json:"logging,omitempty"`
}

// InitializeResult is the `initialize` result.
type InitializeResult struct {
	ProtocolVersion string             `json:"protocolVersion"`
	Capabilities    ServerCapabilities `json:"capabilities"`
	ServerInfo      McpServerInfo      `json:"serverInfo"`
	Instructions    string             `json:"instructions,omitempty"`
}

// Tool is one `tools/list` entry.
type Tool struct {
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	InputSchema  json.RawMessage `json:"inputSchema"`
	OutputSchema json.RawMessage `json:"outputSchema,omitempty"`
	Title        string          `json:"title,omitempty"`
	Execution    *ToolExecution  `json:"execution,omitempty"`
}

// ToolExecution is the tool's `execution` declaration.
type ToolExecution struct {
	TaskSupport string `json:"taskSupport,omitempty"`
}

// ListToolsResult is one `tools/list` page.
type ListToolsResult struct {
	Tools      []Tool `json:"tools"`
	NextCursor string `json:"nextCursor,omitempty"`
}

// CallToolParams is one `tools/call` request.
type CallToolParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// CallToolResult is one `tools/call` answer.
type CallToolResult struct {
	Content           json.RawMessage `json:"content"`
	StructuredContent json.RawMessage `json:"structuredContent,omitempty"`
	IsError           bool            `json:"isError,omitempty"`
}

// ListResourcesResult is one `resources/list` page.
type ListResourcesResult struct {
	Resources  json.RawMessage `json:"resources"`
	NextCursor string          `json:"nextCursor,omitempty"`
}

// ListResourceTemplatesResult is one `resources/templates/list` page.
type ListResourceTemplatesResult struct {
	ResourceTemplates json.RawMessage `json:"resourceTemplates"`
	NextCursor        string          `json:"nextCursor,omitempty"`
}

// ListPromptsResult is one `prompts/list` page.
type ListPromptsResult struct {
	Prompts    json.RawMessage `json:"prompts"`
	NextCursor string          `json:"nextCursor,omitempty"`
}

// GetPromptResult is one `prompts/get` answer.
type GetPromptResult struct {
	Description string          `json:"description,omitempty"`
	Messages    json.RawMessage `json:"messages"`
}

// Client is one MCP client over one transport: request correlation,
// cancellation, and the initialize handshake.
type Client struct {
	name    string
	version string

	mu           sync.Mutex
	nextID       int64
	pending      map[string]chan rpcMessage
	transport    Transport
	serverInfo   *McpServerInfo
	capabilities ServerCapabilities
	instructions string
	protocol     string
	initialized  bool
	closedErr    error
	starting     bool

	// onCloseObservers observe transport closure.
	onCloseObservers []func()
	// OnError observes transport/protocol failures the transport reports
	// outside a request.
	onError func(error)
	// onNotification observes server-to-client notifications.
	onNotification func(method string, params json.RawMessage)
}

// NewClient builds an unconnected client with the given `initialize`
// clientInfo.
func NewClient(name, version string) *Client {
	return &Client{name: name, version: version, pending: map[string]chan rpcMessage{}}
}

// Transport returns the connected transport, or nil.
func (c *Client) Transport() Transport {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.transport
}

// SetOnClose installs the closure observer.
func (c *Client) SetOnClose(observer func()) {
	c.mu.Lock()
	c.onCloseObservers = []func(){observer}
	c.mu.Unlock()
}

// AddOnClose appends a closure observer (the generation and the supervisor
// both observe one transport's closure).
func (c *Client) AddOnClose(observer func()) {
	c.mu.Lock()
	c.onCloseObservers = append(c.onCloseObservers, observer)
	c.mu.Unlock()
}

// PrependOnClose registers a closure observer that runs before the others, so a
// generation records closure before a supervisor reacts to it.
func (c *Client) PrependOnClose(observer func()) {
	c.mu.Lock()
	c.onCloseObservers = append([]func(){observer}, c.onCloseObservers...)
	c.mu.Unlock()
}

// SetOnError installs the failure observer.
func (c *Client) SetOnError(observer func(error)) { c.onError = observer }

// SetOnNotification installs the notification observer.
func (c *Client) SetOnNotification(observer func(method string, params json.RawMessage)) {
	c.onNotification = observer
}

// ServerInfo is the server-reported identity, or nil before `initialize`.
func (c *Client) ServerInfo() *McpServerInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.serverInfo == nil {
		return nil
	}
	info := *c.serverInfo
	return &info
}

// ServerCapabilities returns the negotiated capabilities.
func (c *Client) ServerCapabilities() ServerCapabilities {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.capabilities
}

// Instructions returns the `initialize` instructions, or "".
func (c *Client) Instructions() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.instructions
}

// ProtocolVersion returns the negotiated revision, or "".
func (c *Client) ProtocolVersion() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.protocol
}

// Connect starts the transport, performs the initialize handshake, and sends
// `notifications/initialized`. Deadline failures arrive as
// RequestTimeoutError; ctx cancellation as the context error.
func (c *Client) Connect(ctx context.Context, transport Transport) error {
	c.mu.Lock()
	if c.transport != nil {
		c.mu.Unlock()
		return errors.New("MCP client is already connected")
	}
	c.transport = transport
	c.starting = true
	c.mu.Unlock()

	transport.OnMessage(c.receive)
	transport.OnClose(func() {
		c.failAll(&ConnectionClosedError{})
		c.mu.Lock()
		observers := append([]func(){}, c.onCloseObservers...)
		c.mu.Unlock()
		for _, observer := range observers {
			observer()
		}
	})
	transport.OnError(func(err error) {
		if observer := c.onError; observer != nil {
			observer(err)
		}
	})
	if err := transport.Start(ctx); err != nil {
		c.mu.Lock()
		c.transport = nil
		c.starting = false
		c.mu.Unlock()
		return err
	}

	params, err := json.Marshal(map[string]any{
		"protocolVersion": LatestProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": c.name, "version": c.version},
	})
	if err != nil {
		return err
	}
	raw, err := c.call(ctx, "initialize", params)
	if err != nil {
		return err
	}
	var result InitializeResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return NewMcpLocalError("MCP initialize returned an invalid result: "+err.Error(), CodeRequestFailed, err)
	}
	if !supportedProtocol(result.ProtocolVersion) {
		return NewMcpLocalError(fmt.Sprintf("MCP server protocol version %q is not supported", result.ProtocolVersion), CodeRequestFailed, nil)
	}
	c.mu.Lock()
	c.serverInfo = &result.ServerInfo
	c.capabilities = result.Capabilities
	c.instructions = result.Instructions
	c.protocol = result.ProtocolVersion
	c.initialized = true
	c.starting = false
	c.mu.Unlock()
	transport.SetProtocolVersion(result.ProtocolVersion)
	return c.notify(ctx, "notifications/initialized", nil)
}

func supportedProtocol(version string) bool {
	for _, candidate := range SupportedProtocolVersions {
		if candidate == version {
			return true
		}
	}
	return false
}

// Ping sends `ping`.
func (c *Client) Ping(ctx context.Context) error {
	_, err := c.call(ctx, "ping", nil)
	return err
}

// ListTools aggregates every `tools/list` page.
func (c *Client) ListTools(ctx context.Context) ([]Tool, error) {
	var tools []Tool
	cursor := ""
	for {
		params := json.RawMessage(nil)
		if cursor != "" {
			encoded, err := json.Marshal(map[string]any{"cursor": cursor})
			if err != nil {
				return nil, err
			}
			params = encoded
		}
		raw, err := c.call(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		var page ListToolsResult
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, &InvalidResultError{Message: "tools/list result is invalid: " + err.Error()}
		}
		tools = append(tools, page.Tools...)
		if page.NextCursor == "" {
			return tools, nil
		}
		cursor = page.NextCursor
	}
}

// CallTool sends one `tools/call` and returns the raw result object.
func (c *Client) CallTool(ctx context.Context, params CallToolParams) (json.RawMessage, error) {
	encoded, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	return c.call(ctx, "tools/call", encoded)
}

// ListResources returns one raw `resources/list` page.
func (c *Client) ListResources(ctx context.Context, cursor string) (json.RawMessage, error) {
	params, err := cursorParams(cursor)
	if err != nil {
		return nil, err
	}
	return c.call(ctx, "resources/list", params)
}

// ListResourceTemplates returns one raw `resources/templates/list` page.
func (c *Client) ListResourceTemplates(ctx context.Context, cursor string) (json.RawMessage, error) {
	params, err := cursorParams(cursor)
	if err != nil {
		return nil, err
	}
	return c.call(ctx, "resources/templates/list", params)
}

// ReadResource returns the raw `resources/read` result for one URI.
func (c *Client) ReadResource(ctx context.Context, uri string) (json.RawMessage, error) {
	params, err := json.Marshal(map[string]any{"uri": uri})
	if err != nil {
		return nil, err
	}
	return c.call(ctx, "resources/read", params)
}

// ListPrompts returns one raw `prompts/list` page.
func (c *Client) ListPrompts(ctx context.Context, cursor string) (json.RawMessage, error) {
	params, err := cursorParams(cursor)
	if err != nil {
		return nil, err
	}
	return c.call(ctx, "prompts/list", params)
}

// GetPrompt returns the raw `prompts/get` result.
func (c *Client) GetPrompt(ctx context.Context, name string, arguments json.RawMessage) (json.RawMessage, error) {
	params := map[string]any{"name": name}
	if len(arguments) > 0 {
		params["arguments"] = arguments
	}
	encoded, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	return c.call(ctx, "prompts/get", encoded)
}

// Request sends one arbitrary request; the probe uses it for paginated
// `tools/list`.
func (c *Client) Request(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	return c.call(ctx, method, params)
}

func cursorParams(cursor string) (json.RawMessage, error) {
	if cursor == "" {
		return nil, nil
	}
	return json.Marshal(map[string]any{"cursor": cursor})
}

// call allocates an id, sends the frame, and waits for the matching answer,
// the context's cancellation, or transport closure.
func (c *Client) call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	transport, id, waiter, err := c.begin(method)
	if err != nil {
		return nil, err
	}
	frame, err := json.Marshal(rpcMessage{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	if err != nil {
		c.abandon(id)
		return nil, err
	}
	if err := transport.Send(ctx, frame); err != nil {
		c.abandon(id)
		return nil, err
	}
	select {
	case response := <-waiter:
		c.abandon(id)
		if response.Error != nil {
			return nil, &ProtocolError{Code: response.Error.Code, Message: response.Error.Message, Data: response.Error.Data}
		}
		return response.Result, nil
	case <-ctx.Done():
		c.abandon(id)
		c.cancelRequest(transport, id, ctx)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, &RequestTimeoutError{Message: "MCP request timed out"}
		}
		return nil, ctx.Err()
	}
}

// notify sends a notification frame (no id, no answer).
func (c *Client) notify(ctx context.Context, method string, params json.RawMessage) error {
	transport := c.Transport()
	if transport == nil {
		return &ConnectionClosedError{}
	}
	frame, err := json.Marshal(rpcMessage{JSONRPC: "2.0", Method: method, Params: params})
	if err != nil {
		return err
	}
	return transport.Send(ctx, frame)
}

// cancelRequest tells the server a request was abandoned (the SDK's
// `notifications/cancelled`).
func (c *Client) cancelRequest(transport Transport, id json.RawMessage, ctx context.Context) {
	reason := "Request cancelled"
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		reason = "Request timed out"
	}
	params, err := json.Marshal(map[string]any{"requestId": json.RawMessage(id), "reason": reason})
	if err != nil {
		return
	}
	frame, err := json.Marshal(rpcMessage{JSONRPC: "2.0", Method: "notifications/cancelled", Params: params})
	if err != nil {
		return
	}
	cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	_ = transport.Send(cancelCtx, frame)
}

func (c *Client) begin(method string) (Transport, json.RawMessage, chan rpcMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.transport == nil {
		return nil, nil, nil, &NotConnectedError{}
	}
	if c.closedErr != nil {
		return nil, nil, nil, &ConnectionClosedError{Reason: c.closedErr}
	}
	c.nextID++
	id, err := json.Marshal(c.nextID)
	if err != nil {
		return nil, nil, nil, err
	}
	waiter := make(chan rpcMessage, 1)
	c.pending[string(id)] = waiter
	return c.transport, id, waiter, nil
}

func (c *Client) abandon(id json.RawMessage) {
	c.mu.Lock()
	delete(c.pending, string(id))
	c.mu.Unlock()
}

// receive dispatches one incoming message.
func (c *Client) receive(payload []byte) {
	var message rpcMessage
	if err := json.Unmarshal(payload, &message); err != nil {
		if observer := c.onError; observer != nil {
			observer(&InvalidResultError{Message: "MCP server sent an invalid JSON-RPC message: " + err.Error()})
		}
		return
	}
	switch {
	case message.Method != "" && len(message.ID) > 0:
		// Server-to-client request: the client declares no sampling, roots, or
		// elicitation capability, so only `ping` has a handler.
		c.answerServerRequest(message)
	case message.Method != "":
		// Server-to-client notification: the bridge reacts through the
		// generation's handlers; nothing to correlate here.
		if c.onNotification != nil {
			c.onNotification(message.Method, message.Params)
		}
	case len(message.ID) > 0:
		c.mu.Lock()
		waiter := c.pending[string(message.ID)]
		delete(c.pending, string(message.ID))
		c.mu.Unlock()
		if waiter != nil {
			waiter <- message
		}
	}
}

// answerServerRequest replies to one server-initiated request.
func (c *Client) answerServerRequest(message rpcMessage) {
	transport := c.Transport()
	if transport == nil {
		return
	}
	var result json.RawMessage
	switch message.Method {
	case "ping":
		// The SDK's Protocol base class registers `ping` and nothing else:
		// initialize declares `capabilities: {}`, so `roots/list`,
		// `sampling/createMessage`, and `elicitation/create` have no handler.
		result = json.RawMessage(`{}`)
	default:
		errorBody, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": message.ID,
			"error": map[string]any{"code": rpcMethodNotFound, "message": "Method not found"},
		})
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = transport.Send(ctx, errorBody)
		return
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": message.ID, "result": result})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = transport.Send(ctx, body)
}

// failAll rejects every waiting request with err and marks the client closed.
func (c *Client) failAll(err error) {
	c.mu.Lock()
	c.closedErr = err
	pending := c.pending
	c.pending = map[string]chan rpcMessage{}
	c.mu.Unlock()
	for _, waiter := range pending {
		waiter <- rpcMessage{Error: &rpcError{Code: rpcInternalError, Message: err.Error()}}
	}
}

// Close closes the transport; the client never reconnects.
func (c *Client) Close() error {
	transport := c.Transport()
	if transport == nil {
		return nil
	}
	c.failAll(errors.New("MCP client closed"))
	return transport.Close()
}
