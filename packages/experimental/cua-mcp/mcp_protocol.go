// Go-only: the parts of @modelcontextprotocol/server 2.2.0 that DSH
// packages/experimental/cua-mcp/src/server.ts and src/index.ts use — the
// deprecated low-level `Server` (2025-era `initialize` negotiation, `ping`,
// `tools/list`, `tools/call`, `notifications/initialized`,
// `notifications/cancelled`, the server-to-client `elicitation/create`
// request) and `StdioServerTransport`. Behaviour follows the SDK's
// `Protocol`/`Server` classes: handler errors become JSON-RPC errors with
// their integer code or -32603, cancelled requests are never answered, and a
// closed transport aborts every in-flight handler and pending request.

package cuamcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"sync"
	"time"
)

// LATEST_PROTOCOL_VERSION is the SDK's newest 2025-era revision.
const LATEST_PROTOCOL_VERSION = "2025-11-25"

// SUPPORTED_PROTOCOL_VERSIONS are the revisions `initialize` negotiates, in
// preference order (the SDK's default list; no 2026-era revision is served).
var SUPPORTED_PROTOCOL_VERSIONS = []string{LATEST_PROTOCOL_VERSION, "2025-06-18", "2025-03-26", "2024-11-05", "2024-10-07"}

// DefaultRequestTimeout is the SDK's DEFAULT_REQUEST_TIMEOUT_MSEC for a
// server-to-client request.
const DefaultRequestTimeout = 60 * time.Second

// JSON-RPC and MCP error codes (SDK ProtocolErrorCode).
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
)

// ProtocolError is an error with a JSON-RPC code: thrown by a handler it is
// answered with that code; received in a response it rejects the request.
type ProtocolError struct {
	Code    int
	Message string
	Data    json.RawMessage
}

func (e *ProtocolError) Error() string { return e.Message }

// SdkError is a local protocol failure (SDK `SdkError`): a timeout, a closed
// connection, a missing client capability.
type SdkError struct {
	Code    string
	Message string
}

func (e *SdkError) Error() string { return e.Message }

// SDK error codes used here.
const (
	SdkRequestTimeout         = "REQUEST_TIMEOUT"
	SdkConnectionClosed       = "CONNECTION_CLOSED"
	SdkCapabilityNotSupported = "CAPABILITY_NOT_SUPPORTED"
	SdkNotConnected           = "NOT_CONNECTED"
)

// Implementation names an MCP implementation (`serverInfo`).
type Implementation struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Transport carries JSON-RPC messages (SDK `Transport`).
type Transport interface {
	// Start begins delivering inbound messages; onClose runs once when the
	// transport closes for any reason.
	Start(onMessage func(raw json.RawMessage), onClose func()) error
	// Send writes one message.
	Send(message any) error
	// Close closes the transport and runs onClose.
	Close() error
}

// RequestContext is one inbound request's handler context.
type RequestContext struct {
	// ID is the request id as received.
	ID json.RawMessage
	// Method is the request method.
	Method string
	// Signal is aborted by `notifications/cancelled` for this id and by a
	// closed connection; an aborted request is never answered.
	Signal context.Context
}

// Future is a handler's eventual result.
type Future struct {
	done  chan struct{}
	value any
	err   error
}

func newFuture() *Future { return &Future{done: make(chan struct{})} }

func (f *Future) settle(value any, err error) {
	f.value, f.err = value, err
	close(f.done)
}

// Wait blocks until the future settles.
func (f *Future) Wait() (any, error) {
	<-f.done
	return f.value, f.err
}

// Resolved returns a settled future.
func Resolved(value any) *Future {
	f := newFuture()
	f.settle(value, nil)
	return f
}

// Rejected returns a failed future.
func Rejected(err error) *Future {
	f := newFuture()
	f.settle(nil, err)
	return f
}

