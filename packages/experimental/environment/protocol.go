// Port of DSH packages/experimental/environment/src/protocol.ts.
//
// Length-prefixed frames shared by the execution environment service and its
// daemon, and the hash that names a run's definition on both sides. A message
// whose encoding exceeds the frame limit travels as `part` frames that the
// receiver reassembles; parts of different messages may interleave, and the
// messages a peer sends as parts at one time fit the message limit together.
//
// Go mapping (PARITY.md): `AbortSignal` is `context.Context` with
// `context.Cause`, `PromiseWithResolvers` is a one-shot channel, and the
// per-frame write tail is a mutex plus a direct write.

package environment

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"sync"
	"time"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// ProtocolVersion is the wire version checked by the `auth` request that opens
// every connection (DSH `ENVIRONMENT_PROTOCOL_VERSION`).
const ProtocolVersion = 3

// MinLimitBytes is the smallest `maxFrameBytes` and `maxMessageBytes` a
// connection accepts, so that every `part` frame carries message bytes and
// every handshake message fits (DSH `MIN_LIMIT_BYTES`).
const MinLimitBytes = 1024

// HandshakeLimits are the bounds a daemon applies to a connection until its
// `auth` request sets the host's limits: one small outstanding request.
var HandshakeLimits = RpcLimits{MaxFrameBytes: 64 * 1024, MaxMessageBytes: 64 * 1024, MaxPending: 1, CancelGraceMs: 10_000}

// cancelledMessage is DSH's `CANCELLED` text: the error a request answered with
// after its requester cancelled it.
const cancelledMessage = "Execution environment request cancelled by its caller"

// errorFrameFields is DSH's `ERROR_FRAME_FIELDS`: bytes an error frame needs
// besides its name and message.
const errorFrameFields = 128

// RunDefinition is what a `run` request names by hash and a daemon keeps per
// connection: a function source and its origin method names.
type RunDefinition struct {
	// Source is the source text of the function (Go: the definition's
	// registered label, see Function.Source).
	Source string
	// Methods are the names of the `env.origin` methods its runs expose, in
	// order.
	Methods []string
}

// DefinitionHash names a definition on a connection; the host and the daemon
// compute it alike: the SHA-256 hex digest of the JSON encoding of
// `[source, methods]`.
func DefinitionHash(definition RunDefinition) string {
	methods := make([]Value, len(definition.Methods))
	for i, method := range definition.Methods {
		methods[i] = method
	}
	sum := sha256.Sum256([]byte(sf.Stringify([]Value{definition.Source, methods})))
	return hex.EncodeToString(sum[:])
}

// RpcLimits bounds every frame, every message and concurrently served
// requests (DSH `RpcLimits`).
type RpcLimits struct {
	// MaxFrameBytes is the largest frame payload, without its 4-byte length
	// prefix; at least MinLimitBytes and at most MaxMessageBytes.
	MaxFrameBytes int
	// MaxMessageBytes is the largest message encoding either peer may send, in
	// one frame or as `part` frames, and the largest total of the encodings a
	// peer sends as parts at one time.
	MaxMessageBytes int
	// MaxPending is the largest number of outstanding requests in each
	// direction.
	MaxPending int
	// CancelGraceMs is the time the other peer has to answer a cancelled
	// request before this peer closes the connection.
	CancelGraceMs int
}

// RemoteFailure is what a remote function threw: its error's name and message,
// and its `code` when that is a string (DSH `EnvironmentRemoteFailure`).
type RemoteFailure struct {
	// Name is the error's name, such as `TypeError`.
	Name string
	// Message is the error's message.
	Message string
	// Code is a string code, such as an errno name; "" means absent.
	Code string
}

// Error renders the failure as its message (the JavaScript `error.message`).
func (f RemoteFailure) Error() string { return f.Message }

// RemoteRequestError reports that the other peer reported a failure for one
// request (DSH `RemoteRequestError`).
type RemoteRequestError struct {
	// Failure is the remote error's name, message and optional code.
	Failure RemoteFailure
}

// Error implements error with the remote message, like DSH's `super(failure.message)`.
func (e *RemoteRequestError) Error() string { return e.Failure.Message }

