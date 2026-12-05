// Port of DSH packages/experimental/inspector/src/worker/bridge/runtime-rpc.ts
// and src/worker/bridge/session.ts.
//
// Worker-owned routing between synthetic Client execution contexts and source
// generations. DSH correlates operations with promises; Go blocks on the same
// correlation channel with the same timeout and the same error strings.

package inspector

import (
	"fmt"
	"sync"
	"time"
)

// ClientRuntimeTarget is one connected projection of a Client realm into a
// synthetic CDP execution context.
type ClientRuntimeTarget struct {
	// ContextID is the synthetic numeric execution-context id.
	ContextID float64
	// UniqueContextID is the synthetic unique execution-context id.
	UniqueContextID string
	// Source is the active source generation.
	Source SourceDescriptor
	// Capability is the declared Client Runtime capability.
	Capability ClientRuntimeCapability
}

// ClientRuntimeTargetEventType enumerates context admission and removal.
type ClientRuntimeTargetEventType string

// Context lifecycle kinds.
const (
	// ClientRuntimeTargetOpened reports a new synthetic context.
	ClientRuntimeTargetOpened ClientRuntimeTargetEventType = "opened"
	// ClientRuntimeTargetClosed reports a removed synthetic context.
	ClientRuntimeTargetClosed ClientRuntimeTargetEventType = "closed"
)

// ClientRuntimeTargetEvent is one context admission or removal.
type ClientRuntimeTargetEvent struct {
	// Type is the event kind.
	Type ClientRuntimeTargetEventType
	// Target is the affected context.
	Target *ClientRuntimeTarget
}

type clientRuntimePending struct {
	target    *ClientRuntimeTarget
	sessionID string
	op        string
	settle    chan clientRuntimeSettlement
}

type clientRuntimeSettlement struct {
	result *ClientRuntimeResult
	err    error
}

type clientConsoleSubscription struct {
	target    *ClientRuntimeTarget
	sessionID string
	listener  func(RuntimeConsoleBackendEvent)
}

// ClientRuntimeRouter is the Runtime context registry and correlated
// Worker-to-Client request owner.
type ClientRuntimeRouter struct {
	sources   *SourceRegistry
	timeoutMs int

	mutex         sync.Mutex
	targets       map[string]*ClientRuntimeTarget
	order         []string
	pending       map[string]*clientRuntimePending
	console       map[*clientConsoleSubscription]struct{}
	nextContextID float64
	listeners     []func(ClientRuntimeTargetEvent)
	unsubscribe   func()
	closed        bool
}

// NewClientRuntimeRouter creates the router over the source registry.
func NewClientRuntimeRouter(sources *SourceRegistry, timeoutMs int) *ClientRuntimeRouter {
	router := &ClientRuntimeRouter{
		sources: sources, timeoutMs: timeoutMs, targets: map[string]*ClientRuntimeTarget{},
		pending: map[string]*clientRuntimePending{}, console: map[*clientConsoleSubscription]struct{}{},
		nextContextID: -1,
	}
	router.unsubscribe = sources.SubscribeEvents(func(event SourceEvent) { router.receiveSourceEvent(event) })
	return router
}

// Targets snapshots all active Client execution contexts in admission order.
func (r *ClientRuntimeRouter) Targets() []*ClientRuntimeTarget {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	targets := make([]*ClientRuntimeTarget, 0, len(r.order))
	for _, sourceID := range r.order {
		if target, ok := r.targets[sourceID]; ok {
			targets = append(targets, target)
		}
	}
	return targets
}

// BySource resolves the Client target for one active source generation.
func (r *ClientRuntimeRouter) BySource(source SourceDescriptor) *ClientRuntimeTarget {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	target, ok := r.targets[source.SourceID]
	if !ok || target.Source.Generation != source.Generation {
		return nil
	}
	return target
}