// Async runs fn on its own goroutine.
func Async(fn func() (any, error)) *Future {
	f := newFuture()
	go func() {
		defer func() {
			if r := recover(); r != nil {
				f.settle(nil, fmt.Errorf("%v", r))
			}
		}()
		value, err := fn()
		f.settle(value, err)
	}()
	return f
}

// RequestHandler runs synchronously on the reading goroutine, in arrival
// order (DSH handlers start in arrival order on one thread), and returns the
// eventual result; long work belongs in Async.
type RequestHandler func(params json.RawMessage, rc *RequestContext) *Future

// ServerOptions are the low-level server's capabilities and instructions.
type ServerOptions struct {
	// Capabilities is the advertised capability object, verbatim JSON.
	Capabilities json.RawMessage
	// Instructions are returned by `initialize` when non-empty.
	Instructions string
}

type inflight struct {
	cancel context.CancelCauseFunc
}

type responseMessage struct {
	result json.RawMessage
	err    error
}

// Server is the low-level MCP server (SDK `Server`).
type Server struct {
	info         Implementation
	capabilities json.RawMessage
	instructions string

	mu                 sync.Mutex
	handlers           map[string]RequestHandler
	transport          Transport
	clientCapabilities map[string]any
	negotiated         string
	inflight           map[string]*inflight
	pending            map[int64]chan responseMessage
	nextID             int64
	onerror            func(error)
}

// NewServer creates a server with the built-in `initialize` and `ping`
// handlers.
func NewServer(info Implementation, options ServerOptions) *Server {
	s := &Server{
		info: info, capabilities: options.Capabilities, instructions: options.Instructions,
		handlers: map[string]RequestHandler{}, inflight: map[string]*inflight{}, pending: map[int64]chan responseMessage{},
	}
	if len(s.capabilities) == 0 {
		s.capabilities = json.RawMessage(`{}`)
	}
	s.handlers["ping"] = func(json.RawMessage, *RequestContext) *Future { return Resolved(json.RawMessage(`{}`)) }
	s.handlers["initialize"] = func(params json.RawMessage, _ *RequestContext) *Future { return s.onInitialize(params) }
	return s
}

// SetRequestHandler installs the handler for method.
func (s *Server) SetRequestHandler(method string, handler RequestHandler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlers[method] = handler
}

// OnError installs the out-of-band error callback (SDK `onerror`).
func (s *Server) OnError(callback func(error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onerror = callback
}

func (s *Server) reportError(err error) {
	s.mu.Lock()
	callback := s.onerror
	s.mu.Unlock()
	if callback != nil {
		callback(err)
	}
}

// GetClientCapabilities returns the capabilities the client declared in
// `initialize`, or nil before initialization.
func (s *Server) GetClientCapabilities() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clientCapabilities
}

// NegotiatedProtocolVersion returns the version `initialize` answered with.
func (s *Server) NegotiatedProtocolVersion() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.negotiated
}

type initializeResult struct {
	ProtocolVersion string          `json:"protocolVersion"`
	Capabilities    json.RawMessage `json:"capabilities"`
	ServerInfo      Implementation  `json:"serverInfo"`
	Instructions    string          `json:"instructions,omitempty"`
}

func (s *Server) onInitialize(params json.RawMessage) *Future {
	var decoded struct {
		ProtocolVersion *string        `json:"protocolVersion"`
		Capabilities    map[string]any `json:"capabilities"`
		ClientInfo      *struct {
			Name    *string `json:"name"`
			Version *string `json:"version"`
		} `json:"clientInfo"`
	}
	if err := json.Unmarshal(params, &decoded); err != nil || decoded.ProtocolVersion == nil || decoded.Capabilities == nil ||
		decoded.ClientInfo == nil || decoded.ClientInfo.Name == nil || decoded.ClientInfo.Version == nil {
		return Rejected(errors.New("Invalid initialize request parameters"))
	}
	capabilities := decoded.Capabilities
	// SDK ElicitationCapabilitySchema: an empty `elicitation` object means form support.
	if elicitation, ok := capabilities["elicitation"].(map[string]any); ok && len(elicitation) == 0 {
		capabilities["elicitation"] = map[string]any{"form": map[string]any{}}
	}
	version := LATEST_PROTOCOL_VERSION
	for _, supported := range SUPPORTED_PROTOCOL_VERSIONS {
		if supported == *decoded.ProtocolVersion {
			version = supported
		}
	}
	s.mu.Lock()
	s.clientCapabilities = capabilities
	s.negotiated = version
	s.mu.Unlock()
	return Resolved(initializeResult{ProtocolVersion: version, Capabilities: s.capabilities, ServerInfo: s.info, Instructions: s.instructions})
}

