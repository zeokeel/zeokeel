// Port of DSH packages/ssh/ssh/src/protocol.ts.
//
// Bounded, versioned requests between an SSH client and its private remote
// helper: 4-byte big-endian length-prefixed JSON frames carrying `request`,
// `result`, `error`, and `cancel`.

package ssh

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"sync"

	"github.com/zeokeel/zeokeel/packages/util/crypto"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// SSH_PROTOCOL_VERSION is the wire version shared by the client package, the
// installed helper and its embedded PTC worker.
const SSH_PROTOCOL_VERSION = 3

// SSH_MAX_PROCESS_HANDLES is the maximum prepared or running process handles
// owned by one helper.
const SSH_MAX_PROCESS_HANDLES = 128

// SSH_MAX_TEXT_STREAMS is the maximum open text iterators owned by one helper.
const SSH_MAX_TEXT_STREAMS = 128

var managementLimits = map[string]int{
	"heartbeat":         1,
	"close":             1,
	"process.terminate": SSH_MAX_PROCESS_HANDLES,
	"fs.streamClose":    SSH_MAX_TEXT_STREAMS,
}

const ordinaryClass = "ordinary"

// requestClass: all other private operations share the configured request budget.
func requestClass(method string) string {
	if _, ok := managementLimits[method]; ok {
		return method
	}
	return ordinaryClass
}

// RequestHandler serves one inbound request; ctx is cancelled by a peer
// `cancel` frame or by connection loss. A nil value is sent as JSON null.
type RequestHandler func(ctx context.Context, method string, params json.RawMessage) (any, error)

// Schema validates a remote response before it reaches the caller (DSH zod
// schema argument).
type Schema[T any] func(raw json.RawMessage) (T, error)

// RemoteOperationError is a remote error retaining its typed filesystem or
// sandbox code.
type RemoteOperationError struct {
	Message string
	// Code is the remote code, "" when absent.
	Code string
}

func (e *RemoteOperationError) Error() string { return e.Message }

// ErrorName reports the DSH error name.
func (e *RemoteOperationError) ErrorName() string { return "RemoteOperationError" }

// ErrorCode reports the remote code ("" when absent).
func (e *RemoteOperationError) ErrorCode() string { return e.Code }

// NewRemoteOperationError is DSH `new RemoteOperationError(message, code?)`.
func NewRemoteOperationError(message, code string) *RemoteOperationError {
	return &RemoteOperationError{Message: message, Code: code}
}

type wireError struct {
	Name    string  `json:"name"`
	Message string  `json:"message"`
	Code    *string `json:"code,omitempty"`
}

type requestFrame struct {
	Type   string `json:"type"`
	ID     string `json:"id"`
	Method string `json:"method"`
	Params any    `json:"params"`
}

type resultFrame struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Value any    `json:"value"`
}

type errorFrame struct {
	Type  string    `json:"type"`
	ID    string    `json:"id"`
	Error wireError `json:"error"`
}

type cancelFrame struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// frame is one parsed inbound frame.
type frame struct {
	typ    string
	id     string
	method string
	params json.RawMessage
	value  json.RawMessage
	err    wireError
}

var (
	errInvalidFrameLength = errors.New("SSH helper sent an invalid frame length")
	errUnexpectedRequest  = errors.New("SSH helper received an unexpected or excessive request")
	errQueueLimit         = errors.New("SSH helper frame or write queue limit exceeded")
)

// ProtocolError is a malformed frame (DSH ZodError / SyntaxError).
type ProtocolError struct{ Message string }

func (e *ProtocolError) Error() string { return e.Message }

func protocolError(message string) error { return &ProtocolError{Message: message} }