// ErrorName is the remote error's name (DSH sets `this.name = failure.name`).
func (e *RemoteRequestError) ErrorName() string { return e.Failure.Name }

// ErrorCode returns the remote error's string code, or "" when absent.
func (e *RemoteRequestError) ErrorCode() string { return e.Failure.Code }

// RpcNotSentError reports that a request was refused because the peer had
// already closed; it was never sent.
type RpcNotSentError struct {
	// Message is the reason the peer closed.
	Message string
	// Cause is the close reason.
	Cause error
}

// Error implements error.
func (e *RpcNotSentError) Error() string { return e.Message }

// Unwrap exposes the close reason.
func (e *RpcNotSentError) Unwrap() error { return e.Cause }

// ErrorName implements the DSH error name.
func (*RpcNotSentError) ErrorName() string { return "RpcNotSentError" }

// RpcDisconnectedError reports that the other peer closed its stream at a
// frame boundary.
type RpcDisconnectedError struct{}

// Error returns DSH's text.
func (*RpcDisconnectedError) Error() string {
	return "Execution environment peer disconnected; the outcome of pending requests is unknown"
}

// ErrorName implements the DSH error name.
func (*RpcDisconnectedError) ErrorName() string { return "RpcDisconnectedError" }

// RpcHandler serves one request from the other peer. It returns a value the
// clone supports; `sf.Undefined` is preserved. A cancelled request gets a
// cancelled context.
type RpcHandler func(ctx context.Context, method string, params Value) (Value, error)

// failureOf describes a thrown error for an error frame (DSH `failureOf`).
func failureOf(err error) RemoteFailure {
	if err == nil {
		return RemoteFailure{Name: "Error", Message: "Execution environment request failed with a value that cannot be described"}
	}
	name := "Error"
	if named, ok := err.(interface{ ErrorName() string }); ok {
		if value := named.ErrorName(); value != "" {
			name = value
		}
	}
	failure := RemoteFailure{Name: name, Message: err.Error()}
	if coded, ok := err.(interface{ ErrorCode() string }); ok {
		failure.Code = coded.ErrorCode()
	}
	return failure
}

// partOverheadBytes is the byte count of a `part` frame besides its data, for
// the largest id and size and a five-byte data length. Measured on first use.
var (
	partOverheadOnce sync.Once
	partOverhead     int
)

func partOverheadBytes() int {
	partOverheadOnce.Do(func() {
		probe := NewObject(
			"type", "part",
			"id", float64(9007199254740991),
			"reply", false,
			"size", float64(9007199254740991),
			"data", []byte{},
		)
		encoded, err := Serialize(probe)
		if err != nil {
			partOverhead = 4
			return
		}
		partOverhead = len(encoded) + 4
	})
	return partOverhead
}

// MinPartBytes is the smallest data of a `part` frame other than the last part
// of its message (DSH `minPartBytes`).
func MinPartBytes() int { return MinLimitBytes - partOverheadBytes() }

// frame is one decoded wire frame.
type frame struct {
	kind   string // request | result | error | cancel | part
	id     uint64
	method string
	params Value
	value  Value
	fail   RemoteFailure
	reply  bool
	size   int
	data   []byte
}

// incoming is a message whose `part` frames are still arriving.
type incoming struct {
	size     int
	received int
	// pieces are the slices received so far; nil once the reply's request was
	// cancelled, after which later slices are only counted.
	pieces [][]byte
}

// queuedSend is a message waiting until the messages its peer sends as parts
// leave room for it.
type queuedSend struct {
	size    int
	turn    chan struct{}
	once    sync.Once
	granted bool
}

func (q *queuedSend) resolve() { q.once.Do(func() { close(q.turn) }) }

// pendingCall is one outstanding request.
type pendingCall struct {
	done   chan struct{}
	value  Value
	err    error
	settle sync.Once
}

func (p *pendingCall) resolve(value Value) {
	p.settle.Do(func() {
		p.value = value
		close(p.done)
	})
}

func (p *pendingCall) reject(err error) {
	p.settle.Do(func() {
		p.err = err
		close(p.done)
	})
}