// Connect attaches the transport and starts it (SDK `connect`).
func (s *Server) Connect(transport Transport) error {
	s.mu.Lock()
	s.transport = transport
	s.mu.Unlock()
	return transport.Start(s.onMessage, func() { s.onClose(transport) })
}

// Close closes the transport (SDK `close`).
func (s *Server) Close() error {
	s.mu.Lock()
	transport := s.transport
	s.mu.Unlock()
	if transport == nil {
		return nil
	}
	return transport.Close()
}

func (s *Server) onClose(transport Transport) {
	s.mu.Lock()
	if s.transport != transport {
		s.mu.Unlock()
		return
	}
	s.transport = nil
	running := s.inflight
	s.inflight = map[string]*inflight{}
	pending := s.pending
	s.pending = map[int64]chan responseMessage{}
	s.mu.Unlock()
	closed := &SdkError{Code: SdkConnectionClosed, Message: "Connection closed"}
	for _, channel := range pending {
		channel <- responseMessage{err: closed}
	}
	for _, request := range running {
		request.cancel(closed)
	}
}

// --- inbound ---

type rawMessage struct {
	JSONRPC *string          `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id"`
	Method  *string          `json:"method"`
	Params  *json.RawMessage `json:"params"`
	Result  *json.RawMessage `json:"result"`
	Error   *json.RawMessage `json:"error"`
}

// requestIDKey is a typed key for a request id: a string or a safe integer.
func requestIDKey(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", false
	}
	if trimmed[0] == '"' {
		var text string
		if json.Unmarshal(trimmed, &text) != nil {
			return "", false
		}
		return "s:" + text, true
	}
	var number float64
	if json.Unmarshal(trimmed, &number) != nil || number != math.Trunc(number) || math.IsInf(number, 0) {
		return "", false
	}
	return "n:" + strconv.FormatFloat(number, 'f', -1, 64), true
}

func isObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '{'
}

// onMessage classifies one inbound line the way JSONRPCMessageSchema does
// (strict objects); anything else is reported out of band and dropped.
func (s *Server) onMessage(raw json.RawMessage) {
	var keys map[string]json.RawMessage
	var message rawMessage
	if json.Unmarshal(raw, &keys) != nil || json.Unmarshal(raw, &message) != nil ||
		message.JSONRPC == nil || *message.JSONRPC != "2.0" {
		s.reportError(fmt.Errorf("invalid JSON-RPC message: %s", raw))
		return
	}
	allowed := func(names ...string) bool {
		for key := range keys {
			found := false
			for _, name := range names {
				if key == name {
					found = true
				}
			}
			if !found {
				return false
			}
		}
		return true
	}
	switch {
	case message.Method != nil && message.ID != nil:
		key, ok := requestIDKey(*message.ID)
		if !ok || !allowed("jsonrpc", "id", "method", "params") || (message.Params != nil && !isObject(*message.Params)) {
			s.reportError(fmt.Errorf("invalid JSON-RPC message: %s", raw))
			return
		}
		params := json.RawMessage(`{}`)
		if message.Params != nil {
			params = *message.Params
		}
		s.onRequest(*message.ID, key, *message.Method, params)
	case message.Method != nil:
		if !allowed("jsonrpc", "method", "params") || (message.Params != nil && !isObject(*message.Params)) {
			s.reportError(fmt.Errorf("invalid JSON-RPC message: %s", raw))
			return
		}
		params := json.RawMessage(`{}`)
		if message.Params != nil {
			params = *message.Params
		}
		s.onNotification(*message.Method, params)
	case message.Result != nil && message.ID != nil:
		if !allowed("jsonrpc", "id", "result") || !isObject(*message.Result) {
			s.reportError(fmt.Errorf("invalid JSON-RPC message: %s", raw))
			return
		}
		s.onResponse(*message.ID, responseMessage{result: *message.Result})
	case message.Error != nil:
		var failure struct {
			Code    *float64        `json:"code"`
			Message *string         `json:"message"`
			Data    json.RawMessage `json:"data"`
		}
		if !allowed("jsonrpc", "id", "error") || json.Unmarshal(*message.Error, &failure) != nil || failure.Code == nil ||
			*failure.Code != math.Trunc(*failure.Code) || failure.Message == nil {
			s.reportError(fmt.Errorf("invalid JSON-RPC message: %s", raw))
			return
		}
		if message.ID == nil {
			s.reportError(fmt.Errorf("Received a response for an unknown message ID: %s", raw))
			return
		}
		s.onResponse(*message.ID, responseMessage{err: &ProtocolError{Code: int(*failure.Code), Message: *failure.Message, Data: failure.Data}})
	default:
		s.reportError(fmt.Errorf("Unknown message type: %s", raw))
	}
}