// parseFrame is DSH `frameSchema.parse(JSON.parse(payload))`.
func parseFrame(payload []byte) (frame, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return frame{}, err
	}
	if fields == nil {
		return frame{}, protocolError("Invalid input: expected object, received null")
	}
	str := func(key string) (string, error) {
		raw, ok := fields[key]
		if !ok {
			return "", protocolError("Invalid input: expected string at " + key)
		}
		var value string
		if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &value) != nil {
			return "", protocolError("Invalid input: expected string at " + key)
		}
		return value, nil
	}
	typ, err := str("type")
	if err != nil {
		return frame{}, protocolError("Invalid discriminator value")
	}
	allowed := map[string][]string{
		"request": {"type", "id", "method", "params"},
		"result":  {"type", "id", "value"},
		"error":   {"type", "id", "error"},
		"cancel":  {"type", "id"},
	}[typ]
	if allowed == nil {
		return frame{}, protocolError("Invalid discriminator value")
	}
	for key := range fields {
		if !containsString(allowed, key) {
			return frame{}, protocolError("Unrecognized key: " + key)
		}
	}
	f := frame{typ: typ}
	if f.id, err = str("id"); err != nil {
		return frame{}, err
	}
	switch typ {
	case "request":
		if f.method, err = str("method"); err != nil {
			return frame{}, err
		}
		f.params = fields["params"]
	case "result":
		f.value = fields["value"]
	case "error":
		raw, ok := fields["error"]
		if !ok {
			return frame{}, protocolError("Invalid input: expected object at error")
		}
		if f.err, err = parseWireError(raw); err != nil {
			return frame{}, err
		}
	}
	return f, nil
}

func parseWireError(raw json.RawMessage) (wireError, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return wireError{}, protocolError("Invalid input: expected object at error")
	}
	var out wireError
	for key, value := range fields {
		var text string
		if len(value) == 0 || value[0] != '"' || json.Unmarshal(value, &text) != nil {
			return wireError{}, protocolError("Invalid input: expected string at error." + key)
		}
		switch key {
		case "name":
			out.Name = text
		case "message":
			out.Message = text
		case "code":
			out.Code = &text
		default:
			return wireError{}, protocolError("Unrecognized key: " + key)
		}
	}
	if _, ok := fields["name"]; !ok {
		return wireError{}, protocolError("Invalid input: expected string at error.name")
	}
	if _, ok := fields["message"]; !ok {
		return wireError{}, protocolError("Invalid input: expected string at error.message")
	}
	return out, nil
}

func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

type reply struct {
	value json.RawMessage
	err   error
}

type pendingCall struct {
	result chan reply
	class  string
}

type activeCall struct {
	cancel context.CancelCauseFunc
	class  string
}

type outbound struct {
	bytes []byte
	done  chan error
}

// SshRpcPeer owns pending calls and rejects ambiguous operations on
// connection loss; it never replays requests.
type SshRpcPeer struct {
	input         io.Reader
	output        io.Writer
	maxFrameBytes int
	maxPending    int
	handler       RequestHandler

	mu          sync.Mutex
	pending     map[string]*pendingCall
	active      map[string]*activeCall
	queue       []*outbound
	writing     bool
	queuedBytes int
	failure     error
	closed      chan struct{}
	listeners   []func(error)
}

// NewSshRpcPeer starts reading frames from input and writing to output. A
// nil handler refuses inbound requests.
func NewSshRpcPeer(input io.Reader, output io.Writer, maxFrameBytes, maxPending int, handler RequestHandler) *SshRpcPeer {
	p := &SshRpcPeer{
		input: input, output: output, maxFrameBytes: maxFrameBytes, maxPending: maxPending, handler: handler,
		pending: map[string]*pendingCall{}, active: map[string]*activeCall{}, closed: make(chan struct{}),
	}
	go func() { p.Close(p.readFrames()) }()
	return p
}

// OnClosed registers a one-shot listener for the `closed` event; it runs
// immediately when the peer already closed.
func (p *SshRpcPeer) OnClosed(listener func(error)) {
	p.mu.Lock()
	if p.failure != nil {
		failure := p.failure
		p.mu.Unlock()
		listener(failure)
		return
	}
	p.listeners = append(p.listeners, listener)
	p.mu.Unlock()
}

// Done is closed once the peer closed.
func (p *SshRpcPeer) Done() <-chan struct{} { return p.closed }

// Failure is the closing error, nil while open.
func (p *SshRpcPeer) Failure() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.failure
}

// Call sends one request and validates its response with schema before
// exposing it to the caller.
func Call[T any](ctx context.Context, p *SshRpcPeer, method string, params any, schema Schema[T]) (T, error) {
	var zero T
	raw, err := p.Request(ctx, method, params)
	if err != nil {
		return zero, err
	}
	return schema(raw)
}

