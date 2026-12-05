// Port of DSH packages/experimental/inspector/src/worker/bridge/source-rpc.ts.
//
// Worker-owned request routing for Client read-only source catalogs.

package inspector

import (
	"fmt"
	"sync"
	"time"
)

type clientSourcePending struct {
	source    SourceDescriptor
	sessionID string
	command   ClientSourceCommand
	settle    chan clientSourceSettlement
}

type clientSourceSettlement struct {
	result *ClientSourceResult
	err    error
}

// ClientSourceRouter correlates bounded source requests with one active Client
// source generation.
type ClientSourceRouter struct {
	sources         *SourceRegistry
	timeoutMs       int
	maxContentBytes int
	chunkBytes      int64
	mutex           sync.Mutex
	pending         map[string]*clientSourcePending
	unsubscribe     func()
	closed          bool
}

// NewClientSourceRouter creates the router over the source registry.
func NewClientSourceRouter(sources *SourceRegistry, timeoutMs int, maxContentBytes int, maxFrameBytes int) *ClientSourceRouter {
	chunk := (maxFrameBytes - 4_096) * 3 / 4
	if chunk < 1 {
		chunk = 1
	}
	router := &ClientSourceRouter{
		sources: sources, timeoutMs: timeoutMs, maxContentBytes: maxContentBytes,
		chunkBytes: int64(chunk), pending: map[string]*clientSourcePending{},
	}
	router.unsubscribe = sources.SubscribeEvents(func(event SourceEvent) { router.receiveSourceEvent(event) })
	return router
}

// ChunkBytes is the maximum decoded bytes requested in one source-content
// response.
func (r *ClientSourceRouter) ChunkBytes() int64 { return r.chunkBytes }

// MaxContentBytes is the maximum decoded script content size.
func (r *ClientSourceRouter) MaxContentBytes() int { return r.maxContentBytes }

// Request executes one operation against an active Client source generation.
func (r *ClientSourceRouter) Request(
	source SourceDescriptor,
	sessionID string,
	command ClientSourceCommand,
) (ClientSourceResult, error) {
	r.mutex.Lock()
	closed := r.closed
	r.mutex.Unlock()
	if closed {
		return ClientSourceResult{}, fmt.Errorf("Client source router is closed")
	}
	requestID := RandomUUID()
	pending := &clientSourcePending{
		source: source, sessionID: sessionID, command: command,
		settle: make(chan clientSourceSettlement, 1),
	}
	r.mutex.Lock()
	r.pending[requestID] = pending
	r.mutex.Unlock()
	frame := ClientSourceRequestFrame{
		SourceID: source.SourceID, Generation: source.Generation,
		SessionID: sessionID, RequestID: requestID, Command: command,
	}
	sent, err := r.sources.Send(source, WorkerToSourceFrame{Type: "client-sources/request", ClientFrame: frame.Object()})
	if err != nil {
		r.rejectPending(requestID, err)
	} else if !sent {
		r.rejectPending(requestID, fmt.Errorf("Client source disconnected before dispatch"))
	}
	timer := time.NewTimer(time.Duration(r.timeoutMs) * time.Millisecond)
	defer timer.Stop()
	timeoutError := fmt.Errorf("Client source %s timed out after %dms", command.Op, r.timeoutMs)
	select {
	case settlement := <-pending.settle:
		if settlement.err != nil {
			return ClientSourceResult{}, settlement.err
		}
		return *settlement.result, nil
	case <-timer.C:
		r.rejectPending(requestID, timeoutError)
		settlement := <-pending.settle
		if settlement.err != nil {
			return ClientSourceResult{}, settlement.err
		}
		if settlement.result == nil {
			return ClientSourceResult{}, timeoutError
		}
		return *settlement.result, nil
	}
}

