// Port of DSH packages/ptc-runtime/ptc-runtime-node/src/rpc.ts.
//
// birpc 4.2.0 over newline-delimited JSON on the bounded private process
// channel. The Go endpoint speaks birpc's wire shapes exactly: requests
// `{"m","a","t":"q","i"}` (notifications omit `i`), responses
// `{"t":"s","i","r"}` or `{"t":"s","i","e":{"message"}}`. Incoming messages
// are dispatched in order on the reader goroutine; a local method answers
// through its reply callback, possibly later. Outgoing lines go through one
// writer goroutine whose queued bytes stand in for Node's writableLength.

package ptcruntimenode

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"strings"
	"sync"
)

// Failure kinds reported by the RPC endpoint.
const (
	rpcFailureIO       = "io"
	rpcFailureClosed   = "closed"
	rpcFailureProtocol = "protocol"
)

// rpcMethod is one locally callable method. reply must be called at most
// once; for notifications it is a no-op.
type rpcMethod func(args []json.RawMessage, reply func(result any, err error))

type rpcPending struct {
	method string
	done   chan rpcReply
}

type rpcReply struct {
	result json.RawMessage
	err    error
}

// processRPC is one owned control endpoint (DSH `createProcessRpc`).
type processRPC struct {
	stream          io.ReadWriteCloser
	maxMessageBytes int
	functions       map[string]rpcMethod
	failure         func(err error, kind string)

	mu      sync.Mutex
	closed  bool
	pending map[string]*rpcPending
	queue   [][]byte
	queued  int
	wake    chan struct{}

	readerDone chan struct{}
}

const nanoidAlphabet = "useandom-26T198340PX75pxJACKVERYMINDBUSHWOLF_GQZbfghjklqvwyzrict"

func nanoid() string {
	var id [21]byte
	for index := range id {
		id[index] = nanoidAlphabet[rand.IntN(64)]
	}
	return string(id[:])
}

// newProcessRPC connects typed methods over one control endpoint; execution
// owns all deadlines. failure receives the first I/O error, peer closure or
// malformed-message failure after the endpoint closes.
func newProcessRPC(stream io.ReadWriteCloser, maxMessageBytes int, functions map[string]rpcMethod, failure func(err error, kind string)) *processRPC {
	rpc := &processRPC{
		stream: stream, maxMessageBytes: maxMessageBytes, functions: functions, failure: failure,
		pending: map[string]*rpcPending{}, wake: make(chan struct{}, 1), readerDone: make(chan struct{}),
	}
	go rpc.writeLoop()
	go rpc.readLoop()
	return rpc
}

// Closed reports DSH `$closed`.
func (r *processRPC) Closed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closed
}

// Close is DSH `$close()`: it rejects outstanding calls and destroys the stream.
func (r *processRPC) Close() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	pending := r.pending
	r.pending = map[string]*rpcPending{}
	r.queue, r.queued = nil, 0
	r.mu.Unlock()
	for _, call := range pending {
		call.done <- rpcReply{err: fmt.Errorf(`[birpc] rpc is closed, cannot call "%s"`, call.method)}
	}
	_ = r.stream.Close()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *processRPC) fail(err error, kind string) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()
	r.Close()
	r.failure(err, kind)
}

// post enqueues one serialized line (DSH `post`).
func (r *processRPC) post(line []byte) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	if r.queued+len(line) > r.maxMessageBytes {
		r.mu.Unlock()
		r.fail(fmt.Errorf("control output exceeds %d queued bytes", r.maxMessageBytes), rpcFailureProtocol)
		return
	}
	r.queue = append(r.queue, line)
	r.queued += len(line)
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *processRPC) writeLoop() {
	for {
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			return
		}
		if len(r.queue) == 0 {
			r.mu.Unlock()
			<-r.wake
			continue
		}
		line := r.queue[0]
		r.mu.Unlock()
		_, err := r.stream.Write(line)
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			return
		}
		r.queue = r.queue[1:]
		r.queued -= len(line)
		r.mu.Unlock()
		if err != nil {
			r.fail(err, rpcFailureIO)
			return
		}
	}
}

type rpcErrorEnvelope struct {
	Message any `json:"message"`
}

func (r *processRPC) serialize(message any) []byte {
	return append(marshalJS(message), '\n')
}

// Call sends a request and returns its reply channel (DSH `rpc.method(...)`).
func (r *processRPC) Call(method string, args ...any) <-chan rpcReply {
	done := make(chan rpcReply, 1)
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		done <- rpcReply{err: fmt.Errorf(`[birpc] rpc is closed, cannot call "%s"`, method)}
		return done
	}
	id := nanoid()
	r.pending[id] = &rpcPending{method: method, done: done}
	r.mu.Unlock()
	if args == nil {
		args = []any{}
	}
	r.post(r.serialize(struct {
		M string `json:"m"`
		A []any  `json:"a"`
		T string `json:"t"`
		I string `json:"i"`
	}{method, args, "q", id}))
	return done
}

// Event sends a notification without a response identifier.
func (r *processRPC) Event(method string, args ...any) error {
	if r.Closed() {
		return fmt.Errorf(`[birpc] rpc is closed, cannot call "%s"`, method)
	}
	if args == nil {
		args = []any{}
	}
	r.post(r.serialize(struct {
		M string `json:"m"`
		A []any  `json:"a"`
		T string `json:"t"`
	}{method, args, "q"}))
	return nil
}

func errorMessage(err error) string { return err.Error() }