func (p *SshRpcPeer) atCapacity(class string, count int) bool {
	limit, ok := managementLimits[class]
	if !ok {
		limit = p.maxPending
	}
	return count >= limit
}

func (p *SshRpcPeer) countPending(class string) int {
	count := 0
	for _, call := range p.pending {
		if call.class == class {
			count++
		}
	}
	return count
}

func (p *SshRpcPeer) countActive(class string) int {
	count := 0
	for _, call := range p.active {
		if call.class == class {
			count++
		}
	}
	return count
}

// Request sends one request; cancellation through ctx rejects without
// rollback of remote effects. The raw JSON result is returned unvalidated
// (see Call).
func (p *SshRpcPeer) Request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	p.mu.Lock()
	if p.failure != nil {
		failure := p.failure
		p.mu.Unlock()
		return nil, failure
	}
	class := requestClass(method)
	if p.atCapacity(class, p.countPending(class)) {
		p.mu.Unlock()
		return nil, errors.New("SSH helper pending request limit reached")
	}
	id := string(crypto.RandomUUID())
	call := &pendingCall{result: make(chan reply, 1), class: class}
	p.pending[id] = call
	p.mu.Unlock()

	sent, err := p.send(requestFrame{Type: "request", ID: id, Method: method, Params: params})
	if err != nil {
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
		return nil, err
	}
	go func() {
		if err := <-sent; err != nil {
			p.mu.Lock()
			if p.pending[id] == call {
				delete(p.pending, id)
			}
			p.mu.Unlock()
			select {
			case call.result <- reply{err: err}:
			default:
			}
		}
	}()
	select {
	case r := <-call.result:
		return r.value, r.err
	case <-ctx.Done():
		// Keep the credit until the remote handler replies; cancellation does
		// not mean its resource cleanup has finished.
		if _, err := p.send(cancelFrame{Type: "cancel", ID: id}); err != nil {
			_ = err
		}
		select {
		case r := <-call.result:
			if r.err != nil {
				return nil, r.err
			}
		default:
		}
		return nil, errors.New("SSH operation cancelled; a completed remote mutation is not rolled back")
	}
}

// Close fails pending operations and aborts remote handlers without
// claiming rollback; a nil err is the default connection-lost error.
func (p *SshRpcPeer) Close(err error) {
	if err == nil {
		err = errors.New("SSH connection lost; remote operation outcome and cleanup are unknown")
	}
	p.mu.Lock()
	if p.failure != nil {
		p.mu.Unlock()
		return
	}
	p.failure = err
	pending := p.pending
	active := p.active
	p.pending = map[string]*pendingCall{}
	p.active = map[string]*activeCall{}
	listeners := p.listeners
	p.listeners = nil
	close(p.closed)
	p.mu.Unlock()
	for _, call := range pending {
		select {
		case call.result <- reply{err: err}:
		default:
		}
	}
	for _, call := range active {
		call.cancel(err)
	}
	if closer, ok := p.input.(io.Closer); ok {
		_ = closer.Close()
	}
	if closer, ok := p.output.(io.Closer); ok {
		_ = closer.Close()
	}
	for _, listener := range listeners {
		listener(err)
	}
}

// send queues one frame; the returned channel settles once it was written.
func (p *SshRpcPeer) send(value any) (<-chan error, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	body := bytes.TrimSuffix(buffer.Bytes(), []byte("\n"))
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failure != nil {
		return nil, p.failure
	}
	if len(body) > p.maxFrameBytes || p.queuedBytes+len(body)+4 > p.maxFrameBytes*2 {
		return nil, errQueueLimit
	}
	bytes := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(bytes, uint32(len(body)))
	copy(bytes[4:], body)
	item := &outbound{bytes: bytes, done: make(chan error, 1)}
	p.queuedBytes += len(bytes)
	p.queue = append(p.queue, item)
	if !p.writing {
		p.writing = true
		go p.writeLoop()
	}
	return item.done, nil
}

