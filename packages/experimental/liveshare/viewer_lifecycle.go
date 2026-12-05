// Port of DSH packages/experimental/liveshare/src/host/viewer-lifecycle.ts.
//
// Lifecycle state of one viewer reader: streams, calls, reader Peers, and share
// refusals. Every viewer request is admitted against the share's lifecycle here,
// and every resource a request opens is released from this module.

package liveshare

import (
	"context"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
)

// ViewerStreamIdleTTL is how long one open viewer stream may stay unpolled
// before this host releases it.
const ViewerStreamIdleTTL = 120 * time.Second

// streamSweepInterval is how often open streams are checked against the idle
// TTL.
const streamSweepInterval = 30 * time.Second

// ShareLifecycleRefusal is the refusal one share's own lifecycle applies,
// whatever a viewer asks through it.
func ShareLifecycleRefusal(share *ForkShareState) *ViewerAnswer {
	if share == nil {
		return nil
	}
	if share.Stopped {
		return &ViewerAnswer{Status: 403, Body: map[string]any{"error": "share-stopped",
			"message": "this share is stopped"}}
	}
	if IsExpired(share.ExpiresAt, nowTime()) {
		return &ViewerAnswer{Status: 403, Body: map[string]any{"error": "share-expired",
			"message": "this share has expired"}}
	}
	return nil
}

// streamPull is one owned pull of an open stream.
type streamPull struct {
	done  chan struct{}
	value any
	ok    bool
	err   error
}

// OpenStream is one stream this reader holds open for a viewer page.
type OpenStream struct {
	ShareID  string
	ID       int64
	Endpoint string
	// Actor is the identity the stream opened as, re-checked on every poll.
	Actor        liveshareprotocol.ShareRpcActor
	Cancel       context.CancelCauseFunc
	Context      context.Context
	Stream       gateway.RemoteStream
	Pending      *streamPull
	LastPolledAt time.Time
}

// readerPeer is the Peer one reader of one share speaks for.
type readerPeer struct {
	shareID string
	actor   liveshareprotocol.ShareRpcActor
	peer    connection.PeerScope
}

// ViewerCall is one viewer call this reader is serving.
type ViewerCall struct {
	ShareID    string
	Actor      liveshareprotocol.ShareRpcActor
	Cancel     context.CancelCauseFunc
	Signal     context.Context
	Refreshing bool
}

// OpeningReservation is a stream opening reserved before the gateway answers.
type OpeningReservation struct {
	ShareID string
	Actor   liveshareprotocol.ShareRpcActor
	Cancel  context.CancelCauseFunc
	Context context.Context
}

// ViewerLifecycle is the lifecycle state and refusal answers one viewer reader
// exposes.
type ViewerLifecycle struct {
	deps ViewerReadDeps

	mu          sync.Mutex
	streams     map[string]*OpenStream
	calls       map[*ViewerCall]bool
	opening     map[string]*OpeningReservation
	enforcement map[string]func()
	peers       map[string]*readerPeer
	sweepStop   chan struct{}
}

// NewViewerLifecycle builds the lifecycle state of one viewer reader.
func NewViewerLifecycle(deps ViewerReadDeps) *ViewerLifecycle {
	return &ViewerLifecycle{deps: deps, streams: map[string]*OpenStream{}, calls: map[*ViewerCall]bool{},
		opening: map[string]*OpeningReservation{}, enforcement: map[string]func(){}, peers: map[string]*readerPeer{}}
}

// streamKey is one open stream's key within one share.
func streamKey(shareID string, id int64) string {
	return shareID + "\x00" + itoa64(id)
}

// actorIdentityKey is the canonical identity key of one Relay actor.
func actorIdentityKey(actor liveshareprotocol.ShareRpcActor) string {
	return liveshareprotocol.IdentityKeyOf(liveshareprotocol.IdentityTriple{ProviderID: actor.ProviderID,
		TenantID: actor.TenantID, SubjectID: actor.SubjectID})
}

