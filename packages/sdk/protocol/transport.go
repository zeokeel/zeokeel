// Port of DSH packages/sdk/protocol/src/transport.ts.
//
// Newline-delimited JSON-RPC 2.0 over byte streams. Frames with `id` and
// `method` are requests, `id` alone is a response, and `method` alone is a
// notification. Malformed lines are ignored; handler failures become error
// frames.

package protocol

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// ResponseError is a JSON-RPC error response, preserving the wire `code` and
// optional `data`.
type ResponseError struct {
	// Code is the wire error code; nil when the peer sent none.
	Code *int
	// Message is the wire error message.
	Message string
	// Data is the optional structured error payload, verbatim; nil = absent.
	Data json.RawMessage
}

// Error implements error.
func (e *ResponseError) Error() string { return e.Message }

// Peer is the outbound request and notification surface used by the runtime
// server and SDK clients.
type Peer interface {
	// Request sends a request and awaits its response. params must be a JSON
	// object. Cancelling ctx removes the pending waiter and rejects with the
	// context's cause; a late response is ignored.
	Request(ctx context.Context, method string, params any) (json.RawMessage, error)
	// Notify sends a notification; nil params produce no `params` member.
	Notify(method string, params any)
}

// RequestHandler answers one incoming request. params is always a JSON
// object (non-object or absent params normalize to `{}`); the returned value
// is written as the response `result`, and a non-nil error becomes a `-32603`
// error response carrying err.Error().
type RequestHandler func(method string, params json.RawMessage) (any, error)

// NotificationHandler observes one incoming notification. params is always a
// JSON object.
type NotificationHandler func(method string, params json.RawMessage)

// Transport sentinel failures (verbatim DSH messages).
var (
	// ErrTransportClosed rejects pending and later outbound requests after
	// Close.
	ErrTransportClosed = errors.New("JSON-RPC transport closed")
	// ErrInputClosed rejects pending and later outbound requests after the
	// input reaches EOF.
	ErrInputClosed = errors.New("JSON-RPC input closed")
	// ErrMalformedResponseMessage is the fallback message of an error
	// response frame with no message member (DSH `'JSON-RPC error'`).
	ErrMalformedResponseMessage = errors.New("JSON-RPC error")
)

// AbortCause is a non-error request-abandonment reason: Request rejects with
// "JSON-RPC request aborted: <reason>", matching DSH's stringification of a
// non-Error abort reason.
type AbortCause string

// Error implements error with DSH's aborted-request text.
func (c AbortCause) Error() string { return "JSON-RPC request aborted: " + string(c) }

// MethodNotFoundError is the `-32601` message for a missing request handler.
func MethodNotFoundError(method string) error {
	return fmt.Errorf("method not found: %s", method)
}

type pendingRequest struct {
	settle chan settleResult
}

type settleResult struct {
	result json.RawMessage
	err    error
}

// LineTransport is a line-delimited JSON-RPC endpoint over caller-owned
// streams. Start attaches the reader; Close detaches it and rejects pending
// requests without closing the streams. Closure, input end, and input errors
// permanently reject later outbound requests with the first failure; Start
// does not reset that failure. Missing request handlers return `-32601`;
// handler failures return `-32603`. Notifications without a handler are
// dropped.
type LineTransport struct {
	input  io.Reader
	output io.Writer

	writeMu sync.Mutex

	mu                  sync.Mutex
	pending             map[string]*pendingRequest
	failure             error
	started             bool
	closed              bool
	requestHandler      RequestHandler
	notificationHandler NotificationHandler
}

// NewLineTransport builds a transport over caller-owned streams; call Start
// to begin reading frames.
func NewLineTransport(input io.Reader, output io.Writer) *LineTransport {
	return &LineTransport{input: input, output: output, pending: map[string]*pendingRequest{}}
}

// Start attaches the reader and begins reading frames. Idempotent.
func (t *LineTransport) Start() {
	t.mu.Lock()
	if t.started {
		t.mu.Unlock()
		return
	}
	t.started = true
	t.mu.Unlock()
	go t.readLoop()
}

// Close detaches the reader and rejects pending and future outbound requests
// with ErrTransportClosed. Safe before Start; starting again does not reset the
// request failure.
func (t *LineTransport) Close() {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	t.failPending(ErrTransportClosed)
}

// OnRequest installs the request handler, replacing any prior handler.
func (t *LineTransport) OnRequest(handler RequestHandler) {
	t.mu.Lock()
	t.requestHandler = handler
	t.mu.Unlock()
}

// OnNotification installs the notification handler, replacing any prior
// handler.
func (t *LineTransport) OnNotification(handler NotificationHandler) {
	t.mu.Lock()
	t.notificationHandler = handler
	t.mu.Unlock()
}