func (p *SshRpcPeer) writeLoop() {
	for {
		p.mu.Lock()
		if len(p.queue) == 0 {
			p.writing = false
			p.mu.Unlock()
			return
		}
		item := p.queue[0]
		p.queue = p.queue[1:]
		failure := p.failure
		p.mu.Unlock()
		err := failure
		if err == nil {
			_, err = p.output.Write(item.bytes)
		}
		p.mu.Lock()
		p.queuedBytes -= len(item.bytes)
		if err != nil && p.failure != nil {
			err = p.failure
		}
		p.mu.Unlock()
		if err != nil && failure == nil {
			p.Close(err)
			p.mu.Lock()
			err = p.failure
			p.mu.Unlock()
		}
		item.done <- err
	}
}

func (p *SshRpcPeer) readFrames() error {
	header := make([]byte, 4)
	for {
		if _, err := io.ReadFull(p.input, header); err != nil {
			switch {
			case errors.Is(err, io.EOF):
				return errors.New("SSH helper disconnected; outcome is unknown")
			case errors.Is(err, io.ErrUnexpectedEOF):
				return errors.New("SSH helper disconnected during a frame; outcome is unknown")
			}
			return err
		}
		size := binary.BigEndian.Uint32(header)
		if size == 0 || int64(size) > int64(p.maxFrameBytes) {
			return errInvalidFrameLength
		}
		payload := make([]byte, size)
		if _, err := io.ReadFull(p.input, payload); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return errors.New("SSH helper disconnected during a frame; outcome is unknown")
			}
			return err
		}
		f, err := parseFrame(payload)
		if err != nil {
			return err
		}
		if err := p.receive(f); err != nil {
			return err
		}
	}
}

func (p *SshRpcPeer) receive(f frame) error {
	switch f.typ {
	case "result", "error":
		p.mu.Lock()
		call := p.pending[f.id]
		delete(p.pending, f.id)
		p.mu.Unlock()
		if call == nil {
			return nil // A cancelled request can still complete remotely.
		}
		var r reply
		if f.typ == "result" {
			r.value = f.value
			if r.value == nil {
				r.value = json.RawMessage("null")
			}
		} else {
			code := ""
			if f.err.Code != nil {
				code = *f.err.Code
			}
			r.err = NewRemoteOperationError(f.err.Message, code)
		}
		select {
		case call.result <- r:
		default:
		}
		return nil
	case "cancel":
		p.mu.Lock()
		call := p.active[f.id]
		p.mu.Unlock()
		if call != nil {
			call.cancel(errors.New("SSH caller cancelled the operation"))
		}
		return nil
	}
	class := requestClass(f.method)
	p.mu.Lock()
	if p.handler == nil || p.active[f.id] != nil || p.atCapacity(class, p.countActive(class)) {
		p.mu.Unlock()
		return errUnexpectedRequest
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	call := &activeCall{cancel: cancel, class: class}
	p.active[f.id] = call
	p.mu.Unlock()
	params := f.params
	if params == nil {
		params = json.RawMessage("null")
	}
	go func() {
		// The slot is released when the handler returns, not when its reply
		// has been flushed: a caller may issue its next request the instant
		// it observes this reply, which on a one-slot peer can precede the
		// queued write completion. Holding the slot across the write turned
		// that sequential request into an "excessive" one and closed the peer.
		value, err := p.handler(ctx, f.method, params)
		p.mu.Lock()
		if p.active[f.id] == call {
			delete(p.active, f.id)
		}
		p.mu.Unlock()
		cancel(nil)
		var out any
		if err != nil {
			out = errorFrame{Type: "error", ID: f.id, Error: errorToWire(err)}
		} else {
			if value == nil {
				value = json.RawMessage("null")
			}
			out = resultFrame{Type: "result", ID: f.id, Value: value}
		}
		sent, err := p.send(out)
		if err == nil {
			err = <-sent
		}
		if err != nil {
			p.Close(err)
		}
	}()
	return nil
}

// errorToWire is DSH's `{ name, message, code? }` projection; only string
// codes travel.
func errorToWire(err error) wireError {
	name := "Error"
	var named interface{ ErrorName() string }
	if errors.As(err, &named) {
		name = named.ErrorName()
	}
	out := wireError{Name: name, Message: err.Error()}
	if code, ok := dsherror.CodeOf(err); ok && code != "" {
		out.Code = &code
	}
	return out
}