func (r *processRPC) respond(id json.RawMessage, result any, err error) {
	if err != nil {
		r.post(r.serialize(struct {
			T string           `json:"t"`
			I json.RawMessage  `json:"i"`
			E rpcErrorEnvelope `json:"e"`
		}{"s", id, rpcErrorEnvelope{Message: errorMessage(err)}}))
		return
	}
	if result == nil {
		r.post(r.serialize(struct {
			T string          `json:"t"`
			I json.RawMessage `json:"i"`
		}{"s", id}))
		return
	}
	r.post(r.serialize(struct {
		T string          `json:"t"`
		I json.RawMessage `json:"i"`
		R any             `json:"r"`
	}{"s", id, result}))
}

// receive handles one complete line (DSH birpc `onMessage`).
func (r *processRPC) receive(line []byte) error {
	var message map[string]json.RawMessage
	if err := json.Unmarshal(line, &message); err != nil {
		return err
	}
	var kind string
	_ = json.Unmarshal(message["t"], &kind)
	// birpc answers when `i` is truthy and echoes it unchanged.
	rawID, hasID := message["i"]
	if hasID && isFalsyJSON(rawID) {
		hasID = false
	}
	if kind == "q" {
		var methodValue any
		_ = json.Unmarshal(message["m"], &methodValue)
		method, isString := methodValue.(string)
		var optional any
		_ = json.Unmarshal(message["o"], &optional)
		reply := func(result any, err error) {
			if !hasID {
				return
			}
			r.mu.Lock()
			closed := r.closed
			r.mu.Unlock()
			if closed {
				return
			}
			r.respond(rawID, result, err)
		}
		fn, own := r.functions[method]
		if !isString || !own {
			if optional != nil && optional != false {
				reply(nil, nil)
				return nil
			}
			reply(nil, fmt.Errorf(`[birpc] function "%s" not found`, jsString(methodValue)))
			return nil
		}
		if r.Closed() {
			return nil
		}
		var args []json.RawMessage
		rawArgs := bytes.TrimSpace(message["a"])
		if len(rawArgs) > 0 && rawArgs[0] == '[' {
			if err := json.Unmarshal(rawArgs, &args); err != nil {
				return err
			}
		} else if len(rawArgs) > 0 && rawArgs[0] != '{' && string(rawArgs) != "null" {
			reply(nil, errors.New("CreateListFromArrayLike called on non-object"))
			return nil
		}
		fn(args, reply)
		return nil
	}
	var id string
	if !hasID || json.Unmarshal(rawID, &id) != nil {
		return nil
	}
	r.mu.Lock()
	call := r.pending[id]
	delete(r.pending, id)
	r.mu.Unlock()
	if call == nil {
		return nil
	}
	var envelope struct {
		Message any `json:"message"`
	}
	if rawError, ok := message["e"]; ok && len(rawError) > 0 && !isFalsyJSON(rawError) {
		_ = json.Unmarshal(rawError, &envelope)
		call.done <- rpcReply{err: errors.New(jsString(envelope.Message))}
		return nil
	}
	call.done <- rpcReply{result: message["r"]}
	return nil
}

func isFalsyJSON(raw json.RawMessage) bool {
	switch strings.TrimSpace(string(raw)) {
	case "null", "false", "0", `""`:
		return true
	}
	return false
}

// jsString renders a decoded JSON value like JavaScript's String(value).
func jsString(value any) string {
	switch v := value.(type) {
	case nil:
		return "undefined"
	case string:
		return v
	case bool:
		if v {
			return "true"
		}
		return "false"
	case float64:
		return formatJSNumber(v)
	case []any:
		parts := make([]string, len(v))
		for index, item := range v {
			if item != nil {
				parts[index] = jsString(item)
			}
		}
		return strings.Join(parts, ",")
	default:
		return "[object Object]"
	}
}

func (r *processRPC) readLoop() {
	defer close(r.readerDone)
	var parts []byte
	size := 0
	buffer := func(part []byte) error {
		if size == 0 && len(part) > 0 && part[0] != '{' {
			return errors.New("control message is not a JSON object; the Node bootstrap may be from another release")
		}
		size += len(part)
		if size > r.maxMessageBytes {
			return fmt.Errorf("RPC message exceeds %d bytes", r.maxMessageBytes)
		}
		parts = append(parts, part...)
		return nil
	}
	chunk := make([]byte, 64*1024)
	for {
		n, err := r.stream.Read(chunk)
		if n > 0 {
			data := chunk[:n]
			for {
				end := bytes.IndexByte(data, '\n')
				if end == -1 {
					break
				}
				if failure := buffer(data[:end]); failure != nil {
					r.fail(failure, rpcFailureProtocol)
					return
				}
				line := bytes.ToValidUTF8(parts, []byte("�"))
				parts, size = nil, 0
				data = data[end+1:]
				if failure := r.receive(line); failure != nil {
					r.fail(failure, rpcFailureProtocol)
					return
				}
				if r.Closed() {
					return
				}
			}
			if failure := buffer(data); failure != nil {
				r.fail(failure, rpcFailureProtocol)
				return
			}
		}
		if err != nil {
			if r.Closed() {
				return
			}
			if errors.Is(err, io.EOF) {
				if size == 0 {
					r.fail(errors.New("control channel ended before the program settled"), rpcFailureClosed)
				} else {
					r.fail(errors.New("incomplete RPC message"), rpcFailureProtocol)
				}
				return
			}
			r.fail(err, rpcFailureIO)
			return
		}
	}
}