// sameActor reports whether two Relay actors are the same identity.
func sameActor(left, right liveshareprotocol.ShareRpcActor) bool {
	return actorIdentityKey(left) == actorIdentityKey(right)
}

// itoa64 renders one int64 (keys only).
func itoa64(value int64) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	digits := []byte{}
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	if negative {
		return "-" + string(digits)
	}
	return string(digits)
}

// RefreshAdmission refreshes authoritative admission, marking the call whose
// signal it is as refreshing.
func (l *ViewerLifecycle) RefreshAdmission(shareID string, signal context.Context) error {
	if l.deps.RefreshAdmission == nil {
		return nil
	}
	l.mu.Lock()
	var current *ViewerCall
	for call := range l.calls {
		if call.Signal == signal {
			current = call
			break
		}
	}
	if current != nil {
		current.Refreshing = true
	}
	l.mu.Unlock()
	err := l.deps.RefreshAdmission(shareID, signal)
	if current != nil {
		l.mu.Lock()
		current.Refreshing = false
		l.mu.Unlock()
	}
	return err
}

// cancelCalls aborts pending calls, optionally only one viewer's.
func (l *ViewerLifecycle) cancelCalls(shareID string, actor *liveshareprotocol.ShareRpcActor) {
	l.mu.Lock()
	var cancelled []*ViewerCall
	for call := range l.calls {
		if call.ShareID != shareID || (actor != nil && !sameActor(call.Actor, *actor)) {
			continue
		}
		delete(l.calls, call)
		cancelled = append(cancelled, call)
	}
	l.mu.Unlock()
	for _, call := range cancelled {
		reason := "Share access ended"
		if actor != nil {
			reason = "Viewer access ended"
		}
		call.Cancel(nil)
		_ = reason
	}
}

// ShareRefusal is the answer refusing one viewer request over a share this host
// may no longer serve it through.
func (l *ViewerLifecycle) ShareRefusal(shareID string, actor liveshareprotocol.ShareRpcActor) *ViewerAnswer {
	var state *ForkShareState
	if l.deps.ForkStateOf != nil {
		state = l.deps.ForkStateOf(shareID)
	}
	if lifecycle := ShareLifecycleRefusal(state); lifecycle != nil {
		return lifecycle
	}
	if l.deps.ViewerStillAdmitted == nil {
		return nil
	}
	if l.deps.ViewerStillAdmitted(shareID, actor) {
		return nil
	}
	return &ViewerAnswer{Status: 403, Body: map[string]any{"error": "viewer-not-authorized",
		"message": "this viewer no longer holds access to this share"}}
}

// AccessRefusal is the policy's refusal of one reader prompt or cancel on one
// Session, as the page's refusal answer.
func (l *ViewerLifecycle) AccessRefusal(shareID string, actor liveshareprotocol.ShareRpcActor, action, sessionID string,
	concrete bool) *ViewerAnswer {
	if l.deps.WriteRefusal == nil {
		return nil
	}
	reason := l.deps.WriteRefusal(ShareViewerPrincipalOf(shareID, actor), action, sessionID, concrete)
	if reason == "" {
		return nil
	}
	return &ViewerAnswer{Status: 403, Body: map[string]any{"error": reason}}
}

// TrustedState is the share's lifecycle refusal followed by the policy's write
// refusal.
func (l *ViewerLifecycle) TrustedState(shareID string, actor liveshareprotocol.ShareRpcActor, action, source string) *ViewerAnswer {
	if refusal := l.ShareRefusal(shareID, actor); refusal != nil {
		return refusal
	}
	return l.AccessRefusal(shareID, actor, action, source, true)
}

// BeginCall tracks one call as in flight.
func (l *ViewerLifecycle) BeginCall(shareID string, actor liveshareprotocol.ShareRpcActor, cancel context.CancelCauseFunc,
	signal context.Context) *ViewerCall {
	call := &ViewerCall{ShareID: shareID, Actor: actor, Cancel: cancel, Signal: signal}
	l.mu.Lock()
	l.calls[call] = true
	l.mu.Unlock()
	return call
}