// RpcPeer is one symmetric request peer. A closed peer rejects every pending
// request and aborts every served request; it never reconnects or replays a
// request.
type RpcPeer struct {
	input   io.Reader
	output  io.Writer
	handler RpcHandler

	// lifetime is cancelled when the peer closes; served requests derive
	// their contexts from it.
	lifetime   context.Context
	lifecycle  context.CancelCauseFunc
	closed     chan struct{}
	closeOnce  sync.Once
	failureMu  sync.Mutex
	failure    error
	limitsMu   sync.Mutex
	limits     RpcLimits
	writeMu    sync.Mutex
	mu         sync.Mutex
	pending    map[uint64]*pendingCall
	deadlines  map[uint64]*time.Timer
	served     map[uint64]context.CancelFunc
	partialReq map[uint64]*incoming
	partialRep map[uint64]*incoming
	retained   int
	splitting  int
	queued     []*queuedSend
	nextID     uint64
}

// NewRpcPeer starts reading frames from input and writing frames to output.
// A nil handler rejects every inbound request.
func NewRpcPeer(input io.Reader, output io.Writer, limits RpcLimits, handler RpcHandler) *RpcPeer {
	lifetime, cancel := context.WithCancelCause(context.Background())
	peer := &RpcPeer{
		input:      input,
		output:     output,
		handler:    handler,
		lifetime:   lifetime,
		lifecycle:  cancel,
		closed:     make(chan struct{}),
		limits:     limits,
		pending:    map[uint64]*pendingCall{},
		deadlines:  map[uint64]*time.Timer{},
		served:     map[uint64]context.CancelFunc{},
		partialReq: map[uint64]*incoming{},
		partialRep: map[uint64]*incoming{},
		nextID:     1,
	}
	go func() {
		err := peer.read()
		if err == nil {
			peer.Close(&RpcDisconnectedError{})
			return
		}
		peer.Close(err)
	}()
	return peer
}

// Failed reports whether the peer has closed; every later request fails.
func (p *RpcPeer) Failed() bool {
	p.failureMu.Lock()
	defer p.failureMu.Unlock()
	return p.failure != nil
}

// Closed is closed once the peer fails or is closed.
func (p *RpcPeer) Closed() <-chan struct{} { return p.closed }

// Failure is the close reason, or nil while the peer is open.
func (p *RpcPeer) Failure() error {
	p.failureMu.Lock()
	defer p.failureMu.Unlock()
	return p.failure
}

// SetLimits replaces the bounds for later frames and requests, as a daemon
// does once `auth` has set the host's limits.
func (p *RpcPeer) SetLimits(limits RpcLimits) {
	p.limitsMu.Lock()
	p.limits = limits
	p.limitsMu.Unlock()
}

func (p *RpcPeer) currentLimits() RpcLimits {
	p.limitsMu.Lock()
	defer p.limitsMu.Unlock()
	return p.limits
}

// Request sends one request and returns the unvalidated result.
//
// A cancelled ctx rejects the request; once sent, the request keeps its pending
// slot until the other peer answers, and the peer closes if the answer takes
// longer than `cancelGraceMs`.
func (p *RpcPeer) Request(ctx context.Context, method string, params Value) (Value, error) {
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	if failure := p.Failure(); failure != nil {
		return nil, &RpcNotSentError{Message: failure.Error(), Cause: failure}
	}
	limits := p.currentLimits()
	p.mu.Lock()
	if len(p.pending) >= limits.MaxPending {
		p.mu.Unlock()
		return nil, errors.New("Execution environment pending request limit reached")
	}
	id := p.nextID
	p.nextID++
	call := &pendingCall{done: make(chan struct{})}
	p.pending[id] = call
	p.mu.Unlock()

	message := NewObject("type", "request", "id", float64(id), "method", method, "params", params)
	payload, err := p.encode(message)
	if err != nil {
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
		return nil, err
	}
	sent := make(chan struct{})
	var sentOnce sync.Once
	markSent := func() { sentOnce.Do(func() { close(sent) }) }
	sendingCtx, cancelSending := context.WithCancel(context.Background())
	go func() {
		_ = p.transmit(sendingCtx, id, false, payload, markSent)
	}()
	select {
	case <-call.done:
		cancelSending()
		return call.value, call.err
	case <-ctx.Done():
		// The request is cancelled: reject it, stop queueing further parts, and
		// free or keep its slot as DSH decides.
		cancelSending()
		cause := context.Cause(ctx)
		if cause == nil {
			cause = context.Canceled
		}
		call.reject(cause)
		wasSent := false
		select {
		case <-sent:
			wasSent = true
		default:
		}
		if !wasSent {
			p.mu.Lock()
			if p.pending[id] == call {
				delete(p.pending, id)
			}
			p.mu.Unlock()
			return call.value, call.err
		}
		p.mu.Lock()
		if reply, ok := p.partialRep[id]; ok {
			p.dropLocked(p.partialRep, id)
			p.discardLocked(reply)
		}
		p.mu.Unlock()
		grace := time.Duration(limits.CancelGraceMs) * time.Millisecond
		timer := time.AfterFunc(grace, func() {
			p.Close(fmt.Errorf("Execution environment peer did not stop a cancelled request within %d ms", limits.CancelGraceMs))
		})
		p.mu.Lock()
		p.deadlines[id] = timer
		p.mu.Unlock()
		p.post(frame{kind: "cancel", id: id})
		return call.value, call.err
	}
}