func (s *Server) onNotification(method string, params json.RawMessage) {
	if method != "notifications/cancelled" {
		// `notifications/initialized` and `notifications/progress` have no
		// effect on this server; other notifications have no handler.
		return
	}
	var cancelled struct {
		RequestID json.RawMessage `json:"requestId"`
		Reason    *string         `json:"reason"`
	}
	if json.Unmarshal(params, &cancelled) != nil || cancelled.RequestID == nil {
		return
	}
	key, ok := requestIDKey(cancelled.RequestID)
	if !ok {
		return
	}
	s.mu.Lock()
	request := s.inflight[key]
	s.mu.Unlock()
	if request == nil {
		return
	}
	var reason error = context.Canceled
	if cancelled.Reason != nil {
		reason = errors.New(*cancelled.Reason)
	}
	request.cancel(reason)
}

type resultEnvelope struct {
	Result  any             `json:"result"`
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
}

type errorBody struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type errorEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   errorBody       `json:"error"`
}

func (s *Server) onRequest(id json.RawMessage, key, method string, params json.RawMessage) {
	s.mu.Lock()
	transport := s.transport
	handler := s.handlers[method]
	s.mu.Unlock()
	if transport == nil {
		return
	}
	sendError := func(code int, message string, data json.RawMessage) {
		if err := transport.Send(errorEnvelope{JSONRPC: "2.0", ID: id, Error: errorBody{Code: code, Message: message, Data: data}}); err != nil {
			s.reportError(fmt.Errorf("Failed to send an error response: %w", err))
		}
	}
	if handler == nil {
		sendError(CodeMethodNotFound, "Method not found", nil)
		return
	}
	signal, cancel := context.WithCancelCause(context.Background())
	request := &inflight{cancel: cancel}
	s.mu.Lock()
	s.inflight[key] = request
	s.mu.Unlock()
	rc := &RequestContext{ID: id, Method: method, Signal: signal}
	var future *Future
	func() {
		defer func() {
			if r := recover(); r != nil {
				future = Rejected(fmt.Errorf("%v", r))
			}
		}()
		future = handler(params, rc)
	}()
	go func() {
		value, err := future.Wait()
		defer func() {
			s.mu.Lock()
			if s.inflight[key] == request {
				delete(s.inflight, key)
			}
			s.mu.Unlock()
			cancel(nil)
		}()
		if signal.Err() != nil {
			return
		}
		if err == nil {
			if sendErr := transport.Send(resultEnvelope{Result: value, JSONRPC: "2.0", ID: id}); sendErr != nil {
				s.reportError(fmt.Errorf("Failed to send response: %w", sendErr))
			}
			return
		}
		code := CodeInternalError
		var data json.RawMessage
		var protocol *ProtocolError
		if errors.As(err, &protocol) {
			code, data = protocol.Code, protocol.Data
		}
		if sendErr := transport.Send(errorEnvelope{JSONRPC: "2.0", ID: id, Error: errorBody{Code: code, Message: err.Error(), Data: data}}); sendErr != nil {
			s.reportError(fmt.Errorf("Failed to send response: %w", sendErr))
		}
	}()
}