// EndCall stops tracking one call.
func (l *ViewerLifecycle) EndCall(call *ViewerCall) {
	l.mu.Lock()
	delete(l.calls, call)
	l.mu.Unlock()
}

// PeerFor is the Peer one reader of one share speaks for, created on its first
// dispatch.
func (l *ViewerLifecycle) PeerFor(shareID string, actor liveshareprotocol.ShareRpcActor) connection.PeerScope {
	if l.deps.Connection == nil {
		return nil
	}
	key := shareID + "\x00" + actorIdentityKey(actor)
	l.mu.Lock()
	held := l.peers[key]
	l.mu.Unlock()
	if held != nil && !peerAborted(held.peer) {
		return held.peer
	}
	principal := protocol.Principal{Kind: ShareViewerKind, ShareID: shareID, ShareActor: &protocol.SharePrincipalActor{
		ProviderID: actor.ProviderID, TenantID: actor.TenantID, SubjectID: actor.SubjectID, DisplayName: actor.DisplayName}}
	peer, err := l.deps.Connection.CreatePeer(l.deps.Context, connection.PeerOptions{Principal: principal})
	if err != nil {
		return nil
	}
	l.mu.Lock()
	l.peers[key] = &readerPeer{shareID: shareID, actor: actor, peer: peer}
	l.mu.Unlock()
	return peer
}

// peerAborted reports a disposed Peer.
func peerAborted(peer connection.PeerScope) bool {
	if peer == nil {
		return true
	}
	signal := peer.Signal()
	return signal != nil && signal.Err() != nil
}

// DisposePeers disposes every tracked reader Peer that matches.
func (l *ViewerLifecycle) DisposePeers(matches func(readerPeer) bool) {
	l.mu.Lock()
	var dispose []connection.PeerScope
	for key, entry := range l.peers {
		if !matches(*entry) {
			continue
		}
		delete(l.peers, key)
		dispose = append(dispose, entry.peer)
	}
	l.mu.Unlock()
	for _, peer := range dispose {
		if peer != nil {
			_ = peer.Dispose()
		}
	}
}

// StreamOf returns one open stream.
func (l *ViewerLifecycle) StreamOf(shareID string, id int64) *OpenStream {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.streams[streamKey(shareID, id)]
}

// OpeningOf returns one reserved stream opening.
func (l *ViewerLifecycle) OpeningOf(shareID string, id int64) *OpeningReservation {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.opening[streamKey(shareID, id)]
}

// ReserveOpening reserves one stream id before the gateway answers.
func (l *ViewerLifecycle) ReserveOpening(shareID string, id int64, reservation *OpeningReservation) {
	l.mu.Lock()
	l.opening[streamKey(shareID, id)] = reservation
	l.mu.Unlock()
}

// ReleaseOpening drops one opening reservation when it is still the one held.
func (l *ViewerLifecycle) ReleaseOpening(shareID string, id int64, reservation *OpeningReservation) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	key := streamKey(shareID, id)
	if l.opening[key] != reservation {
		return false
	}
	delete(l.opening, key)
	return true
}

// RegisterStream records one opened stream and arms the idle sweep.
func (l *ViewerLifecycle) RegisterStream(stream *OpenStream) {
	l.mu.Lock()
	l.streams[streamKey(stream.ShareID, stream.ID)] = stream
	arm := l.sweepStop == nil
	if arm {
		l.sweepStop = make(chan struct{})
	}
	stop := l.sweepStop
	l.mu.Unlock()
	if arm {
		go l.sweep(stop)
	}
}

// sweep releases every stream no page has polled within the idle TTL.
func (l *ViewerLifecycle) sweep(stop <-chan struct{}) {
	ticker := time.NewTicker(streamSweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			l.SweepIdleStreams()
		}
	}
}