// Close rejects pending requests, aborts served requests, drops partially
// received messages and closes both streams. Idempotent.
func (p *RpcPeer) Close(err error) {
	if err == nil {
		err = errors.New("Execution environment peer closed")
	}
	p.closeOnce.Do(func() {
		p.failureMu.Lock()
		p.failure = err
		p.failureMu.Unlock()
		p.mu.Lock()
		pending := p.pending
		p.pending = map[uint64]*pendingCall{}
		deadlines := p.deadlines
		p.deadlines = map[uint64]*time.Timer{}
		served := p.served
		p.served = map[uint64]context.CancelFunc{}
		queued := p.queued
		p.queued = nil
		p.partialReq = map[uint64]*incoming{}
		p.partialRep = map[uint64]*incoming{}
		p.retained = 0
		p.mu.Unlock()
		for _, call := range pending {
			call.reject(err)
		}
		for _, timer := range deadlines {
			timer.Stop()
		}
		for _, cancel := range served {
			cancel()
		}
		p.lifecycle(err)
		for _, entry := range queued {
			entry.resolve()
		}
		if closer, ok := p.input.(io.Closer); ok {
			_ = closer.Close()
		}
		if closer, ok := p.output.(io.Closer); ok {
			_ = closer.Close()
		}
		close(p.closed)
	})
}

// encode serializes one message for the wire, refusing values the clone cannot
// copy and messages over `maxMessageBytes`.
func (p *RpcPeer) encode(message *Object) ([]byte, error) {
	payload, err := Serialize(message)
	if err != nil {
		return nil, fmt.Errorf("Execution environment cannot send a value that structured clone does not support: %w", err)
	}
	limits := p.currentLimits()
	if len(payload) > limits.MaxMessageBytes {
		return nil, fmt.Errorf("Execution environment message of %d bytes exceeds maxMessageBytes (%d)", len(payload), limits.MaxMessageBytes)
	}
	return payload, nil
}

// transmit queues an encoded message as one frame, or as `part` frames when it
// exceeds `maxFrameBytes`. A message sent as parts first waits until the
// messages this peer is sending as parts leave room for it within
// `maxMessageBytes`.
func (p *RpcPeer) transmit(ctx context.Context, id uint64, reply bool, payload []byte, started func()) error {
	limits := p.currentLimits()
	if len(payload) <= limits.MaxFrameBytes {
		started()
		return p.writeFrame(payload)
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	held := true
	if waiting := p.reserve(len(payload), ctx); waiting != nil {
		held = false
		stop := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
				p.cancelQueued(waiting)
			case <-stop:
			}
		}()
		select {
		case <-waiting.turn:
		case <-p.closed:
			close(stop)
			return p.Failure()
		case <-ctx.Done():
			close(stop)
			p.mu.Lock()
			granted := waiting.granted
			p.mu.Unlock()
			if !granted {
				return context.Cause(ctx)
			}
			held = true
		}
		close(stop)
		p.mu.Lock()
		held = held || waiting.granted
		p.mu.Unlock()
	}
	if err := context.Cause(ctx); err != nil {
		if held {
			p.releaseRoom(len(payload))
		}
		return err
	}
	if held {
		defer p.releaseRoom(len(payload))
	}
	room := limits.MaxFrameBytes - partOverheadBytes()
	if room < 1 {
		room = 1
	}
	first := true
	for offset := 0; offset < len(payload); offset += room {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		if failure := p.Failure(); failure != nil {
			return failure
		}
		if first {
			started()
			first = false
		}
		end := offset + room
		if end > len(payload) {
			end = len(payload)
		}
		part := NewObject(
			"type", "part",
			"id", float64(id),
			"reply", reply,
			"size", float64(len(payload)),
			"data", append([]byte(nil), payload[offset:end]...),
		)
		if err := p.writeObject(part); err != nil {
			return err
		}
	}
	return nil
}