// Subscribe observes synthetic execution-context lifecycle.
func (r *ClientRuntimeRouter) Subscribe(listener func(ClientRuntimeTargetEvent)) func() {
	r.mutex.Lock()
	r.listeners = append(r.listeners, listener)
	index := len(r.listeners) - 1
	r.mutex.Unlock()
	return func() {
		r.mutex.Lock()
		defer r.mutex.Unlock()
		if index < len(r.listeners) {
			r.listeners = append(r.listeners[:index], r.listeners[index+1:]...)
		}
	}
}

// SubscribeConsole enables Console events for one Client realm and DevTools
// session.
func (r *ClientRuntimeRouter) SubscribeConsole(
	target *ClientRuntimeTarget,
	sessionID string,
	listener func(RuntimeConsoleBackendEvent),
) (func(), error) {
	frame := ClientConsoleEnableFrame{
		SourceID: target.Source.SourceID, Generation: target.Source.Generation, SessionID: sessionID,
	}
	sent, err := r.sources.Send(target.Source, WorkerToSourceFrame{Type: "client-console/enable", ClientFrame: frame.Object()})
	if err != nil {
		return nil, err
	}
	if !sent {
		return nil, fmt.Errorf("Client Console source disconnected before enable")
	}
	subscription := &clientConsoleSubscription{target: target, sessionID: sessionID, listener: listener}
	r.mutex.Lock()
	r.console[subscription] = struct{}{}
	r.mutex.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			r.mutex.Lock()
			_, active := r.console[subscription]
			delete(r.console, subscription)
			r.mutex.Unlock()
			if !active {
				return
			}
			disable := ClientConsoleDisableFrame{
				SourceID: target.Source.SourceID, Generation: target.Source.Generation, SessionID: sessionID,
			}
			_, _ = r.sources.Send(target.Source,
				WorkerToSourceFrame{Type: "client-console/disable", ClientFrame: disable.Object()})
		})
	}, nil
}

// Request executes one typed command in its currently active source generation.
func (r *ClientRuntimeRouter) Request(
	target *ClientRuntimeTarget,
	sessionID string,
	command ClientRuntimeCommand,
) (ClientRuntimeResult, error) {
	r.mutex.Lock()
	current, active := r.targets[target.Source.SourceID]
	closed := r.closed
	r.mutex.Unlock()
	if closed || !active || current != target {
		return ClientRuntimeResult{}, fmt.Errorf("Client execution context is no longer available")
	}
	requestID := RandomUUID()
	pending := &clientRuntimePending{
		target: target, sessionID: sessionID, op: command.Op,
		settle: make(chan clientRuntimeSettlement, 1),
	}
	r.mutex.Lock()
	r.pending[requestID] = pending
	r.mutex.Unlock()
	frame := ClientRuntimeRequestFrame{
		SourceID: target.Source.SourceID, Generation: target.Source.Generation,
		SessionID: sessionID, RequestID: requestID, Command: command,
	}
	sent, err := r.sources.Send(target.Source, WorkerToSourceFrame{Type: "client-runtime/request", ClientFrame: frame.Object()})
	if err != nil {
		r.rejectPending(requestID, err)
	} else if !sent {
		r.rejectPending(requestID, fmt.Errorf("Client execution context disconnected before dispatch"))
	}
	timer := time.NewTimer(time.Duration(r.timeoutMs) * time.Millisecond)
	defer timer.Stop()
	timeoutError := fmt.Errorf("Client Runtime %s timed out after %dms", command.Op, r.timeoutMs)
	select {
	case settlement := <-pending.settle:
		if settlement.err != nil {
			return ClientRuntimeResult{}, settlement.err
		}
		return *settlement.result, nil
	case <-timer.C:
		r.mutex.Lock()
		_, stillPending := r.pending[requestID]
		r.mutex.Unlock()
		if stillPending {
			r.cancelClientResponse(target.Source, sessionID, requestID)
			r.rejectPending(requestID, timeoutError)
		}
		settlement := <-pending.settle
		if settlement.err != nil {
			return ClientRuntimeResult{}, settlement.err
		}
		if settlement.result == nil {
			return ClientRuntimeResult{}, timeoutError
		}
		return *settlement.result, nil
	}
}