// SweepIdleStreams releases every idle stream once.
func (l *ViewerLifecycle) SweepIdleStreams() {
	now := time.Now()
	l.mu.Lock()
	var idle []*OpenStream
	for key, stream := range l.streams {
		if now.Sub(stream.LastPolledAt) <= ViewerStreamIdleTTL {
			continue
		}
		delete(l.streams, key)
		idle = append(idle, stream)
	}
	stopSweep := len(l.streams) == 0 && l.sweepStop != nil
	if stopSweep {
		close(l.sweepStop)
		l.sweepStop = nil
	}
	l.mu.Unlock()
	for _, stream := range idle {
		stream.Cancel(nil)
		if stream.Stream != nil {
			stream.Stream.Close()
		}
	}
}

// Release releases one stream and the upstream subscription it holds.
func (l *ViewerLifecycle) Release(shareID string, id int64) {
	key := streamKey(shareID, id)
	l.mu.Lock()
	reserved := l.opening[key]
	if reserved != nil {
		delete(l.opening, key)
	}
	stream := l.streams[key]
	if stream != nil {
		delete(l.streams, key)
	}
	stopSweep := len(l.streams) == 0 && l.sweepStop != nil
	if stopSweep {
		close(l.sweepStop)
		l.sweepStop = nil
	}
	l.mu.Unlock()
	if reserved != nil {
		reserved.Cancel(nil)
	}
	if stream != nil {
		stream.Cancel(nil)
		if stream.Stream != nil {
			stream.Stream.Close()
		}
	}
}

// StreamIsCurrent reports whether one stream is still the open one under its
// key.
func (l *ViewerLifecycle) StreamIsCurrent(shareID string, id int64, stream *OpenStream) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return stream.Context.Err() == nil && l.streams[streamKey(shareID, id)] == stream
}

// ArmSweep arms the timer that reclaims streams nothing polls.
func (l *ViewerLifecycle) ArmSweep() {
	l.mu.Lock()
	if l.sweepStop != nil {
		l.mu.Unlock()
		return
	}
	l.sweepStop = make(chan struct{})
	stop := l.sweepStop
	l.mu.Unlock()
	go l.sweep(stop)
}

// HoldEnforcement keeps one child's enforcement release until its share or
// reader ends.
func (l *ViewerLifecycle) HoldEnforcement(childSessionID string, release func()) {
	l.mu.Lock()
	l.enforcement[childSessionID] = release
	l.mu.Unlock()
}

// CancelPendingCalls cancels pending calls without releasing retained streams.
func (l *ViewerLifecycle) CancelPendingCalls(shareID string) {
	l.cancelCalls(shareID, nil)
}

// RecheckAdmission ends only calls, streams, and reader Peers whose reader lost
// admission.
func (l *ViewerLifecycle) RecheckAdmission(shareID string) {
	l.mu.Lock()
	var calls []*ViewerCall
	for call := range l.calls {
		if call.ShareID == shareID && !call.Refreshing {
			calls = append(calls, call)
		}
	}
	var streams []*OpenStream
	for _, stream := range l.streams {
		if stream.ShareID == shareID {
			streams = append(streams, stream)
		}
	}
	var openings []*OpeningReservation
	for _, reserved := range l.opening {
		if reserved.ShareID == shareID {
			openings = append(openings, reserved)
		}
	}
	l.mu.Unlock()
	for _, call := range calls {
		if l.ShareRefusal(shareID, call.Actor) != nil {
			call.Cancel(nil)
		}
	}
	for _, stream := range streams {
		if l.ShareRefusal(shareID, stream.Actor) != nil {
			l.Release(shareID, stream.ID)
		}
	}
	for _, reserved := range openings {
		if l.ShareRefusal(shareID, reserved.Actor) != nil {
			l.mu.Lock()
			for key, candidate := range l.opening {
				if candidate == reserved {
					delete(l.opening, key)
				}
			}
			l.mu.Unlock()
			reserved.Cancel(nil)
		}
	}
	l.DisposePeers(func(entry readerPeer) bool {
		return entry.shareID == shareID && l.ShareRefusal(shareID, entry.actor) != nil
	})
}