// releaseRoom returns the room a sent-as-parts message held.
func (p *RpcPeer) releaseRoom(size int) {
	p.mu.Lock()
	p.splitting -= size
	p.mu.Unlock()
	p.admitQueued()
}

// cancelQueued stops waiting for room before the message's first part.
func (p *RpcPeer) cancelQueued(entry *queuedSend) {
	p.mu.Lock()
	index := -1
	for i, candidate := range p.queued {
		if candidate == entry {
			index = i
			break
		}
	}
	if index < 0 {
		p.mu.Unlock()
		return
	}
	p.queued = append(p.queued[:index], p.queued[index+1:]...)
	p.mu.Unlock()
	entry.resolve()
	p.admitQueued()
}

// reserve takes room for a message to send as parts, in the order messages
// arrive. A nil return means the room was taken at once.
func (p *RpcPeer) reserve(size int, ctx context.Context) *queuedSend {
	limits := p.currentLimits()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.queued) == 0 && p.splitting+size <= limits.MaxMessageBytes {
		p.splitting += size
		return nil
	}
	entry := &queuedSend{size: size, turn: make(chan struct{})}
	p.queued = append(p.queued, entry)
	return entry
}

// admitQueued gives room to the waiting messages that fit, in order.
func (p *RpcPeer) admitQueued() {
	limits := p.currentLimits()
	p.mu.Lock()
	ready := make([]*queuedSend, 0, len(p.queued))
	for len(p.queued) > 0 {
		next := p.queued[0]
		if p.splitting+next.size > limits.MaxMessageBytes {
			break
		}
		p.queued = p.queued[1:]
		p.splitting += next.size
		next.granted = true
		ready = append(ready, next)
	}
	p.mu.Unlock()
	for _, entry := range ready {
		entry.resolve()
	}
}

// post queues a frame that must fit in one: a cancellation, or an error
// answering a request.
func (p *RpcPeer) post(f frame) {
	var message *Object
	switch f.kind {
	case "cancel":
		message = NewObject("type", "cancel", "id", float64(f.id))
	case "error":
		message = NewObject("type", "error", "id", float64(f.id), "error", failureObject(f.fail))
	default:
		return
	}
	payload, err := Serialize(message)
	if err != nil {
		return
	}
	limits := p.currentLimits()
	if f.kind != "error" || len(payload) <= limits.MaxFrameBytes {
		_ = p.writeFrame(payload)
		return
	}
	// Each text takes at most two bytes per UTF-16 code unit;
	// ERROR_FRAME_FIELDS bytes hold the rest of the frame.
	room := (limits.MaxFrameBytes - errorFrameFields) / 4
	cut := func(text string) string {
		if len(text) <= room {
			return text
		}
		return truncateRunes(text, room-1) + "…"
	}
	trimmed := NewObject("type", "error", "id", float64(f.id),
		"error", failureObject(RemoteFailure{Name: cut(f.fail.Name), Message: cut(f.fail.Message), Code: f.fail.Code}))
	if encoded, err := Serialize(trimmed); err == nil {
		_ = p.writeFrame(encoded)
	}
}

// failureObject renders a remote failure as a wire object.
func failureObject(failure RemoteFailure) Value {
	object := NewObject("name", failure.Name, "message", failure.Message)
	if failure.Code != "" {
		object.Set("code", failure.Code)
	}
	return object
}

func (p *RpcPeer) writeObject(object *Object) error {
	payload, err := Serialize(object)
	if err != nil {
		return err
	}
	return p.writeFrame(payload)
}