// CloseTargetSession closes one realm-local Runtime session without notifying
// sibling Client realms.
func (r *ClientRuntimeRouter) CloseTargetSession(target *ClientRuntimeTarget, sessionID string) {
	r.mutex.Lock()
	var requestIDs []string
	for requestID, pending := range r.pending {
		if pending.target != target || pending.sessionID != sessionID {
			continue
		}
		requestIDs = append(requestIDs, requestID)
	}
	for subscription := range r.console {
		if subscription.target == target && subscription.sessionID == sessionID {
			delete(r.console, subscription)
		}
	}
	r.mutex.Unlock()
	for _, requestID := range requestIDs {
		r.rejectPending(requestID, fmt.Errorf("DevTools Runtime session closed"))
	}
	SendClientSessionClosed(r.sources, target.Source, ClientRuntimeSessionClosedFrame{
		SourceID: target.Source.SourceID, Generation: target.Source.Generation, SessionID: sessionID,
	})
}

// Close stops routing and rejects every outstanding operation.
func (r *ClientRuntimeRouter) Close() {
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
	r.targets = map[string]*ClientRuntimeTarget{}
	r.order = nil
	r.console = map[*clientConsoleSubscription]struct{}{}
	r.listeners = nil
	r.mutex.Unlock()
	if unsubscribe != nil {
		unsubscribe()
	}
	for _, requestID := range requestIDs {
		r.rejectPending(requestID, fmt.Errorf("Client Runtime router closed"))
	}
}

func (r *ClientRuntimeRouter) receiveSourceEvent(event SourceEvent) {
	switch event.Type {
	case SourceEventOpened:
		r.open(event.Source)
	case SourceEventClosed:
		r.remove(event.Source, event.Reason)
	case SourceEventClientRuntimeResponse:
		r.settle(event.Source, *event.RuntimeResponse)
	case SourceEventClientConsoleEvent:
		r.consoleEvent(event.Source, *event.ConsoleEvent)
	case SourceEventClientSourceResponse:
		// The source router owns these responses.
	}
}

func (r *ClientRuntimeRouter) open(source SourceDescriptor) {
	if source.Parsed.Runtime == nil {
		return
	}
	target := &ClientRuntimeTarget{
		ContextID:       r.nextContextID,
		UniqueContextID: fmt.Sprintf("dsh-client:%s:%s", source.SourceID, source.Generation),
		Source:          source,
		Capability:      *source.Parsed.Runtime,
	}
	r.nextContextID--
	r.mutex.Lock()
	r.targets[source.SourceID] = target
	r.order = append(r.order, source.SourceID)
	listeners := append([]func(ClientRuntimeTargetEvent){}, r.listeners...)
	r.mutex.Unlock()
	r.emit(listeners, ClientRuntimeTargetEvent{Type: ClientRuntimeTargetOpened, Target: target})
}

func (r *ClientRuntimeRouter) remove(source SourceDescriptor, reason string) {
	r.mutex.Lock()
	target, ok := r.targets[source.SourceID]
	if !ok || target.Source.Generation != source.Generation {
		r.mutex.Unlock()
		return
	}
	delete(r.targets, source.SourceID)
	r.order = removeString(r.order, source.SourceID)
	var requestIDs []string
	for requestID, pending := range r.pending {
		if pending.target == target {
			requestIDs = append(requestIDs, requestID)
		}
	}
	for subscription := range r.console {
		if subscription.target == target {
			delete(r.console, subscription)
		}
	}
	listeners := append([]func(ClientRuntimeTargetEvent){}, r.listeners...)
	r.mutex.Unlock()
	for _, requestID := range requestIDs {
		r.rejectPending(requestID, fmt.Errorf("Client execution context closed: %s", reason))
	}
	r.emit(listeners, ClientRuntimeTargetEvent{Type: ClientRuntimeTargetClosed, Target: target})
}

