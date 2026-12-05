// Port of DSH packages/api/gateway/src/stream-server.ts.
//
// Host WebSocket owner for multiplexed Typert Remote streams, on
// github.com/coder/websocket instead of `ws`.

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

// remoteStreamOpener opens one validated Remote stream for a decoded wire
// request on behalf of one Peer. abort cancels the logical stream; aborting
// it with a Remote failure as the cause delivers that failure to the Client.
type remoteStreamOpener func(endpoint string, payload json.RawMessage, uplink UplinkSource, peer PeerScope, signal context.Context, abort context.CancelCauseFunc, window RemoteUplinkWindow) (RemoteStream, error)

// remoteStreamFailureMapper converts a failure to a stable wire value.
type remoteStreamFailureMapper func(err error) RemoteStreamFailure

const (
	maxMissedHeartbeats = 2
	// maxPayloadBytes is `ws`'s default maxPayload (100 MiB).
	maxPayloadBytes = 100 * 1024 * 1024
	// compressionThreshold is the frame size from which the mux deflates.
	compressionThreshold = 1024
)

type muxOptions struct {
	heartbeatIntervalMs int
	streamInboxBytes    int
	streamOutboxBytes   int
	compression         bool
}

// remoteStreamMuxServer owns every accepted socket and active logical
// stream.
type remoteStreamMuxServer struct {
	open    remoteStreamOpener
	failure remoteStreamFailureMapper
	options muxOptions

	mu          sync.Mutex
	closed      bool
	connections map[*muxConnection]struct{}
	wg          sync.WaitGroup
}

func newRemoteStreamMuxServer(open remoteStreamOpener, failure remoteStreamFailureMapper, options muxOptions) *remoteStreamMuxServer {
	return &remoteStreamMuxServer{open: open, failure: failure, options: options, connections: map[*muxConnection]struct{}{}}
}

// handleUpgrade upgrades one admitted request and serves its logical
// streams. Every stream speaks for the Peer admitted at upgrade; the socket
// closes when that Peer's scope is disposed.
func (m *remoteStreamMuxServer) handleUpgrade(r *http.Request, socket *webserver.UpgradeSocket, peer webserver.PeerScope) error {
	connection := &muxConnection{
		server: m, peer: peer, streams: map[string]*activeStream{},
		wake: make(chan struct{}, 1), closedCh: make(chan struct{}),
	}
	mode := websocket.CompressionDisabled
	if m.options.compression {
		mode = websocket.CompressionContextTakeover
	}
	conn, err := websocket.Accept(socket, r, &websocket.AcceptOptions{
		// Host/Origin trust is Connection's admission, already applied.
		InsecureSkipVerify:   true,
		CompressionMode:      mode,
		CompressionThreshold: compressionThreshold,
		OnPongReceived:       func(context.Context, []byte) { connection.alive() },
	})
	if err != nil {
		return nil
	}
	conn.SetReadLimit(maxPayloadBytes)
	connection.conn = conn
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = conn.CloseNow()
		return nil
	}
	m.connections[connection] = struct{}{}
	m.wg.Add(1)
	m.mu.Unlock()
	release, bound := bindPeer(connection, peer)
	// WebServer closes the upgraded socket once this handler returns, so the
	// connection is served on the handler's goroutine.
	defer m.wg.Done()
	defer func() {
		m.mu.Lock()
		delete(m.connections, connection)
		m.mu.Unlock()
	}()
	if !bound {
		connection.closeWith(websocket.StatusGoingAway, "peer left")
	}
	connection.run()
	if release != nil {
		release()
	}
	return nil
}

// close terminates every socket and waits until every stream has returned.
func (m *remoteStreamMuxServer) close() {
	m.mu.Lock()
	m.closed = true
	connections := make([]*muxConnection, 0, len(m.connections))
	for connection := range m.connections {
		connections = append(connections, connection)
	}
	m.mu.Unlock()
	for _, connection := range connections {
		_ = connection.conn.CloseNow()
	}
	m.wg.Wait()
}