// CloseSession rejects pending operations and notifies one Client source
// session that it closed.
func (r *ClientSourceRouter) CloseSession(source SourceDescriptor, sessionID string) {
	r.mutex.Lock()
	var requestIDs []string
	for requestID, pending := range r.pending {
		if pending.source.SourceID != source.SourceID ||
			pending.source.Generation != source.Generation ||
			pending.sessionID != sessionID {
			continue
		}
		requestIDs = append(requestIDs, requestID)
	}
	r.mutex.Unlock()
	for _, requestID := range requestIDs {
		r.rejectPending(requestID, fmt.Errorf("DevTools source session closed"))
	}
	SendClientSessionClosed(r.sources, source, ClientSourceSessionClosedFrame{
		SourceID: source.SourceID, Generation: source.Generation, SessionID: sessionID,
	})
}

// Close stops routing and rejects every outstanding source operation.
func (r *ClientSourceRouter) Close() {
	r.mutex.Lock()
	if r.closed {
		r.mutex.Unlock()
		return
	}
	r.closed = true
	unsubscribe := r.unsubscribe
	var requestIDs []string
	for requestID := range r.pending {
		requestIDs = append(requestIDs, requestID)
	}
	r.mutex.Unlock()
	if unsubscribe != nil {
		unsubscribe()
	}
	for _, requestID := range requestIDs {
		r.rejectPending(requestID, fmt.Errorf("Client source router closed"))
	}
}

func (r *ClientSourceRouter) receiveSourceEvent(event SourceEvent) {
	switch event.Type {
	case SourceEventClosed:
		r.mutex.Lock()
		var requestIDs []string
		for requestID, pending := range r.pending {
			if pending.source.SourceID == event.Source.SourceID &&
				pending.source.Generation == event.Source.Generation {
				requestIDs = append(requestIDs, requestID)
			}
		}
		r.mutex.Unlock()
		for _, requestID := range requestIDs {
			r.rejectPending(requestID, fmt.Errorf("Client source closed: %s", event.Reason))
		}
	case SourceEventClientSourceResponse:
		r.settle(event.Source, *event.SourceResponse)
	case SourceEventOpened, SourceEventClientRuntimeResponse, SourceEventClientConsoleEvent:
	}
}

func (r *ClientSourceRouter) settle(source SourceDescriptor, frame ClientSourceResponseFrame) {
	r.mutex.Lock()
	pending, ok := r.pending[frame.RequestID]
	r.mutex.Unlock()
	if !ok {
		return
	}
	if pending.source.SourceID != source.SourceID ||
		pending.source.Generation != source.Generation ||
		pending.sessionID != frame.SessionID {
		r.rejectPending(frame.RequestID, fmt.Errorf("Client source response correlation mismatch"))
		return
	}
	if !frame.Outcome.OK {
		code := "internal-error"
		message := "Client source error"
		if frame.Outcome.Error != nil {
			code = frame.Outcome.Error.Code
			message = frame.Outcome.Error.Message
		}
		r.rejectPending(frame.RequestID, &ClientSourceError{Code: code, Message: message})
		return
	}
	if frame.Outcome.Result == nil || !clientSourceMatches(pending.command, *frame.Outcome.Result) {
		r.rejectPending(frame.RequestID, fmt.Errorf("Client source response does not match its request"))
		return
	}
	r.settlePending(frame.RequestID, frame.Outcome.Result, nil)
}

func (r *ClientSourceRouter) rejectPending(requestID string, err error) {
	r.settlePending(requestID, nil, err)
}

func (r *ClientSourceRouter) settlePending(requestID string, result *ClientSourceResult, err error) {
	r.mutex.Lock()
	pending, ok := r.pending[requestID]
	if ok {
		delete(r.pending, requestID)
	}
	r.mutex.Unlock()
	if !ok {
		return
	}
	select {
	case pending.settle <- clientSourceSettlement{result: result, err: err}:
	default:
	}
}

func clientSourceMatches(command ClientSourceCommand, result ClientSourceResult) bool {
	if command.Op != result.Op {
		return false
	}
	if command.Op == "list-scripts" || result.Op == "list-scripts" {
		return true
	}
	return result.ScriptKey == command.ScriptKey &&
		result.Content == command.Content &&
		(!result.Available || result.Offset == command.Offset)
}