// CloseShare cancels pending calls, releases every stream, and disposes every
// reader Peer of one share.
func (l *ViewerLifecycle) CloseShare(shareID string) {
	l.cancelCalls(shareID, nil)
	l.mu.Lock()
	var openings []*OpeningReservation
	for key, reserved := range l.opening {
		if reserved.ShareID == shareID {
			delete(l.opening, key)
			openings = append(openings, reserved)
		}
	}
	var streams []*OpenStream
	for key, stream := range l.streams {
		if stream.ShareID == shareID {
			delete(l.streams, key)
			streams = append(streams, stream)
		}
	}
	var enforcements []func()
	for childSessionID, release := range l.enforcement {
		child := l.deps.Forks.Find(childSessionID)
		if child == nil || child.ShareID != shareID {
			continue
		}
		delete(l.enforcement, childSessionID)
		enforcements = append(enforcements, release)
	}
	stopSweep := len(l.streams) == 0 && l.sweepStop != nil
	if stopSweep {
		close(l.sweepStop)
		l.sweepStop = nil
	}
	l.mu.Unlock()
	for _, reserved := range openings {
		reserved.Cancel(nil)
	}
	for _, stream := range streams {
		stream.Cancel(nil)
		if stream.Stream != nil {
			stream.Stream.Close()
		}
	}
	l.DisposePeers(func(entry readerPeer) bool { return entry.shareID == shareID })
	for _, release := range enforcements {
		release()
	}
}

// CloseViewerStreams cancels pending calls, releases every stream, and disposes
// the Peer of one reader of one share.
func (l *ViewerLifecycle) CloseViewerStreams(shareID string, viewer liveshareprotocol.ShareRpcActor) int {
	l.cancelCalls(shareID, &viewer)
	released := 0
	l.mu.Lock()
	var openings []*OpeningReservation
	for key, reserved := range l.opening {
		if reserved.ShareID != shareID || !sameActor(reserved.Actor, viewer) {
			continue
		}
		delete(l.opening, key)
		openings = append(openings, reserved)
		released++
	}
	var streams []*OpenStream
	for key, stream := range l.streams {
		if stream.ShareID != shareID || !sameActor(stream.Actor, viewer) {
			continue
		}
		delete(l.streams, key)
		streams = append(streams, stream)
		released++
	}
	stopSweep := len(l.streams) == 0 && l.sweepStop != nil
	if stopSweep {
		close(l.sweepStop)
		l.sweepStop = nil
	}
	l.mu.Unlock()
	for _, reserved := range openings {
		reserved.Cancel(nil)
	}
	for _, stream := range streams {
		stream.Cancel(nil)
		if stream.Stream != nil {
			stream.Stream.Close()
		}
	}
	l.DisposePeers(func(entry readerPeer) bool {
		return entry.shareID == shareID && sameActor(entry.actor, viewer)
	})
	return released
}

// Close cancels pending calls, releases every open stream, and disposes every
// reader Peer.
func (l *ViewerLifecycle) Close() {
	l.mu.Lock()
	calls := make([]*ViewerCall, 0, len(l.calls))
	for call := range l.calls {
		calls = append(calls, call)
	}
	l.calls = map[*ViewerCall]bool{}
	openings := make([]*OpeningReservation, 0, len(l.opening))
	for _, reserved := range l.opening {
		openings = append(openings, reserved)
	}
	l.opening = map[string]*OpeningReservation{}
	streams := make([]*OpenStream, 0, len(l.streams))
	for _, stream := range l.streams {
		streams = append(streams, stream)
	}
	l.streams = map[string]*OpenStream{}
	enforcements := make([]func(), 0, len(l.enforcement))
	for _, release := range l.enforcement {
		enforcements = append(enforcements, release)
	}
	l.enforcement = map[string]func(){}
	if l.sweepStop != nil {
		close(l.sweepStop)
		l.sweepStop = nil
	}
	l.mu.Unlock()
	for _, call := range calls {
		call.Cancel(nil)
	}
	for _, reserved := range openings {
		reserved.Cancel(nil)
	}
	for _, stream := range streams {
		stream.Cancel(nil)
		if stream.Stream != nil {
			stream.Stream.Close()
		}
	}
	l.DisposePeers(func(readerPeer) bool { return true })
	for _, release := range enforcements {
		release()
	}
}