// bindPeer closes the socket when the Peer's scope is disposed; false when
// the scope is already gone.
func bindPeer(connection *muxConnection, peer webserver.PeerScope) (func(), bool) {
	var disposer *cordis.Disposer
	var err error
	func() {
		defer func() {
			if recover() != nil {
				err = errors.New("peer scope unavailable")
			}
		}()
		disposer, err = peer.Ctx().EffectLabeled("api-gateway: Remote stream socket bound to its Peer", func() cordis.Effect {
			return cordis.Effect{cordis.CleanupOf(func() {
				go connection.closeWith(websocket.StatusGoingAway, "peer left")
			})}
		})
	}()
	if err != nil || disposer == nil {
		return nil, false
	}
	return func() { disposer.Dispose() }, true
}

type activeStream struct {
	signal context.Context
	abort  context.CancelCauseFunc
	inbox  *uplinkInbox
	done   chan struct{}
}

// stop cancels the logical stream and ends any Host read still waiting on
// its uplink.
func (a *activeStream) stop(reason error) {
	a.abort(reason)
	a.inbox.fail(reason)
}

type outgoing struct {
	text   []byte
	result chan error
}

// muxConnection is one WebSocket's logical streams. Every downlink frame
// enters one connection-wide write queue when its stream produces it, so
// frames leave in production order across streams; only the connection
// backlog pauses sources.
type muxConnection struct {
	server *remoteStreamMuxServer
	peer   webserver.PeerScope
	conn   *websocket.Conn
	missed atomic.Int32

	mu          sync.Mutex
	streams     map[string]*activeStream
	queue       []outgoing
	queuedBytes int
	drained     chan struct{}
	wake        chan struct{}
	open        atomic.Bool
	closedCh    chan struct{}
	closeOnce   sync.Once
}

func (c *muxConnection) alive() { c.missed.Store(0) }

func (c *muxConnection) closeWith(code websocket.StatusCode, reason string) {
	go func() { _ = c.conn.Close(code, reason) }()
}

// run serves frames until the socket closes, then stops every stream and
// waits for them.
func (c *muxConnection) run() {
	c.open.Store(true)
	c.alive()
	ctx, cancel := context.WithCancel(context.Background())
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		c.writeLoop(ctx)
	}()
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		c.heartbeat(ctx)
	}()
	for {
		kind, data, err := c.conn.Read(ctx)
		if err != nil {
			break
		}
		c.alive()
		if kind == websocket.MessageBinary {
			c.closeWith(websocket.StatusUnsupportedData, "text messages required")
			continue
		}
		if err := c.receive(data); err != nil {
			c.closeWith(websocket.StatusPolicyViolation, "invalid Remote stream request")
		}
	}
	// Closing the generation under c.mu makes the check in send atomic with
	// this write: after this point no frame can be queued, so no producer can
	// wait on a result the writer will never deliver.
	c.mu.Lock()
	c.open.Store(false)
	c.releaseDrainedLocked()
	active := make([]*activeStream, 0, len(c.streams))
	for _, stream := range c.streams {
		active = append(active, stream)
	}
	c.mu.Unlock()
	_ = c.conn.CloseNow()
	cancel()
	// Frames queued before the generation closed may never be written (the
	// writer can be leaving through ctx.Done); fail them so every producer's
	// result channel settles and run can wait for the streams below.
	c.failQueued()
	c.closeOnce.Do(func() { close(c.closedCh) })
	for _, stream := range active {
		stream.stop(errors.New("Remote stream socket closed"))
	}
	for _, stream := range active {
		<-stream.done
	}
	<-writerDone
	<-heartbeatDone
	c.failQueued()
}

// heartbeat pings every interval and terminates a socket that missed two
// Pongs in a row.
func (c *muxConnection) heartbeat(ctx context.Context) {
	interval := time.Duration(c.server.options.heartbeatIntervalMs) * time.Millisecond
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if c.missed.Load() >= maxMissedHeartbeats {
			_ = c.conn.CloseNow()
			return
		}
		c.missed.Add(1)
		go func() {
			pingCtx, cancel := context.WithTimeout(ctx, interval*(maxMissedHeartbeats+1))
			defer cancel()
			_ = c.conn.Ping(pingCtx)
		}()
	}
}