// writeFrame queues one frame behind earlier frames.
func (p *RpcPeer) writeFrame(payload []byte) error {
	if p.Failed() {
		return nil
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	header := make([]byte, 4)
	binary.BigEndian.PutUint32(header, uint32(len(payload)))
	if _, err := p.output.Write(header); err != nil {
		p.Close(err)
		return err
	}
	if _, err := p.output.Write(payload); err != nil {
		p.Close(err)
		return err
	}
	return nil
}

// read consumes frames until the input ends or the protocol fails.
func (p *RpcPeer) read() error {
	header := make([]byte, 4)
	for {
		if _, err := io.ReadFull(p.input, header); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			if errors.Is(err, io.ErrUnexpectedEOF) {
				return errors.New("Execution environment peer disconnected during a frame; the outcome of pending requests is unknown")
			}
			return err
		}
		// Every frame of protocol 2 and earlier was a JSON object on one line.
		if header[0] == '{' {
			return fmt.Errorf("Execution environment peer sent newline-delimited JSON, which protocol 2 and earlier use; this peer speaks protocol %d", ProtocolVersion)
		}
		size := int(binary.BigEndian.Uint32(header))
		limits := p.currentLimits()
		if size == 0 || size > limits.MaxFrameBytes {
			return fmt.Errorf("Execution environment peer sent a frame of %d bytes; frames hold 1 to %d bytes", size, limits.MaxFrameBytes)
		}
		payload := make([]byte, size)
		if _, err := io.ReadFull(p.input, payload); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return errors.New("Execution environment peer disconnected during a frame; the outcome of pending requests is unknown")
			}
			return err
		}
		decoded, err := Deserialize(payload)
		if err != nil {
			return fmt.Errorf("Execution environment peer sent an undecodable frame: %w", err)
		}
		decodedFrame, err := parseFrame(decoded)
		if err != nil {
			return err
		}
		if decodedFrame.kind != "part" && size > p.currentLimits().MaxMessageBytes {
			return fmt.Errorf("Execution environment peer sent a message of %d bytes, over maxMessageBytes (%d)", size, p.currentLimits().MaxMessageBytes)
		}
		if err := p.receive(decodedFrame); err != nil {
			return err
		}
	}
}

// receive dispatches one frame.
func (p *RpcPeer) receive(f frame) error {
	switch f.kind {
	case "part":
		return p.assemble(f)
	case "result", "error":
		// An error also ends an answer whose remaining parts its sender stopped
		// sending.
		p.mu.Lock()
		if reply, ok := p.partialRep[f.id]; ok {
			p.dropLocked(p.partialRep, f.id)
			p.discardLocked(reply)
		}
		pending := p.settleLocked(f.id)
		p.mu.Unlock()
		if pending == nil {
			return nil
		}
		if f.kind == "result" {
			pending.resolve(f.value)
		} else {
			pending.reject(&RemoteRequestError{Failure: f.fail})
		}
		return nil
	case "cancel":
		p.mu.Lock()
		dropped := false
		if request, ok := p.partialReq[f.id]; ok {
			p.dropLocked(p.partialReq, f.id)
			p.discardLocked(request)
			dropped = true
		}
		cancel := p.served[f.id]
		p.mu.Unlock()
		if dropped {
			p.post(frame{kind: "error", id: f.id, fail: RemoteFailure{Name: "Error", Message: cancelledMessage}})
		} else if cancel != nil {
			cancel()
		}
		return nil
	case "request":
		return p.serve(f)
	default:
		return fmt.Errorf("Execution environment peer sent an unknown frame")
	}
}