// --- outbound ---

type requestEnvelope struct {
	Method  string `json:"method"`
	Params  any    `json:"params"`
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
}

type cancelledParams struct {
	RequestID int64  `json:"requestId"`
	Reason    string `json:"reason"`
}

type notificationEnvelope struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

func (s *Server) onResponse(id json.RawMessage, response responseMessage) {
	var number float64
	if json.Unmarshal(id, &number) != nil {
		var text string
		if json.Unmarshal(id, &text) == nil {
			number, _ = strconv.ParseFloat(text, 64)
		}
	}
	s.mu.Lock()
	channel, ok := s.pending[int64(number)]
	if ok {
		delete(s.pending, int64(number))
	}
	s.mu.Unlock()
	if !ok {
		s.reportError(fmt.Errorf("Received a response for an unknown message ID: %s", id))
		return
	}
	channel <- response
}

// Request sends a server-to-client request and waits for its result. signal
// (nil = none) cancels it with a `notifications/cancelled`; timeout (0 = the
// SDK default) does the same with "Request timed out".
func (s *Server) Request(method string, params any, signal context.Context, timeout time.Duration) (json.RawMessage, error) {
	s.mu.Lock()
	transport := s.transport
	if transport == nil {
		s.mu.Unlock()
		return nil, errors.New("Not connected")
	}
	if signal != nil && signal.Err() != nil {
		s.mu.Unlock()
		return nil, abortError(signal)
	}
	id := s.nextID
	s.nextID++
	channel := make(chan responseMessage, 1)
	s.pending[id] = channel
	s.mu.Unlock()
	if timeout <= 0 {
		timeout = DefaultRequestTimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	if err := transport.Send(requestEnvelope{Method: method, Params: params, JSONRPC: "2.0", ID: id}); err != nil {
		s.forget(id)
		return nil, err
	}
	var done <-chan struct{}
	if signal != nil {
		done = signal.Done()
	}
	cancel := func(reason error) (json.RawMessage, error) {
		if !s.forget(id) {
			// The response arrived first.
			response := <-channel
			return response.result, response.err
		}
		if err := transport.Send(notificationEnvelope{JSONRPC: "2.0", Method: "notifications/cancelled", Params: cancelledParams{RequestID: id, Reason: jsString(reason)}}); err != nil {
			s.reportError(fmt.Errorf("Failed to send cancellation: %w", err))
		}
		return nil, reason
	}
	select {
	case response := <-channel:
		return response.result, response.err
	case <-done:
		return cancel(abortError(signal))
	case <-timer.C:
		return cancel(&SdkError{Code: SdkRequestTimeout, Message: "Request timed out"})
	}
}

// forget removes a pending request; false when its response already won.
func (s *Server) forget(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.pending[id]; !ok {
		return false
	}
	delete(s.pending, id)
	return true
}

// abortError is the rejection of an aborted outbound request: its reason as
// an SdkError (SDK: `new SdkError(RequestTimeout, String(reason))`).
func abortError(signal context.Context) error {
	cause := context.Cause(signal)
	var sdk *SdkError
	if errors.As(cause, &sdk) {
		return sdk
	}
	return &SdkError{Code: SdkRequestTimeout, Message: jsString(cause)}
}

// jsString renders an error the way JavaScript's String(error) does: the
// error name, a colon, and the message.
func jsString(err error) string {
	if err == nil {
		return "undefined"
	}
	var named interface{ ErrorName() string }
	if errors.As(err, &named) {
		return named.ErrorName() + ": " + err.Error()
	}
	var protocol *ProtocolError
	if errors.As(err, &protocol) {
		return "ProtocolError: " + err.Error()
	}
	if errors.Is(err, context.Canceled) {
		return "AbortError: This operation was aborted"
	}
	return "Error: " + err.Error()
}

// --- elicitation ---

// ElicitFormParams are `elicitation/create` form parameters.
type ElicitFormParams struct {
	Mode            string          `json:"mode"`
	Message         string          `json:"message"`
	RequestedSchema json.RawMessage `json:"requestedSchema"`
}

// ElicitResult is the client's elicitation answer.
type ElicitResult struct {
	Action  string         `json:"action"`
	Content map[string]any `json:"content,omitempty"`
}

// ElicitInput sends a form elicitation (SDK `elicitInput`): the client must
// have declared form elicitation; accepted content is validated against the
// requested schema.
func (s *Server) ElicitInput(params ElicitFormParams, signal context.Context) (ElicitResult, error) {
	capabilities := s.GetClientCapabilities()
	elicitation, _ := capabilities["elicitation"].(map[string]any)
	if _, ok := elicitation["form"]; !ok {
		return ElicitResult{}, &SdkError{Code: SdkCapabilityNotSupported, Message: "Client does not support form elicitation."}
	}
	raw, err := s.Request("elicitation/create", params, signal, 0)
	if err != nil {
		return ElicitResult{}, err
	}
	var decoded struct {
		Action  *string         `json:"action"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &decoded) != nil || decoded.Action == nil ||
		(*decoded.Action != "accept" && *decoded.Action != "decline" && *decoded.Action != "cancel") {
		return ElicitResult{}, &SdkError{Code: "INVALID_RESULT", Message: "Invalid result for elicitation/create: action must be one of accept, decline, cancel"}
	}
	result := ElicitResult{Action: *decoded.Action}
	if len(decoded.Content) > 0 && string(bytes.TrimSpace(decoded.Content)) != "null" {
		if json.Unmarshal(decoded.Content, &result.Content) != nil {
			return ElicitResult{}, &SdkError{Code: "INVALID_RESULT", Message: "Invalid result for elicitation/create: content must be an object"}
		}
	}
	if result.Action == "accept" && result.Content != nil {
		if message := validateFormContent(params.RequestedSchema, result.Content); message != "" {
			return ElicitResult{}, &ProtocolError{Code: CodeInvalidParams, Message: "Elicitation response content does not match requested schema: " + message}
		}
	}
	return result, nil
}

// validateFormContent checks flat form content against its requested schema
// (required properties, primitive types, string enums) and returns the
// validator's error text, or "" when it matches.
func validateFormContent(schema json.RawMessage, content map[string]any) string {
	var form struct {
		Properties map[string]struct {
			Type string   `json:"type"`
			Enum []string `json:"enum"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if json.Unmarshal(schema, &form) != nil {
		return ""
	}
	for _, name := range form.Required {
		if _, ok := content[name]; !ok {
			return fmt.Sprintf("data must have required property '%s'", name)
		}
	}
	for name, property := range form.Properties {
		value, ok := content[name]
		if !ok {
			continue
		}
		switch property.Type {
		case "string":
			text, isString := value.(string)
			if !isString {
				return fmt.Sprintf("data/%s must be string", name)
			}
			if property.Enum != nil {
				found := false
				for _, option := range property.Enum {
					if option == text {
						found = true
					}
				}
				if !found {
					return fmt.Sprintf("data/%s must be equal to one of the allowed values", name)
				}
			}
		case "number", "integer":
			if _, isNumber := value.(float64); !isNumber {
				return fmt.Sprintf("data/%s must be %s", name, property.Type)
			}
		case "boolean":
			if _, isBool := value.(bool); !isBool {
				return fmt.Sprintf("data/%s must be boolean", name)
			}
		}
	}
	return ""
}