// receive dispatches one frame. item, end and cancel for a stream this
// connection no longer owns are dropped; a duplicate open closes the socket.
func (c *muxConnection) receive(text []byte) error {
	message, err := ParseRemoteStreamClientMessage(text)
	if err != nil {
		return err
	}
	c.mu.Lock()
	stream := c.streams[message.StreamID]
	c.mu.Unlock()
	switch message.Type {
	case "open":
		return c.openStream(message)
	case "item":
		if stream != nil {
			stream.inbox.push(message.Value, len(text))
		}
	case "end":
		if stream != nil {
			stream.inbox.end()
		}
	case "cancel":
		if stream != nil {
			stream.stop(errors.New("Remote stream cancelled"))
		}
	}
	return nil
}

func (c *muxConnection) openStream(message RemoteStreamClientMessage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.streams[message.StreamID]; exists {
		return fmt.Errorf("api gateway: duplicate Remote stream id %s", jsonQuote(message.StreamID))
	}
	signal, abort := context.WithCancelCause(context.Background())
	active := &activeStream{signal: signal, abort: abort, done: make(chan struct{})}
	// Created before the opener runs so items the Client sends right after
	// `open` wait in the inbox instead of being lost.
	active.inbox = newUplinkInbox(c.server.options.streamInboxBytes, message.Endpoint, func(err error) { abort(err) })
	c.streams[message.StreamID] = active
	go func() {
		defer func() {
			c.mu.Lock()
			if c.streams[message.StreamID] == active {
				delete(c.streams, message.StreamID)
			}
			c.mu.Unlock()
			abort(nil)
			close(active.done)
		}()
		c.pump(message.StreamID, message.Endpoint, message.Payload, active)
	}()
	return nil
}

func (c *muxConnection) pump(streamID, endpoint string, payload json.RawMessage, active *activeStream) {
	overhead, _ := json.Marshal(struct {
		Type     string `json:"type"`
		StreamID string `json:"streamId"`
		Value    any    `json:"value"`
	}{"item", streamID, nil})
	var failure error
	source, err := c.openSource(endpoint, payload, active, RemoteUplinkWindow{
		MaxBytes: c.server.options.streamInboxBytes, FrameOverheadBytes: len(overhead) - len("null"),
	})
	if err != nil {
		failure = err
	} else {
		var written chan error
		var writeFailure atomic.Pointer[error]
		for {
			if failed := writeFailure.Load(); failed != nil {
				failure = *failed
				break
			}
			value, ok, err := c.nextItem(source, active.signal)
			if err != nil {
				failure = err
				break
			}
			if !ok {
				break
			}
			if failed := writeFailure.Load(); failed != nil {
				failure = *failed
				break
			}
			result, err := c.send(RemoteStreamServerMessage{Type: "item", StreamID: streamID, Value: value})
			if err != nil {
				failure = err
				break
			}
			written = make(chan error, 1)
			go func(result chan error, written chan error) {
				err := <-result
				if err != nil {
					writeFailure.CompareAndSwap(nil, &err)
				}
				written <- err
			}(result, written)
			c.backlogDrained(active.signal)
			// A cancelled stream stops at once.
			if active.signal.Err() != nil {
				break
			}
		}
		source.Close()
		if failure == nil && active.signal.Err() == nil && written != nil {
			if err := <-written; err != nil {
				failure = err
			}
		}
	}
	// The downlink has settled; later uplink frames cannot change the outcome.
	active.inbox.fail(errors.New("Remote stream ended"))
	if active.signal.Err() != nil {
		// A Remote failure as the abort cause is the Gateway or this mux
		// failing the stream; any other abort is a cancellation.
		if reason := context.Cause(active.signal); RemoteErrorOf(reason) != nil {
			c.sendFailure(streamID, reason)
		}
		return
	}
	if failure != nil {
		c.sendFailure(streamID, failure)
		return
	}
	result, err := c.send(RemoteStreamServerMessage{Type: "end", StreamID: streamID})
	if err == nil {
		err = <-result
	}
	if err != nil {
		c.sendFailure(streamID, err)
	}
}