// assemble collects one `part` frame; a completed message is validated and
// received like a single frame.
func (p *RpcPeer) assemble(f frame) error {
	limits := p.currentLimits()
	p.mu.Lock()
	partial := p.partialReq
	if f.reply {
		partial = p.partialRep
	}
	current := partial[f.id]
	if current == nil && f.size > limits.MaxMessageBytes {
		p.mu.Unlock()
		return fmt.Errorf("Execution environment peer sent a message of %d bytes, over maxMessageBytes (%d)", f.size, limits.MaxMessageBytes)
	}
	received := len(f.data)
	if current != nil {
		received += current.received
		if f.size != current.size || received > f.size {
			p.mu.Unlock()
			return errors.New("Execution environment peer sent inconsistent message parts")
		}
	}
	if received < f.size && len(f.data) < MinPartBytes() {
		p.mu.Unlock()
		return fmt.Errorf("Execution environment peer sent a part of %d bytes before the last part of its message; such parts carry at least %d bytes", len(f.data), MinPartBytes())
	}
	if current == nil {
		if f.reply {
			// Answers to no outstanding request are ignored, as their single
			// frames are.
			if _, ok := p.pending[f.id]; !ok {
				p.mu.Unlock()
				return nil
			}
		} else if err := p.admitLocked(f.id); err != nil {
			p.mu.Unlock()
			return err
		}
		kept := !f.reply || p.deadlines[f.id] == nil
		if kept && p.retained+f.size > limits.MaxMessageBytes {
			p.mu.Unlock()
			return fmt.Errorf("Execution environment peer sent parts of messages totalling %d bytes at once, over maxMessageBytes (%d)", p.retained+f.size, limits.MaxMessageBytes)
		}
		if kept {
			p.retained += f.size
		}
		current = &incoming{size: f.size}
		if kept {
			current.pieces = [][]byte{}
		}
		partial[f.id] = current
	}
	current.received = received
	if current.pieces != nil {
		current.pieces = append(current.pieces, f.data)
	}
	if received < f.size {
		p.mu.Unlock()
		return nil
	}
	pieces := current.pieces
	p.dropLocked(partial, f.id)
	p.mu.Unlock()
	if pieces == nil {
		// The dropped answer of a cancelled request still frees its slot.
		p.mu.Lock()
		p.settleLocked(f.id)
		p.mu.Unlock()
		return nil
	}
	joined := joinPieces(pieces, f.size)
	decoded, err := Deserialize(joined)
	if err != nil {
		return fmt.Errorf("Execution environment peer sent an undecodable frame: %w", err)
	}
	message, err := parseFrame(decoded)
	if err != nil {
		return err
	}
	if message.id != f.id || (message.kind == "request") == f.reply {
		return errors.New("Execution environment peer sent inconsistent message parts")
	}
	return p.receive(message)
}

// dropLocked stops receiving a partially received message.
func (p *RpcPeer) dropLocked(partial map[uint64]*incoming, id uint64) bool {
	current, ok := partial[id]
	if !ok {
		return false
	}
	delete(partial, id)
	p.discardLocked(current)
	return true
}

// discardLocked stops keeping the parts of a partially received message.
func (p *RpcPeer) discardLocked(current *incoming) {
	if current.pieces != nil {
		p.retained -= current.size
	}
	current.pieces = nil
}

// settleLocked releases the slot and cancellation deadline of a request the
// other peer has answered.
func (p *RpcPeer) settleLocked(id uint64) *pendingCall {
	pending, ok := p.pending[id]
	if !ok {
		return nil
	}
	delete(p.pending, id)
	if timer, ok := p.deadlines[id]; ok {
		timer.Stop()
		delete(p.deadlines, id)
	}
	return pending
}

// admitLocked admits a request the other peer starts.
func (p *RpcPeer) admitLocked(id uint64) error {
	_, inUse := p.served[id]
	_, arriving := p.partialReq[id]
	if p.handler == nil || inUse || arriving || len(p.served)+len(p.partialReq) >= p.currentLimits().MaxPending {
		return errors.New("Execution environment peer sent an unexpected or excessive request")
	}
	return nil
}

// serve runs the handler for one inbound request and transmits its answer.
func (p *RpcPeer) serve(f frame) error {
	p.mu.Lock()
	if err := p.admitLocked(f.id); err != nil {
		p.mu.Unlock()
		return err
	}
	ctx, cancel := context.WithCancelCause(p.lifetime)
	p.served[f.id] = func() { cancel(errors.New(cancelledMessage)) }
	p.mu.Unlock()
	handler := p.handler
	go func() {
		var answer *Object
		value, err := handler(ctx, f.method, f.params)
		if err != nil {
			answer = NewObject("type", "error", "id", float64(f.id), "error", failureObject(failureOf(err)))
		} else {
			answer = NewObject("type", "result", "id", float64(f.id), "value", value)
		}
		// The answer cannot be cloned, exceeds maxMessageBytes, or was
		// cancelled while its parts were queued; report that instead.
		payload, encodeErr := p.encode(answer)
		if encodeErr == nil {
			encodeErr = p.transmit(ctx, f.id, true, payload, func() {})
		}
		if encodeErr != nil {
			p.post(frame{kind: "error", id: f.id, fail: failureOf(encodeErr)})
		}
		p.mu.Lock()
		delete(p.served, f.id)
		p.mu.Unlock()
		cancel(nil)
	}()
	return nil
}