func (r *ClientRuntimeRouter) consoleEvent(source SourceDescriptor, frame ClientConsoleEventFrame) {
	r.mutex.Lock()
	target, ok := r.targets[source.SourceID]
	active := ok && target.Source.Generation == source.Generation
	subscriptions := make([]*clientConsoleSubscription, 0, len(r.console))
	if active {
		for subscription := range r.console {
			if subscription.target == target && subscription.sessionID == frame.SessionID {
				subscriptions = append(subscriptions, subscription)
			}
		}
	}
	r.mutex.Unlock()
	for _, subscription := range subscriptions {
		func() {
			defer func() { _ = recover() }()
			subscription.listener(frame.Event)
		}()
	}
}

func (r *ClientRuntimeRouter) settle(source SourceDescriptor, frame ClientRuntimeResponseFrame) {
	r.mutex.Lock()
	pending, ok := r.pending[frame.RequestID]
	r.mutex.Unlock()
	if !ok {
		r.cancelClientResponse(source, frame.SessionID, frame.RequestID)
		return
	}
	if pending.target.Source.SourceID != source.SourceID ||
		pending.target.Source.Generation != source.Generation ||
		pending.sessionID != frame.SessionID {
		r.cancelClientResponse(source, frame.SessionID, frame.RequestID)
		r.cancelClientResponse(pending.target.Source, pending.sessionID, frame.RequestID)
		r.rejectPending(frame.RequestID, fmt.Errorf("Client Runtime response correlation mismatch"))
		return
	}
	if !frame.Outcome.OK {
		r.acknowledgeClientResponse(source, frame.SessionID, frame.RequestID)
		message := "Client Runtime error"
		code := "internal-error"
		if frame.Outcome.Error != nil {
			message = frame.Outcome.Error.Message
			code = frame.Outcome.Error.Code
		}
		r.rejectPending(frame.RequestID, &ClientRuntimeError{Code: code, Message: message})
		return
	}
	result := frame.Outcome.Result
	if result == nil || result.Op != pending.op {
		op := ""
		if result != nil {
			op = result.Op
		}
		r.cancelClientResponse(source, frame.SessionID, frame.RequestID)
		r.rejectPending(frame.RequestID, fmt.Errorf(
			"Client Runtime response op %s does not match %s", op, pending.op))
		return
	}
	if !r.acknowledgeClientResponse(source, frame.SessionID, frame.RequestID) {
		r.rejectPending(frame.RequestID, fmt.Errorf("Client execution context disconnected before acknowledgement"))
		return
	}
	r.settlePending(frame.RequestID, result, nil)
}

func (r *ClientRuntimeRouter) acknowledgeClientResponse(
	source SourceDescriptor,
	sessionID string,
	requestID string,
) bool {
	frame := ClientRuntimeResponseAcknowledgedFrame{
		SourceID: source.SourceID, Generation: source.Generation, SessionID: sessionID, RequestID: requestID,
	}
	sent, err := r.sources.Send(source,
		WorkerToSourceFrame{Type: "client-runtime/response-acknowledged", ClientFrame: frame.Object()})
	return err == nil && sent
}

func (r *ClientRuntimeRouter) cancelClientResponse(source SourceDescriptor, sessionID string, requestID string) {
	frame := ClientRuntimeCancelFrame{
		SourceID: source.SourceID, Generation: source.Generation, SessionID: sessionID, RequestID: requestID,
	}
	_, _ = r.sources.Send(source, WorkerToSourceFrame{Type: "client-runtime/cancel", ClientFrame: frame.Object()})
}

func (r *ClientRuntimeRouter) rejectPending(requestID string, err error) {
	r.settlePending(requestID, nil, err)
}

func (r *ClientRuntimeRouter) settlePending(requestID string, result *ClientRuntimeResult, err error) {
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
	case pending.settle <- clientRuntimeSettlement{result: result, err: err}:
	default:
	}
}

func (r *ClientRuntimeRouter) emit(listeners []func(ClientRuntimeTargetEvent), event ClientRuntimeTargetEvent) {
	for _, listener := range listeners {
		func() {
			defer func() { _ = recover() }()
			listener(event)
		}()
	}
}