func (c *muxConnection) openSource(endpoint string, payload json.RawMessage, active *activeStream, window RemoteUplinkWindow) (source RemoteStream, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			source, err = nil, fmt.Errorf("%v", recovered)
		}
	}()
	return c.server.open(endpoint, payload, active.inbox, c.peer, active.signal, active.abort, window)
}

func (c *muxConnection) nextItem(source RemoteStream, signal context.Context) (value any, ok bool, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			value, ok, err = nil, false, fmt.Errorf("%v", recovered)
		}
	}()
	return source.Next(signal)
}

func (c *muxConnection) sendFailure(streamID string, err error) {
	if !c.open.Load() {
		return
	}
	failure := c.server.failure(err)
	result, sendErr := c.send(RemoteStreamServerMessage{Type: "error", StreamID: streamID, Error: &failure})
	if sendErr == nil {
		sendErr = <-result
	}
	if sendErr != nil {
		// A terminal frame that cannot be written leaves the logical stream
		// ambiguous, so fail the physical generation.
		c.closeWith(websocket.StatusInternalError, "Remote stream failure could not be delivered")
	}
}

// backlogDrained returns once the connection backlog is within its bound,
// the socket closed, or the stream is cancelled.
func (c *muxConnection) backlogDrained(signal context.Context) {
	for {
		c.mu.Lock()
		if c.queuedBytes <= c.server.options.streamOutboxBytes || !c.open.Load() || signal.Err() != nil {
			c.mu.Unlock()
			return
		}
		if c.drained == nil {
			c.drained = make(chan struct{})
		}
		drained := c.drained
		c.mu.Unlock()
		select {
		case <-drained:
		case <-signal.Done():
		case <-c.closedCh:
		}
	}
}

func (c *muxConnection) releaseDrainedLocked() {
	if c.drained != nil {
		close(c.drained)
		c.drained = nil
	}
}

// sendWindowHook, when set, runs inside send's critical section after the open
// check and before the frame enters the queue, so a test can place a client
// disconnect exactly in the window the close path has to settle. Production
// leaves it empty.
var sendWindowHook struct {
	mu sync.Mutex
	fn func()
}

func setSendWindowHook(fn func()) {
	sendWindowHook.mu.Lock()
	sendWindowHook.fn = fn
	sendWindowHook.mu.Unlock()
}

func currentSendWindowHook() func() {
	sendWindowHook.mu.Lock()
	defer sendWindowHook.mu.Unlock()
	return sendWindowHook.fn
}

// send queues one frame behind every frame queued before it on this
// connection. It fails at once when the frame is not JSON serializable.
func (c *muxConnection) send(message RemoteStreamServerMessage) (chan error, error) {
	text, err := message.MarshalJSON()
	if err != nil {
		return nil, fmt.Errorf("api gateway: Remote stream item is not JSON serializable: %w", err)
	}
	result := make(chan error, 1)
	c.mu.Lock()
	if !c.open.Load() {
		c.mu.Unlock()
		result <- errors.New("api gateway: Remote stream socket is closed")
		return result, nil
	}
	if hook := currentSendWindowHook(); hook != nil {
		hook()
	}
	c.queue = append(c.queue, outgoing{text: text, result: result})
	c.queuedBytes += len(text)
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
	return result, nil
}

func (c *muxConnection) writeLoop(ctx context.Context) {
	for {
		c.mu.Lock()
		if len(c.queue) == 0 {
			c.mu.Unlock()
			select {
			case <-c.wake:
				continue
			case <-ctx.Done():
				// Leave no queued frame without a result: the connection is
				// closing and its producers are waiting on this writer.
				c.failQueued()
				return
			}
		}
		next := c.queue[0]
		c.queue = c.queue[1:]
		c.mu.Unlock()
		var err error
		if !c.open.Load() {
			err = errors.New("api gateway: Remote stream socket is closed")
		} else {
			err = c.conn.Write(ctx, websocket.MessageText, next.text)
		}
		c.mu.Lock()
		c.queuedBytes -= len(next.text)
		if c.queuedBytes <= c.server.options.streamOutboxBytes {
			c.releaseDrainedLocked()
		}
		c.mu.Unlock()
		next.result <- err
	}
}