// parseFrame validates a decoded value against the wire schema (DSH's zod
// union of message and frame shapes).
func parseFrame(decoded Value) (frame, error) {
	object, ok := AsObject(decoded)
	if !ok {
		return frame{}, errors.New("Execution environment peer sent a frame that is not an object")
	}
	kind, _ := sf.AsString(object.At("type"))
	f := frame{kind: kind}
	id, ok := sf.AsNumber(object.At("id"))
	if !ok || id < 1 || id != math.Trunc(id) {
		return frame{}, fmt.Errorf("Execution environment peer sent a frame with an invalid id")
	}
	f.id = uint64(id)
	switch kind {
	case "request":
		method, ok := sf.AsString(object.At("method"))
		if !ok {
			return frame{}, errors.New("Execution environment peer sent a request without a method")
		}
		f.method = method
		if object.Len() != 4 || !object.Has("params") {
			return frame{}, errors.New("Execution environment peer sent a request with an unexpected shape")
		}
		f.params = object.At("params")
	case "result":
		if object.Len() != 3 || !object.Has("value") {
			return frame{}, errors.New("Execution environment peer sent a result with an unexpected shape")
		}
		f.value = object.At("value")
	case "error":
		if object.Len() != 3 || !object.Has("error") {
			return frame{}, errors.New("Execution environment peer sent an error with an unexpected shape")
		}
		failure, err := parseFailure(object.At("error"))
		if err != nil {
			return frame{}, err
		}
		f.fail = failure
	case "cancel":
		if object.Len() != 2 {
			return frame{}, errors.New("Execution environment peer sent a cancel with an unexpected shape")
		}
	case "part":
		reply, ok := sf.AsBool(object.At("reply"))
		if !ok {
			return frame{}, errors.New("Execution environment peer sent a part without a reply flag")
		}
		size, ok := sf.AsNumber(object.At("size"))
		if !ok || size < 1 || size != math.Trunc(size) {
			return frame{}, errors.New("Execution environment peer sent a part with an invalid size")
		}
		data, ok := object.At("data").([]byte)
		if !ok {
			return frame{}, errors.New("Execution environment peer sent a part without byte data")
		}
		f.reply = reply
		f.size = int(size)
		f.data = data
	default:
		return frame{}, errors.New("Execution environment peer sent an unknown frame")
	}
	return f, nil
}

// parseFailure validates an error frame's failure object.
func parseFailure(value Value) (RemoteFailure, error) {
	object, ok := AsObject(value)
	if !ok {
		return RemoteFailure{}, errors.New("Execution environment peer sent an error without a failure object")
	}
	name, nameOK := sf.AsString(object.At("name"))
	message, messageOK := sf.AsString(object.At("message"))
	if !nameOK || !messageOK {
		return RemoteFailure{}, errors.New("Execution environment peer sent an invalid failure")
	}
	failure := RemoteFailure{Name: name, Message: message}
	if object.Has("code") {
		code, ok := sf.AsString(object.At("code"))
		if !ok {
			return RemoteFailure{}, errors.New("Execution environment peer sent an invalid failure code")
		}
		failure.Code = code
	}
	if object.Len() > 3 {
		return RemoteFailure{}, errors.New("Execution environment peer sent an error with an unexpected shape")
	}
	return failure, nil
}

// joinPieces copies consecutive ranges into memory of their own.
func joinPieces(pieces [][]byte, size int) []byte {
	out := make([]byte, 0, size)
	for _, piece := range pieces {
		out = append(out, piece...)
	}
	return out
}

// truncateRunes keeps at most n leading runes of text.
func truncateRunes(text string, n int) string {
	if n <= 0 {
		return ""
	}
	count := 0
	for index := range text {
		if count == n {
			return text[:index]
		}
		count++
	}
	return text
}
