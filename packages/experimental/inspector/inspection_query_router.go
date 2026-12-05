// Port of DSH packages/experimental/inspector/src/worker/inspection/
// {query-router,cordis-query}.ts.
//
// Worker-side admission, execution, and bounded settlement of non-CDP queries.

package inspector

import (
	"fmt"
	"sync"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// InspectorQueryPeerTransport is the carrier owned by one Worker query peer.
type InspectorQueryPeerTransport struct {
	// Send sends one bounded Worker response.
	Send func(frame QueryResponseFrame)
	// Close rejects a malformed peer whose request cannot be correlated.
	Close func(code int, reason string)
}

type acceptedQueryGeneration struct {
	sourceID   string
	generation string
}

// InspectorQueryRouter creates isolated query peers over one shared semantic
// reader.
type InspectorQueryRouter struct {
	reader       CordisRuntimeTreeReader
	maxFrameSize int

	mutex          sync.Mutex
	peers          map[*InspectorQueryPeer]struct{}
	activeBySource map[string]activeQueryPeer
	closed         bool
}

type activeQueryPeer struct {
	generation string
	peer       *InspectorQueryPeer
}

// NewInspectorQueryRouter creates the router over the semantic tree reader.
func NewInspectorQueryRouter(reader CordisRuntimeTreeReader, maxFrameBytes int) *InspectorQueryRouter {
	return &InspectorQueryRouter{
		reader: reader, maxFrameSize: maxFrameBytes,
		peers: map[*InspectorQueryPeer]struct{}{}, activeBySource: map[string]activeQueryPeer{},
	}
}

// Open creates query state for one Host MessagePort or Client WebSocket.
func (r *InspectorQueryRouter) Open(transport InspectorQueryPeerTransport) *InspectorQueryPeer {
	var peer *InspectorQueryPeer
	peer = newInspectorQueryPeer(
		r.reader, r.maxFrameSize, transport,
		func(accepted acceptedQueryGeneration) {
			r.mutex.Lock()
			for sourceID, active := range r.activeBySource {
				if active.peer == peer {
					delete(r.activeBySource, sourceID)
				}
			}
			r.activeBySource[accepted.sourceID] = activeQueryPeer{generation: accepted.generation, peer: peer}
			r.mutex.Unlock()
		},
		func(accepted acceptedQueryGeneration) bool {
			r.mutex.Lock()
			defer r.mutex.Unlock()
			active, ok := r.activeBySource[accepted.sourceID]
			return ok && active.peer == peer && active.generation == accepted.generation
		},
		func() {
			r.mutex.Lock()
			delete(r.peers, peer)
			for sourceID, active := range r.activeBySource {
				if active.peer == peer {
					delete(r.activeBySource, sourceID)
				}
			}
			r.mutex.Unlock()
		},
	)
	r.mutex.Lock()
	r.peers[peer] = struct{}{}
	r.mutex.Unlock()
	return peer
}

// Disconnect revokes query access when the source registry closes one
// generation.
func (r *InspectorQueryRouter) Disconnect(source SourceDescriptor) {
	r.mutex.Lock()
	active, ok := r.activeBySource[source.SourceID]
	if !ok || active.generation != source.Generation {
		r.mutex.Unlock()
		return
	}
	delete(r.activeBySource, source.SourceID)
	r.mutex.Unlock()
	active.peer.Revoke(source.SourceID, source.Generation)
}

// Close revokes every peer during Worker shutdown.
func (r *InspectorQueryRouter) Close() {
	r.mutex.Lock()
	if r.closed {
		r.mutex.Unlock()
		return
	}
	r.closed = true
	peers := make([]*InspectorQueryPeer, 0, len(r.peers))
	for peer := range r.peers {
		peers = append(peers, peer)
	}
	r.activeBySource = map[string]activeQueryPeer{}
	r.mutex.Unlock()
	for _, peer := range peers {
		peer.Close()
	}
}

// InspectorQueryPeer is the query protocol state associated with exactly one
// source carrier.
type InspectorQueryPeer struct {
	reader       CordisRuntimeTreeReader
	maxFrame     int
	transport    InspectorQueryPeerTransport
	register     func(accepted acceptedQueryGeneration)
	isRegistered func(accepted acceptedQueryGeneration) bool
	unregister   func()

	mutex    sync.Mutex
	accepted *acceptedQueryGeneration
	inFlight map[string]acceptedQueryGeneration
	closed   bool
}

func newInspectorQueryPeer(
	reader CordisRuntimeTreeReader,
	maxFrameBytes int,
	transport InspectorQueryPeerTransport,
	register func(accepted acceptedQueryGeneration),
	isRegistered func(accepted acceptedQueryGeneration) bool,
	unregister func(),
) *InspectorQueryPeer {
	return &InspectorQueryPeer{
		reader: reader, maxFrame: maxFrameBytes, transport: transport,
		register: register, isRegistered: isRegistered, unregister: unregister,
		inFlight: map[string]acceptedQueryGeneration{},
	}
}

// Accept admits the source generation after the source registry accepts it.
func (p *InspectorQueryPeer) Accept(sourceID string, generation string) {
	p.mutex.Lock()
	if p.closed {
		p.mutex.Unlock()
		return
	}
	accepted := acceptedQueryGeneration{sourceID: sourceID, generation: generation}
	p.accepted = &accepted
	p.inFlight = map[string]acceptedQueryGeneration{}
	p.mutex.Unlock()
	p.register(accepted)
}

// Revoke revokes one generation while leaving its carrier available for a later
// source/open.
func (p *InspectorQueryPeer) Revoke(sourceID string, generation string) {
	p.mutex.Lock()
	if p.accepted == nil || p.accepted.sourceID != sourceID || p.accepted.generation != generation {
		p.mutex.Unlock()
		return
	}
	p.accepted = nil
	p.inFlight = map[string]acceptedQueryGeneration{}
	p.mutex.Unlock()
}

// Receive consumes a decoded carrier value when it belongs to the query
// protocol.
func (p *InspectorQueryPeer) Receive(value sessionformat.Value) bool {
	if !IsQueryRequestEnvelope(value) {
		return false
	}
	frame, err := ParseQueryRequestFrame(value)
	if err == nil {
		if size := JSONByteLength(value); size > p.maxFrame {
			err = protocolError(fmt.Sprintf("inspector protocol: query request exceeds %d bytes", p.maxFrame))
		}
	}
	p.mutex.Lock()
	accepted := p.accepted
	closed := p.closed
	p.mutex.Unlock()
	if err != nil {
		p.rejectMalformed(value, err)
		return true
	}
	if closed || accepted == nil || !p.isRegistered(*accepted) ||
		accepted.sourceID != frame.SourceID || accepted.generation != frame.Generation {
		identity := QueryFrameIdentity{
			SourceID: frame.SourceID, Generation: frame.Generation, RequestID: frame.RequestID,
		}
		p.sendFailure(identity, QueryErrorStaleSource,
			"Inspector query does not belong to the accepted source generation")
		return true
	}
	p.mutex.Lock()
	_, duplicate := p.inFlight[frame.RequestID]
	if !duplicate {
		p.inFlight[frame.RequestID] = *accepted
	}
	p.mutex.Unlock()
	if duplicate {
		identity := QueryFrameIdentity{
			SourceID: frame.SourceID, Generation: frame.Generation, RequestID: frame.RequestID,
		}
		p.sendFailure(identity, QueryErrorInvalidRequest, "Inspector query requestId is already in flight")
		return true
	}
	p.execute(frame, *accepted)
	return true
}

// Close stops this peer and suppresses completion from in-flight readers.
func (p *InspectorQueryPeer) Close() {
	p.mutex.Lock()
	if p.closed {
		p.mutex.Unlock()
		return
	}
	p.closed = true
	p.accepted = nil
	p.inFlight = map[string]acceptedQueryGeneration{}
	p.mutex.Unlock()
	p.unregister()
}

func (p *InspectorQueryPeer) execute(frame QueryRequestFrame, accepted acceptedQueryGeneration) {
	tree, err := p.reader.GetTree()
	if err != nil {
		if p.canReply(frame, accepted) {
			p.sendFailure(identityOf(frame), QueryErrorInternalError, err.Error())
		}
		p.clearInFlight(frame.RequestID, accepted)
		return
	}
	if !p.canReply(frame, accepted) {
		p.clearInFlight(frame.RequestID, accepted)
		return
	}
	response := QueryResponseFrame{
		SourceID: frame.SourceID, Generation: frame.Generation, RequestID: frame.RequestID,
		OK:     true,
		Result: &InspectorQueryResult{Op: frame.Query.Op, Tree: &tree},
	}
	if size := JSONByteLength(response.Object()); size > p.maxFrame {
		p.sendFailure(identityOf(frame), QueryErrorResultTooLarge,
			fmt.Sprintf("Inspector query result exceeds %d bytes", p.maxFrame))
		p.clearInFlight(frame.RequestID, accepted)
		return
	}
	p.deliver(response)
	p.clearInFlight(frame.RequestID, accepted)
}

func (p *InspectorQueryPeer) clearInFlight(requestID string, accepted acceptedQueryGeneration) {
	p.mutex.Lock()
	if current, ok := p.inFlight[requestID]; ok && current == accepted {
		delete(p.inFlight, requestID)
	}
	p.mutex.Unlock()
}

func (p *InspectorQueryPeer) rejectMalformed(value sessionformat.Value, err error) {
	identity, identityErr := ParseQueryFrameIdentity(value)
	if identityErr != nil {
		p.rejectTransport(1008, err.Error())
		return
	}
	p.sendFailure(identity, QueryErrorInvalidRequest, err.Error())
}

func (p *InspectorQueryPeer) sendFailure(identity QueryFrameIdentity, code string, message string) {
	p.mutex.Lock()
	closed := p.closed
	p.mutex.Unlock()
	if closed {
		return
	}
	response := QueryResponseFrame{
		SourceID: identity.SourceID, Generation: identity.Generation, RequestID: identity.RequestID,
		Error: &InspectorQueryError{Code: code, Message: message},
	}
	if size := JSONByteLength(response.Object()); size > p.maxFrame {
		p.rejectTransport(1009, "Inspector query error exceeds the frame limit")
		return
	}
	p.deliver(response)
}

func (p *InspectorQueryPeer) canReply(frame QueryRequestFrame, accepted acceptedQueryGeneration) bool {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	if p.closed || p.accepted == nil || *p.accepted != accepted || !p.isRegistered(accepted) {
		return false
	}
	current, ok := p.inFlight[frame.RequestID]
	return ok && current == accepted
}

func (p *InspectorQueryPeer) deliver(frame QueryResponseFrame) {
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				p.rejectTransport(1011, fmt.Sprintf("%v", recovered))
			}
		}()
		p.transport.Send(frame)
	}()
}

func (p *InspectorQueryPeer) rejectTransport(code int, reason string) {
	p.Close()
	if len(reason) > 123 {
		reason = reason[:123]
	}
	defer func() { _ = recover() }()
	p.transport.Close(code, reason)
}

func identityOf(frame QueryRequestFrame) QueryFrameIdentity {
	return QueryFrameIdentity{
		SourceID: frame.SourceID, Generation: frame.Generation, RequestID: frame.RequestID,
	}
}