func (c *muxConnection) failQueued() {
	c.mu.Lock()
	queue := c.queue
	c.queue = nil
	c.queuedBytes = 0
	c.mu.Unlock()
	for _, item := range queue {
		item.result <- errors.New("api gateway: Remote stream socket is closed")
	}
}

type uplinkEntry struct {
	value json.RawMessage
	bytes int
}

// uplinkInbox is the bounded single-consumer uplink queue of one logical
// stream. Overflow, and an item after the Client's end, fail the queue and
// report a Remote failure that fails the logical stream.
type uplinkInbox struct {
	maxBytes    int
	endpoint    string
	onViolation func(err error)

	mu      sync.Mutex
	queue   []uplinkEntry
	bytes   int
	ended   bool
	closed  bool
	failure error
	wake    chan struct{}
}

func newUplinkInbox(maxBytes int, endpoint string, onViolation func(error)) *uplinkInbox {
	return &uplinkInbox{maxBytes: maxBytes, endpoint: endpoint, onViolation: onViolation, wake: make(chan struct{}, 1)}
}

func (u *uplinkInbox) push(value json.RawMessage, frameBytes int) {
	u.mu.Lock()
	if u.failure != nil || u.closed {
		u.mu.Unlock()
		return
	}
	if u.ended {
		u.mu.Unlock()
		u.violate(NewRemoteError(CodeProtocol, "api gateway: Remote stream uplink item after end", map[string]any{"endpoint": u.endpoint}))
		return
	}
	if u.bytes+frameBytes > u.maxBytes {
		u.mu.Unlock()
		u.violate(NewRemoteError(CodeUplinkOverflow, fmt.Sprintf("api gateway: Remote stream uplink exceeded %d buffered bytes", u.maxBytes), map[string]any{"endpoint": u.endpoint}))
		return
	}
	u.queue = append(u.queue, uplinkEntry{value, frameBytes})
	u.bytes += frameBytes
	u.mu.Unlock()
	u.signal()
}

// end is the Client half-close; idempotent.
func (u *uplinkInbox) end() {
	u.mu.Lock()
	u.ended = true
	u.mu.Unlock()
	u.signal()
}

// fail ends the consumer's next read with err; idempotent, drops buffered
// items.
func (u *uplinkInbox) fail(err error) {
	u.mu.Lock()
	if u.failure != nil {
		u.mu.Unlock()
		return
	}
	u.failure = err
	u.queue = nil
	u.bytes = 0
	u.mu.Unlock()
	u.signal()
}

// Next implements UplinkSource.
func (u *uplinkInbox) Next(ctx context.Context) (json.RawMessage, bool, error) {
	var done <-chan struct{}
	if ctx != nil {
		done = ctx.Done()
	}
	for {
		u.mu.Lock()
		if u.closed {
			u.mu.Unlock()
			return nil, false, nil
		}
		if len(u.queue) > 0 {
			entry := u.queue[0]
			u.queue = u.queue[1:]
			u.bytes -= entry.bytes
			u.mu.Unlock()
			return entry.value, true, nil
		}
		failure, ended := u.failure, u.ended
		u.mu.Unlock()
		if failure != nil {
			return nil, false, failure
		}
		if ended {
			return nil, false, nil
		}
		select {
		case <-u.wake:
		case <-done:
			return nil, false, ctx.Err()
		}
	}
}

// Return implements UplinkSource: later items are dropped, a pending read
// ends.
func (u *uplinkInbox) Return() {
	u.mu.Lock()
	u.closed = true
	u.queue = nil
	u.bytes = 0
	u.mu.Unlock()
	u.signal()
}

func (u *uplinkInbox) violate(err error) {
	u.fail(err)
	u.onViolation(err)
}

func (u *uplinkInbox) signal() {
	select {
	case u.wake <- struct{}{}:
	default:
	}
}