// Request sends a request and awaits its response. params must marshal to a
// JSON object. Cancelling ctx removes the pending entry, so nothing is
// retained for a response that may never come, and rejects with the context's
// cause (context.Canceled when it has none).
func (t *LineTransport) Request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	t.mu.Lock()
	failure := t.failure
	t.mu.Unlock()
	if failure != nil {
		return nil, failure
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, abortError(ctx)
		}
	}
	id := "req_" + randomHex(16)
	key, _ := idKey(json.RawMessage(`"` + id + `"`))
	waiter := &pendingRequest{settle: make(chan settleResult, 1)}
	t.mu.Lock()
	t.pending[key] = waiter
	t.mu.Unlock()

	frame := requestFrame{JSONRPC: "2.0", ID: id, Method: method, Params: params}
	if err := t.write(frame); err != nil {
		t.mu.Lock()
		delete(t.pending, key)
		t.mu.Unlock()
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case settled := <-waiter.settle:
		return settled.result, settled.err
	case <-ctx.Done():
		t.mu.Lock()
		_, still := t.pending[key]
		delete(t.pending, key)
		t.mu.Unlock()
		if !still {
			// The response settled while the cancellation was in flight.
			settled := <-waiter.settle
			return settled.result, settled.err
		}
		return nil, abortError(ctx)
	}
}

// Notify sends a notification. Nil params produce no `params` member.
func (t *LineTransport) Notify(method string, params any) {
	var frame notificationFrame
	frame.JSONRPC = "2.0"
	frame.Method = method
	if params != nil {
		frame.Params = params
		frame.hasParams = true
	}
	_ = t.write(frame)
}

// Flush waits for all earlier output writes. Go's io.Writer has no write
// callback barrier, so Flush serializes with the write lock and then flushes
// the output when it implements `Flush() error` (a *bufio.Writer, for
// example). The empty barrier emits no bytes.
func (t *LineTransport) Flush() error {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if flusher, ok := t.output.(interface{ Flush() error }); ok {
		return flusher.Flush()
	}
	return nil
}

type requestFrame struct {
	JSONRPC string `json:"jsonrpc"`
	ID      string `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type notificationFrame struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`

	hasParams bool
}

// MarshalJSON writes `{jsonrpc, method}` or `{jsonrpc, method, params}`
// (DSH's notify omits params only when they are undefined).
func (f notificationFrame) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString(`{"jsonrpc":`)
	if err := encodeJSONTo(&buf, f.JSONRPC); err != nil {
		return nil, err
	}
	buf.WriteString(`,"method":`)
	if err := encodeJSONTo(&buf, f.Method); err != nil {
		return nil, err
	}
	if f.hasParams {
		buf.WriteString(`,"params":`)
		if err := encodeJSONTo(&buf, f.Params); err != nil {
			return nil, err
		}
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

type resultFrame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result"`
}

type errorBody struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type errorFrame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   errorBody       `json:"error"`
}

type incomingFrame struct {
	JSONRPC json.RawMessage `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  *string         `json:"method"`
	Params  json.RawMessage `json:"params"`
	Error   json.RawMessage `json:"error"`
	Result  json.RawMessage `json:"result"`
}

func (t *LineTransport) readLoop() {
	reader := bufio.NewReader(t.input)
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 && line[len(line)-1] == '\n' {
			line = line[:len(line)-1]
			t.handleLine(line)
		} else if err != nil && len(line) > 0 {
			// DSH's StringDecoder appends the tail at end-of-input and only
			// drains newline-terminated lines, so a final unterminated line is
			// dropped.
			line = ""
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				t.failPending(ErrInputClosed)
			} else {
				t.failPending(err)
			}
			return
		}
	}
}

func (t *LineTransport) handleLine(line string) {
	trimmed := bytes.TrimSpace([]byte(line))
	if len(trimmed) == 0 {
		return
	}
	var frame incomingFrame
	if err := json.Unmarshal(trimmed, &frame); err != nil {
		// Only JSON syntax errors reach this branch; malformed peer lines are
		// ignored.
		return
	}
	id, hasID := normalizeID(frame.ID)
	method := ""
	hasMethod := frame.Method != nil
	if hasMethod {
		method = *frame.Method
	}
	if hasID && hasMethod {
		t.handleIncomingRequest(id, method, objectParams(frame.Params))
		return
	}
	if hasID {
		t.handleIncomingResponse(id, frame)
		return
	}
	if hasMethod {
		t.mu.Lock()
		handler := t.notificationHandler
		closed := t.closed
		t.mu.Unlock()
		if handler != nil && !closed {
			handler(method, objectParams(frame.Params))
		}
	}
}

// handleIncomingRequest dispatches one request without blocking the reader.
//
// DSH's `drainLines` runs `void this.handleLine(line)`, i.e. every request
// handler is a promise the reader never awaits, so a long-lived request (an ACP
// or SDK `session/prompt`) does not stop the transport from reading
// notifications (`session/cancel`) or responses (a client's answer to a
// server-initiated request). The reader therefore hands each request to its own
// goroutine. `entered` is unbuffered, so handlers still start in arrival order:
// the reader waits until the goroutine is about to call the handler before it
// reads the next frame.
func (t *LineTransport) handleIncomingRequest(id json.RawMessage, method string, params json.RawMessage) {
	t.mu.Lock()
	handler := t.requestHandler
	closed := t.closed
	t.mu.Unlock()
	if handler == nil {
		t.writeError(id, -32601, MethodNotFoundError(method).Error())
		return
	}
	if closed {
		return
	}
	entered := make(chan struct{})
	go func() {
		close(entered)
		var result any
		var err error
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					err = fmt.Errorf("%v", recovered)
				}
			}()
			result, err = handler(method, params)
		}()
		if err != nil {
			t.writeError(id, -32603, err.Error())
			return
		}
		if result == nil {
			// JSON-RPC 2.0 requires a result member; DSH writes `{}` for an
			// undefined handler result and `null` otherwise.
			result = struct{}{}
		}
		_ = t.write(resultFrame{JSONRPC: "2.0", ID: id, Result: result})
	}()
	<-entered
}

func (t *LineTransport) handleIncomingResponse(id json.RawMessage, frame incomingFrame) {
	key, ok := idKey(id)
	if !ok {
		return
	}
	t.mu.Lock()
	pending, ok := t.pending[key]
	if !ok {
		t.mu.Unlock()
		return
	}
	delete(t.pending, key)
	t.mu.Unlock()

	if body, isError := decodeErrorBody(frame.Error); isError {
		pending.settle <- settleResult{err: body}
		return
	}
	pending.settle <- settleResult{result: frame.Result}
}

// decodeErrorBody reads an error frame member. A `null` or absent member and
// non-object values are not errors (DSH's `frame.error && typeof === 'object'`).
func decodeErrorBody(raw json.RawMessage) (*ResponseError, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || trimmed[0] != '{' {
		return nil, false
	}
	var body struct {
		Code    json.RawMessage `json:"code"`
		Message json.RawMessage `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(trimmed, &body); err != nil {
		return nil, false
	}
	err := &ResponseError{Message: ErrMalformedResponseMessage.Error()}
	if code := bytes.TrimSpace(body.Code); len(code) > 0 && code[0] != 'n' {
		var number int
		if json.Unmarshal(code, &number) == nil {
			err.Code = &number
		}
	}
	if message := bytes.TrimSpace(body.Message); len(message) > 0 && message[0] == '"' {
		var text string
		if json.Unmarshal(message, &text) == nil {
			err.Message = text
		}
	}
	if data := bytes.TrimSpace(body.Data); len(data) > 0 {
		err.Data = append(json.RawMessage{}, data...)
	}
	return err, true
}

func (t *LineTransport) writeError(id json.RawMessage, code int, message string) {
	_ = t.write(errorFrame{JSONRPC: "2.0", ID: id, Error: errorBody{Code: code, Message: message}})
}

func (t *LineTransport) write(message any) error {
	payload, err := json.Marshal(message)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if _, err := t.output.Write(payload); err != nil {
		return err
	}
	return nil
}

func (t *LineTransport) failPending(err error) {
	t.mu.Lock()
	if t.failure == nil {
		t.failure = err
	}
	waiters := make([]*pendingRequest, 0, len(t.pending))
	for _, waiter := range t.pending {
		waiters = append(waiters, waiter)
	}
	t.pending = map[string]*pendingRequest{}
	t.mu.Unlock()
	for _, waiter := range waiters {
		waiter.settle <- settleResult{err: err}
	}
}

// objectParams normalizes JSON-RPC `params` to a JSON object: absent,
// non-object, and array params collapse to `{}`.
func objectParams(params json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		return append(json.RawMessage{}, trimmed...)
	}
	return json.RawMessage(`{}`)
}

// normalizeID reports whether the frame carries a JSON-RPC id (a string or a
// number) and returns it verbatim so a response echoes the peer's spelling.
func normalizeID(raw json.RawMessage) (json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, false
	}
	switch {
	case trimmed[0] == '"':
		return append(json.RawMessage{}, trimmed...), true
	case trimmed[0] >= '0' && trimmed[0] <= '9', trimmed[0] == '-':
		return append(json.RawMessage{}, trimmed...), true
	default:
		return nil, false
	}
}

// idKey canonicalizes a JSON-RPC id for the pending map: a string id keeps its
// decoded value, a number its literal, and the two never collide (DSH's map
// distinguishes 7 from "7").
func idKey(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", false
	}
	switch {
	case trimmed[0] == '"':
		var text string
		if json.Unmarshal(trimmed, &text) != nil {
			return "", false
		}
		return "s:" + text, true
	case trimmed[0] >= '0' && trimmed[0] <= '9', trimmed[0] == '-':
		return "n:" + string(trimmed), true
	default:
		return "", false
	}
}

// abortError maps a cancelled context to the rejection error: the context's
// cause when it has one, otherwise context.Canceled.
func abortError(ctx context.Context) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return ctx.Err()
}

func randomHex(size int) string {
	buffer := make([]byte, size)
	if _, err := rand.Read(buffer); err != nil {
		// crypto/rand does not fail on the platforms this project ships.
		panic(err)
	}
	return hex.EncodeToString(buffer)
}

func encodeJSONTo(buf *bytes.Buffer, value any) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	buf.Write(payload)
	return nil
}
